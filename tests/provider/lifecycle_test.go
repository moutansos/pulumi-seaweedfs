package provider_test

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/moutansos/pulumi-seaweedfs/tests/fixture"
)

const bucketType = "seaweedfs:index:Bucket"

// bucketProgram declares one bucket named by the bucketName config value.
const bucketProgram = `name: bucket-test
runtime: yaml
config:
  bucketName:
    type: string
resources:
  bucket:
    type: seaweedfs:index:Bucket
    properties:
      name: ${bucketName}
outputs:
  arn: ${bucket.arn}
`

func bucketStack(t *testing.T, gw *fixture.Gateway, name string) *stack {
	s := newStack(t, gw, map[string]string{"Pulumi.yaml": bucketProgram})
	s.must("config", "set", "bucketName", name)
	return s
}

func TestBucket(t *testing.T) {
	requireTools(t)
	gw := fixture.Start(t, fixture.Options{})
	admin := adminS3(gw)

	t.Run("Lifecycle", func(t *testing.T) {
		name := fixture.RandomName("pl-", 12)
		s := bucketStack(t, gw, name)

		out := s.must("preview", "--diff")
		wantContains(t, out, "+ seaweedfs:index:Bucket")
		if bucketExists(t, gw, name) {
			t.Fatal("preview created the bucket")
		}

		s.up()
		if !bucketExists(t, gw, name) {
			t.Fatal("up did not create the bucket")
		}
		if got := s.output("arn"); got != "arn:aws:s3:::"+name {
			t.Errorf("arn = %q", got)
		}
		assertPrivate(t, gw, name)

		s.must("preview", "--expect-no-changes")
		s.must("up", "--yes", "--expect-no-changes")
		s.must("refresh", "--yes", "--expect-no-changes")

		renamed := fixture.RandomName("pl-", 12)
		s.must("config", "set", "bucketName", renamed)
		out = s.must("preview", "--diff")
		wantContains(t, out, "+-seaweedfs:index:Bucket", "replace")
		s.up()
		if !bucketExists(t, gw, renamed) || bucketExists(t, gw, name) {
			t.Fatalf("rename did not replace %s with %s", name, renamed)
		}

		// Out-of-band deletion: refresh drops the bucket, up recreates it.
		if _, err := admin.DeleteBucket(t.Context(), &s3.DeleteBucketInput{Bucket: aws.String(renamed)}); err != nil {
			t.Fatal(err)
		}
		s.must("refresh", "--yes")
		if got := s.resources(bucketType); len(got) != 0 {
			t.Fatalf("refresh kept a deleted bucket in state: %v", got)
		}
		s.up()
		if !bucketExists(t, gw, renamed) {
			t.Fatal("up did not recreate the deleted bucket")
		}

		// Deleting a bucket that is already gone succeeds.
		if _, err := admin.DeleteBucket(t.Context(), &s3.DeleteBucketInput{Bucket: aws.String(renamed)}); err != nil {
			t.Fatal(err)
		}
		s.must("destroy", "--yes", "--skip-preview")
		if got := s.resources(bucketType); len(got) != 0 {
			t.Fatalf("destroy left state: %v", got)
		}
	})

	t.Run("SafeDestroy", func(t *testing.T) {
		name := fixture.RandomName("pl-", 12)
		s := bucketStack(t, gw, name)
		s.up()
		ctx := t.Context()
		key, body := "keep/me.txt", "must survive a failed destroy"
		if _, err := admin.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(name), Key: aws.String(key), Body: strings.NewReader(body)}); err != nil {
			t.Fatal(err)
		}

		out := s.fails("destroy", "--yes", "--skip-preview")
		wantContains(t, out, "is not empty (objects)", "never deletes bucket contents")
		assertObject(t, admin, name, key, body)
		if got := s.resources(bucketType); len(got) != 1 {
			t.Fatalf("failed destroy changed state: %v", got)
		}

		// An incomplete multipart upload also blocks deletion, because the
		// gateway would discard it with the bucket.
		up, err := admin.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(name), Key: aws.String("pending")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := admin.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(name), Key: aws.String(key)}); err != nil {
			t.Fatal(err)
		}
		out = s.fails("destroy", "--yes", "--skip-preview")
		wantContains(t, out, "incomplete multipart uploads")
		if !bucketExists(t, gw, name) {
			t.Fatal("failed destroy deleted the bucket")
		}
		uploads, err := admin.ListMultipartUploads(ctx, &s3.ListMultipartUploadsInput{Bucket: aws.String(name)})
		if err != nil || len(uploads.Uploads) != 1 {
			t.Fatalf("pending upload not intact: %v, %v", uploads, err)
		}

		if _, err := admin.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: aws.String(name), Key: aws.String("pending"), UploadId: up.UploadId}); err != nil {
			t.Fatal(err)
		}

		// A versioned bucket whose only object was deleted still holds the old
		// version and a delete marker.
		if _, err := admin.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{Bucket: aws.String(name),
			VersioningConfiguration: &types.VersioningConfiguration{Status: types.BucketVersioningStatusEnabled}}); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(name), Key: aws.String("v"), Body: strings.NewReader("old")}); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(name), Key: aws.String("v")}); err != nil {
			t.Fatal(err)
		}
		out = s.fails("destroy", "--yes", "--skip-preview")
		wantContains(t, out, "object versions or delete markers")
		vers, err := admin.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String(name)})
		if err != nil {
			t.Fatal(err)
		}
		if len(vers.Versions) == 0 || len(vers.DeleteMarkers) == 0 {
			t.Fatalf("failed destroy changed versions: %d versions, %d delete markers", len(vers.Versions), len(vers.DeleteMarkers))
		}
		for _, v := range vers.Versions {
			if _, err := admin.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(name), Key: v.Key, VersionId: v.VersionId}); err != nil {
				t.Fatal(err)
			}
		}
		for _, m := range vers.DeleteMarkers {
			if _, err := admin.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(name), Key: m.Key, VersionId: m.VersionId}); err != nil {
				t.Fatal(err)
			}
		}
		s.must("destroy", "--yes", "--skip-preview")
		if bucketExists(t, gw, name) {
			t.Fatal("destroy of an empty bucket left it in place")
		}
	})

	t.Run("Import", func(t *testing.T) {
		name := fixture.RandomName("pl-", 12)
		if _, err := admin.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: aws.String(name)}); err != nil {
			t.Fatal(err)
		}
		// Pulumi YAML requires a literal import ID.
		s := newStack(t, gw, map[string]string{"Pulumi.yaml": strings.Replace(bucketProgram,
			"      name: ${bucketName}\n", "      name: ${bucketName}\n    options:\n      import: "+name+"\n", 1)})
		s.must("config", "set", "bucketName", name)
		out := s.must("up", "--yes")
		wantContains(t, out, "1 imported")
		s.must("up", "--yes", "--expect-no-changes")
		s.must("refresh", "--yes", "--expect-no-changes")

		// The CLI import command adopts a bucket into a stack as well.
		other := fixture.RandomName("pl-", 12)
		if _, err := admin.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: aws.String(other)}); err != nil {
			t.Fatal(err)
		}
		s.must("import", bucketType, "cli", other, "--yes", "--generate-code=false")
		if got := s.resources(bucketType); len(got) != 2 {
			t.Fatalf("CLI import: state has %v", got)
		}

		out = s.fails("import", bucketType, "missing", fixture.RandomName("pl-", 12), "--yes", "--generate-code=false")
		wantContains(t, out, "does not exist")
		out = s.fails("import", bucketType, "invalid", "Not_A_Bucket", "--yes", "--generate-code=false")
		wantContains(t, out, "invalid bucket ID")
	})

	t.Run("NameConflict", func(t *testing.T) {
		name := fixture.RandomName("pl-", 12)
		ctx := t.Context()
		if _, err := admin.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(name)}); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(name), Key: aws.String("existing"), Body: strings.NewReader("x")}); err != nil {
			t.Fatal(err)
		}
		s := bucketStack(t, gw, name)
		out := s.fails("preview")
		wantContains(t, out, "already exists", "pulumi import "+bucketType)
		out = s.fails("up", "--yes", "--skip-preview")
		wantContains(t, out, "already exists and was not adopted", "pulumi import "+bucketType)
		if got := s.resources(bucketType); len(got) != 0 {
			t.Fatalf("conflicting bucket was adopted: %v", got)
		}
		assertObject(t, admin, name, "existing", "x")
	})

	t.Run("PermissionErrors", func(t *testing.T) {
		name := fixture.RandomName("pl-", 12)
		s := bucketStack(t, gw, name)
		s.up()

		// A user with no policies may authenticate but not act.
		key := newUser(t, gw, "")
		s.setSecretConfig("seaweedfs:accessKeyId", key.AccessKeyID)
		s.setSecretConfig("seaweedfs:secretAccessKey", key.SecretAccessKey)

		// Refresh must fail and keep the bucket rather than treat denial as absence.
		// --run-program makes refresh use the new configuration instead of the
		// provider inputs saved in state.
		out := s.fails("refresh", "--yes", "--run-program")
		wantContains(t, out, "lack permission")
		if got := s.resources(bucketType); len(got) != 1 {
			t.Fatalf("denied refresh changed state: %v", got)
		}
		s.must("config", "set", "bucketName", fixture.RandomName("pl-", 12))
		out = s.fails("up", "--yes", "--skip-preview")
		wantContains(t, out, "AccessDenied", "lack permission")
		if !bucketExists(t, gw, name) {
			t.Fatal("denied replacement deleted the original bucket")
		}

		// A wrong secret is reported as a credential problem.
		wrong, err := fixture.RandomSecret(40)
		if err != nil {
			t.Fatal(err)
		}
		gw.AddSecret(wrong)
		s.setSecretConfig("seaweedfs:accessKeyId", gw.AdminAccessKeyID)
		s.setSecretConfig("seaweedfs:secretAccessKey", wrong)
		out = s.fails("refresh", "--yes", "--run-program")
		wantContains(t, out, "SignatureDoesNotMatch", "Check the provider's accessKeyId and secretAccessKey")

		// destroy uses the provider configuration saved in state, which the
		// failed update above left with the unprivileged key. Restoring the
		// administrator takes an update first, as docs/provider.md describes.
		s.setSecretConfig("seaweedfs:secretAccessKey", gw.AdminSecretAccessKey)
		s.must("config", "set", "bucketName", name)
		s.up()
		if !bucketExists(t, gw, name) {
			t.Fatal("restoring credentials replaced the bucket")
		}
		s.must("destroy", "--yes", "--skip-preview")
	})

	t.Run("ProviderConfigChange", func(t *testing.T) {
		name := fixture.RandomName("pl-", 12)
		s := bucketStack(t, gw, name)
		s.up()

		// Rotate to a second administrator and change the timeout. The
		// provider is updated in place; the bucket is untouched.
		key := newUser(t, gw, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:*"],"Resource":["*"]}]}`)
		s.setSecretConfig("seaweedfs:accessKeyId", key.AccessKeyID)
		s.setSecretConfig("seaweedfs:secretAccessKey", key.SecretAccessKey)
		s.must("config", "set", "seaweedfs:requestTimeoutSeconds", "45")
		out := s.must("preview", "--diff")
		if strings.Contains(out, "replace") {
			t.Fatalf("provider configuration change plans a replacement:\n%s", gw.Redact(out))
		}
		out = s.up()
		if strings.Contains(out, "replac") || !bucketExists(t, gw, name) {
			t.Fatalf("provider configuration change replaced the bucket:\n%s", gw.Redact(out))
		}
		s.must("preview", "--expect-no-changes")
		s.must("refresh", "--yes", "--expect-no-changes")
		s.must("destroy", "--yes", "--skip-preview")
	})

	t.Run("Configuration", func(t *testing.T) {
		name := fixture.RandomName("pl-", 12)
		s := bucketStack(t, gw, name)

		// Plain HTTP needs the explicit opt-in.
		s.must("config", "rm", "seaweedfs:allowHttp")
		wantContains(t, s.fails("preview"), "set allowHttp to true")
		s.must("config", "set", "seaweedfs:allowHttp", "true")

		// Credentials and the endpoint can come from the environment instead.
		s.must("config", "rm", "seaweedfs:endpoint")
		s.must("config", "rm", "seaweedfs:accessKeyId")
		s.must("config", "rm", "seaweedfs:secretAccessKey")
		s.setEnv("SEAWEEDFS_ENDPOINT=" + gw.Endpoint)

		// AWS variables are never a fallback, even when they hold working
		// credentials, and never redirect requests.
		s.setEnv("AWS_ACCESS_KEY_ID="+gw.AdminAccessKeyID, "AWS_SECRET_ACCESS_KEY="+gw.AdminSecretAccessKey,
			"AWS_ENDPOINT_URL=http://127.0.0.1:9", "AWS_ENDPOINT_URL_S3=http://127.0.0.1:9", "AWS_REGION=eu-west-1")
		wantContains(t, s.fails("preview"), "credentials are required")

		s.setEnv("SEAWEEDFS_ACCESS_KEY_ID=" + gw.AdminAccessKeyID)
		wantContains(t, s.fails("preview"), "must be set together")
		s.setEnv("SEAWEEDFS_SECRET_ACCESS_KEY=" + gw.AdminSecretAccessKey)
		s.up()
		if !bucketExists(t, gw, name) {
			t.Fatal("environment configuration did not create the bucket")
		}
		s.must("destroy", "--yes", "--skip-preview")
	})

	t.Run("SecretsStayEncrypted", func(t *testing.T) {
		name := fixture.RandomName("pl-", 12)
		s := bucketStack(t, gw, name)
		out := s.up()
		out += s.must("stack", "export")
		out += s.stateFiles()
		out += readFile(t, filepath.Join(s.dir, "Pulumi.test.yaml"))
		for _, secret := range []string{gw.AdminAccessKeyID, gw.AdminSecretAccessKey} {
			if strings.Contains(out, secret) {
				t.Error("a credential appears in plaintext in output, state, or stack configuration")
			}
		}
		s.must("destroy", "--yes", "--skip-preview")
	})

	t.Run("YAMLExample", func(t *testing.T) {
		runExample(t, gw, "yaml")
	})

	t.Run("GoExample", func(t *testing.T) {
		runExample(t, gw, "go")
	})
}

// TestTwoProviders checks that explicit provider instances keep separate
// endpoints and credentials within one stack.
func TestTwoProviders(t *testing.T) {
	requireTools(t)
	gwA := fixture.Start(t, fixture.Options{})
	gwB := fixture.Start(t, fixture.Options{})
	nameA, nameB := fixture.RandomName("pa-", 12), fixture.RandomName("pb-", 12)
	s := newStack(t, gwA, map[string]string{"Pulumi.yaml": `name: two-providers
runtime: yaml
config:
  endpointA: {type: string}
  keyA: {type: string, secret: true}
  secretA: {type: string, secret: true}
  endpointB: {type: string}
  keyB: {type: string, secret: true}
  secretB: {type: string, secret: true}
  nameA: {type: string}
  nameB: {type: string}
resources:
  a:
    type: pulumi:providers:seaweedfs
    properties: {endpoint: "${endpointA}", allowHttp: true, accessKeyId: "${keyA}", secretAccessKey: "${secretA}"}
  b:
    type: pulumi:providers:seaweedfs
    properties: {endpoint: "${endpointB}", allowHttp: true, accessKeyId: "${keyB}", secretAccessKey: "${secretB}"}
  bucketA:
    type: seaweedfs:index:Bucket
    properties: {name: "${nameA}"}
    options: {provider: "${a}"}
  bucketB:
    type: seaweedfs:index:Bucket
    properties: {name: "${nameB}"}
    options: {provider: "${b}"}
`})
	for _, secret := range gwB.Secrets() {
		gwA.AddSecret(secret)
	}
	s.must("config", "set", "endpointA", gwA.Endpoint)
	s.must("config", "set", "endpointB", gwB.Endpoint)
	s.setSecretConfig("keyA", gwA.AdminAccessKeyID)
	s.setSecretConfig("secretA", gwA.AdminSecretAccessKey)
	s.setSecretConfig("keyB", gwB.AdminAccessKeyID)
	s.setSecretConfig("secretB", gwB.AdminSecretAccessKey)
	s.must("config", "set", "nameA", nameA)
	s.must("config", "set", "nameB", nameB)
	// The default provider is configured for gateway A; it must not be used.
	s.must("config", "set", "seaweedfs:endpoint", "https://default-provider.invalid")

	out := s.up()
	if !bucketExists(t, gwA, nameA) || bucketExists(t, gwA, nameB) {
		t.Error("gateway A does not hold exactly bucket A")
	}
	if !bucketExists(t, gwB, nameB) || bucketExists(t, gwB, nameA) {
		t.Error("gateway B does not hold exactly bucket B")
	}
	out += s.stateFiles()
	for _, secret := range []string{gwA.AdminSecretAccessKey, gwB.AdminSecretAccessKey, gwA.AdminAccessKeyID, gwB.AdminAccessKeyID} {
		if strings.Contains(out, secret) {
			t.Error("an explicit provider credential appears in plaintext")
		}
	}
	s.must("destroy", "--yes", "--skip-preview")
	if bucketExists(t, gwA, nameA) || bucketExists(t, gwB, nameB) {
		t.Error("destroy left buckets behind")
	}
}

// runExample deploys an example project unchanged except for the local plugin
// path and, for Go, the SDK location, then checks a no-op update and destroy.
func runExample(t *testing.T, gw *fixture.Gateway, dir string) {
	src := filepath.Join(repoRoot, "examples", dir)
	files := map[string]string{}
	for _, f := range []string{"Pulumi.yaml", "main.go", "go.mod", "go.sum"} {
		if data, err := os.ReadFile(filepath.Join(src, f)); err == nil {
			files[f] = string(data)
		}
	}
	s := newStack(t, gw, files)
	if _, ok := files["go.mod"]; ok {
		cmd := exec.Command("go", "mod", "edit", "-replace=github.com/moutansos/pulumi-seaweedfs/sdk="+filepath.Join(repoRoot, "sdk"))
		cmd.Dir = s.dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go mod edit: %v\n%s", err, out)
		}
	}
	name, user := fixture.RandomName("ex-", 12), fixture.RandomName("ex-", 8)
	s.must("config", "set", "bucketName", name)
	s.must("config", "set", "userName", user)
	s.up()
	if !bucketExists(t, gw, name) {
		t.Fatal("example did not create its bucket")
	}
	if got := s.output("arn"); got != "arn:aws:s3:::"+name {
		t.Errorf("arn = %q", got)
	}
	key := fixture.Credentials{AccessKeyID: s.output("accessKeyId"), SecretAccessKey: s.secretOutput("secretAccessKey")}
	assertKeyScopedTo(t, gw, key, name, false)
	s.must("up", "--yes", "--expect-no-changes")
	if got := s.output("accessKeyId"); got != key.AccessKeyID {
		t.Errorf("an unchanged update replaced the key: %s -> %s", key.AccessKeyID, got)
	}
	s.must("destroy", "--yes", "--skip-preview")
	if bucketExists(t, gw, name) || userExists(t, gw, user) {
		t.Fatal("destroy left the example's bucket or user")
	}
}

func assertObject(t *testing.T, c *s3.Client, bucket, key, want string) {
	t.Helper()
	obj, err := c.GetObject(t.Context(), &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		t.Fatalf("object %s/%s: %v", bucket, key, err)
	}
	defer obj.Body.Close()
	got, err := io.ReadAll(obj.Body)
	if err != nil || string(got) != want {
		t.Fatalf("object %s/%s = %q, %v; want %q", bucket, key, got, err, want)
	}
}

// newUser creates a gateway user with an optional inline policy and returns a
// new access key for it.
func newUser(t *testing.T, gw *fixture.Gateway, policy string) fixture.Credentials {
	t.Helper()
	ctx := t.Context()
	iamc := fixture.IAMClient(gw.Endpoint, fixture.DefaultRegion, fixture.Credentials{
		AccessKeyID: gw.AdminAccessKeyID, SecretAccessKey: gw.AdminSecretAccessKey,
	})
	user := fixture.RandomName("pl-", 8)
	if _, err := iamc.CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String(user)}); err != nil {
		t.Fatal(err)
	}
	if policy != "" {
		if _, err := iamc.PutUserPolicy(ctx, &iam.PutUserPolicyInput{UserName: aws.String(user),
			PolicyName: aws.String("test"), PolicyDocument: aws.String(policy)}); err != nil {
			t.Fatal(err)
		}
	}
	key, err := iamc.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{UserName: aws.String(user)})
	if err != nil {
		t.Fatal(err)
	}
	gw.AddSecret(*key.AccessKey.SecretAccessKey)
	return fixture.Credentials{AccessKeyID: *key.AccessKey.AccessKeyId, SecretAccessKey: *key.AccessKey.SecretAccessKey}
}

// assertPrivate checks that only the owner is granted access and that
// anonymous requests are refused.
func assertPrivate(t *testing.T, gw *fixture.Gateway, name string) {
	t.Helper()
	acl, err := adminS3(gw).GetBucketAcl(t.Context(), &s3.GetBucketAclInput{Bucket: aws.String(name)})
	if err != nil {
		t.Fatalf("GetBucketAcl: %v", err)
	}
	for _, g := range acl.Grants {
		if g.Grantee == nil || g.Grantee.Type != types.TypeCanonicalUser || acl.Owner == nil ||
			aws.ToString(g.Grantee.ID) != aws.ToString(acl.Owner.ID) || g.Permission != types.PermissionFullControl {
			t.Errorf("bucket grants access beyond its owner: %+v", g)
		}
	}
	resp, err := fixture.RestrictedHTTPClient(gw.Endpoint).Get(gw.Endpoint + "/" + name)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Errorf("anonymous ListObjects: HTTP %d, want 403", resp.StatusCode)
	}
}
