package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/moutansos/pulumi-seaweedfs/tests/fixture"
)

// commandTimeout bounds one Pulumi CLI command. The first Go program run
// compiles the Pulumi SDK, which dominates.
const commandTimeout = 10 * time.Minute

var (
	providerBin string
	pulumiBin   string
	repoRoot    string
)

func TestMain(m *testing.M) {
	providerBin = os.Getenv("PROVIDER_BIN")
	pulumiBin = os.Getenv("PULUMI_BIN")
	if wd, err := os.Getwd(); err == nil {
		repoRoot = filepath.Dir(filepath.Dir(wd))
	}
	fixture.Main(m)
}

func requireTools(t *testing.T) {
	t.Helper()
	if providerBin != "" && pulumiBin != "" {
		return
	}
	msg := "PROVIDER_BIN and PULUMI_BIN must be set; run `make test-provider`"
	if os.Getenv("SEAWEEDFS_FIXTURE_REQUIRED") != "" {
		t.Fatal(msg)
	}
	t.Skip(msg)
}

// stack is a Pulumi project and stack in a temporary directory, with its own
// Pulumi home and local state backend.
type stack struct {
	t     *testing.T
	gw    *fixture.Gateway
	root  string
	dir   string
	env   []string
	extra []string // environment for the next commands, set by setEnv

	// downloadPlugin makes the CLI download the plugin as a user's would,
	// instead of using the local build.
	downloadPlugin bool

	mu      sync.Mutex
	outputs []string // every scanned command's output, rechecked at cleanup
}

// newStack copies files into a new project directory, adds the local plugin to
// Pulumi.yaml, and creates a stack configured for gw with the admin
// credentials as secret configuration.
func newStack(t *testing.T, gw *fixture.Gateway, files map[string]string) *stack {
	t.Helper()
	return newStackWith(t, gw, files, false)
}

// newStackWith creates a stack. With downloadPlugin, the project does not
// point at the local plugin build and the CLI may download plugins.
func newStackWith(t *testing.T, gw *fixture.Gateway, files map[string]string, downloadPlugin bool) *stack {
	t.Helper()
	requireTools(t)
	root := t.TempDir()
	s := &stack{t: t, gw: gw, root: root, dir: filepath.Join(root, "project"), downloadPlugin: downloadPlugin}
	if err := os.Mkdir(filepath.Join(root, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		s.writeFile(name, content)
	}
	passphrase, err := fixture.RandomSecret(24)
	if err != nil {
		t.Fatal(err)
	}
	gw.AddSecret(passphrase)
	s.env = append(cleanEnviron(),
		"PATH="+filepath.Dir(pulumiBin)+string(os.PathListSeparator)+os.Getenv("PATH"),
		"PULUMI_HOME="+filepath.Join(root, "home"),
		"PULUMI_BACKEND_URL=file://"+filepath.Join(root, "state"),
		"PULUMI_CONFIG_PASSPHRASE="+passphrase,
		"PULUMI_SKIP_UPDATE_CHECK=true",
		"PULUMI_DIY_BACKEND_NO_LEGACY_WARNING=true",
	)
	if !downloadPlugin {
		s.env = append(s.env, "PULUMI_DISABLE_AUTOMATIC_PLUGIN_ACQUISITION=true")
	}
	// Secrets registered later, such as minted access keys, must not appear in
	// any earlier output either.
	t.Cleanup(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, secret := range gw.Secrets() {
			for _, out := range s.outputs {
				if secret != "" && strings.Contains(out, secret) {
					t.Errorf("a secret appeared in Pulumi CLI output")
					return
				}
			}
		}
	})
	s.must("stack", "init", "test")
	s.must("config", "set", "seaweedfs:endpoint", gw.Endpoint)
	s.must("config", "set", "seaweedfs:allowHttp", "true")
	s.setSecretConfig("seaweedfs:accessKeyId", gw.AdminAccessKeyID)
	s.setSecretConfig("seaweedfs:secretAccessKey", gw.AdminSecretAccessKey)
	return s
}

// writeFile writes a project file. Pulumi.yaml gets the local plugin path.
func (s *stack) writeFile(name, content string) {
	s.t.Helper()
	path := filepath.Join(s.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if name == "Pulumi.yaml" && !s.downloadPlugin {
		content = strings.TrimRight(content, "\n") + "\nplugins:\n  providers:\n    - name: seaweedfs\n      path: " +
			filepath.Dir(providerBin) + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

// writeProgram replaces the project's Pulumi.yaml.
func (s *stack) writeProgram(content string) { s.writeFile("Pulumi.yaml", content) }

// cleanEnviron drops variables that could point the provider, the AWS SDK, or
// the Pulumi CLI at anything other than this test's gateway and state.
func cleanEnviron() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(k, "SEAWEEDFS_"), strings.HasPrefix(k, "AWS_"), strings.HasPrefix(k, "PULUMI_"),
			k == "PATH":
			continue
		}
		env = append(env, kv)
	}
	return env
}

// setSecretConfig passes the value on stdin, so it never appears in argv.
func (s *stack) setSecretConfig(key, value string) {
	s.t.Helper()
	if _, err := s.runInput(value, "config", "set", "--secret", key); err != nil {
		s.t.Fatalf("pulumi config set --secret %s: %v", key, err)
	}
}

// setEnv adds environment variables to later commands.
func (s *stack) setEnv(kv ...string) { s.extra = append(s.extra, kv...) }

// run executes the Pulumi CLI in the project and returns its combined output,
// unredacted so callers can assert that secrets are absent.
func (s *stack) run(args ...string) (string, error) {
	s.t.Helper()
	return s.runInput("", args...)
}

func (s *stack) runInput(stdin string, args ...string) (string, error) {
	s.t.Helper()
	out, err := s.exec(stdin, args...)
	if err != nil {
		s.t.Logf("pulumi %s failed: %v\n%s", s.gw.Redact(strings.Join(args, " ")), err, s.gw.Redact(out))
	}
	return out, err
}

func (s *stack) exec(stdin string, args ...string) (string, error) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, pulumiBin, append([]string{"--non-interactive", "--color=never"}, args...)...)
	cmd.Dir = s.dir
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = append(append([]string{}, s.env...), s.extra...)
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	text := string(out)
	s.mu.Lock()
	s.outputs = append(s.outputs, text)
	s.mu.Unlock()
	for _, secret := range s.gw.Secrets() {
		if secret != "" && strings.Contains(text, secret) {
			s.t.Errorf("pulumi %s printed a secret", args[0])
		}
	}
	return text, err
}

func (s *stack) must(args ...string) string {
	s.t.Helper()
	out, err := s.run(args...)
	if err != nil {
		s.t.Fatalf("pulumi %s: %v", s.gw.Redact(strings.Join(args, " ")), err)
	}
	return out
}

// fails runs a command that must fail and returns its output.
func (s *stack) fails(args ...string) string {
	s.t.Helper()
	out, err := s.exec("", args...)
	if err == nil {
		s.t.Fatalf("pulumi %s succeeded; want failure\n%s", s.gw.Redact(strings.Join(args, " ")), s.gw.Redact(out))
	}
	return out
}

func (s *stack) up(extra ...string) string {
	return s.must(append([]string{"up", "--yes", "--skip-preview"}, extra...)...)
}

// secretOutput reads a secret stack output in plaintext, registers it as a
// secret, and keeps it out of the output scan.
func (s *stack) secretOutput(name string) string {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, pulumiBin, "--non-interactive", "--color=never", "stack", "output", "--show-secrets", name)
	cmd.Dir = s.dir
	cmd.Env = append(append([]string{}, s.env...), s.extra...)
	out, err := cmd.Output()
	if err != nil {
		s.t.Fatalf("pulumi stack output --show-secrets %s: %v", name, err)
	}
	v := strings.TrimSpace(string(out))
	s.gw.AddSecret(v)
	return v
}

func (s *stack) output(name string) string {
	s.t.Helper()
	return strings.TrimSpace(s.must("stack", "output", name))
}

// resources returns the URNs of the stack's custom resources by type.
func (s *stack) resources(typ string) []string {
	s.t.Helper()
	out := s.must("stack", "export")
	var dep struct {
		Deployment struct {
			Resources []struct {
				URN  string `json:"urn"`
				Type string `json:"type"`
			} `json:"resources"`
		} `json:"deployment"`
	}
	if err := json.Unmarshal([]byte(out), &dep); err != nil {
		s.t.Fatalf("stack export: %v", err)
	}
	var urns []string
	for _, r := range dep.Deployment.Resources {
		if r.Type == typ {
			urns = append(urns, r.URN)
		}
	}
	return urns
}

// resourceOutputs returns the outputs of the first resource of type typ.
func (s *stack) resourceOutputs(typ string) map[string]any {
	s.t.Helper()
	var dep struct {
		Deployment struct {
			Resources []struct {
				Type    string         `json:"type"`
				Outputs map[string]any `json:"outputs"`
			} `json:"resources"`
		} `json:"deployment"`
	}
	if err := json.Unmarshal([]byte(s.must("stack", "export")), &dep); err != nil {
		s.t.Fatalf("stack export: %v", err)
	}
	for _, r := range dep.Deployment.Resources {
		if r.Type == typ {
			return r.Outputs
		}
	}
	s.t.Fatalf("no %s in state", typ)
	return nil
}

// stateFiles returns the raw contents of everything in the state backend.
func (s *stack) stateFiles() string {
	s.t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(filepath.Join(s.root, "state"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		b.Write(data)
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return b.String()
}

func adminS3(gw *fixture.Gateway) *s3.Client {
	return fixture.S3Client(gw.Endpoint, fixture.DefaultRegion, fixture.Credentials{
		AccessKeyID: gw.AdminAccessKeyID, SecretAccessKey: gw.AdminSecretAccessKey,
	})
}

func bucketExists(t *testing.T, gw *fixture.Gateway, name string) bool {
	t.Helper()
	_, err := adminS3(gw).HeadBucket(t.Context(), &s3.HeadBucketInput{Bucket: aws.String(name)})
	if err == nil {
		return true
	}
	var nf interface{ ErrorCode() string }
	if errors.As(err, &nf) && (nf.ErrorCode() == "NotFound" || nf.ErrorCode() == "NoSuchBucket") {
		return false
	}
	t.Fatalf("HeadBucket %s: %v", name, err)
	return false
}

func wantContains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Errorf("output lacks %q", p)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
