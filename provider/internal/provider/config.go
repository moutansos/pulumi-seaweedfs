package provider

import (
	"context"
	"fmt"
	"os"
	"time"

	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/infer"

	"github.com/moutansos/pulumi-seaweedfs/provider/internal/client"
)

// Environment variables read when the corresponding configuration is unset.
const (
	EnvEndpoint        = "SEAWEEDFS_ENDPOINT"
	EnvRegion          = "SEAWEEDFS_REGION"
	EnvAccessKeyID     = "SEAWEEDFS_ACCESS_KEY_ID"
	EnvSecretAccessKey = "SEAWEEDFS_SECRET_ACCESS_KEY"
)

// Config is the provider configuration.
type Config struct {
	Endpoint              string `pulumi:"endpoint,optional"`
	IAMEndpoint           string `pulumi:"iamEndpoint,optional"`
	Region                string `pulumi:"region,optional"`
	AccessKeyID           string `pulumi:"accessKeyId,optional" provider:"secret"`
	SecretAccessKey       string `pulumi:"secretAccessKey,optional" provider:"secret"`
	AllowHTTP             bool   `pulumi:"allowHttp,optional"`
	RequestTimeoutSeconds int    `pulumi:"requestTimeoutSeconds,optional"`

	client *client.Client
}

var (
	_ infer.Annotated       = (*Config)(nil)
	_ infer.CustomConfigure = (*Config)(nil)
)

func (c *Config) Annotate(a infer.Annotator) {
	a.Describe(&c.Endpoint, "URL of the SeaweedFS S3 gateway, for example `https://s3.example.com`. "+
		"Defaults to the `"+EnvEndpoint+"` environment variable. Must not contain credentials, a path, or a query.")
	a.Describe(&c.IAMEndpoint, "URL of the IAM API. Defaults to `endpoint`, where the gateway serves its embedded IAM API. "+
		"The provider refuses any IAM endpoint that accepts a request signed with an invalid secret, "+
		"which rules out the separate listener started by `weed server -iam`.")
	a.Describe(&c.Region, "SigV4 signing region. Defaults to the `"+EnvRegion+"` environment variable, then `"+client.DefaultRegion+"`.")
	a.Describe(&c.AccessKeyID, "Access key ID of a gateway administrator. Defaults to the `"+EnvAccessKeyID+"` environment variable. "+
		"Set it together with `secretAccessKey`, or set neither.")
	a.Describe(&c.SecretAccessKey, "Secret access key of a gateway administrator. Defaults to the `"+EnvSecretAccessKey+"` environment variable. "+
		"Set it together with `accessKeyId`, or set neither.")
	a.Describe(&c.AllowHTTP, "Permit plain-HTTP endpoints. Credentials and secrets then cross the network unencrypted, "+
		"so use this only in isolated development environments.")
	a.Describe(&c.RequestTimeoutSeconds, fmt.Sprintf("Timeout for each HTTP request to the gateway, in seconds. Defaults to %d.",
		int(client.DefaultRequestTimeout/time.Second)))
}

// Configure builds the provider instance's client. Explicit configuration
// takes precedence over environment variables. Credentials come as a pair from
// one source: if either is configured explicitly, both must be.
func (c *Config) Configure(ctx context.Context) error {
	s, err := c.settings(os.Getenv)
	if err != nil {
		return err
	}
	s.Version = p.GetRunInfo(ctx).Version
	cl, err := client.New(s)
	if err != nil {
		return err
	}
	c.client = cl
	return nil
}

func (c *Config) settings(getenv func(string) string) (client.Settings, error) {
	s := client.Settings{
		Endpoint:    c.Endpoint,
		IAMEndpoint: c.IAMEndpoint,
		Region:      c.Region,
		AllowHTTP:   c.AllowHTTP,
	}
	if s.Endpoint == "" {
		s.Endpoint = getenv(EnvEndpoint)
	}
	if s.Region == "" {
		s.Region = getenv(EnvRegion)
	}
	if c.AccessKeyID != "" || c.SecretAccessKey != "" {
		s.AccessKeyID, s.SecretAccessKey = c.AccessKeyID, c.SecretAccessKey
	} else {
		s.AccessKeyID, s.SecretAccessKey = getenv(EnvAccessKeyID), getenv(EnvSecretAccessKey)
		if (s.AccessKeyID == "") != (s.SecretAccessKey == "") {
			return s, fmt.Errorf("%s and %s must be set together", EnvAccessKeyID, EnvSecretAccessKey)
		}
	}
	if c.RequestTimeoutSeconds < 0 {
		return s, fmt.Errorf("requestTimeoutSeconds must not be negative")
	}
	s.RequestTimeout = time.Duration(c.RequestTimeoutSeconds) * time.Second
	return s.Normalize()
}

// clientFrom returns the configured client for the provider instance serving ctx.
func clientFrom(ctx context.Context) (*client.Client, error) {
	cfg := infer.GetConfig[Config](ctx)
	if cfg.client == nil {
		return nil, fmt.Errorf("the seaweedfs provider is not configured")
	}
	return cfg.client, nil
}
