package client

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go/middleware"
)

// Client is scoped to one provider instance. It never consults environment
// credentials, shared AWS configuration, or instance metadata.
type Client struct {
	settings Settings
	s3       *s3.Client
	iam      *iam.Client

	s3Gate  gate
	iamGate gate
}

// gate runs a check once. Its one-slot semaphore guards ok, so concurrent
// callers share one check and waiting respects cancellation.
type gate struct {
	slot chan struct{}
	ok   bool
}

func newGate() gate { return gate{slot: make(chan struct{}, 1)} }

// check reports whether its success may be cached.
func (g *gate) run(ctx context.Context, check func() (bool, error)) error {
	select {
	case g.slot <- struct{}{}:
	case <-ctx.Done():
		return classify(ctx, "preflight", ctx.Err())
	}
	defer func() { <-g.slot }()
	if g.ok {
		return nil
	}
	settled, err := check()
	if err != nil {
		return err
	}
	g.ok = settled
	return nil
}

// New returns a client for normalized settings.
func New(s Settings) (*Client, error) {
	s, err := s.Normalize()
	if err != nil {
		return nil, err
	}
	cfg := awsConfig(s, s.AccessKeyID, s.SecretAccessKey)
	return &Client{
		settings: s,
		s3:       newS3(cfg, s.Endpoint),
		iam:      newIAM(cfg, s.IAMEndpoint),
		s3Gate:   newGate(),
		iamGate:  newGate(),
	}, nil
}

// Settings returns the normalized settings, including secrets. Never log them.
func (c *Client) Settings() Settings { return c.settings }

// userAgentProduct identifies the provider in the User-Agent header, which
// carries it as pulumi-seaweedfs/<version> next to the AWS SDK's own fields.
const userAgentProduct = "pulumi-seaweedfs"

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
		APIOptions: []func(*middleware.Stack) error{
			awsmiddleware.AddUserAgentKeyValue(userAgentProduct, s.Version),
		},
	}
}

func newS3(cfg aws.Config, endpoint string) *s3.Client {
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	})
}

func newIAM(cfg aws.Config, endpoint string) *iam.Client {
	return iam.NewFromConfig(cfg, func(o *iam.Options) {
		o.BaseEndpoint = aws.String(endpoint)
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

// noRetry and noIAMRetry disable retries for operations that are not safe to
// repeat when the first attempt's outcome is unknown.
func noRetry(o *s3.Options)     { o.RetryMaxAttempts = 1 }
func noIAMRetry(o *iam.Options) { o.RetryMaxAttempts = 1 }

const probeSecret = "pulumi-seaweedfs-preflight-invalid-secret"

// Preflight confirms the S3 gateway enforces request signing, by sending a
// request signed with a deliberately wrong secret, and that it accepts the
// configured credentials. It caches success.
//
// A gateway that accepts the request is refusing to authenticate anyone, so
// managing credentials through it would be meaningless. See the separate IAM
// listener in docs/compatibility.md.
func (c *Client) Preflight(ctx context.Context) error {
	return c.s3Gate.run(ctx, func() (bool, error) {
		probe := newS3(awsConfig(c.settings, c.settings.AccessKeyID, probeSecret), c.settings.Endpoint)
		_, err := probe.ListBuckets(ctx, &s3.ListBucketsInput{}, noRetry)
		if err := c.probeRejected(ctx, c.settings.Endpoint, "ListBuckets", err); err != nil {
			return false, err
		}
		// Check the configured credentials too. HEAD responses carry no error
		// code, so a bad signature there would look like missing permission.
		// ListBuckets needs no policy: it lists only the caller's buckets.
		if _, err := c.s3.ListBuckets(ctx, &s3.ListBucketsInput{MaxBuckets: aws.Int32(1)}); err != nil {
			err = classify(ctx, "ListBuckets", err)
			if cl := ClassOf(err); cl == ClassCredentials || cl == ClassCanceled {
				return false, err
			}
			// Other failures surface from the operation itself; check the
			// credentials again before the next one.
			return false, nil
		}
		return true, nil
	})
}

// PreflightIAM applies the same signature check to the IAM endpoint, which
// may be a separate listener.
func (c *Client) PreflightIAM(ctx context.Context) error {
	return c.iamGate.run(ctx, func() (bool, error) {
		probe := newIAM(awsConfig(c.settings, c.settings.AccessKeyID, probeSecret), c.settings.IAMEndpoint)
		_, err := probe.ListUsers(ctx, &iam.ListUsersInput{MaxItems: aws.Int32(1)}, noIAMRetry)
		if err := c.probeRejected(ctx, c.settings.IAMEndpoint, "ListUsers", err); err != nil {
			return false, err
		}
		if _, err := c.iam.ListUsers(ctx, &iam.ListUsersInput{MaxItems: aws.Int32(1)}); err != nil {
			err = classify(ctx, "ListUsers", err)
			if cl := ClassOf(err); cl == ClassCredentials || cl == ClassCanceled {
				return false, err
			}
			return false, nil
		}
		return true, nil
	})
}

// probeRejected returns nil when the probe signed with a wrong secret was
// refused for its credentials.
func (c *Client) probeRejected(ctx context.Context, endpoint, op string, err error) error {
	if err == nil {
		return fmt.Errorf("the gateway at %s accepted a request signed with an invalid secret, so it is not enforcing authentication; refusing to manage it", endpoint)
	}
	switch ClassOf(classify(ctx, "preflight", err)) {
	case ClassCredentials, ClassAccessDenied:
		return nil
	case ClassCanceled:
		return classify(ctx, "preflight", err)
	}
	return fmt.Errorf("could not reach the gateway at %s: %w", endpoint, classify(ctx, op, err))
}
