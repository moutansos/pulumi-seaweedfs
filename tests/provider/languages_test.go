package provider_test

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moutansos/pulumi-seaweedfs/tests/fixture"
)

// language prepares a copy of one example to run against the SDK packages
// built by `make build-sdks`, never against a registry.
type language struct {
	dir     string
	prepare func(t *testing.T, s *stack, p sdkPackages)
	// published prepares the example to use the released SDK from its public
	// registry; nil when the language has no published package.
	published func(t *testing.T, s *stack, version string)
}

// sdkPackages locates the output of `make build-sdks`.
type sdkPackages struct {
	dir   string // npm tarball, Python wheel, NuGet package
	maven string // Maven repository with the Java SDK
	nuget string // NuGet global packages folder for the tests
}

var languages = []language{
	{dir: "yaml"},
	{dir: "go", prepare: func(t *testing.T, s *stack, _ sdkPackages) {
		s.tool("go", "mod", "edit", "-replace=github.com/moutansos/pulumi-seaweedfs/sdk="+filepath.Join(repoRoot, "sdk"))
	}, published: func(t *testing.T, s *stack, version string) {
		// The documented steps for a consumer of the tagged module.
		if gomod := readFile(t, filepath.Join(s.dir, "go.mod")); !strings.Contains(gomod, "\tgithub.com/moutansos/pulumi-seaweedfs/sdk v"+version+"\n") {
			t.Fatalf("the Go example does not require SDK v%s:\n%s", version, gomod)
		}
		s.tool("go", "mod", "edit", "-dropreplace=github.com/moutansos/pulumi-seaweedfs/sdk")
		s.tool("go", "mod", "tidy")
	}},
	{dir: "typescript", prepare: func(t *testing.T, s *stack, p sdkPackages) {
		npmInstall(t, s, p)
		// Type-check the strict project; Pulumi itself runs it with ts-node.
		s.tool("npx", "--no-install", "tsc", "--noEmit")
	}, published: func(t *testing.T, s *stack, _ string) {
		s.tool("npm", "install", "--no-audit", "--no-fund")
		s.tool("npx", "--no-install", "tsc", "--noEmit")
	}},
	{dir: "javascript", prepare: npmInstall, published: func(t *testing.T, s *stack, _ string) {
		s.tool("npm", "install", "--no-audit", "--no-fund")
	}},
	{dir: "python", prepare: func(t *testing.T, s *stack, p sdkPackages) {
		// The wheel by path, so pip never looks for the SDK on PyPI.
		s.tool("python3", "-m", "venv", "venv")
		s.tool(filepath.Join("venv", "bin", "pip"), "install", "--quiet", onePackage(t, p.dir, "pulumi_seaweedfs-*.whl"),
			"-r", "requirements.txt")
	}},
	{dir: "csharp", prepare: dotnetBuild, published: dotnetPublished},
	// F# checks that the shared assembly works from a second .NET language.
	{dir: "fsharp", prepare: dotnetBuild, published: dotnetPublished},
	{dir: "java", prepare: func(t *testing.T, s *stack, p sdkPackages) {
		// The SDK's group resolves only from the local build, never Maven Central.
		gradle := readFile(t, filepath.Join(s.dir, "build.gradle"))
		s.writeFile("build.gradle", strings.Replace(gradle, "mavenCentral()", `exclusiveContent {
        forRepository { maven { url = uri("`+filepath.ToSlash(p.maven)+`") } }
        filter { includeGroup("io.github.moutansos") }
    }
    mavenCentral()`, 1))
		// A daemon would outlive the test with the stack's secrets in its environment.
		s.setEnv("GRADLE_OPTS=-Dorg.gradle.daemon=false")
	}},
	{dir: "hcl"},
}

// TestLanguages runs the four-resource example in every language against one
// gateway: update, access check, clean second preview, refresh, unchanged
// update, and destroy.
//
// With SDK_SOURCE=published, it instead installs SDK_VERSION of each published
// SDK from its public registry, in a clean project with an empty plugin cache,
// so the CLI downloads the plugin from the release.
func TestLanguages(t *testing.T) {
	requireTools(t)
	if os.Getenv("SDK_SOURCE") == "published" {
		testPublished(t, os.Getenv("SDK_VERSION"))
		return
	}
	p := sdkPackages{dir: os.Getenv("SDK_PACKAGES_DIR"), maven: os.Getenv("SDK_MAVEN_REPO")}
	if p.dir == "" || p.maven == "" {
		msg := "SDK_PACKAGES_DIR and SDK_MAVEN_REPO must be set; run `make test-languages`"
		if os.Getenv("SEAWEEDFS_FIXTURE_REQUIRED") != "" {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}
	// A package rebuilt with the same version must not be served from a cache.
	p.nuget = filepath.Join(filepath.Dir(p.dir), "nuget-packages")
	if err := os.RemoveAll(filepath.Join(p.nuget, "moutansos.seaweedfs")); err != nil {
		t.Fatal(err)
	}
	gw := fixture.Start(t, fixture.Options{})
	for _, lang := range languages {
		t.Run(lang.dir, func(t *testing.T) {
			t.Parallel()
			s := newStack(t, gw, exampleFiles(t, lang.dir))
			s.setEnv("NUGET_PACKAGES="+p.nuget, "DOTNET_CLI_TELEMETRY_OPTOUT=1", "DOTNET_NOLOGO=1")
			if lang.prepare != nil {
				lang.prepare(t, s, p)
			}
			runExample(t, gw, s)
		})
	}
}

func testPublished(t *testing.T, version string) {
	if version == "" {
		t.Fatal("SDK_SOURCE=published needs SDK_VERSION")
	}
	gw := fixture.Start(t, fixture.Options{})
	for _, lang := range languages {
		t.Run(lang.dir, func(t *testing.T) {
			if lang.published == nil {
				t.Skip("no published package")
			}
			t.Parallel()
			s := newStackWith(t, gw, exampleFiles(t, lang.dir), true)
			s.setEnv("NUGET_PACKAGES="+filepath.Join(s.root, "nuget"), "DOTNET_CLI_TELEMETRY_OPTOUT=1", "DOTNET_NOLOGO=1",
				"GOFLAGS=-mod=mod")
			lang.published(t, s, version)
			runExample(t, gw, s)
		})
	}
}

func runExample(t *testing.T, gw *fixture.Gateway, s *stack) {
	name, user := fixture.RandomName("ex-", 12), fixture.RandomName("ex-", 8)
	s.must("config", "set", "bucketName", name)
	s.must("config", "set", "userName", user)
	s.up()
	if !bucketExists(t, gw, name) || !userExists(t, gw, user) {
		t.Fatal("example did not create its bucket and user")
	}
	if got := s.output("arn"); got != "arn:aws:s3:::"+name {
		t.Errorf("arn = %q", got)
	}
	if got := s.output("bucketName"); got != name {
		t.Errorf("bucketName = %q", got)
	}
	if got := s.output("userName"); got != user {
		t.Errorf("userName = %q", got)
	}
	key := fixture.Credentials{AccessKeyID: s.output("accessKeyId"), SecretAccessKey: s.secretOutput("secretAccessKey")}
	// Writes and removes only its own test objects.
	assertKeyScopedTo(t, gw, key, name, false)
	if strings.Contains(s.stateFiles(), key.SecretAccessKey) {
		t.Error("the issued secret is stored in plaintext in the state backend")
	}

	s.must("preview", "--expect-no-changes")
	s.must("refresh", "--yes", "--expect-no-changes")
	s.must("up", "--yes", "--expect-no-changes")
	if got := s.output("accessKeyId"); got != key.AccessKeyID {
		t.Errorf("an unchanged update replaced the key: %s -> %s", key.AccessKeyID, got)
	}
	s.must("destroy", "--yes", "--skip-preview")
	if bucketExists(t, gw, name) || userExists(t, gw, user) {
		t.Fatal("destroy left the example's bucket or user")
	}
}

// exampleFiles reads an example's sources, skipping dependency and build
// directories left by running it locally.
func exampleFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	src := filepath.Join(repoRoot, "examples", dir)
	files := map[string]string{}
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "venv", "bin", "obj", "build", ".gradle":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), "Pulumi.") && d.Name() != "Pulumi.yaml" {
			return nil // stack settings from a local run
		}
		rel, _ := filepath.Rel(src, path)
		files[rel] = readFile(t, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func npmInstall(t *testing.T, s *stack, p sdkPackages) {
	t.Helper()
	s.tool("npm", "pkg", "set", "dependencies.@moutansos/pulumi-seaweedfs=file:"+onePackage(t, p.dir, "moutansos-pulumi-seaweedfs-*.tgz"))
	s.tool("npm", "install", "--no-audit", "--no-fund", "--no-package-lock")
}

// onePackage returns the single file in dir matching pattern.
func onePackage(t *testing.T, dir, pattern string) string {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(dir, pattern))
	if len(matches) != 1 {
		t.Fatalf("want one %s in %s, found %v", pattern, dir, matches)
	}
	return matches[0]
}

func dotnetBuild(t *testing.T, s *stack, p sdkPackages) {
	t.Helper()
	s.writeFile("nuget.config", `<?xml version="1.0" encoding="utf-8"?>
<configuration>
  <packageSources>
    <clear />
    <add key="local" value="`+p.dir+`" />
    <add key="nuget.org" value="https://api.nuget.org/v3/index.json" />
  </packageSources>
  <packageSourceMapping>
    <packageSource key="local">
      <package pattern="Moutansos.Seaweedfs" />
    </packageSource>
    <packageSource key="nuget.org">
      <package pattern="*" />
    </packageSource>
  </packageSourceMapping>
</configuration>
`)
	s.tool("dotnet", "build", "--nologo")
}

// dotnetPublished builds against nuget.org only, with an empty package cache.
func dotnetPublished(t *testing.T, s *stack, _ string) {
	t.Helper()
	s.tool("dotnet", "build", "--nologo")
}

// tool runs a language toolchain command in the project with the stack's
// environment and fails the test on error. Its output is scanned for secrets
// like the Pulumi CLI's.
func (s *stack) tool(name string, args ...string) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = s.dir
	// Only the Pulumi CLI needs the GitHub token, to download the plugin.
	for _, kv := range append(append([]string{}, s.env...), s.extra...) {
		if !strings.HasPrefix(kv, "GITHUB_TOKEN=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	text := string(out)
	s.mu.Lock()
	s.outputs = append(s.outputs, text)
	s.mu.Unlock()
	for _, secret := range s.gw.Secrets() {
		if secret != "" && strings.Contains(text, secret) {
			s.t.Errorf("%s printed a secret", name)
		}
	}
	if err != nil {
		s.t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, s.gw.Redact(text))
	}
}
