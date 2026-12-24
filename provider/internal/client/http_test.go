package client

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const listBucketsOK = `<?xml version="1.0" encoding="UTF-8"?>
<ListAllMyBucketsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Owner><ID>admin</ID></Owner><Buckets></Buckets></ListAllMyBucketsResult>`

func writeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>` + code + `</Code><Message>test</Message></Error>`))
}

func writeOK(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(listBucketsOK))
}

// fake serves handler, passing the 1-based request number.
func fake(t *testing.T, handler func(n int64, w http.ResponseWriter, r *http.Request)) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(hits.Add(1), w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func testClient(t *testing.T, endpoint string) *Client {
	t.Helper()
	c, err := New(Settings{
		Endpoint: endpoint, AllowHTTP: strings.HasPrefix(endpoint, "http:"),
		AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "correct-secret",
		RequestTimeout: 2 * time.Second, MaxAttempts: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPreflightRefusesGatewayThatIgnoresSignatures(t *testing.T) {
	srv, _ := fake(t, func(_ int64, w http.ResponseWriter, _ *http.Request) { writeOK(w) })
	err := testClient(t, srv.URL).Preflight(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not enforcing authentication") {
		t.Fatalf("got %v", err)
	}
}

func TestPreflightAcceptsSignatureRejection(t *testing.T) {
	for _, code := range []string{"SignatureDoesNotMatch", "InvalidAccessKeyId", "AccessDenied"} {
		t.Run(code, func(t *testing.T) {
			// The first request is the probe with the wrong secret.
			srv, hits := fake(t, func(n int64, w http.ResponseWriter, _ *http.Request) {
				if n == 1 {
					writeError(w, http.StatusForbidden, code)
					return
				}
				writeOK(w)
			})
			c := testClient(t, srv.URL)
			if err := c.Preflight(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := c.Preflight(context.Background()); err != nil || hits.Load() != 2 {
				t.Fatalf("second preflight: %v after %d requests; want cached success", err, hits.Load())
			}
		})
	}
}

func TestPreflightReportsRejectedCredentials(t *testing.T) {
	srv, _ := fake(t, func(_ int64, w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusForbidden, "SignatureDoesNotMatch")
	})
	err := testClient(t, srv.URL).Preflight(context.Background())
	if ClassOf(err) != ClassCredentials || strings.Contains(err.Error(), "correct-secret") {
		t.Fatalf("got %v (class %s)", err, ClassOf(err))
	}
}

func TestRequestsIdentifyTheProvider(t *testing.T) {
	for name, api := range map[string]struct {
		preflight func(*Client, context.Context) error
		refuse    func(w http.ResponseWriter, status int, code string)
	}{
		"s3":  {(*Client).Preflight, writeError},
		"iam": {(*Client).PreflightIAM, iamError},
	} {
		t.Run(name, func(t *testing.T) {
			srv, hits := fake(t, func(n int64, w http.ResponseWriter, r *http.Request) {
				if ua := r.UserAgent(); !slices.Contains(strings.Fields(ua), "pulumi-seaweedfs/1.2.3-rc.4") {
					t.Errorf("request %d has User-Agent %q", n, ua)
				}
				api.refuse(w, http.StatusForbidden, "SignatureDoesNotMatch")
			})
			c, err := New(Settings{
				Endpoint: srv.URL, AllowHTTP: true, AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "s",
				MaxAttempts: 1, Version: "1.2.3-rc.4",
			})
			if err != nil {
				t.Fatal(err)
			}
			// Both the probe and the check of the configured credentials.
			if err := api.preflight(c, context.Background()); ClassOf(err) != ClassCredentials || hits.Load() != 2 {
				t.Fatalf("got %v after %d requests", err, hits.Load())
			}
		})
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	target, targetHits := fake(t, func(_ int64, w http.ResponseWriter, _ *http.Request) { writeOK(w) })
	origin, _ := fake(t, func(_ int64, w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	})
	err := testClient(t, origin.URL).Preflight(context.Background())
	if err == nil {
		t.Fatal("preflight succeeded through a redirect")
	}
	if n := targetHits.Load(); n != 0 {
		t.Fatalf("redirect target received %d requests", n)
	}
}

func TestTLSCertificatesAreVerified(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		writeOK(w)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the failed handshake is expected
	srv.StartTLS()
	t.Cleanup(srv.Close)
	err := testClient(t, srv.URL).Preflight(context.Background())
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("self-signed certificate: got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatal("request reached a server with an untrusted certificate")
	}
}

func TestRequestTimeoutIsServerError(t *testing.T) {
	release := make(chan struct{})
	srv, _ := fake(t, func(_ int64, w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	t.Cleanup(func() { close(release) })
	c, err := New(Settings{
		Endpoint: srv.URL, AllowHTTP: true, AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "s",
		RequestTimeout: 200 * time.Millisecond, MaxAttempts: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = c.Preflight(context.Background())
	if ClassOf(err) != ClassServer {
		t.Fatalf("timeout: got %v (class %s), want server error", err, ClassOf(err))
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Preflight(ctx); ClassOf(err) != ClassCanceled {
		t.Fatalf("canceled caller: got %v (class %s)", err, ClassOf(err))
	}
}
