package client

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Client is scoped to one provider instance. It never consults environment
// credentials, shared AWS configuration, or instance metadata.
type Client struct {
	settings Settings
	s3       *s3.Client

	// preflight is a one-slot semaphore guarding preflightOK, so concurrent
	// callers share one check and waiting respects cancellation.
	preflight   chan struct{}
	preflightOK bool
}

// New returns a client for normalized settings.
func New(s Settings) (*Client, error) {
	s, err := s.Normalize()
	if err != nil {
		return nil, err
	}
	cfg := awsConfig(s, s.AccessKeyID, s.SecretAccessKey)
	return &Client{
		settings:  s,
		s3:        newS3(cfg, s.Endpoint),
		preflight: make(chan struct{}, 1),
	}, nil
}

// Settings returns the normalized settings, including secrets. Never log them.
func (c *Client) Settings() Settings { return c.settings }

func awsConfig(s Settings, accessKeyID, secret string) aws.Config {
	return aws.Config{
		Region:      s.Region,
		Credentials: aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(accessKeyID, secret, "")),
		HTTPClient:  httpClient(s),
		Retryer: func() aws.Retryer {
			return retry.NewStandard(func(o *retry.StandardOptions) {
				o.MaxAttempts = s.MaxAttempts
				o.MaxBackoff = 5 * time.Second
			})
		},
	}
}

func newS3(cfg aws.Config, endpoint string) *s3.Client {
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	})
}

func httpClient(s Settings) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: s.RequestTimeout,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   8,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   s.RequestTimeout,
		// Never follow redirects: a redirect could send signed requests, or
		// the provider's operations, to an endpoint the user did not configure.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// noRetry disables retries for operations that are not safe to repeat when
// the first attempt's outcome is unknown.
func noRetry(o *s3.Options) { o.RetryMaxAttempts = 1 }

// Preflight confirms the gateway enforces request signing, by sending a
// request signed with a deliberately wrong secret, and that it accepts the
// configured credentials. It caches success.
//
// A gateway that accepts the request is refusing to authenticate anyone, so
// managing credentials through it would be meaningless. See the separate IAM
// listener in docs/compatibility.md.
func (c *Client) Preflight(ctx context.Context) error {
	select {
	case c.preflight <- struct{}{}:
	case <-ctx.Done():
		return classify(ctx, "preflight", ctx.Err())
	}
	defer func() { <-c.preflight }()
	if c.preflightOK {
		return nil
	}
	wrong := awsConfig(c.settings, c.settings.AccessKeyID, "pulumi-seaweedfs-preflight-invalid-secret")
	probe := newS3(wrong, c.settings.Endpoint)
	_, err := probe.ListBuckets(ctx, &s3.ListBucketsInput{}, noRetry)
	if err == nil {
		return fmt.Errorf("the gateway at %s accepted a request signed with an invalid secret, so it is not enforcing authentication; refusing to manage it", c.settings.Endpoint)
	}
	switch ClassOf(classify(ctx, "preflight", err)) {
	case ClassCredentials, ClassAccessDenied:
	case ClassCanceled:
		return classify(ctx, "preflight", err)
	default:
		return fmt.Errorf("could not reach the gateway at %s: %w", c.settings.Endpoint, classify(ctx, "ListBuckets", err))
	}
	// Check the configured credentials too. HEAD responses carry no error
	// code, so a bad signature there would look like missing permission.
	// ListBuckets needs no policy: it lists only the caller's buckets.
	if _, err := c.s3.ListBuckets(ctx, &s3.ListBucketsInput{MaxBuckets: aws.Int32(1)}); err != nil {
		err = classify(ctx, "ListBuckets", err)
		if cl := ClassOf(err); cl == ClassCredentials || cl == ClassCanceled {
			return err
		}
		// Other failures surface from the operation itself.
		return nil
	}
	c.preflightOK = true
	return nil
}
