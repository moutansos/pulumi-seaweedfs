package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeIAM is an in-memory IAM query API for one user.
type fakeIAM struct {
	mu        sync.Mutex
	user      string
	keys      map[string]string // ID -> secret
	listUsers int
	creates   int
	received  []string // every SecretAccessKey sent

	// Hooks for the next CreateAccessKey calls, consumed in order:
	// "store-drop" stores the key and drops the response, "drop" drops the
	// request unprocessed, "500" answers ServiceFailure without storing,
	// "replay" stores the key and answers EntityAlreadyExists as if a proxy
	// had replayed an applied request, and "409" answers EntityAlreadyExists
	// without storing.
	createPlan []string
	// listFailures makes the next ListAccessKeys calls answer 500.
	listFailures int
	// noAuth accepts the preflight's invalid signature.
	noAuth bool
}

func newFakeIAM(t *testing.T, f *fakeIAM) *httptest.Server {
	t.Helper()
	if f.keys == nil {
		f.keys = map[string]string{}
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeIAM) serve(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		iamError(w, 400, "InvalidInput")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	user := r.Form.Get("UserName")
	switch r.Form.Get("Action") {
	case "ListUsers":
		f.listUsers++
		if f.listUsers == 1 && !f.noAuth {
			iamError(w, 403, "SignatureDoesNotMatch")
			return
		}
		iamOK(w, "ListUsers", `<Users></Users><IsTruncated>false</IsTruncated>`)
	case "GetUser":
		if user != f.user {
			iamError(w, 404, "NoSuchEntity")
			return
		}
		iamOK(w, "GetUser", `<User><UserName>`+user+`</UserName><Arn>arn:aws:iam:::user/`+user+`</Arn><Path>/</Path><UserId>`+user+`</UserId><CreateDate>2026-01-01T00:00:00Z</CreateDate></User>`)
	case "ListAccessKeys":
		if f.listFailures > 0 {
			f.listFailures--
			iamError(w, 500, "ServiceFailure")
			return
		}
		var b strings.Builder
		if user == f.user {
			for id := range f.keys {
				fmt.Fprintf(&b, `<member><UserName>%s</UserName><AccessKeyId>%s</AccessKeyId><Status>Active</Status></member>`, user, id)
			}
		}
		iamOK(w, "ListAccessKeys", `<AccessKeyMetadata>`+b.String()+`</AccessKeyMetadata><IsTruncated>false</IsTruncated>`)
	case "CreateAccessKey":
		f.creates++
		id, secret := r.Form.Get("AccessKeyId"), r.Form.Get("SecretAccessKey")
		f.received = append(f.received, secret)
		plan := ""
		if len(f.createPlan) > 0 {
			plan, f.createPlan = f.createPlan[0], f.createPlan[1:]
		}
		switch {
		case plan == "drop":
			hangUp(w)
			return
		case plan == "500":
			iamError(w, 500, "ServiceFailure")
			return
		case plan == "409":
			iamError(w, 409, "EntityAlreadyExists")
			return
		case plan == "limit":
			iamError(w, 409, "LimitExceeded")
			return
		case plan == "replay":
			f.keys[id] = secret
			iamError(w, 409, "EntityAlreadyExists")
			return
		case user != f.user:
			iamError(w, 404, "NoSuchEntity")
			return
		case id == "" || secret == "":
			iamError(w, 400, "InvalidInput")
			return
		}
		if _, taken := f.keys[id]; taken {
			iamError(w, 409, "EntityAlreadyExists")
			return
		}
		f.keys[id] = secret
		if plan == "store-drop" {
			hangUp(w)
			return
		}
		iamOK(w, "CreateAccessKey", `<AccessKey><UserName>`+user+`</UserName><AccessKeyId>`+id+`</AccessKeyId><Status>Active</Status><SecretAccessKey>`+secret+`</SecretAccessKey></AccessKey>`)
	case "DeleteAccessKey":
		delete(f.keys, r.Form.Get("AccessKeyId"))
		iamOK(w, "DeleteAccessKey", "")
	default:
		iamError(w, 400, "InvalidAction")
	}
}

func hangUp(w http.ResponseWriter) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		conn.Close()
	}
}

func iamOK(w http.ResponseWriter, action, result string) {
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<%[1]sResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><%[1]sResult>%[2]s</%[1]sResult><ResponseMetadata><RequestId>r</RequestId></ResponseMetadata></%[1]sResponse>`, action, result)
}

func iamError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<ErrorResponse><Error><Type>Sender</Type><Code>%s</Code><Message>test</Message></Error><RequestId>r</RequestId></ErrorResponse>`, code)
}

func iamClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	c, err := New(Settings{
		Endpoint: srv.URL, AllowHTTP: true, AccessKeyID: "AKIAADMIN", SecretAccessKey: "admin-secret",
		RequestTimeout: 2 * time.Second, MaxAttempts: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCreateAccessKeySendsGeneratedCredentials(t *testing.T) {
	f := &fakeIAM{user: "alice"}
	c := iamClient(t, newFakeIAM(t, f))
	k, err := c.CreateAccessKey(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateAccessKeyID(k.ID); err != nil || !strings.HasPrefix(k.ID, "AKIA") || len(k.ID) != 20 || len(k.Secret) != 40 {
		t.Fatalf("generated key %q (secret length %d)", k.ID, len(k.Secret))
	}
	if f.keys[k.ID] != k.Secret || f.creates != 1 {
		t.Fatalf("gateway holds %v after %d creates", len(f.keys), f.creates)
	}
}

func TestCreateAccessKeyResolvesLostResponses(t *testing.T) {
	cases := map[string]struct {
		plan         []string
		listFailures int
		creates      int
	}{
		// Created, response lost: the listing settles it with no second create.
		"created then lost": {plan: []string{"store-drop"}, creates: 1},
		// Lost before processing: the listing shows nothing, so it creates again.
		"lost before processing": {plan: []string{"drop"}, creates: 2},
		// Created, response lost, listing fails on every SDK attempt: the
		// retry hits EntityAlreadyExists, and the listing then proves the
		// key is ours.
		"created, lost, listing failed": {plan: []string{"store-drop"}, listFailures: 3, creates: 2},
		// The last allowed attempt creates the key and its response is lost.
		"last attempt lost": {plan: []string{"500", "500", "store-drop"}, creates: 3},
		// A proxy replayed the applied first request: 409, yet the key is ours.
		"replayed first request": {plan: []string{"replay"}, creates: 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeIAM{user: "alice", createPlan: tc.plan, listFailures: tc.listFailures}
			c := iamClient(t, newFakeIAM(t, f))
			if err := c.PreflightIAM(context.Background()); err != nil {
				t.Fatal(err)
			}
			k, err := c.CreateAccessKey(context.Background(), "alice")
			if err != nil {
				t.Fatal(err)
			}
			if len(f.keys) != 1 || f.keys[k.ID] != k.Secret {
				t.Fatalf("gateway holds %d keys; want exactly the returned one", len(f.keys))
			}
			if f.creates != tc.creates {
				t.Errorf("%d CreateAccessKey requests, want %d", f.creates, tc.creates)
			}
		})
	}
}

func TestCreateAccessKeyReportsUnresolvedOutcome(t *testing.T) {
	f := &fakeIAM{user: "alice", createPlan: []string{"500", "500", "500"}}
	c := iamClient(t, newFakeIAM(t, f))
	_, err := c.CreateAccessKey(context.Background(), "alice")
	var amb *AmbiguousKeyError
	if !errors.As(err, &amb) {
		t.Fatalf("got %v, want AmbiguousKeyError", err)
	}
	if err := ValidateAccessKeyID(amb.ID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(amb.Error(), amb.ID) || !strings.Contains(amb.Error(), `"alice"`) {
		t.Errorf("error does not name the key and user: %v", amb)
	}
	if len(f.keys) != 0 || f.creates != 3 {
		t.Errorf("%d keys after %d creates", len(f.keys), f.creates)
	}
}

func TestCreateAccessKeyConflictForAnotherOwner(t *testing.T) {
	f := &fakeIAM{user: "alice", createPlan: []string{"409"}}
	c := iamClient(t, newFakeIAM(t, f))
	_, err := c.CreateAccessKey(context.Background(), "alice")
	var amb *AmbiguousKeyError
	if !errors.As(err, &amb) || len(f.keys) != 0 || f.creates != 1 {
		t.Fatalf("got %v with %d keys after %d creates; want AmbiguousKeyError and no retry", err, len(f.keys), f.creates)
	}
}

func TestCreateAccessKeyDefinitiveFailure(t *testing.T) {
	f := &fakeIAM{user: "alice"}
	c := iamClient(t, newFakeIAM(t, f))
	_, err := c.CreateAccessKey(context.Background(), "bob")
	var amb *AmbiguousKeyError
	if errors.As(err, &amb) || !IsNotFound(err) {
		t.Fatalf("missing user: got %v, want a plain NoSuchEntity error", err)
	}
	if f.creates != 1 {
		t.Errorf("%d creates; a definitive answer must not be retried", f.creates)
	}

	f = &fakeIAM{user: "alice", createPlan: []string{"limit"}}
	c = iamClient(t, newFakeIAM(t, f))
	_, err = c.CreateAccessKey(context.Background(), "alice")
	if errors.As(err, &amb) || errorCode(err) != "LimitExceeded" || f.creates != 1 {
		t.Fatalf("key limit: got %v after %d creates, want a plain LimitExceeded error", err, f.creates)
	}
}

func TestCreateAccessKeyNeverLeaksTheSecret(t *testing.T) {
	f := &fakeIAM{user: "alice", createPlan: []string{"store-drop"}}
	srv := newFakeIAM(t, f)
	c := iamClient(t, srv)
	k, err := c.CreateAccessKey(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	// Force failures whose messages could echo request contents.
	f.createPlan = []string{"500", "500", "500"}
	_, err = c.CreateAccessKey(context.Background(), "alice")
	if err == nil || len(f.received) < 4 {
		t.Fatalf("got %v after %d requests", err, len(f.received))
	}
	for _, secret := range append(f.received, k.Secret) {
		if strings.Contains(err.Error(), secret) {
			t.Fatal("error message contains a secret")
		}
	}
}

func TestGetAccessKeyNeedsUserForAbsence(t *testing.T) {
	f := &fakeIAM{user: "alice", keys: map[string]string{"AKIAAAAAAAAAAAAAAAAA": "s"}}
	c := iamClient(t, newFakeIAM(t, f))
	ctx := context.Background()
	if _, found, err := c.GetAccessKey(ctx, "alice", "AKIAAAAAAAAAAAAAAAAA"); err != nil || !found {
		t.Fatalf("existing key: %v %v", found, err)
	}
	if _, found, err := c.GetAccessKey(ctx, "alice", "AKIABBBBBBBBBBBBBBBB"); err != nil || found {
		t.Fatalf("revoked key: %v %v", found, err)
	}
	// The gateway lists no keys for a missing user; GetUser confirms absence.
	if _, found, err := c.GetAccessKey(ctx, "nobody", "AKIAAAAAAAAAAAAAAAAA"); err != nil || found {
		t.Fatalf("missing user: %v %v", found, err)
	}
	f.listFailures = 10
	if _, _, err := c.GetAccessKey(ctx, "alice", "AKIAAAAAAAAAAAAAAAAA"); err == nil {
		t.Fatal("a failed listing was treated as an answer")
	}
}

func TestDeleteAccessKeyConfirmsAbsence(t *testing.T) {
	f := &fakeIAM{user: "alice", keys: map[string]string{"AKIAAAAAAAAAAAAAAAAA": "s", "AKIAKEEPKEEPKEEPKEEP": "k"}}
	c := iamClient(t, newFakeIAM(t, f))
	if err := c.DeleteAccessKey(context.Background(), "alice", "AKIAAAAAAAAAAAAAAAAA"); err != nil {
		t.Fatal(err)
	}
	if _, kept := f.keys["AKIAKEEPKEEPKEEPKEEP"]; !kept || len(f.keys) != 1 {
		t.Fatalf("keys after delete: %v", f.keys)
	}
	// Already gone.
	if err := c.DeleteAccessKey(context.Background(), "alice", "AKIAAAAAAAAAAAAAAAAA"); err != nil {
		t.Fatal(err)
	}
}

func TestPreflightIAMRefusesUnauthenticatedEndpoint(t *testing.T) {
	f := &fakeIAM{user: "alice", noAuth: true}
	c := iamClient(t, newFakeIAM(t, f))
	_, err := c.CreateAccessKey(context.Background(), "alice")
	if err == nil || !strings.Contains(err.Error(), "not enforcing authentication") {
		t.Fatalf("got %v", err)
	}
	if f.creates != 0 {
		t.Fatal("a key was created through an unauthenticated endpoint")
	}
}

func TestNameValidation(t *testing.T) {
	for _, n := range []string{"alice", "a+b=c,d.e@f-g_h", strings.Repeat("u", 64)} {
		if err := ValidateUserName(n); err != nil {
			t.Errorf("%q: %v", n, err)
		}
	}
	for _, n := range []string{"", strings.Repeat("u", 65), "a/b", "a/../b", "sp ace", "é", "a:b"} {
		if err := ValidateUserName(n); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
	if ValidatePolicyName(strings.Repeat("p", 128)) != nil || ValidatePolicyName(strings.Repeat("p", 129)) == nil || ValidatePolicyName("a/b") == nil {
		t.Error("policy name limits")
	}
	if ValidateAccessKeyID("AKIAAAAAAAAAAAAAAAAA") != nil || ValidateAccessKeyID("AKIA/x") == nil || ValidateAccessKeyID("abc") == nil {
		t.Error("access key ID shape")
	}
}
