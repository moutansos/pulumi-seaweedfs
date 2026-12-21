package provider_test

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/moutansos/pulumi-seaweedfs/tests/fixture"
)

const (
	userType   = "seaweedfs:index:User"
	policyType = "seaweedfs:index:UserPolicy"
	keyType    = "seaweedfs:index:AccessKey"
)

// accessProgram is the four-resource workflow: a bucket, a user, a policy
// derived from both, and a key issued after the policy.
const accessProgram = `name: access-test
runtime: yaml
config:
  bucketName: {type: string}
  userName: {type: string}
  rotation: {type: string, default: "1"}
resources:
  bucket:
    type: seaweedfs:index:Bucket
    properties: {name: "${bucketName}"}
  user:
    type: seaweedfs:index:User
    properties: {name: "${userName}"}
  policy:
    type: seaweedfs:index:UserPolicy
    properties:
      userName: ${user.name}
      name: bucket-access
      policy:
        fn::toJSON:
          Version: "2012-10-17"
          Statement:
            - Effect: Allow
              Action: [s3:ListBucket, s3:ListBucketMultipartUploads]
              Resource: ${bucket.arn}
            - Effect: Allow
              Action: [s3:GetObject, s3:PutObject, s3:DeleteObject, s3:AbortMultipartUpload, s3:ListMultipartUploadParts]
              Resource: ${bucket.arn}/*
            # The gateway returns one-element condition lists as strings.
            - Effect: Allow
              Action: [s3:GetObjectTagging]
              Resource: ${bucket.arn}/*
              Condition:
                StringLike:
                  s3:prefix: [home/]
  key:
    type: seaweedfs:index:AccessKey
    properties:
      userName: ${user.name}
      # Interpolated so YAML passes a string even for numeric values.
      rotationId: "rotation-${rotation}"
    options:
      dependsOn: ["${policy}"]
outputs:
  accessKeyId: ${key.accessKeyId}
  secretAccessKey: ${key.secretAccessKey}
  userArn: ${user.arn}
`

func accessStack(t *testing.T, gw *fixture.Gateway) (s *stack, bucket, user string) {
	t.Helper()
	bucket, user = fixture.RandomName("ac-", 12), fixture.RandomName("ac-", 8)
	s = newStack(t, gw, map[string]string{"Pulumi.yaml": accessProgram})
	s.must("config", "set", "bucketName", bucket)
	s.must("config", "set", "userName", user)
	return s, bucket, user
}

func adminIAM(gw *fixture.Gateway) *iam.Client {
	return fixture.IAMClient(gw.Endpoint, fixture.DefaultRegion, fixture.Credentials{
		AccessKeyID: gw.AdminAccessKeyID, SecretAccessKey: gw.AdminSecretAccessKey,
	})
}

func TestAccess(t *testing.T) {
	requireTools(t)
	gw := fixture.Start(t, fixture.Options{SelfServiceRequiresGrant: true})
	admin := adminIAM(gw)

	t.Run("Workflow", func(t *testing.T) {
		s, bucket, user := accessStack(t, gw)
		ctx := t.Context()

		s.must("preview", "--diff")
		if userExists(t, gw, user) {
			t.Fatal("preview created the user")
		}

		s.up()
		key := fixture.Credentials{AccessKeyID: s.output("accessKeyId"), SecretAccessKey: s.secretOutput("secretAccessKey")}
		assertKeyScopedTo(t, gw, key, bucket, true)
		if strings.Contains(s.stateFiles(), key.SecretAccessKey) {
			t.Error("the issued secret is stored in plaintext in the state backend")
		}
		if got := s.output("userArn"); !strings.HasSuffix(got, ":user/"+user) {
			t.Errorf("user ARN %q", got)
		}

		// An unchanged update and a refresh keep the key and its secret.
		s.must("up", "--yes", "--expect-no-changes")
		s.must("refresh", "--yes", "--expect-no-changes")
		if strings.Contains(s.stateFiles(), key.SecretAccessKey) {
			t.Error("refresh stored the secret in plaintext")
		}
		if s.output("accessKeyId") != key.AccessKeyID || s.secretOutput("secretAccessKey") != key.SecretAccessKey {
			t.Fatal("an unchanged update or refresh changed the key")
		}
		if got := keyIDs(t, admin, user); len(got) != 1 {
			t.Fatalf("user has keys %v; want exactly one", got)
		}

		// Policy drift: refresh records it, the next update restores it.
		narrowed := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListBucket","Resource":"arn:aws:s3:::` + bucket + `"}]}`
		putPolicy(t, admin, user, narrowed)
		s.must("refresh", "--yes")
		out := s.must("preview", "--diff")
		wantContains(t, out, "~ seaweedfs:index:UserPolicy")
		s.up()
		if doc := getPolicy(t, admin, user); !strings.Contains(doc, "s3:PutObject") {
			t.Fatalf("update did not restore the policy: %s", doc)
		}
		s.must("preview", "--expect-no-changes")

		// The same document in another form is not drift.
		reformatted := `{"Statement":[{"Resource":"arn:aws:s3:::` + bucket + `","Action":["s3:ListBucket","s3:ListBucketMultipartUploads"],"Effect":"Allow"},` +
			`{"Resource":["arn:aws:s3:::` + bucket + `/*"],"Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:DeleteObject","s3:AbortMultipartUpload","s3:ListMultipartUploadParts"]},` +
			`{"Condition":{"StringLike":{"s3:prefix":"home/"}},"Resource":"arn:aws:s3:::` + bucket + `/*","Effect":"Allow","Action":"s3:GetObjectTagging"}],"Version":"2012-10-17"}`
		putPolicy(t, admin, user, reformatted)
		s.must("refresh", "--yes", "--expect-no-changes")

		// A revoked key: refresh drops it, the next update issues a new one.
		if _, err := admin.DeleteAccessKey(ctx, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: &key.AccessKeyID}); err != nil {
			t.Fatal(err)
		}
		s.must("refresh", "--yes")
		if got := s.resources(keyType); len(got) != 0 {
			t.Fatalf("refresh kept a revoked key: %v", got)
		}
		s.up()
		reissued := fixture.Credentials{AccessKeyID: s.output("accessKeyId"), SecretAccessKey: s.secretOutput("secretAccessKey")}
		if reissued.AccessKeyID == key.AccessKeyID {
			t.Fatal("the revoked key ID came back")
		}
		assertKeyScopedTo(t, gw, reissued, bucket, true)

		// Rotation creates the new key, then revokes only the old one.
		s.must("config", "set", "rotation", "2")
		out = s.must("preview", "--diff")
		wantContains(t, out, "+-seaweedfs:index:AccessKey")
		s.up()
		rotated := fixture.Credentials{AccessKeyID: s.output("accessKeyId"), SecretAccessKey: s.secretOutput("secretAccessKey")}
		if got := keyIDs(t, admin, user); !slices.Equal(got, []string{rotated.AccessKeyID}) {
			t.Fatalf("after rotation the user has keys %v; want only %s", got, rotated.AccessKeyID)
		}
		assertKeyScopedTo(t, gw, rotated, bucket, true)
		assertRejected(t, gw, reissued)

		// A failed rotation keeps the current key in state and working.
		weak := newUser(t, gw, "")
		s.setSecretConfig("seaweedfs:accessKeyId", weak.AccessKeyID)
		s.setSecretConfig("seaweedfs:secretAccessKey", weak.SecretAccessKey)
		s.must("config", "set", "rotation", "3")
		out = s.fails("up", "--yes", "--skip-preview")
		wantContains(t, out, "lack permission")
		if got := s.output("accessKeyId"); got != rotated.AccessKeyID {
			t.Fatalf("failed rotation changed the key in state to %s", got)
		}
		if got := keyIDs(t, admin, user); !slices.Equal(got, []string{rotated.AccessKeyID}) {
			t.Fatalf("failed rotation left keys %v", got)
		}
		assertKeyScopedTo(t, gw, rotated, bucket, true)
		s.setSecretConfig("seaweedfs:accessKeyId", gw.AdminAccessKeyID)
		s.setSecretConfig("seaweedfs:secretAccessKey", gw.AdminSecretAccessKey)
		s.up()
		final := s.output("accessKeyId")
		if final == rotated.AccessKeyID || !slices.Equal(keyIDs(t, admin, user), []string{final}) {
			t.Fatalf("retried rotation: state %s, gateway %v", final, keyIDs(t, admin, user))
		}

		// Diagnostics at the highest verbosity contain no secrets either,
		// including the current key's, registered here.
		s.secretOutput("secretAccessKey")
		s.must("preview", "--expect-no-changes", "--debug", "--logtostderr", "--logflow", "-v=9")

		s.must("destroy", "--yes", "--skip-preview")
		if userExists(t, gw, user) || bucketExists(t, gw, bucket) {
			t.Fatal("destroy left the user or bucket")
		}
	})

	t.Run("Import", func(t *testing.T) {
		ctx := t.Context()
		user := fixture.RandomName("im-", 8)
		if _, err := admin.CreateUser(ctx, &iam.CreateUserInput{UserName: &user}); err != nil {
			t.Fatal(err)
		}
		doc := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject"],"Resource":["arn:aws:s3:::x/*"]}]}`
		putPolicy(t, admin, user, doc)
		created, err := admin.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{UserName: &user})
		if err != nil {
			t.Fatal(err)
		}
		gw.AddSecret(*created.AccessKey.SecretAccessKey)
		keyID := *created.AccessKey.AccessKeyId

		// The program states the policy in another, equivalent form.
		program := `name: import-test
runtime: yaml
resources:
  user:
    type: seaweedfs:index:User
    properties: {name: ` + user + `}
    options: {import: ` + user + `}
  policy:
    type: seaweedfs:index:UserPolicy
    properties:
      userName: ${user.name}
      name: bucket-access
      policy: '{"Statement":{"Resource":"arn:aws:s3:::x/*","Action":"s3:GetObject","Effect":"Allow"},"Version":"2012-10-17"}'
    options: {import: ` + user + `/bucket-access}
  key:
    type: seaweedfs:index:AccessKey
    properties: {userName: "${user.name}"}
    options: {import: ` + user + `/` + keyID + `}
outputs:
  accessKeyId: ${key.accessKeyId}
`
		s := newStack(t, gw, map[string]string{"Pulumi.yaml": program})
		out := s.must("up", "--yes")
		wantContains(t, out, "3 imported")
		s.must("up", "--yes", "--expect-no-changes")
		s.must("refresh", "--yes", "--expect-no-changes")
		if got := s.output("accessKeyId"); got != keyID {
			t.Fatalf("imported key ID %q, want %s", got, keyID)
		}
		if v, ok := s.resourceOutputs(keyType)["secretAccessKey"]; ok {
			t.Errorf("an imported key has a secretAccessKey in state: %v", v)
		}

		// Importing what does not exist fails.
		wantContains(t, s.fails("import", userType, "nouser", fixture.RandomName("im-", 8), "--yes", "--generate-code=false"), "does not exist")
		wantContains(t, s.fails("import", policyType, "nopolicy", user+"/missing", "--yes", "--generate-code=false"), "has no inline policy")
		wantContains(t, s.fails("import", keyType, "nokey", user+"/AKIAAAAAAAAAAAAAAAAA", "--yes", "--generate-code=false"), "has no access key")
		wantContains(t, s.fails("import", keyType, "badid", "no-separator", "--yes", "--generate-code=false"), "expected <userName>/<accessKeyId>")

		// Setting rotationId replaces the imported key with one whose secret is known.
		// Pulumi refuses to replace a resource that still declares import.
		rotating := regexp.MustCompile(`(?m)^    options: \{import: .*\}\n`).ReplaceAllString(program, "")
		s.writeProgram(strings.Replace(rotating, `properties: {userName: "${user.name}"}`,
			`properties: {userName: "${user.name}", rotationId: "1"}`, 1))
		s.up()
		replaced := s.output("accessKeyId")
		if replaced == keyID || !slices.Equal(keyIDs(t, admin, user), []string{replaced}) {
			t.Fatalf("rotation of the imported key: state %s, gateway %v", replaced, keyIDs(t, admin, user))
		}
		s.must("destroy", "--yes", "--skip-preview")
		if userExists(t, gw, user) {
			t.Fatal("destroy left the imported user")
		}
	})

	t.Run("Conflicts", func(t *testing.T) {
		ctx := t.Context()
		s, _, user := accessStack(t, gw)
		if _, err := admin.CreateUser(ctx, &iam.CreateUserInput{UserName: &user}); err != nil {
			t.Fatal(err)
		}
		wantContains(t, s.fails("preview"), "already exists", "pulumi import "+userType)
		wantContains(t, s.fails("up", "--yes", "--skip-preview"), "already exists and was not adopted")

		// An unmanaged inline policy is never overwritten.
		unmanaged := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::keep/*"}]}`
		putPolicy(t, admin, user, unmanaged)
		other := newStack(t, gw, map[string]string{"Pulumi.yaml": `name: conflict-test
runtime: yaml
resources:
  policy:
    type: seaweedfs:index:UserPolicy
    properties:
      userName: ` + user + `
      name: bucket-access
      policy: '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"arn:aws:s3:::x/*"}]}'
`})
		wantContains(t, other.fails("preview"), "already has an inline policy", "pulumi import "+policyType)
		wantContains(t, other.fails("up", "--yes", "--skip-preview"), "was not adopted")
		if doc := getPolicy(t, admin, user); !strings.Contains(doc, "arn:aws:s3:::keep/*") {
			t.Fatalf("unmanaged policy was overwritten: %s", doc)
		}
	})

	t.Run("UserDeletionRefusals", func(t *testing.T) {
		ctx := t.Context()
		s := newStack(t, gw, map[string]string{"Pulumi.yaml": `name: user-only
runtime: yaml
config:
  userName: {type: string}
resources:
  user:
    type: seaweedfs:index:User
    properties: {name: "${userName}"}
`})
		user := fixture.RandomName("ud-", 8)
		s.must("config", "set", "userName", user)
		s.up()
		putPolicy(t, admin, user, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::x/*"}]}`)
		key, err := admin.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{UserName: &user})
		if err != nil {
			t.Fatal(err)
		}
		gw.AddSecret(*key.AccessKey.SecretAccessKey)
		out := s.fails("destroy", "--yes", "--skip-preview")
		wantContains(t, out, "inline policies bucket-access", "access keys "+*key.AccessKey.AccessKeyId)
		if !userExists(t, gw, user) || getPolicy(t, admin, user) == "" || len(keyIDs(t, admin, user)) != 1 {
			t.Fatal("refused deletion changed the user")
		}
		if _, err := admin.DeleteAccessKey(ctx, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: key.AccessKey.AccessKeyId}); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.DeleteUserPolicy(ctx, &iam.DeleteUserPolicyInput{UserName: &user, PolicyName: aws.String("bucket-access")}); err != nil {
			t.Fatal(err)
		}
		s.must("destroy", "--yes", "--skip-preview")
		if userExists(t, gw, user) {
			t.Fatal("destroy left the user")
		}
	})

	t.Run("ConcurrentStacks", func(t *testing.T) {
		// Independent stacks proceed in parallel.
		a, bucketA, userA := accessStack(t, gw)
		b, bucketB, userB := accessStack(t, gw)
		parallel(t, func() error { _, err := a.run("up", "--yes", "--skip-preview"); return err },
			func() error { _, err := b.run("up", "--yes", "--skip-preview"); return err })
		keyA := fixture.Credentials{AccessKeyID: a.output("accessKeyId"), SecretAccessKey: a.secretOutput("secretAccessKey")}
		keyB := fixture.Credentials{AccessKeyID: b.output("accessKeyId"), SecretAccessKey: b.secretOutput("secretAccessKey")}
		assertKeyScopedTo(t, gw, keyA, bucketA, true)
		assertKeyScopedTo(t, gw, keyB, bucketB, true)
		parallel(t, func() error { _, err := a.run("destroy", "--yes", "--skip-preview"); return err },
			func() error { _, err := b.run("destroy", "--yes", "--skip-preview"); return err })
		if userExists(t, gw, userA) || userExists(t, gw, userB) {
			t.Fatal("concurrent destroys left users")
		}

		// Two stacks racing for one user name: exactly one wins, and the loser
		// adopts nothing.
		user := fixture.RandomName("race-", 8)
		program := `name: race
runtime: yaml
resources:
  user:
    type: seaweedfs:index:User
    properties: {name: ` + user + `}
`
		c := newStack(t, gw, map[string]string{"Pulumi.yaml": program})
		d := newStack(t, gw, map[string]string{"Pulumi.yaml": program})
		var errs [2]error
		var wg sync.WaitGroup
		for i, st := range []*stack{c, d} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = st.exec("", "up", "--yes", "--skip-preview")
			}()
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("racing stacks: errors %v and %v; want exactly one failure", errs[0], errs[1])
		}
		if n := len(c.resources(userType)) + len(d.resources(userType)); n != 1 {
			t.Fatalf("%d stacks manage the raced user; want 1", n)
		}
		for _, st := range []*stack{c, d} {
			st.must("destroy", "--yes", "--skip-preview")
		}
	})

	t.Run("AmbiguousCreateAccessKey", func(t *testing.T) {
		// A proxy in front of the IAM API applies the first CreateAccessKey,
		// then drops the connection before the response arrives.
		proxy := newDroppingProxy(t, gw.Endpoint, 1)
		s := newStack(t, gw, map[string]string{"Pulumi.yaml": `name: ambiguous
runtime: yaml
config:
  userName: {type: string}
resources:
  user:
    type: seaweedfs:index:User
    properties: {name: "${userName}"}
  key:
    type: seaweedfs:index:AccessKey
    properties: {userName: "${user.name}"}
outputs:
  accessKeyId: ${key.accessKeyId}
  secretAccessKey: ${key.secretAccessKey}
`})
		user := fixture.RandomName("am-", 8)
		s.must("config", "set", "userName", user)
		s.must("config", "set", "seaweedfs:iamEndpoint", proxy.URL)
		s.up()
		if proxy.dropped.Load() != 1 {
			t.Fatalf("proxy dropped %d responses; want 1", proxy.dropped.Load())
		}
		key := fixture.Credentials{AccessKeyID: s.output("accessKeyId"), SecretAccessKey: s.secretOutput("secretAccessKey")}
		if got := keyIDs(t, admin, user); !slices.Equal(got, []string{key.AccessKeyID}) {
			t.Fatalf("after a lost response the user has keys %v; want only %s", got, key.AccessKeyID)
		}
		waitAuthenticates(t, gw, key)
		s.must("destroy", "--yes", "--skip-preview")
	})
}

// TestIAMConfiguration checks gateways the provider must refuse or explain.
func TestIAMConfiguration(t *testing.T) {
	requireTools(t)
	userProgram := `name: iam-config
runtime: yaml
config:
  userName: {type: string}
resources:
  user:
    type: seaweedfs:index:User
    properties: {name: "${userName}"}
`
	t.Run("ReadOnlyIAM", func(t *testing.T) {
		gw := fixture.Start(t, fixture.Options{IAMReadOnly: true})
		s := newStack(t, gw, map[string]string{"Pulumi.yaml": userProgram})
		s.must("config", "set", "userName", fixture.RandomName("ro-", 8))
		wantContains(t, s.fails("up", "--yes", "--skip-preview"), "-s3.iam.readOnly=false")
	})

	t.Run("UnauthenticatedIAMListener", func(t *testing.T) {
		gw := fixture.Start(t, fixture.Options{StandaloneIAM: true})
		s := newStack(t, gw, map[string]string{"Pulumi.yaml": userProgram})
		user := fixture.RandomName("sa-", 8)
		s.must("config", "set", "userName", user)
		s.must("config", "set", "seaweedfs:iamEndpoint", gw.IAMEndpoint)
		wantContains(t, s.fails("up", "--yes", "--skip-preview"), "not enforcing authentication")
		if userExists(t, gw, user) {
			t.Fatal("a user was created through an unauthenticated listener")
		}
	})
}

// assertKeyScopedTo checks that key can use bucket and nothing else: no other
// bucket, no IAM administration, and no minting of its own keys.
// selfServiceBlocked says whether the gateway runs with
// -s3.iam.selfServiceRequiresGrant=true.
func assertKeyScopedTo(t *testing.T, gw *fixture.Gateway, key fixture.Credentials, bucket string, selfServiceBlocked bool) {
	t.Helper()
	ctx := t.Context()
	waitAuthenticates(t, gw, key)
	c := fixture.S3Client(gw.Endpoint, fixture.DefaultRegion, key)
	objKey := fixture.RandomName("obj-", 8)
	if _, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: &bucket, Key: &objKey, Body: strings.NewReader("data")}); err != nil {
		t.Fatalf("issued key cannot write to its bucket: %v", err)
	}
	if _, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &objKey}); err != nil {
		t.Fatalf("issued key cannot read its bucket: %v", err)
	}
	if _, err := c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &bucket, Key: &objKey}); err != nil {
		t.Fatalf("issued key cannot delete in its bucket: %v", err)
	}
	other := fixture.RandomName("other-", 10)
	if _, err := adminS3(gw).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &other}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: &other, Key: &objKey, Body: strings.NewReader("x")}); errorCode(err) != "AccessDenied" {
		t.Errorf("issued key wrote to another bucket: %v", err)
	}
	_, _ = adminS3(gw).DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: &other})
	ic := fixture.IAMClient(gw.Endpoint, fixture.DefaultRegion, key)
	if _, err := ic.CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String(fixture.RandomName("x-", 8))}); errorCode(err) != "AccessDenied" {
		t.Errorf("issued key administers IAM: %v", err)
	}
	if selfServiceBlocked {
		if _, err := ic.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{}); errorCode(err) != "AccessDenied" {
			t.Errorf("issued key minted a key for itself: %v", err)
		}
	}
}

func assertRejected(t *testing.T, gw *fixture.Gateway, key fixture.Credentials) {
	t.Helper()
	_, err := fixture.S3Client(gw.Endpoint, fixture.DefaultRegion, key).ListBuckets(t.Context(), &s3.ListBucketsInput{})
	if code := errorCode(err); code != "InvalidAccessKeyId" {
		t.Errorf("revoked key: got %v, want InvalidAccessKeyId", err)
	}
}

func waitAuthenticates(t *testing.T, gw *fixture.Gateway, key fixture.Credentials) {
	t.Helper()
	if _, err := fixture.S3Client(gw.Endpoint, fixture.DefaultRegion, key).ListBuckets(t.Context(), &s3.ListBucketsInput{}); err != nil {
		t.Fatalf("issued key does not authenticate: %v", err)
	}
}

func errorCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}
	return ""
}

func userExists(t *testing.T, gw *fixture.Gateway, name string) bool {
	t.Helper()
	_, err := adminIAM(gw).GetUser(t.Context(), &iam.GetUserInput{UserName: &name})
	if err == nil {
		return true
	}
	if errorCode(err) == "NoSuchEntity" {
		return false
	}
	t.Fatalf("GetUser %s: %v", name, err)
	return false
}

func keyIDs(t *testing.T, c *iam.Client, user string) []string {
	t.Helper()
	out, err := c.ListAccessKeys(t.Context(), &iam.ListAccessKeysInput{UserName: &user})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, k := range out.AccessKeyMetadata {
		ids = append(ids, *k.AccessKeyId)
	}
	slices.Sort(ids)
	return ids
}

func putPolicy(t *testing.T, c *iam.Client, user, doc string) {
	t.Helper()
	if _, err := c.PutUserPolicy(t.Context(), &iam.PutUserPolicyInput{UserName: &user, PolicyName: aws.String("bucket-access"), PolicyDocument: &doc}); err != nil {
		t.Fatal(err)
	}
}

func getPolicy(t *testing.T, c *iam.Client, user string) string {
	t.Helper()
	out, err := c.GetUserPolicy(t.Context(), &iam.GetUserPolicyInput{UserName: &user, PolicyName: aws.String("bucket-access")})
	if err != nil {
		t.Fatal(err)
	}
	return aws.ToString(out.PolicyDocument)
}

func parallel(t *testing.T, fns ...func() error) {
	t.Helper()
	errs := make([]error, len(fns))
	var wg sync.WaitGroup
	for i, fn := range fns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = fn()
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("parallel command %d: %v", i, err)
		}
	}
}

type droppingProxy struct {
	*httptest.Server
	dropped atomic.Int32
}

// newDroppingProxy forwards requests to target, keeping the Host header so
// signatures stay valid. The first n CreateAccessKey requests are applied by
// the gateway, but their responses are discarded and the connection closed.
func newDroppingProxy(t *testing.T, target string, n int32) *droppingProxy {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	p := &droppingProxy{}
	remaining := atomic.Int32{}
	remaining.Store(n)
	rp := httputil.NewSingleHostReverseProxy(u)
	rp.Transport = fixture.RestrictedHTTPClient(target).Transport
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		form, _ := url.ParseQuery(string(body))
		if form.Get("Action") == "CreateAccessKey" && remaining.Add(-1) >= 0 {
			out := r.Clone(r.Context())
			out.URL.Scheme, out.URL.Host, out.RequestURI = u.Scheme, u.Host, ""
			out.Body = io.NopCloser(bytes.NewReader(body))
			if resp, err := rp.Transport.RoundTrip(out); err == nil {
				resp.Body.Close()
			}
			p.dropped.Add(1)
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				conn.Close()
			}
			return
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(p.Close)
	return p
}
