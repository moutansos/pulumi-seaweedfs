package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	smithy "github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

func valid() Settings {
	return Settings{Endpoint: "https://s3.example.com", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "secret"}
}

func TestNormalizeDefaults(t *testing.T) {
	s, err := valid().Normalize()
	if err != nil {
		t.Fatal(err)
	}
	if s.Region != DefaultRegion || s.IAMEndpoint != "https://s3.example.com" || s.RequestTimeout != DefaultRequestTimeout || s.MaxAttempts != 4 {
		t.Errorf("defaults not applied: %+v", s)
	}
	again, err := s.Normalize()
	if err != nil || again != s {
		t.Errorf("Normalize is not idempotent: %+v, %v", again, err)
	}
}

func TestNormalizeEndpoints(t *testing.T) {
	cases := []struct {
		endpoint  string
		allowHTTP bool
		want      string
		errPart   string
	}{
		{endpoint: "https://s3.example.com/", want: "https://s3.example.com"},
		{endpoint: "https://s3.example.com:8443", want: "https://s3.example.com:8443"},
		{endpoint: "http://127.0.0.1:8333", allowHTTP: true, want: "http://127.0.0.1:8333"},
		{endpoint: "http://127.0.0.1:8333", errPart: "allowHttp"},
		{endpoint: "", errPart: "endpoint is required"},
		{endpoint: "https://user:pass@s3.example.com", errPart: "must not contain credentials"},
		{endpoint: "ftp://s3.example.com", errPart: "must use https"},
		{endpoint: "s3.example.com", errPart: "must use https"},
		{endpoint: "https://s3.example.com/bucket", errPart: "must not contain a path"},
		{endpoint: "https://s3.example.com/?x=1", errPart: "query"},
		{endpoint: "https://", errPart: "must include a host"},
	}
	for _, tc := range cases {
		s := valid()
		s.Endpoint, s.AllowHTTP = tc.endpoint, tc.allowHTTP
		got, err := s.Normalize()
		if tc.errPart != "" {
			if err == nil || !strings.Contains(err.Error(), tc.errPart) {
				t.Errorf("%q: want error containing %q, got %v", tc.endpoint, tc.errPart, err)
			}
			continue
		}
		if err != nil || got.Endpoint != tc.want {
			t.Errorf("%q: got %q, %v; want %q", tc.endpoint, got.Endpoint, err, tc.want)
		}
	}
}

func TestNormalizeNeverEchoesURLCredentials(t *testing.T) {
	for _, ep := range []string{"https://user:hunter2@s3.example.com", "https://user:hunter2@[::1"} {
		s := valid()
		s.Endpoint = ep
		_, err := s.Normalize()
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: error %v must exist and must not echo the password", ep, err)
		}
	}
}

func TestNormalizeCredentialPairs(t *testing.T) {
	for _, tc := range []struct{ id, secret, errPart string }{
		{"", "", "credentials are required"},
		{"AKIA", "", "secretAccessKey"},
		{"", "secret", "accessKeyId"},
	} {
		s := valid()
		s.AccessKeyID, s.SecretAccessKey = tc.id, tc.secret
		if _, err := s.Normalize(); err == nil || !strings.Contains(err.Error(), tc.errPart) {
			t.Errorf("id=%q secret=%q: want %q, got %v", tc.id, tc.secret, tc.errPart, err)
		}
	}
}

func TestNormalizeRegion(t *testing.T) {
	for region, ok := range map[string]bool{"us-east-1": true, "garage": true, "eu west": false, "a/b": false, "-x": false} {
		s := valid()
		s.Region = region
		if _, err := s.Normalize(); (err == nil) != ok {
			t.Errorf("region %q: got %v", region, err)
		}
	}
}

func TestNormalizeIAMEndpoint(t *testing.T) {
	s := valid()
	s.IAMEndpoint = "http://iam.example.com"
	if _, err := s.Normalize(); err == nil || !strings.Contains(err.Error(), "iamEndpoint") {
		t.Errorf("plain-HTTP iamEndpoint without allowHttp: %v", err)
	}
	s.IAMEndpoint = "https://iam.example.com:8111/"
	got, err := s.Normalize()
	if err != nil || got.IAMEndpoint != "https://iam.example.com:8111" {
		t.Errorf("got %q, %v", got.IAMEndpoint, err)
	}
}

func apiErr(code, msg string, status int) error {
	return &awshttp.ResponseError{
		ResponseError: &smithyhttp.ResponseError{
			Response: &smithyhttp.Response{Response: &http.Response{StatusCode: status}},
			Err:      &smithy.GenericAPIError{Code: code, Message: msg},
		},
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		err  error
		want Class
	}{
		{apiErr("NoSuchBucket", "", 404), ClassNotFound},
		{apiErr("NoSuchEntity", "", 404), ClassNotFound},
		{apiErr("NotFound", "", 404), ClassNotFound},
		{apiErr("", "", 404), ClassNotFound},
		{apiErr("BucketAlreadyOwnedByYou", "", 409), ClassConflict},
		{apiErr("BucketAlreadyExists", "", 409), ClassConflict},
		{apiErr("BucketNotEmpty", "", 409), ClassConflict},
		{apiErr("DeleteConflict", "", 409), ClassConflict},
		{apiErr("EntityAlreadyExists", "", 409), ClassConflict},
		{apiErr("AccessDenied", "Access Denied.", 403), ClassAccessDenied},
		{apiErr("Forbidden", "", 403), ClassAccessDenied},
		{apiErr("", "", 403), ClassAccessDenied},
		{apiErr("AccessDenied", "IAM write operations are disabled on this server", 403), ClassIAMReadOnly},
		{apiErr("InvalidAccessKeyId", "", 403), ClassCredentials},
		{apiErr("InvalidClientTokenId", "", 403), ClassCredentials},
		{apiErr("SignatureDoesNotMatch", "", 403), ClassCredentials},
		{apiErr("MalformedPolicyDocument", "", 400), ClassInvalidInput},
		{apiErr("InvalidBucketName", "", 400), ClassInvalidInput},
		{apiErr("ServiceFailure", "", 500), ClassServer},
		{apiErr("", "", 503), ClassServer},
		{apiErr("InvalidAction", "", 404), ClassUnsupported},
		// With a live caller context, a deadline is the HTTP client's timeout.
		{context.DeadlineExceeded, ClassServer},
		{&url.Error{Op: "Get", URL: "https://x", Err: context.DeadlineExceeded}, ClassServer},
		{errors.New("something else"), ClassUnknown},
	}
	ctx := context.Background()
	for _, tc := range cases {
		err := classify(ctx, "Op", tc.err)
		if got := ClassOf(err); got != tc.want {
			t.Errorf("%v: got %s, want %s", tc.err, got, tc.want)
		}
		if !errors.Is(err, tc.err) {
			t.Errorf("%v: classified error does not wrap the original", tc.err)
		}
	}
	if classify(ctx, "Op", nil) != nil {
		t.Error("classify(nil) must be nil")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for _, err := range []error{context.Canceled, context.DeadlineExceeded, apiErr("", "", 503)} {
		if got := ClassOf(classify(canceled, "Op", err)); got != ClassCanceled {
			t.Errorf("%v with an ended caller context: got %s, want canceled", err, got)
		}
	}
}

func TestErrorMessages(t *testing.T) {
	ctx := context.Background()
	err := classify(ctx, "PutUserPolicy", apiErr("AccessDenied", "IAM write operations are disabled on this server", 403))
	if !strings.Contains(err.Error(), "-s3.iam.readOnly=false") {
		t.Errorf("read-only hint missing: %v", err)
	}
	unsupported := apiErr("InvalidAction", "", 400)
	var re *awshttp.ResponseError
	errors.As(unsupported, &re)
	re.Response.Header = http.Header{"Server": {"SeaweedFS 30GB 4.57"}}
	if got := classify(ctx, "GetAccessKeyLastUsed", unsupported).Error(); !strings.Contains(got, "SeaweedFS 30GB 4.57") {
		t.Errorf("unsupported error lacks the server version: %q", got)
	}
	err = classify(ctx, "HeadBucket", apiErr("NotFound", "", 404))
	if got := err.Error(); got != "HeadBucket: NotFound (HTTP 404)" {
		t.Errorf("got %q", got)
	}
}

func TestValidateBucketName(t *testing.T) {
	ok := []string{"abc", "my-bucket", "my.bucket.1", strings.Repeat("a", 63), "1bucket"}
	bad := []string{"ab", strings.Repeat("a", 64), "Upper", "under_score", "-start", "end-", ".start", "a..b", "a.-b", "a-.b",
		"192.168.1.1", "filemeta", "xn--abc", "sthree-x", "x-s3alias", "x--ol-s3", "sp ace", "slash/x"}
	for _, n := range ok {
		if err := ValidateBucketName(n); err != nil {
			t.Errorf("%q: %v", n, err)
		}
	}
	for _, n := range bad {
		if err := ValidateBucketName(n); err == nil {
			t.Errorf("%q: want error", n)
		}
	}
}

func TestBucketContents(t *testing.T) {
	if !(BucketContents{}).Empty() || (BucketContents{}).String() != "nothing" {
		t.Error("zero value should be empty")
	}
	c := BucketContents{Objects: true, PendingUploads: true}
	if c.Empty() || c.String() != "objects, incomplete multipart uploads" {
		t.Errorf("got %q", c.String())
	}
}
