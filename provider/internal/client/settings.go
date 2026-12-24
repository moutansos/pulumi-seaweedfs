// Package client talks to a SeaweedFS S3 gateway's S3 and embedded IAM APIs.
//
// Every SeaweedFS behavior that differs from AWS, as recorded in
// docs/compatibility.md, is handled here so that resources see one consistent
// contract.
package client

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// DefaultRegion is the signing region used when none is configured. The
// gateway does not check it.
const DefaultRegion = "us-east-1"

// DefaultRequestTimeout bounds a single HTTP request, including retries' individual attempts.
const DefaultRequestTimeout = 30 * time.Second

// regionPattern is the host-label rule the AWS SDK applies to signing regions.
var regionPattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// Settings configure a Client. They are scoped to one provider instance.
type Settings struct {
	// Endpoint is the S3 gateway URL, for example https://s3.example.com.
	Endpoint string
	// IAMEndpoint is the URL of the IAM API. Empty means Endpoint.
	IAMEndpoint string
	// Region is the SigV4 signing region. Empty means DefaultRegion.
	Region string

	AccessKeyID     string
	SecretAccessKey string

	// AllowHTTP permits plain-HTTP endpoints. Use only in isolated development.
	AllowHTTP bool
	// RequestTimeout bounds each HTTP request. Zero means DefaultRequestTimeout.
	RequestTimeout time.Duration
	// MaxAttempts bounds attempts for retryable requests. Zero means 4.
	MaxAttempts int
	// Version is the provider version sent in the User-Agent header. Empty
	// means "dev".
	Version string
}

// Normalize validates s and fills defaults.
func (s Settings) Normalize() (Settings, error) {
	var errs []error
	ep, err := normalizeEndpoint("endpoint", s.Endpoint, s.AllowHTTP)
	if err != nil {
		errs = append(errs, err)
	}
	s.Endpoint = ep
	if s.IAMEndpoint == "" {
		s.IAMEndpoint = s.Endpoint
	} else {
		iamEP, err := normalizeEndpoint("iamEndpoint", s.IAMEndpoint, s.AllowHTTP)
		if err != nil {
			errs = append(errs, err)
		}
		s.IAMEndpoint = iamEP
	}
	if s.Region == "" {
		s.Region = DefaultRegion
	} else if !regionPattern.MatchString(s.Region) {
		errs = append(errs, fmt.Errorf("region %q must be letters, digits, and hyphens, like us-east-1", s.Region))
	}
	switch {
	case s.AccessKeyID == "" && s.SecretAccessKey == "":
		errs = append(errs, errors.New("credentials are required: set accessKeyId and secretAccessKey, or SEAWEEDFS_ACCESS_KEY_ID and SEAWEEDFS_SECRET_ACCESS_KEY"))
	case s.AccessKeyID == "":
		errs = append(errs, errors.New("secretAccessKey is set but accessKeyId is not; both are required"))
	case s.SecretAccessKey == "":
		errs = append(errs, errors.New("accessKeyId is set but secretAccessKey is not; both are required"))
	}
	if s.RequestTimeout == 0 {
		s.RequestTimeout = DefaultRequestTimeout
	}
	if s.RequestTimeout < 0 {
		errs = append(errs, errors.New("request timeout must not be negative"))
	}
	if s.MaxAttempts == 0 {
		s.MaxAttempts = 4
	}
	if s.MaxAttempts < 1 {
		errs = append(errs, errors.New("max attempts must be at least 1"))
	}
	if s.Version == "" {
		s.Version = "dev"
	}
	return s, errors.Join(errs...)
}

func normalizeEndpoint(field, raw string, allowHTTP bool) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", fmt.Errorf("%s is required: set it in provider configuration or SEAWEEDFS_ENDPOINT", field)
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		// url.Parse errors repeat the input, which may contain credentials.
		return "", fmt.Errorf("%s is not a valid URL", field)
	}
	if u.User != nil {
		return "", fmt.Errorf("%s must not contain credentials; use accessKeyId and secretAccessKey", field)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !allowHTTP {
			return "", fmt.Errorf("%s uses plain HTTP; set allowHttp to true to permit this in isolated development environments", field)
		}
	default:
		return "", fmt.Errorf("%s must use https (or http with allowHttp), got %q", field, u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("%s must include a host", field)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%s must not contain a query or fragment", field)
	}
	if u.Path != "" && u.Path != "/" {
		return "", fmt.Errorf("%s must not contain a path; the gateway is addressed path-style from its root", field)
	}
	return u.Scheme + "://" + u.Host, nil
}
