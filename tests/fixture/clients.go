package fixture

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// DefaultRegion is the signing region used by the tests and by the provider default.
const DefaultRegion = "us-east-1"

// ErrEgressBlocked is returned when a test client tries to reach anything other
// than the fixture endpoint.
var ErrEgressBlocked = errors.New("fixture: egress blocked")

// RestrictedHTTPClient returns an HTTP client that can only connect to the
// host and port of endpoint. It ignores proxy environment variables and does
// not follow redirects, so a test cannot accidentally reach a real cloud
// service, a metadata endpoint, or a proxy.
func RestrictedHTTPClient(endpoint string) *http.Client {
	allowed := ""
	if u, err := url.Parse(endpoint); err == nil {
		allowed = u.Host
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != allowed {
				return nil, fmt.Errorf("%w: %s %s (only %s is allowed)", ErrEgressBlocked, network, addr, allowed)
			}
			return dialer.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Credentials is an access key pair.
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
}

// AWSConfig builds an aws.Config by hand instead of calling
// config.LoadDefaultConfig, so no environment variables, shared config files,
// SSO caches, or instance metadata endpoints are consulted.
func AWSConfig(endpoint, region string, creds Credentials) aws.Config {
	return aws.Config{
		Region:      region,
		Credentials: aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(creds.AccessKeyID, creds.SecretAccessKey, "")),
		HTTPClient:  RestrictedHTTPClient(endpoint),
		// The compatibility tests observe single responses, so they do not retry.
		RetryMaxAttempts: 1,
		RetryMode:        aws.RetryModeStandard,
	}
}

// S3Client returns a path-style S3 client for the fixture.
func S3Client(endpoint, region string, creds Credentials, optFns ...func(*s3.Options)) *s3.Client {
	cfg := AWSConfig(endpoint, region, creds)
	return s3.NewFromConfig(cfg, append([]func(*s3.Options){func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	}}, optFns...)...)
}

// IAMClient returns an IAM client that targets the gateway's embedded IAM API.
func IAMClient(endpoint, region string, creds Credentials) *iam.Client {
	cfg := AWSConfig(endpoint, region, creds)
	return iam.NewFromConfig(cfg, func(o *iam.Options) {
		o.BaseEndpoint = aws.String(endpoint)
	})
}

// SignedIAM sends a SigV4-signed IAM query-protocol request and returns the raw
// status and body. It is used for SeaweedFS extensions that the AWS SDK cannot
// express, such as caller-supplied access key IDs, and for readiness probes.
func SignedIAM(ctx context.Context, client *http.Client, endpoint, region, accessKeyID, secret string, form url.Values) (int, string, error) {
	if form.Get("Version") == "" {
		form.Set("Version", "2010-05-08")
	}
	body := form.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/", strings.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	sum := sha256.Sum256([]byte(body))
	hash := hex.EncodeToString(sum[:])
	creds := aws.Credentials{AccessKeyID: accessKeyID, SecretAccessKey: secret}
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, hash, "iam", region, time.Now()); err != nil {
		return 0, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, "", err
	}
	return resp.StatusCode, string(data), nil
}
