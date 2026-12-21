// Package compat verifies the SeaweedFS S3 and IAM behavior that the Pulumi
// provider relies on. Each suite starts its own disposable gateway.
//
// Run with `make compat`. Set COMPAT_REPORT_DIR to write JSON reports and
// SEAWEEDFS_IMAGE to test another pinned release.
package compat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/moutansos/pulumi-seaweedfs/tests/fixture"
)

const (
	propagationTimeout = 15 * time.Second
	callTimeout        = 30 * time.Second
	subtestTimeout     = 5 * time.Minute
)

func TestMain(m *testing.M) {
	fixture.Main(m)
}

type env struct {
	t     *testing.T
	gw    *fixture.Gateway
	rec   *recorder
	admin fixture.Credentials

	mu      sync.Mutex
	clients map[string]any
}

func newEnv(t *testing.T, suite string, opts fixture.Options) *env {
	gw := fixture.Start(t, opts)
	e := &env{
		t:     t,
		gw:    gw,
		rec:   newRecorder(t, suite, gw),
		admin: fixture.Credentials{AccessKeyID: gw.AdminAccessKeyID, SecretAccessKey: gw.AdminSecretAccessKey},
	}
	e.rec.note("server.version", gw.Version)
	return e
}

// client returns a cached client for the current endpoint and key, so retry
// loops do not build a new HTTP transport on every attempt.
func client[T any](e *env, kind string, c fixture.Credentials, build func() T) T {
	k := kind + "|" + e.gw.Endpoint + "|" + e.gw.IAMEndpoint + "|" + c.AccessKeyID + "|" + c.SecretAccessKey
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.clients == nil {
		e.clients = map[string]any{}
	}
	if v, ok := e.clients[k]; ok {
		return v.(T)
	}
	v := build()
	e.clients[k] = v
	return v
}

func (e *env) s3(c fixture.Credentials) *s3.Client {
	return client(e, "s3", c, func() *s3.Client { return fixture.S3Client(e.gw.Endpoint, fixture.DefaultRegion, c) })
}

func (e *env) iam(c fixture.Credentials) *iam.Client {
	return client(e, "iam", c, func() *iam.Client { return fixture.IAMClient(e.gw.Endpoint, fixture.DefaultRegion, c) })
}

// sepIAM targets the standalone IAM listener.
func (e *env) sepIAM(c fixture.Credentials) *iam.Client {
	return client(e, "sep", c, func() *iam.Client { return fixture.IAMClient(e.gw.IAMEndpoint, fixture.DefaultRegion, c) })
}

func (e *env) raw(c fixture.Credentials, form url.Values) (int, string, error) {
	ctx, cancel := callCtx()
	defer cancel()
	return fixture.SignedIAM(ctx, fixture.RestrictedHTTPClient(e.gw.Endpoint), e.gw.Endpoint, fixture.DefaultRegion, c.AccessKeyID, c.SecretAccessKey, form)
}

// callCtx bounds a single request or retry attempt.
func callCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), callTimeout)
}

// subCtx bounds a whole subtest, which may include several retry loops.
func subCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), subtestTimeout)
}

// eventually retries fn until it returns nil or timeout elapses, returning the
// time it took and the last error.
func eventually(timeout time.Duration, fn func() error) (time.Duration, error) {
	start := time.Now()
	for {
		err := fn()
		if err == nil || time.Since(start) > timeout {
			return time.Since(start).Round(10 * time.Millisecond), err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (e *env) waitAuthenticates(k fixture.Credentials) error {
	_, err := eventually(propagationTimeout, func() error {
		c, cancel := callCtx()
		defer cancel()
		_, err := e.s3(k).ListBuckets(c, &s3.ListBucketsInput{})
		return err
	})
	return err
}

// TestWritableGateway exercises every operation the first provider release
// needs against a gateway with IAM writes enabled.
func TestWritableGateway(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "writable", fixture.Options{})

	// Later steps depend on the resources earlier ones create. Stop at the
	// first failed foundation step rather than piling up follow-on failures.
	must := func() {
		if t.Failed() {
			t.FailNow()
		}
	}
	e.rec.within(t, "Signing", e.testSigning)
	must()
	buckets := e.testBuckets(t)
	must()
	user := e.testUsers(t)
	must()
	e.testPolicies(t, user, buckets)
	must()
	key := e.testAccessKeys(t, user)
	must()
	e.testAccessBoundaries(t, user, key, buckets)
	e.testKeyEdgeCases(t, user, key)
	e.testConcurrency(t)
	e.testPolicyEnforcementLimits(t, buckets)
	e.testPersistence(t, buckets)
	e.testRevocation(t, user, key, buckets)
}

// TestReadOnlyDefault shows that the embedded IAM API rejects writes unless
// -s3.iam.readOnly=false is set.
func TestReadOnlyDefault(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "iam-readonly-default", fixture.Options{IAMReadOnly: true})
	c, cancel := subCtx()
	defer cancel()
	admin := e.iam(e.admin)

	_, err := admin.ListUsers(c, &iam.ListUsersInput{})
	e.rec.ok("iam.ListUsers.readOnly", err)
	_, err = admin.CreateUser(c, &iam.CreateUserInput{UserName: aws.String(fixture.RandomName("ro-", 8))})
	e.rec.fails("iam.CreateUser.readOnly", err, http.StatusForbidden, "AccessDenied")
	_, err = admin.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: aws.String(fixture.AdminUser)})
	e.rec.fails("iam.CreateAccessKey.readOnly", err, http.StatusForbidden, "AccessDenied")
	_, err = admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: aws.String(fixture.AdminUser), PolicyName: aws.String("p"), PolicyDocument: aws.String(bucketPolicy("x"))})
	e.rec.fails("iam.PutUserPolicy.readOnly", err, http.StatusForbidden, "AccessDenied")
	bucket := fixture.RandomName("ro-", 10)
	_, err = e.s3(e.admin).CreateBucket(c, &s3.CreateBucketInput{Bucket: &bucket})
	e.rec.ok("s3.CreateBucket.readOnlyIAM", err)
	_, err = e.s3(e.admin).DeleteBucket(c, &s3.DeleteBucketInput{Bucket: &bucket})
	e.rec.ok("s3.DeleteBucket.readOnlyIAM", err)
}

// TestSelfServiceRequiresGrant shows that, with the hardening flag, a key
// issued by the provider cannot manage keys for its own user.
func TestSelfServiceRequiresGrant(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "self-service-requires-grant", fixture.Options{SelfServiceRequiresGrant: true})
	c, cancel := subCtx()
	defer cancel()
	admin := e.iam(e.admin)
	s3admin := e.s3(e.admin)

	bucket := fixture.RandomName("ss-", 10)
	_, err := s3admin.CreateBucket(c, &s3.CreateBucketInput{Bucket: &bucket})
	e.rec.ok("s3.CreateBucket", err)
	user := fixture.RandomName("ss-", 8)
	_, err = admin.CreateUser(c, &iam.CreateUserInput{UserName: &user})
	e.rec.ok("iam.CreateUser", err)
	_, err = admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: &user, PolicyName: aws.String("bucket"), PolicyDocument: aws.String(bucketPolicy(bucket))})
	e.rec.ok("iam.PutUserPolicy", err)
	out, err := admin.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: &user})
	if !e.rec.ok("iam.CreateAccessKey.admin", err) {
		return
	}
	key := credsOf(out)
	e.rec.secret(key.SecretAccessKey)

	_, err = eventually(propagationTimeout, func() error {
		c, cancel := callCtx()
		defer cancel()
		_, err := e.s3(key).ListObjectsV2(c, &s3.ListObjectsV2Input{Bucket: &bucket})
		return err
	})
	e.rec.ok("s3.ListObjectsV2.userKey", err)

	self := e.iam(key)
	_, err = self.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: &user})
	e.rec.fails("iam.CreateAccessKey.self", err, http.StatusForbidden, "AccessDenied")
	_, err = self.CreateAccessKey(c, &iam.CreateAccessKeyInput{})
	e.rec.fails("iam.CreateAccessKey.selfImplicit", err, http.StatusForbidden, "AccessDenied")
	_, err = self.ListAccessKeys(c, &iam.ListAccessKeysInput{})
	e.rec.fails("iam.ListAccessKeys.self", err, http.StatusForbidden, "AccessDenied")
	_, err = self.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: &key.AccessKeyID})
	e.rec.fails("iam.DeleteAccessKey.self", err, http.StatusForbidden, "AccessDenied")
	list, err := admin.ListAccessKeys(c, &iam.ListAccessKeysInput{UserName: &user})
	if e.rec.ok("iam.ListAccessKeys.admin", err) {
		e.rec.require("iam.selfService.noKeysMinted", len(list.AccessKeyMetadata) == 1, fmt.Sprintf("%d key(s)", len(list.AccessKeyMetadata)))
	}
}

// TestStandaloneIAMListener records whether the separate IAM listener started
// by `weed server -iam` enforces authentication. None of these checks are
// requirements: the provider does not support this listener.
func TestStandaloneIAMListener(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "standalone-iam", fixture.Options{StandaloneIAM: true})
	c, cancel := subCtx()
	defer cancel()

	_, err := eventually(propagationTimeout, func() error {
		c, cancel := callCtx()
		defer cancel()
		_, err := e.sepIAM(e.admin).ListUsers(c, &iam.ListUsersInput{})
		return err
	})
	e.rec.observe("standalone.iam.ListUsers.staticIdentity", err, "bootstrap identity from -s3.config")

	// probeAuth sends requests that a listener enforcing authentication must reject.
	probeAuth := func(stage string) {
		bogus := fixture.Credentials{AccessKeyID: "AKIAUNKNOWNUNKNOWN00", SecretAccessKey: strings.Repeat("x", 40)}
		_, err := e.sepIAM(bogus).ListUsers(c, &iam.ListUsersInput{})
		e.rec.observe("standalone.iam.ListUsers.unknownKey."+stage, err, "")
		wrong := fixture.Credentials{AccessKeyID: e.admin.AccessKeyID, SecretAccessKey: strings.Repeat("x", 40)}
		_, err = e.sepIAM(wrong).ListUsers(c, &iam.ListUsersInput{})
		e.rec.observe("standalone.iam.ListUsers.wrongSecret."+stage, err, "")
		err = unsignedIAM(e.gw.IAMEndpoint, url.Values{"Action": {"ListUsers"}})
		e.rec.observe("standalone.iam.ListUsers.unsigned."+stage, err, "")
		anonUser := fixture.RandomName("anon-", 6)
		err = unsignedIAM(e.gw.IAMEndpoint, url.Values{"Action": {"CreateUser"}, "UserName": {anonUser}})
		e.rec.observe("standalone.iam.CreateUser.unsigned."+stage, err, "")
	}
	probeAuth("emptyStore")

	// Add an identity to the filer credential store through the embedded API,
	// then probe again.
	embedded := e.iam(e.admin)
	storeUser := fixture.RandomName("store-user-", 6)
	_, err = embedded.CreateUser(c, &iam.CreateUserInput{UserName: &storeUser})
	e.rec.ok("iam.CreateUser.storeUser", err)
	out, err := embedded.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: &storeUser})
	if !e.rec.ok("iam.CreateAccessKey.storeUser", err) {
		return
	}
	k := credsOf(out)
	e.rec.secret(k.SecretAccessKey)
	probeAuth("withStoreIdentity")

	// A user with no policy at all.
	_, err = e.sepIAM(k).ListUsers(c, &iam.ListUsersInput{})
	e.rec.observe("standalone.iam.ListUsers.unprivilegedStoreUser", err, "")
	user := fixture.RandomName("sep-", 6)
	_, err = e.sepIAM(k).CreateUser(c, &iam.CreateUserInput{UserName: &user})
	e.rec.observe("standalone.iam.CreateUser.unprivilegedStoreUser", err, "")
	if err != nil {
		return
	}
	_, err = embedded.GetUser(c, &iam.GetUserInput{UserName: &user})
	e.rec.observe("embedded.iam.GetUser.createdOnStandalone", err, "")
	ko, err := e.sepIAM(k).CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: &user})
	e.rec.observe("standalone.iam.CreateAccessKey.unprivilegedStoreUser", err, "")
	if err == nil {
		nk := credsOf(ko)
		e.rec.secret(nk.SecretAccessKey)
		e.rec.observe("s3.keyFromStandaloneIAM.authenticates", e.waitAuthenticates(nk), "")
	}
}

// unsignedIAM posts an IAM query request without any signature.
func unsignedIAM(endpoint string, form url.Values) error {
	c, cancel := callCtx()
	defer cancel()
	form.Set("Version", "2010-05-08")
	req, err := http.NewRequestWithContext(c, http.MethodPost, endpoint+"/", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := fixture.RestrictedHTTPClient(endpoint).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return rawResult(resp.StatusCode, string(body), nil)
}

func (e *env) testSigning(t *testing.T) {
	c, cancel := subCtx()
	defer cancel()

	_, err := e.s3(e.admin).ListBuckets(c, &s3.ListBucketsInput{})
	e.rec.ok("s3.ListBuckets.admin", err)
	_, err = e.iam(e.admin).ListUsers(c, &iam.ListUsersInput{})
	e.rec.ok("iam.ListUsers.admin", err)

	wrongSecret := fixture.Credentials{AccessKeyID: e.admin.AccessKeyID, SecretAccessKey: strings.Repeat("x", 40)}
	unknownKey := fixture.Credentials{AccessKeyID: "AKIAUNKNOWNUNKNOWN00", SecretAccessKey: strings.Repeat("x", 40)}
	_, err = e.s3(wrongSecret).ListBuckets(c, &s3.ListBucketsInput{})
	e.rec.fails("s3.wrongSecret", err, http.StatusForbidden, "SignatureDoesNotMatch")
	_, err = e.s3(unknownKey).ListBuckets(c, &s3.ListBucketsInput{})
	e.rec.fails("s3.unknownKey", err, http.StatusForbidden, "InvalidAccessKeyId")
	_, err = e.iam(wrongSecret).ListUsers(c, &iam.ListUsersInput{})
	e.rec.fails("iam.wrongSecret", err, http.StatusForbidden, "SignatureDoesNotMatch")
	_, err = e.iam(unknownKey).ListUsers(c, &iam.ListUsersInput{})
	e.rec.fails("iam.unknownKey", err, http.StatusForbidden, "InvalidClientTokenId")

	other := "eu-central-1"
	_, err = fixture.S3Client(e.gw.Endpoint, other, e.admin).ListBuckets(c, &s3.ListBucketsInput{})
	e.rec.observe("s3.signingRegion."+other, err, "")
	_, err = fixture.IAMClient(e.gw.Endpoint, other, e.admin).ListUsers(c, &iam.ListUsersInput{})
	e.rec.observe("iam.signingRegion."+other, err, "")

	status, body, err := anonymous(e.gw.Endpoint, http.MethodGet, "/")
	e.rec.observe("s3.anonymous.ListBuckets", rawResult(status, body, err), "")

	_, err = fixture.RestrictedHTTPClient(e.gw.Endpoint).Get("http://169.254.169.254/latest/meta-data/")
	e.rec.require("fixture.egressBlocked", errors.Is(err, fixture.ErrEgressBlocked), "test clients cannot reach the instance metadata endpoint")
}

type bucketSet struct {
	granted, other string
	seedKey        string
}

func (e *env) testBuckets(t *testing.T) bucketSet {
	b := bucketSet{
		granted: fixture.RandomName("compat-a-", 10),
		other:   fixture.RandomName("compat-b-", 10),
		seedKey: "seed/object.txt",
	}
	e.rec.within(t, "Buckets", func(t *testing.T) {
		c, cancel := subCtx()
		defer cancel()
		s3c := e.s3(e.admin)

		_, err := s3c.HeadBucket(c, &s3.HeadBucketInput{Bucket: &b.granted})
		e.rec.fails("s3.HeadBucket.missing", err, http.StatusNotFound, "NotFound", "NoSuchBucket")
		_, err = s3c.CreateBucket(c, &s3.CreateBucketInput{Bucket: &b.granted})
		e.rec.ok("s3.CreateBucket", err)
		_, err = s3c.CreateBucket(c, &s3.CreateBucketInput{Bucket: &b.other})
		e.rec.ok("s3.CreateBucket.second", err)
		_, err = s3c.CreateBucket(c, &s3.CreateBucketInput{Bucket: &b.granted})
		e.rec.fails("s3.CreateBucket.existingSameOwner", err, http.StatusConflict, "BucketAlreadyOwnedByYou", "BucketAlreadyExists")
		_, err = s3c.HeadBucket(c, &s3.HeadBucketInput{Bucket: &b.granted})
		e.rec.ok("s3.HeadBucket", err)

		acl, err := s3c.GetBucketAcl(c, &s3.GetBucketAclInput{Bucket: &b.granted})
		if e.rec.ok("s3.GetBucketAcl", err) {
			e.rec.require("s3.GetBucketAcl.private", len(acl.Grants) > 0 && !hasPublicGrant(acl.Grants), describeGrants(acl.Grants))
		}
		_, err = s3c.GetBucketPolicy(c, &s3.GetBucketPolicyInput{Bucket: &b.granted})
		e.rec.observe("s3.GetBucketPolicy.none", err, "")
		status, body, err := anonymous(e.gw.Endpoint, http.MethodGet, "/"+b.granted)
		e.rec.fails("s3.anonymous.ListObjects", rawResult(status, body, err), http.StatusForbidden, "AccessDenied")

		for _, name := range []string{"compat.dotted." + fixture.RandomName("", 6), "Upper-" + fixture.RandomName("", 6), "xy", strings.Repeat("a", 64), "under_" + fixture.RandomName("", 6)} {
			_, err = s3c.CreateBucket(c, &s3.CreateBucketInput{Bucket: aws.String(name)})
			e.rec.observe("s3.CreateBucket.name["+name+"]", err, "")
			if err == nil {
				_, err = s3c.DeleteBucket(c, &s3.DeleteBucketInput{Bucket: aws.String(name)})
				e.rec.ok("s3.DeleteBucket.name["+name+"]", err)
			}
		}

		_, err = s3c.PutObject(c, &s3.PutObjectInput{Bucket: &b.other, Key: &b.seedKey, Body: strings.NewReader("seed")})
		e.rec.ok("s3.PutObject.seed", err)
		_, err = s3c.DeleteBucket(c, &s3.DeleteBucketInput{Bucket: &b.other})
		e.rec.fails("s3.DeleteBucket.nonEmpty", err, http.StatusConflict, "BucketNotEmpty")
		_, err = s3c.HeadObject(c, &s3.HeadObjectInput{Bucket: &b.other, Key: &b.seedKey})
		e.rec.ok("s3.DeleteBucket.nonEmpty.objectKept", err)

		_, err = s3c.ListObjectsV2(c, &s3.ListObjectsV2Input{Bucket: &b.granted, MaxKeys: aws.Int32(1)})
		e.rec.ok("s3.ListObjectsV2.empty", err)
		_, err = s3c.ListMultipartUploads(c, &s3.ListMultipartUploadsInput{Bucket: &b.granted})
		e.rec.ok("s3.ListMultipartUploads.empty", err)
		_, err = s3c.ListObjectVersions(c, &s3.ListObjectVersionsInput{Bucket: &b.granted, MaxKeys: aws.Int32(1)})
		e.rec.ok("s3.ListObjectVersions", err)
		_, err = s3c.GetBucketVersioning(c, &s3.GetBucketVersioningInput{Bucket: &b.granted})
		e.rec.observe("s3.GetBucketVersioning", err, "")

		// Does an in-progress multipart upload alone block DeleteBucket?
		pending := fixture.RandomName("compat-mp-", 8)
		_, err = s3c.CreateBucket(c, &s3.CreateBucketInput{Bucket: &pending})
		e.rec.ok("s3.CreateBucket.pendingUpload", err)
		mp, err := s3c.CreateMultipartUpload(c, &s3.CreateMultipartUploadInput{Bucket: &pending, Key: aws.String("pending")})
		e.rec.ok("s3.CreateMultipartUpload.pendingUpload", err)
		_, err = s3c.DeleteBucket(c, &s3.DeleteBucketInput{Bucket: &pending})
		e.rec.observe("s3.DeleteBucket.onlyPendingUpload", err, "an incomplete multipart upload is the bucket's only content")
		if err != nil {
			if mp != nil {
				_, err = s3c.AbortMultipartUpload(c, &s3.AbortMultipartUploadInput{Bucket: &pending, Key: aws.String("pending"), UploadId: mp.UploadId})
				e.rec.ok("s3.AbortMultipartUpload.pendingUpload", err)
			}
			_, err = s3c.DeleteBucket(c, &s3.DeleteBucketInput{Bucket: &pending})
			e.rec.ok("s3.DeleteBucket.afterAbort", err)
		}

		_, err = s3c.DeleteBucket(c, &s3.DeleteBucketInput{Bucket: &pending})
		e.rec.fails("s3.DeleteBucket.missing", err, http.StatusNotFound, "NoSuchBucket")
	})
	return b
}

func (e *env) testUsers(t *testing.T) string {
	user := fixture.RandomName("compat-u-", 8)
	e.rec.within(t, "Users", func(t *testing.T) {
		c, cancel := subCtx()
		defer cancel()
		admin := e.iam(e.admin)

		_, err := admin.GetUser(c, &iam.GetUserInput{UserName: &user})
		e.rec.fails("iam.GetUser.missing", err, http.StatusNotFound, "NoSuchEntity")
		out, err := admin.CreateUser(c, &iam.CreateUserInput{UserName: &user})
		if e.rec.ok("iam.CreateUser", err) {
			e.rec.require("iam.CreateUser.name", aws.ToString(out.User.UserName) == user, aws.ToString(out.User.Arn))
		}
		_, err = admin.CreateUser(c, &iam.CreateUserInput{UserName: &user})
		e.rec.fails("iam.CreateUser.existing", err, http.StatusConflict, "EntityAlreadyExists")
		_, err = admin.GetUser(c, &iam.GetUserInput{UserName: &user})
		e.rec.ok("iam.GetUser", err)

		users, err := admin.ListUsers(c, &iam.ListUsersInput{})
		if e.rec.ok("iam.ListUsers", err) {
			names := userNames(users)
			e.rec.require("iam.ListUsers.containsCreated", slices.Contains(names, user), "")
			e.rec.note("iam.ListUsers.includesStaticIdentity", fmt.Sprint(slices.Contains(names, fixture.AdminUser)))
		}
		_, err = admin.GetUser(c, &iam.GetUserInput{UserName: aws.String(fixture.AdminUser)})
		e.rec.observe("iam.GetUser.staticIdentity", err, "")
		keys, err := admin.ListAccessKeys(c, &iam.ListAccessKeysInput{UserName: aws.String(fixture.AdminUser)})
		detail := ""
		if err == nil {
			detail = fmt.Sprintf("%d key(s) listed", len(keys.AccessKeyMetadata))
		}
		e.rec.observe("iam.ListAccessKeys.staticIdentity", err, detail)

		before, err := admin.ListUsers(c, &iam.ListUsersInput{})
		e.rec.ok("iam.ListUsers.beforeNameProbe", err)

		// AWS allows [\w+=,.@-]{1,64}. Record what the gateway does with names
		// outside that set, because user names become file names in the filer.
		candidates := []string{
			"aws+chars=,.@-_" + fixture.RandomName("", 4),
			strings.Repeat("n", 64),
			strings.Repeat("n", 66),
			"slash/" + fixture.RandomName("", 4),
			"dotdot/../" + fixture.RandomName("", 4),
			"space " + fixture.RandomName("", 4),
			"unicode-é-" + fixture.RandomName("", 4),
		}
		for _, name := range candidates {
			_, err := admin.CreateUser(c, &iam.CreateUserInput{UserName: aws.String(name)})
			e.rec.observe("iam.CreateUser.name["+name+"]", err, "")
			if err == nil {
				_, gerr := admin.GetUser(c, &iam.GetUserInput{UserName: aws.String(name)})
				e.rec.observe("iam.GetUser.name["+name+"]", gerr, "")
				_, derr := admin.DeleteUser(c, &iam.DeleteUserInput{UserName: aws.String(name)})
				e.rec.observe("iam.DeleteUser.name["+name+"]", derr, "")
			}
		}
		after, err := admin.ListUsers(c, &iam.ListUsersInput{})
		if e.rec.ok("iam.ListUsers.afterNameProbe", err) && before != nil {
			var leftovers []string
			for _, n := range userNames(after) {
				if !slices.Contains(userNames(before), n) {
					leftovers = append(leftovers, n)
				}
			}
			e.rec.note("iam.CreateUser.name.newEntriesInListUsers", fmt.Sprintf("%q", leftovers))
		}

		_, err = admin.DeleteUser(c, &iam.DeleteUserInput{UserName: aws.String(fixture.RandomName("compat-none-", 6))})
		e.rec.fails("iam.DeleteUser.missing", err, http.StatusNotFound, "NoSuchEntity")
	})
	return user
}

func bucketPolicy(bucket string) string {
	return fmt.Sprintf(`{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "ListBucket",
      "Effect": "Allow",
      "Action": ["s3:ListBucket", "s3:ListBucketMultipartUploads"],
      "Resource": "arn:aws:s3:::%[1]s"
    },
    {
      "Sid": "Objects",
      "Effect": "Allow",
      "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"],
      "Resource": "arn:aws:s3:::%[1]s/*"
    }
  ]
}`, bucket)
}

func (e *env) testPolicies(t *testing.T, user string, b bucketSet) {
	e.rec.within(t, "UserPolicies", func(t *testing.T) {
		c, cancel := subCtx()
		defer cancel()
		admin := e.iam(e.admin)
		doc := bucketPolicy(b.granted)

		_, err := admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: aws.String(fixture.RandomName("compat-none-", 6)), PolicyName: aws.String("p"), PolicyDocument: &doc})
		e.rec.fails("iam.PutUserPolicy.missingUser", err, http.StatusNotFound, "NoSuchEntity")
		_, err = admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: &user, PolicyName: aws.String("bad"), PolicyDocument: aws.String(`{"Version":`)})
		e.rec.fails("iam.PutUserPolicy.invalidJSON", err, http.StatusBadRequest, "MalformedPolicyDocument")

		variants := map[string]string{
			"deny":          `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"s3:*","Resource":"*"}]}`,
			"unknownAction": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:NotARealAction","Resource":"*"}]}`,
			"iamOnly":       `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"iam:CreateUser","Resource":"*"}]}`,
			"notAction":     `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","NotAction":"s3:DeleteObject","Resource":"*"}]}`,
			"emptyStmt":     `{"Version":"2012-10-17","Statement":[]}`,
			"s3Wildcard":    `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`,
		}
		for _, name := range sortedKeys(variants) {
			pn := "variant-" + name
			_, err := admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: &user, PolicyName: &pn, PolicyDocument: aws.String(variants[name])})
			e.rec.observe("iam.PutUserPolicy.variant["+name+"]", err, "")
			if err == nil {
				_, err = admin.DeleteUserPolicy(c, &iam.DeleteUserPolicyInput{UserName: &user, PolicyName: &pn})
				e.rec.ok("iam.DeleteUserPolicy.variant["+name+"]", err)
			}
		}

		_, err = admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: &user, PolicyName: aws.String("bucket-access"), PolicyDocument: &doc})
		e.rec.ok("iam.PutUserPolicy", err)
		got, err := admin.GetUserPolicy(c, &iam.GetUserPolicyInput{UserName: &user, PolicyName: aws.String("bucket-access")})
		if e.rec.ok("iam.GetUserPolicy", err) {
			decoded, encoded := decodePolicy(aws.ToString(got.PolicyDocument))
			e.rec.note("iam.GetUserPolicy.urlEncoded", fmt.Sprint(encoded))
			eq, diff := semanticallyEqual(doc, decoded)
			e.rec.require("iam.GetUserPolicy.roundTripEqual", eq, diff)
			e.rec.note("iam.GetUserPolicy.returned", decoded)
			e.rec.require("iam.GetUserPolicy.names", aws.ToString(got.UserName) == user && aws.ToString(got.PolicyName) == "bucket-access", "")
		}
		_, err = admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: &user, PolicyName: aws.String("bucket-access"), PolicyDocument: &doc})
		e.rec.ok("iam.PutUserPolicy.overwriteSameDocument", err)

		// Insignificant differences: whitespace, key order, scalar vs one-element array.
		reordered := fmt.Sprintf(`{"Statement":[{"Resource":["arn:aws:s3:::%[1]s"],"Action":"s3:ListBucket","Effect":"Allow"}],"Version":"2012-10-17"}`, b.granted)
		_, err = admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: &user, PolicyName: aws.String("shape"), PolicyDocument: &reordered})
		if e.rec.ok("iam.PutUserPolicy.shape", err) {
			got, err := admin.GetUserPolicy(c, &iam.GetUserPolicyInput{UserName: &user, PolicyName: aws.String("shape")})
			if e.rec.ok("iam.GetUserPolicy.shape", err) {
				decoded, _ := decodePolicy(aws.ToString(got.PolicyDocument))
				e.rec.note("iam.GetUserPolicy.shape.returned", decoded)
				eq, diff := semanticallyEqual(reordered, decoded)
				e.rec.note("iam.GetUserPolicy.shape.exactAfterKeyOrder", fmt.Sprintf("%v %s", eq, diff))
				eq, diff = equivalentPolicies(reordered, decoded)
				e.rec.require("iam.GetUserPolicy.shape.equivalentAfterNormalization", eq, diff)
			}
		}
		withCondition := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Sid":"C","Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::%s/*","Condition":{"StringEquals":{"s3:ExistingObjectTag/team":"a"}}}]}`, b.granted)
		_, err = admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: &user, PolicyName: aws.String("condition"), PolicyDocument: &withCondition})
		if e.rec.ok("iam.PutUserPolicy.condition", err) {
			got, err := admin.GetUserPolicy(c, &iam.GetUserPolicyInput{UserName: &user, PolicyName: aws.String("condition")})
			if e.rec.ok("iam.GetUserPolicy.condition", err) {
				decoded, _ := decodePolicy(aws.ToString(got.PolicyDocument))
				eq, diff := equivalentPolicies(withCondition, decoded)
				e.rec.note("iam.GetUserPolicy.condition.preserved", fmt.Sprintf("%v %s", eq, diff))
			}
		}

		names, err := admin.ListUserPolicies(c, &iam.ListUserPoliciesInput{UserName: &user})
		if e.rec.ok("iam.ListUserPolicies", err) {
			e.rec.require("iam.ListUserPolicies.contents", slices.Contains(names.PolicyNames, "bucket-access") && slices.Contains(names.PolicyNames, "shape"), strings.Join(names.PolicyNames, ","))
		}
		for _, pn := range []string{"shape", "condition"} {
			_, err = admin.DeleteUserPolicy(c, &iam.DeleteUserPolicyInput{UserName: &user, PolicyName: aws.String(pn)})
			e.rec.ok("iam.DeleteUserPolicy["+pn+"]", err)
		}
		_, err = admin.GetUserPolicy(c, &iam.GetUserPolicyInput{UserName: &user, PolicyName: aws.String("shape")})
		e.rec.fails("iam.GetUserPolicy.deleted", err, http.StatusNotFound, "NoSuchEntity")
		_, err = admin.DeleteUserPolicy(c, &iam.DeleteUserPolicyInput{UserName: &user, PolicyName: aws.String("shape")})
		e.rec.observe("iam.DeleteUserPolicy.missingPolicy", err, "AWS returns NoSuchEntity")
		_, err = admin.DeleteUserPolicy(c, &iam.DeleteUserPolicyInput{UserName: aws.String(fixture.RandomName("compat-none-", 6)), PolicyName: aws.String("x")})
		e.rec.fails("iam.DeleteUserPolicy.missingUser", err, http.StatusNotFound, "NoSuchEntity")
		_, err = admin.ListUserPolicies(c, &iam.ListUserPoliciesInput{UserName: aws.String(fixture.RandomName("compat-none-", 6))})
		e.rec.observe("iam.ListUserPolicies.missingUser", err, "AWS returns NoSuchEntity")

		// A user with no inline policies must report none, not a synthesized name.
		bare := fixture.RandomName("compat-bare-", 6)
		_, err = admin.CreateUser(c, &iam.CreateUserInput{UserName: &bare})
		e.rec.ok("iam.CreateUser.bare", err)
		names, err = admin.ListUserPolicies(c, &iam.ListUserPoliciesInput{UserName: &bare})
		if e.rec.ok("iam.ListUserPolicies.bare", err) {
			e.rec.require("iam.ListUserPolicies.bare.empty", len(names.PolicyNames) == 0, strings.Join(names.PolicyNames, ","))
		}
		_, err = admin.GetUserPolicy(c, &iam.GetUserPolicyInput{UserName: &bare, PolicyName: aws.String("anything")})
		e.rec.fails("iam.GetUserPolicy.bare", err, http.StatusNotFound, "NoSuchEntity")
		_, err = admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: &bare, PolicyName: aws.String("p"), PolicyDocument: &doc})
		e.rec.ok("iam.PutUserPolicy.bare", err)
		_, err = admin.DeleteUser(c, &iam.DeleteUserInput{UserName: &bare})
		e.rec.observe("iam.DeleteUser.withInlinePolicy", err, "AWS refuses with DeleteConflict")
		if err == nil {
			_, err = admin.CreateUser(c, &iam.CreateUserInput{UserName: &bare})
			e.rec.ok("iam.CreateUser.recreateAfterDelete", err)
			names, err = admin.ListUserPolicies(c, &iam.ListUserPoliciesInput{UserName: &bare})
			if e.rec.ok("iam.ListUserPolicies.recreated", err) {
				e.rec.require("iam.DeleteUser.removesInlinePolicies", len(names.PolicyNames) == 0, strings.Join(names.PolicyNames, ","))
			}
			_, err = admin.DeleteUser(c, &iam.DeleteUserInput{UserName: &bare})
			e.rec.ok("cleanup.DeleteUser.bare", err)
		}
	})
}

func (e *env) testAccessKeys(t *testing.T, user string) fixture.Credentials {
	var key fixture.Credentials
	e.rec.within(t, "AccessKeys", func(t *testing.T) {
		c, cancel := subCtx()
		defer cancel()
		admin := e.iam(e.admin)

		_, err := admin.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: aws.String(fixture.RandomName("compat-none-", 6))})
		e.rec.fails("iam.CreateAccessKey.missingUser", err, http.StatusNotFound, "NoSuchEntity")

		out, err := admin.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: &user})
		if !e.rec.ok("iam.CreateAccessKey", err) {
			t.FailNow()
		}
		key = credsOf(out)
		e.rec.secret(key.SecretAccessKey)
		e.rec.require("iam.CreateAccessKey.result", strings.HasPrefix(key.AccessKeyID, "AKIA") && len(key.AccessKeyID) == 20 && len(key.SecretAccessKey) == 40 &&
			aws.ToString(out.AccessKey.UserName) == user && out.AccessKey.Status == "Active",
			fmt.Sprintf("idLen=%d secretLen=%d status=%s", len(key.AccessKeyID), len(key.SecretAccessKey), out.AccessKey.Status))

		list, err := admin.ListAccessKeys(c, &iam.ListAccessKeysInput{UserName: &user})
		if e.rec.ok("iam.ListAccessKeys", err) {
			e.rec.require("iam.ListAccessKeys.containsKey", slices.Contains(keyIDs(list), key.AccessKeyID), fmt.Sprintf("%d key(s)", len(list.AccessKeyMetadata)))
		}
		status, body, err := e.raw(e.admin, url.Values{"Action": {"ListAccessKeys"}, "UserName": {user}})
		if e.rec.ok("iam.ListAccessKeys.raw", rawResult(status, body, err)) {
			e.rec.require("iam.ListAccessKeys.raw.noSecret", !strings.Contains(body, key.SecretAccessKey) && !strings.Contains(body, "SecretAccessKey"),
				"raw response body checked for the secret and a SecretAccessKey element")
		}
		missing, err := admin.ListAccessKeys(c, &iam.ListAccessKeysInput{UserName: aws.String(fixture.RandomName("compat-none-", 6))})
		detail := "AWS returns NoSuchEntity"
		if err == nil {
			detail += fmt.Sprintf("; got %d key(s)", len(missing.AccessKeyMetadata))
		}
		e.rec.observe("iam.ListAccessKeys.missingUser", err, detail)

		elapsed, err := eventually(propagationTimeout, func() error {
			c, cancel := callCtx()
			defer cancel()
			_, err := e.s3(key).ListBuckets(c, &s3.ListBucketsInput{})
			return err
		})
		e.rec.ok("s3.newKeyAuthenticates", err)
		e.rec.note("s3.newKeyAuthenticates.latency", elapsed.String())

		_, err = admin.DeleteUser(c, &iam.DeleteUserInput{UserName: &user})
		e.rec.fails("iam.DeleteUser.withAccessKey", err, http.StatusConflict, "DeleteConflict")
	})
	return key
}

func (e *env) testAccessBoundaries(t *testing.T, user string, key fixture.Credentials, b bucketSet) {
	e.rec.within(t, "AccessBoundaries", func(t *testing.T) {
		c, cancel := subCtx()
		defer cancel()
		u := e.s3(key)
		admin := e.s3(e.admin)

		// Data plane in the granted bucket.
		_, err := u.PutObject(c, &s3.PutObjectInput{Bucket: &b.granted, Key: aws.String("dir/hello.txt"), Body: strings.NewReader("hello")})
		e.rec.ok("user.s3.PutObject.granted", err)
		got, err := u.GetObject(c, &s3.GetObjectInput{Bucket: &b.granted, Key: aws.String("dir/hello.txt")})
		if e.rec.ok("user.s3.GetObject.granted", err) {
			data, _ := io.ReadAll(got.Body)
			got.Body.Close()
			e.rec.require("user.s3.GetObject.granted.content", string(data) == "hello", "")
		}
		_, err = u.HeadObject(c, &s3.HeadObjectInput{Bucket: &b.granted, Key: aws.String("dir/hello.txt")})
		e.rec.ok("user.s3.HeadObject.granted", err)
		list, err := u.ListObjectsV2(c, &s3.ListObjectsV2Input{Bucket: &b.granted})
		if e.rec.ok("user.s3.ListObjectsV2.granted", err) {
			e.rec.require("user.s3.ListObjectsV2.granted.contents", len(list.Contents) == 1 && aws.ToString(list.Contents[0].Key) == "dir/hello.txt", "")
		}

		// Multipart upload: two parts, the first at the 5 MiB minimum.
		mpKey := aws.String("multipart.bin")
		mp, err := u.CreateMultipartUpload(c, &s3.CreateMultipartUploadInput{Bucket: &b.granted, Key: mpKey})
		if e.rec.ok("user.s3.CreateMultipartUpload.granted", err) {
			part1 := bytes.Repeat([]byte("a"), 5<<20)
			part2 := []byte("tail")
			p1, err1 := u.UploadPart(c, &s3.UploadPartInput{Bucket: &b.granted, Key: mpKey, UploadId: mp.UploadId, PartNumber: aws.Int32(1), Body: bytes.NewReader(part1)})
			e.rec.ok("user.s3.UploadPart.1", err1)
			p2, err2 := u.UploadPart(c, &s3.UploadPartInput{Bucket: &b.granted, Key: mpKey, UploadId: mp.UploadId, PartNumber: aws.Int32(2), Body: bytes.NewReader(part2)})
			e.rec.ok("user.s3.UploadPart.2", err2)
			_, err = u.ListParts(c, &s3.ListPartsInput{Bucket: &b.granted, Key: mpKey, UploadId: mp.UploadId})
			e.rec.ok("user.s3.ListParts", err)
			ups, err := u.ListMultipartUploads(c, &s3.ListMultipartUploadsInput{Bucket: &b.granted})
			if e.rec.ok("user.s3.ListMultipartUploads", err) {
				e.rec.require("user.s3.ListMultipartUploads.contents", len(ups.Uploads) == 1, fmt.Sprintf("%d upload(s)", len(ups.Uploads)))
			}
			if err1 == nil && err2 == nil {
				_, err = u.CompleteMultipartUpload(c, &s3.CompleteMultipartUploadInput{
					Bucket: &b.granted, Key: mpKey, UploadId: mp.UploadId,
					MultipartUpload: &s3types.CompletedMultipartUpload{Parts: []s3types.CompletedPart{
						{PartNumber: aws.Int32(1), ETag: p1.ETag, ChecksumCRC32: p1.ChecksumCRC32},
						{PartNumber: aws.Int32(2), ETag: p2.ETag, ChecksumCRC32: p2.ChecksumCRC32},
					}},
				})
				e.rec.ok("user.s3.CompleteMultipartUpload", err)
				head, err := u.HeadObject(c, &s3.HeadObjectInput{Bucket: &b.granted, Key: mpKey})
				if e.rec.ok("user.s3.HeadObject.multipart", err) {
					want := int64(len(part1) + len(part2))
					e.rec.require("user.s3.HeadObject.multipart.size", aws.ToInt64(head.ContentLength) == want, fmt.Sprintf("got %d want %d", aws.ToInt64(head.ContentLength), want))
				}
			}
		}
		abortKey := aws.String("aborted.bin")
		mp2, err := u.CreateMultipartUpload(c, &s3.CreateMultipartUploadInput{Bucket: &b.granted, Key: abortKey})
		if e.rec.ok("user.s3.CreateMultipartUpload.toAbort", err) {
			_, err = u.AbortMultipartUpload(c, &s3.AbortMultipartUploadInput{Bucket: &b.granted, Key: abortKey, UploadId: mp2.UploadId})
			e.rec.ok("user.s3.AbortMultipartUpload", err)
		}

		_, err = u.CopyObject(c, &s3.CopyObjectInput{Bucket: &b.granted, Key: aws.String("copy.txt"), CopySource: aws.String(b.granted + "/dir/hello.txt")})
		e.rec.ok("user.s3.CopyObject.withinGranted", err)
		_, err = u.CopyObject(c, &s3.CopyObjectInput{Bucket: &b.granted, Key: aws.String("stolen.txt"), CopySource: aws.String(b.other + "/" + b.seedKey)})
		e.rec.fails("user.s3.CopyObject.fromOther", err, http.StatusForbidden, "AccessDenied")

		// The granted bucket's own configuration and deletion are not granted.
		_, err = u.DeleteBucket(c, &s3.DeleteBucketInput{Bucket: &b.granted})
		e.rec.fails("user.s3.DeleteBucket.granted", err, http.StatusForbidden, "AccessDenied")
		_, err = u.PutBucketPolicy(c, &s3.PutBucketPolicyInput{Bucket: &b.granted, Policy: aws.String(fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::%s/*"}]}`, b.granted))})
		e.rec.fails("user.s3.PutBucketPolicy.granted", err, http.StatusForbidden, "AccessDenied")
		_, err = u.PutBucketAcl(c, &s3.PutBucketAclInput{Bucket: &b.granted, ACL: s3types.BucketCannedACLPublicRead})
		e.rec.fails("user.s3.PutBucketAcl.granted", err, http.StatusForbidden, "AccessDenied")

		// The other bucket is off limits.
		_, err = u.ListObjectsV2(c, &s3.ListObjectsV2Input{Bucket: &b.other})
		e.rec.fails("user.s3.ListObjectsV2.other", err, http.StatusForbidden, "AccessDenied")
		_, err = u.GetObject(c, &s3.GetObjectInput{Bucket: &b.other, Key: &b.seedKey})
		e.rec.fails("user.s3.GetObject.other", err, http.StatusForbidden, "AccessDenied")
		_, err = u.HeadObject(c, &s3.HeadObjectInput{Bucket: &b.other, Key: &b.seedKey})
		e.rec.fails("user.s3.HeadObject.other", err, http.StatusForbidden, "Forbidden", "AccessDenied")
		_, err = u.PutObject(c, &s3.PutObjectInput{Bucket: &b.other, Key: aws.String("intruder.txt"), Body: strings.NewReader("x")})
		e.rec.fails("user.s3.PutObject.other", err, http.StatusForbidden, "AccessDenied")
		_, err = u.CreateMultipartUpload(c, &s3.CreateMultipartUploadInput{Bucket: &b.other, Key: aws.String("intruder.bin")})
		e.rec.fails("user.s3.CreateMultipartUpload.other", err, http.StatusForbidden, "AccessDenied")
		_, err = u.DeleteObject(c, &s3.DeleteObjectInput{Bucket: &b.other, Key: &b.seedKey})
		e.rec.fails("user.s3.DeleteObject.other", err, http.StatusForbidden, "AccessDenied")
		del, err := u.DeleteObjects(c, &s3.DeleteObjectsInput{Bucket: &b.other, Delete: &s3types.Delete{Objects: []s3types.ObjectIdentifier{{Key: &b.seedKey}}}})
		if err == nil {
			// DeleteObjects may report per-key errors in a 200 response.
			codes := make([]string, 0, len(del.Errors))
			for _, de := range del.Errors {
				codes = append(codes, aws.ToString(de.Code))
			}
			e.rec.require("user.s3.DeleteObjects.other.perKeyDenied", len(del.Deleted) == 0 && len(del.Errors) == 1, "HTTP 200 with per-key errors: "+strings.Join(codes, ","))
		} else {
			e.rec.fails("user.s3.DeleteObjects.other", err, http.StatusForbidden, "AccessDenied")
		}
		_, err = admin.HeadObject(c, &s3.HeadObjectInput{Bucket: &b.other, Key: &b.seedKey})
		e.rec.ok("user.s3.other.seedObjectIntact", err)
		_, err = u.DeleteBucket(c, &s3.DeleteBucketInput{Bucket: &b.other})
		e.rec.fails("user.s3.DeleteBucket.other", err, http.StatusForbidden, "AccessDenied")
		newBucket := fixture.RandomName("compat-user-", 8)
		_, err = u.CreateBucket(c, &s3.CreateBucketInput{Bucket: &newBucket})
		e.rec.fails("user.s3.CreateBucket", err, http.StatusForbidden, "AccessDenied")
		if err == nil {
			_, _ = admin.DeleteBucket(c, &s3.DeleteBucketInput{Bucket: &newBucket})
		}
		lb, err := u.ListBuckets(c, &s3.ListBucketsInput{})
		if e.rec.ok("user.s3.ListBuckets", err) {
			names := bucketNames(lb.Buckets)
			e.rec.require("user.s3.ListBuckets.onlyGranted", slices.Equal(names, []string{b.granted}),
				fmt.Sprintf("granted visible=%v, other visible=%v, %d total", slices.Contains(names, b.granted), slices.Contains(names, b.other), len(names)))
		}

		// IAM administration is denied.
		ui := e.iam(key)
		_, err = ui.CreateUser(c, &iam.CreateUserInput{UserName: aws.String(fixture.RandomName("compat-evil-", 6))})
		e.rec.fails("user.iam.CreateUser", err, http.StatusForbidden, "AccessDenied")
		_, err = ui.ListUsers(c, &iam.ListUsersInput{})
		e.rec.fails("user.iam.ListUsers", err, http.StatusForbidden, "AccessDenied")
		_, err = ui.GetUser(c, &iam.GetUserInput{UserName: aws.String(fixture.AdminUser)})
		e.rec.fails("user.iam.GetUser.other", err, http.StatusForbidden, "AccessDenied")
		_, err = ui.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: &user, PolicyName: aws.String("escalate"), PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`)})
		e.rec.fails("user.iam.PutUserPolicy.self", err, http.StatusForbidden, "AccessDenied")
		_, err = ui.DeleteUserPolicy(c, &iam.DeleteUserPolicyInput{UserName: &user, PolicyName: aws.String("bucket-access")})
		e.rec.fails("user.iam.DeleteUserPolicy.self", err, http.StatusForbidden, "AccessDenied")
		_, err = ui.DeleteUser(c, &iam.DeleteUserInput{UserName: &user})
		e.rec.fails("user.iam.DeleteUser.self", err, http.StatusForbidden, "AccessDenied")
		_, err = ui.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: aws.String(fixture.AdminUser)})
		e.rec.fails("user.iam.CreateAccessKey.other", err, http.StatusForbidden, "AccessDenied")
		_, err = ui.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: aws.String(fixture.AdminUser), AccessKeyId: &e.admin.AccessKeyID})
		e.rec.fails("user.iam.DeleteAccessKey.other", err, http.StatusForbidden, "AccessDenied")
		_, err = ui.ListAccessKeys(c, &iam.ListAccessKeysInput{UserName: aws.String(fixture.AdminUser)})
		e.rec.fails("user.iam.ListAccessKeys.other", err, http.StatusForbidden, "AccessDenied")

		// Self-service key management is allowed by default.
		_, err = ui.ListAccessKeys(c, &iam.ListAccessKeysInput{})
		e.rec.observe("user.iam.ListAccessKeys.self", err, "default: -s3.iam.selfServiceRequiresGrant=false")
		minted, err := ui.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: &user})
		e.rec.observe("user.iam.CreateAccessKey.self", err, "default: -s3.iam.selfServiceRequiresGrant=false")
		if err == nil {
			e.rec.secret(aws.ToString(minted.AccessKey.SecretAccessKey))
			_, err = e.iam(e.admin).DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: minted.AccessKey.AccessKeyId})
			e.rec.ok("iam.DeleteAccessKey.selfMinted", err)
		}

		// Remove only the objects this test created.
		for _, k := range []string{"dir/hello.txt", "multipart.bin", "copy.txt"} {
			_, err = admin.DeleteObject(c, &s3.DeleteObjectInput{Bucket: &b.granted, Key: aws.String(k)})
			e.rec.ok("cleanup.DeleteObject["+k+"]", err)
		}
		_, err = u.PutObject(c, &s3.PutObjectInput{Bucket: &b.granted, Key: aws.String("batch-1"), Body: strings.NewReader("1")})
		e.rec.ok("user.s3.PutObject.batch", err)
		del, err = u.DeleteObjects(c, &s3.DeleteObjectsInput{Bucket: &b.granted, Delete: &s3types.Delete{Objects: []s3types.ObjectIdentifier{{Key: aws.String("batch-1")}}}})
		if e.rec.ok("user.s3.DeleteObjects.granted", err) {
			e.rec.require("user.s3.DeleteObjects.granted.noErrors", len(del.Errors) == 0, fmt.Sprintf("%d error(s)", len(del.Errors)))
		}
		_, err = u.DeleteObject(c, &s3.DeleteObjectInput{Bucket: &b.granted, Key: aws.String("never-existed")})
		e.rec.ok("user.s3.DeleteObject.missingKey", err)
		left, err := admin.ListObjectsV2(c, &s3.ListObjectsV2Input{Bucket: &b.granted})
		if e.rec.ok("s3.ListObjectsV2.afterCleanup", err) {
			e.rec.require("s3.granted.emptyAfterCleanup", len(left.Contents) == 0, fmt.Sprintf("%d object(s)", len(left.Contents)))
		}
	})
}

func (e *env) testKeyEdgeCases(t *testing.T, user string, key fixture.Credentials) {
	e.rec.within(t, "AccessKeyEdgeCases", func(t *testing.T) {
		c, cancel := subCtx()
		defer cancel()
		admin := e.iam(e.admin)

		// How many keys may one user hold? AWS allows two.
		var extra []string
		held := 1
		for i := 0; i < 5; i++ {
			out, err := admin.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: &user})
			if err != nil {
				e.rec.observe(fmt.Sprintf("iam.CreateAccessKey.count[%d]", held+1), err, "")
				break
			}
			e.rec.secret(aws.ToString(out.AccessKey.SecretAccessKey))
			extra = append(extra, aws.ToString(out.AccessKey.AccessKeyId))
			held++
		}
		e.rec.note("iam.CreateAccessKey.keysPerUserAccepted", fmt.Sprintf("%d (probe stops at 6)", held))
		e.rec.require("iam.CreateAccessKey.createBeforeDelete", held >= 2, "replacement needs two keys at once")
		for _, id := range extra {
			_, err := admin.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: aws.String(id)})
			e.rec.ok("iam.DeleteAccessKey.extra", err)
		}

		// SeaweedFS extension: caller-supplied key IDs. The provider depends on
		// it: it names a key before creating it, so after a lost response it can
		// check whether creation happened and retry without making a second key.
		suppliedID, _ := fixture.RandomAccessKeyID()
		suppliedSecret, _ := fixture.RandomSecret(40)
		e.rec.secret(suppliedSecret)
		form := url.Values{"Action": {"CreateAccessKey"}, "UserName": {user}, "AccessKeyId": {suppliedID}, "SecretAccessKey": {suppliedSecret}}
		status, body, err := e.raw(e.admin, form)
		if e.rec.ok("iam.CreateAccessKey.callerSuppliedId", rawResult(status, body, err)) {
			e.rec.require("iam.CreateAccessKey.callerSuppliedId.returned", strings.Contains(body, suppliedID), "response names the supplied ID")
			status, body, err = e.raw(e.admin, form)
			e.rec.fails("iam.CreateAccessKey.callerSuppliedId.repeat", rawResult(status, body, err), http.StatusConflict, "EntityAlreadyExists")
			list, err := admin.ListAccessKeys(c, &iam.ListAccessKeysInput{UserName: &user})
			if e.rec.ok("iam.ListAccessKeys.callerSuppliedId", err) {
				e.rec.require("iam.ListAccessKeys.callerSuppliedId.found", slices.Contains(keyIDs(list), suppliedID), "")
				e.rec.require("iam.ListAccessKeys.callerSuppliedId.once", countOf(keyIDs(list), suppliedID) == 1, "the repeat added no key")
			}
			sk := fixture.Credentials{AccessKeyID: suppliedID, SecretAccessKey: suppliedSecret}
			e.rec.ok("s3.callerSuppliedKeyAuthenticates", e.waitAuthenticates(sk))
			_, err = admin.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: &suppliedID})
			e.rec.ok("iam.DeleteAccessKey.callerSuppliedId", err)
		}
		// Caller-supplied ID without a secret: does the server generate the secret?
		idOnly, _ := fixture.RandomAccessKeyID()
		status, body, err = e.raw(e.admin, url.Values{"Action": {"CreateAccessKey"}, "UserName": {user}, "AccessKeyId": {idOnly}})
		e.rec.observe("iam.CreateAccessKey.callerSuppliedIdOnly", rawResult(status, body, err), "")
		if status == http.StatusOK {
			_, _ = admin.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: &idOnly})
		}

		// Deleting a key that does not exist, or naming the wrong owner.
		_, err = admin.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: aws.String("AKIADOESNOTEXIST0000")})
		e.rec.observe("iam.DeleteAccessKey.unknownKey", err, "AWS returns NoSuchEntity")
		_, err = admin.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: aws.String(fixture.RandomName("compat-none-", 6)), AccessKeyId: &key.AccessKeyID})
		e.rec.observe("iam.DeleteAccessKey.missingUser", err, "AWS returns NoSuchEntity")
		other := fixture.RandomName("compat-o-", 8)
		_, err = admin.CreateUser(c, &iam.CreateUserInput{UserName: &other})
		e.rec.ok("iam.CreateUser.other", err)
		_, err = admin.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &other, AccessKeyId: &key.AccessKeyID})
		e.rec.observe("iam.DeleteAccessKey.wrongOwner", err, "")
		list, err := admin.ListAccessKeys(c, &iam.ListAccessKeysInput{UserName: &user})
		if e.rec.ok("iam.ListAccessKeys.afterWrongOwnerDelete", err) {
			e.rec.require("iam.DeleteAccessKey.wrongOwner.keyKept", slices.Contains(keyIDs(list), key.AccessKeyID), "")
		}
		_, err = admin.DeleteUser(c, &iam.DeleteUserInput{UserName: &other})
		e.rec.ok("iam.DeleteUser.other", err)
		_, err = admin.GetAccessKeyLastUsed(c, &iam.GetAccessKeyLastUsedInput{AccessKeyId: &key.AccessKeyID})
		e.rec.observe("iam.GetAccessKeyLastUsed", err, "")

		// Deactivation (not used by the first release, recorded for rotation docs).
		tmp, err := admin.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: &user})
		if e.rec.ok("iam.CreateAccessKey.toDeactivate", err) {
			tk := credsOf(tmp)
			e.rec.secret(tk.SecretAccessKey)
			_ = e.waitAuthenticates(tk)
			_, err = admin.UpdateAccessKey(c, &iam.UpdateAccessKeyInput{UserName: &user, AccessKeyId: &tk.AccessKeyID, Status: "Inactive"})
			e.rec.observe("iam.UpdateAccessKey.inactive", err, "")
			if err == nil {
				var code string
				elapsed, err := eventually(propagationTimeout, func() error {
					c, cancel := callCtx()
					defer cancel()
					_, err := e.s3(tk).ListBuckets(c, &s3.ListBucketsInput{})
					if err == nil {
						return errors.New("inactive key still accepted")
					}
					_, code = errorInfo(err)
					if !slices.Contains([]string{"InvalidAccessKeyId", "AccessDenied", "SignatureDoesNotMatch"}, code) {
						return fmt.Errorf("unexpected error: %w", err)
					}
					return nil
				})
				e.rec.observe("s3.inactiveKeyRejected", err, fmt.Sprintf("code %s after %s", code, elapsed))
			}
			_, err = admin.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: &tk.AccessKeyID})
			e.rec.ok("iam.DeleteAccessKey.deactivated", err)
		}
	})
}

func (e *env) testConcurrency(t *testing.T) {
	e.rec.within(t, "Concurrency", func(t *testing.T) {
		c, cancel := subCtx()
		defer cancel()
		admin := e.iam(e.admin)
		user := fixture.RandomName("compat-c-", 8)
		_, err := admin.CreateUser(c, &iam.CreateUserInput{UserName: &user})
		e.rec.ok("iam.CreateUser.concurrency", err)

		const n = 6
		var wg sync.WaitGroup
		keyErrs := make([]error, n)
		polErrs := make([]error, n)
		userErrs := make([]error, n)
		secrets := make([]string, n)
		users := make([]string, n)
		for i := range n {
			users[i] = fmt.Sprintf("%s-%d", user, i)
			wg.Add(3)
			go func() {
				defer wg.Done()
				out, err := e.iam(e.admin).CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: &user})
				keyErrs[i] = err
				if err == nil {
					secrets[i] = aws.ToString(out.AccessKey.SecretAccessKey)
				}
			}()
			go func() {
				defer wg.Done()
				_, polErrs[i] = e.iam(e.admin).PutUserPolicy(c, &iam.PutUserPolicyInput{
					UserName: &user, PolicyName: aws.String(fmt.Sprintf("p%d", i)),
					PolicyDocument: aws.String(bucketPolicy(fmt.Sprintf("concurrent-%d", i))),
				})
			}()
			go func() {
				defer wg.Done()
				_, userErrs[i] = e.iam(e.admin).CreateUser(c, &iam.CreateUserInput{UserName: &users[i]})
			}()
		}
		wg.Wait()
		for _, s := range secrets {
			e.rec.secret(s)
		}
		e.rec.ok("iam.CreateAccessKey.concurrent", errors.Join(keyErrs...))
		e.rec.ok("iam.PutUserPolicy.concurrent", errors.Join(polErrs...))
		e.rec.ok("iam.CreateUser.concurrent", errors.Join(userErrs...))

		list, err := admin.ListAccessKeys(c, &iam.ListAccessKeysInput{UserName: &user})
		if e.rec.ok("iam.ListAccessKeys.concurrent", err) {
			e.rec.require("iam.CreateAccessKey.concurrent.noLostUpdates", len(list.AccessKeyMetadata) == n, fmt.Sprintf("%d of %d keys present", len(list.AccessKeyMetadata), n))
		}
		pols, err := admin.ListUserPolicies(c, &iam.ListUserPoliciesInput{UserName: &user})
		if e.rec.ok("iam.ListUserPolicies.concurrent", err) {
			e.rec.require("iam.PutUserPolicy.concurrent.noLostUpdates", len(pols.PolicyNames) == n, fmt.Sprintf("%d of %d policies present", len(pols.PolicyNames), n))
		}
		all, err := admin.ListUsers(c, &iam.ListUsersInput{})
		if e.rec.ok("iam.ListUsers.concurrent", err) {
			names := userNames(all)
			found := 0
			for _, u := range users {
				if slices.Contains(names, u) {
					found++
				}
			}
			e.rec.require("iam.CreateUser.concurrent.noLostUpdates", found == n, fmt.Sprintf("%d of %d users present", found, n))
		}

		if list != nil {
			for _, id := range keyIDs(list) {
				_, err := admin.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: aws.String(id)})
				e.rec.ok("cleanup.DeleteAccessKey.concurrent", err)
			}
		}
		if pols != nil {
			for _, p := range pols.PolicyNames {
				_, err := admin.DeleteUserPolicy(c, &iam.DeleteUserPolicyInput{UserName: &user, PolicyName: aws.String(p)})
				e.rec.ok("cleanup.DeleteUserPolicy.concurrent", err)
			}
		}
		for _, u := range append(users, user) {
			_, err = admin.DeleteUser(c, &iam.DeleteUserInput{UserName: aws.String(u)})
			e.rec.ok("cleanup.DeleteUser.concurrent", err)
		}
	})
}

// testPolicyEnforcementLimits records how faithfully inline policies are
// enforced. None of these are provider requirements; they shape the docs.
func (e *env) testPolicyEnforcementLimits(t *testing.T, b bucketSet) {
	e.rec.within(t, "PolicyEnforcement", func(t *testing.T) {
		c, cancel := subCtx()
		defer cancel()
		admin := e.iam(e.admin)
		s3admin := e.s3(e.admin)
		_, err := s3admin.PutObject(c, &s3.PutObjectInput{Bucket: &b.granted, Key: aws.String("probe.txt"), Body: strings.NewReader("probe")})
		e.rec.ok("s3.PutObject.probe", err)

		cases := []struct{ name, doc string }{
			{"getObjectOnly", fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::%s/*"}]}`, b.granted)},
			{"prefixOnly", fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject","s3:PutObject"],"Resource":"arn:aws:s3:::%s/team/*"}]}`, b.granted)},
			{"secureTransportCondition", fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:ListBucket"],"Resource":["arn:aws:s3:::%[1]s","arn:aws:s3:::%[1]s/*"],"Condition":{"Bool":{"aws:SecureTransport":"true"}}}]}`, b.granted)},
			{"bucketArnOnly", fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListBucket","Resource":"arn:aws:s3:::%s"}]}`, b.granted)},
			{"s3WildcardOnBucket", fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":["arn:aws:s3:::%[1]s","arn:aws:s3:::%[1]s/*"]}]}`, b.granted)},
			{"s3WildcardEverywhere", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`},
			{"coarseAdminAction", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:Admin","Resource":"*"}]}`},
		}
		for _, tc := range cases {
			user := fixture.RandomName("compat-pe-", 8)
			_, err := admin.CreateUser(c, &iam.CreateUserInput{UserName: &user})
			e.rec.ok("iam.CreateUser.enforcement["+tc.name+"]", err)
			_, err = admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: &user, PolicyName: aws.String("p"), PolicyDocument: aws.String(tc.doc)})
			e.rec.observe("iam.PutUserPolicy.enforcement["+tc.name+"]", err, "")
			if err != nil {
				_, err = admin.DeleteUser(c, &iam.DeleteUserInput{UserName: &user})
				e.rec.ok("cleanup.DeleteUser.enforcement", err)
				continue
			}
			out, err := admin.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: &user})
			if !e.rec.ok("iam.CreateAccessKey.enforcement["+tc.name+"]", err) {
				continue
			}
			k := credsOf(out)
			e.rec.secret(k.SecretAccessKey)
			u := e.s3(k)
			_ = e.waitAuthenticates(k)
			_, err = u.GetObject(c, &s3.GetObjectInput{Bucket: &b.granted, Key: aws.String("probe.txt")})
			e.rec.observe("enforcement["+tc.name+"].GetObject.root", err, "")
			_, err = u.PutObject(c, &s3.PutObjectInput{Bucket: &b.granted, Key: aws.String("probe-" + tc.name), Body: strings.NewReader("x")})
			e.rec.observe("enforcement["+tc.name+"].PutObject.root", err, "")
			if err == nil {
				_, _ = s3admin.DeleteObject(c, &s3.DeleteObjectInput{Bucket: &b.granted, Key: aws.String("probe-" + tc.name)})
			}
			_, err = u.PutObject(c, &s3.PutObjectInput{Bucket: &b.granted, Key: aws.String("team/probe-" + tc.name), Body: strings.NewReader("x")})
			e.rec.observe("enforcement["+tc.name+"].PutObject.teamPrefix", err, "")
			if err == nil {
				_, _ = s3admin.DeleteObject(c, &s3.DeleteObjectInput{Bucket: &b.granted, Key: aws.String("team/probe-" + tc.name)})
			}
			_, err = u.ListObjectsV2(c, &s3.ListObjectsV2Input{Bucket: &b.granted})
			e.rec.observe("enforcement["+tc.name+"].ListObjectsV2", err, "")
			_, err = u.DeleteObject(c, &s3.DeleteObjectInput{Bucket: &b.granted, Key: aws.String("probe-absent")})
			e.rec.observe("enforcement["+tc.name+"].DeleteObject", err, "")
			_, err = u.ListObjectsV2(c, &s3.ListObjectsV2Input{Bucket: &b.other})
			e.rec.observe("enforcement["+tc.name+"].ListObjectsV2.other", err, "")

			// Does the policy also confer IAM administration?
			probe := fixture.RandomName("compat-esc-", 6)
			_, err = e.iam(k).CreateUser(c, &iam.CreateUserInput{UserName: &probe})
			e.rec.observe("enforcement["+tc.name+"].iam.CreateUser", err, "")
			if err == nil {
				_, err = admin.DeleteUser(c, &iam.DeleteUserInput{UserName: &probe})
				e.rec.ok("cleanup.DeleteUser.escalationProbe", err)
			}

			_, err = admin.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: &k.AccessKeyID})
			e.rec.ok("cleanup.DeleteAccessKey.enforcement", err)
			_, err = admin.DeleteUserPolicy(c, &iam.DeleteUserPolicyInput{UserName: &user, PolicyName: aws.String("p")})
			e.rec.ok("cleanup.DeleteUserPolicy.enforcement", err)
			_, err = admin.DeleteUser(c, &iam.DeleteUserInput{UserName: &user})
			e.rec.ok("cleanup.DeleteUser.enforcement", err)
		}
		_, err = s3admin.DeleteObject(c, &s3.DeleteObjectInput{Bucket: &b.granted, Key: aws.String("probe.txt")})
		e.rec.ok("cleanup.DeleteObject.probe", err)
	})
}

func (e *env) testPersistence(t *testing.T, b bucketSet) {
	e.rec.within(t, "PersistenceAcrossRestart", func(t *testing.T) {
		c, cancel := subCtx()
		defer cancel()
		admin := e.iam(e.admin)
		user := fixture.RandomName("compat-p-", 8)
		_, err := admin.CreateUser(c, &iam.CreateUserInput{UserName: &user})
		e.rec.ok("iam.CreateUser.persist", err)
		_, err = admin.PutUserPolicy(c, &iam.PutUserPolicyInput{UserName: &user, PolicyName: aws.String("p"), PolicyDocument: aws.String(bucketPolicy(b.granted))})
		e.rec.ok("iam.PutUserPolicy.persist", err)
		out, err := admin.CreateAccessKey(c, &iam.CreateAccessKeyInput{UserName: &user})
		if !e.rec.ok("iam.CreateAccessKey.persist", err) {
			return
		}
		k := credsOf(out)
		e.rec.secret(k.SecretAccessKey)

		start := time.Now()
		err = e.gw.Restart(2 * time.Minute)
		if !e.rec.ok("fixture.restart", err) {
			t.FailNow()
		}
		e.rec.note("fixture.restart.duration", time.Since(start).Round(time.Second).String())

		c2, cancel2 := subCtx()
		defer cancel2()
		admin = e.iam(e.admin)
		_, err = admin.GetUser(c2, &iam.GetUserInput{UserName: &user})
		e.rec.ok("persist.GetUser", err)
		_, err = admin.GetUserPolicy(c2, &iam.GetUserPolicyInput{UserName: &user, PolicyName: aws.String("p")})
		e.rec.ok("persist.GetUserPolicy", err)
		list, err := admin.ListAccessKeys(c2, &iam.ListAccessKeysInput{UserName: &user})
		if e.rec.ok("persist.ListAccessKeys", err) {
			e.rec.require("persist.ListAccessKeys.containsKey", slices.Contains(keyIDs(list), k.AccessKeyID), "")
		}
		_, err = eventually(propagationTimeout, func() error {
			c, cancel := callCtx()
			defer cancel()
			_, err := e.s3(k).ListObjectsV2(c, &s3.ListObjectsV2Input{Bucket: &b.granted})
			return err
		})
		e.rec.ok("persist.keyAuthorized", err)
		_, err = e.s3(e.admin).HeadBucket(c2, &s3.HeadBucketInput{Bucket: &b.granted})
		e.rec.ok("persist.HeadBucket", err)
		_, err = e.s3(e.admin).HeadObject(c2, &s3.HeadObjectInput{Bucket: &b.other, Key: &b.seedKey})
		e.rec.ok("persist.HeadObject", err)

		_, err = admin.DeleteAccessKey(c2, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: &k.AccessKeyID})
		e.rec.ok("cleanup.DeleteAccessKey.persist", err)
		_, err = admin.DeleteUserPolicy(c2, &iam.DeleteUserPolicyInput{UserName: &user, PolicyName: aws.String("p")})
		e.rec.ok("cleanup.DeleteUserPolicy.persist", err)
		_, err = admin.DeleteUser(c2, &iam.DeleteUserInput{UserName: &user})
		e.rec.ok("cleanup.DeleteUser.persist", err)
	})
}

func (e *env) testRevocation(t *testing.T, user string, key fixture.Credentials, b bucketSet) {
	e.rec.within(t, "Revocation", func(t *testing.T) {
		c, cancel := subCtx()
		defer cancel()
		admin := e.iam(e.admin)
		u := e.s3(key)

		_, err := u.ListObjectsV2(c, &s3.ListObjectsV2Input{Bucket: &b.granted})
		e.rec.ok("revoke.before.ListObjectsV2", err)

		_, err = admin.DeleteUserPolicy(c, &iam.DeleteUserPolicyInput{UserName: &user, PolicyName: aws.String("bucket-access")})
		e.rec.ok("iam.DeleteUserPolicy", err)
		elapsed, err := eventually(propagationTimeout, func() error {
			c, cancel := callCtx()
			defer cancel()
			_, err := u.ListObjectsV2(c, &s3.ListObjectsV2Input{Bucket: &b.granted})
			if err == nil {
				return errors.New("access still granted")
			}
			if _, code := errorInfo(err); code != "AccessDenied" {
				return err
			}
			return nil
		})
		e.rec.ok("revoke.policyRemoved.accessDenied", err)
		e.rec.note("revoke.policyRemoved.latency", elapsed.String())

		_, err = admin.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: &key.AccessKeyID})
		e.rec.ok("iam.DeleteAccessKey", err)
		elapsed, err = eventually(propagationTimeout, func() error {
			c, cancel := callCtx()
			defer cancel()
			_, err := u.ListBuckets(c, &s3.ListBucketsInput{})
			if _, code := errorInfo(err); code != "InvalidAccessKeyId" {
				return fmt.Errorf("key not yet rejected: %v", err)
			}
			return nil
		})
		e.rec.ok("revoke.keyDeleted.invalidAccessKeyId", err)
		e.rec.note("revoke.keyDeleted.latency", elapsed.String())
		list, err := admin.ListAccessKeys(c, &iam.ListAccessKeysInput{UserName: &user})
		if e.rec.ok("iam.ListAccessKeys.afterDelete", err) {
			e.rec.require("iam.ListAccessKeys.afterDelete.absent", !slices.Contains(keyIDs(list), key.AccessKeyID), "")
		}
		_, err = admin.DeleteAccessKey(c, &iam.DeleteAccessKeyInput{UserName: &user, AccessKeyId: &key.AccessKeyID})
		e.rec.observe("iam.DeleteAccessKey.again", err, "")

		_, err = admin.DeleteUser(c, &iam.DeleteUserInput{UserName: &user})
		e.rec.ok("iam.DeleteUser", err)
		_, err = admin.GetUser(c, &iam.GetUserInput{UserName: &user})
		e.rec.fails("iam.GetUser.afterDelete", err, http.StatusNotFound, "NoSuchEntity")
		_, err = admin.DeleteUser(c, &iam.DeleteUserInput{UserName: &user})
		e.rec.fails("iam.DeleteUser.again", err, http.StatusNotFound, "NoSuchEntity")

		s3c := e.s3(e.admin)
		_, err = s3c.DeleteObject(c, &s3.DeleteObjectInput{Bucket: &b.other, Key: &b.seedKey})
		e.rec.ok("cleanup.DeleteObject.seed", err)
		for _, bucket := range []string{b.granted, b.other} {
			_, err = s3c.DeleteBucket(c, &s3.DeleteBucketInput{Bucket: aws.String(bucket)})
			e.rec.ok("s3.DeleteBucket.empty", err)
		}
		_, err = s3c.HeadBucket(c, &s3.HeadBucketInput{Bucket: &b.granted})
		e.rec.fails("s3.HeadBucket.afterDelete", err, http.StatusNotFound, "NotFound", "NoSuchBucket")
	})
}

func anonymous(endpoint, method, path string) (int, string, error) {
	c, cancel := callCtx()
	defer cancel()
	req, err := http.NewRequestWithContext(c, method, endpoint+path, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := fixture.RestrictedHTTPClient(endpoint).Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, string(body), nil
}

func countOf(ids []string, id string) int {
	n := 0
	for _, v := range ids {
		if v == id {
			n++
		}
	}
	return n
}
