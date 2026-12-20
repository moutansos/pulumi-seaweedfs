// Package fixture starts disposable SeaweedFS gateways for integration tests.
//
// Each gateway runs in its own Docker container with an anonymous data volume,
// a randomly assigned loopback port, and randomly generated bootstrap
// credentials. Containers are removed, along with their volumes, when the test
// finishes, whether it passes or fails.
package fixture

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// DefaultImage is the pinned SeaweedFS release used when SEAWEEDFS_IMAGE is unset.
// Pin by digest so a retagged image cannot change test results.
const DefaultImage = "chrislusf/seaweedfs:4.58@sha256:f26673b1a6c7545d8b68f70513ebe07b71d2c5d1173357039e5b679bcb5ea168"

// ContainerLabel marks every container this package starts, so that leftovers
// from an interrupted run can be found with `docker ps -a --filter label=...`.
const ContainerLabel = "dev.pulumi-seaweedfs.fixture"

// AdminUser is the name of the static identity the gateway is bootstrapped with.
const AdminUser = "fixture-admin"

const (
	s3Port  = "8333/tcp"
	iamPort = "8111/tcp"
)

// Options control how the gateway is started.
type Options struct {
	// Image overrides SEAWEEDFS_IMAGE and DefaultImage.
	Image string
	// IAMReadOnly leaves the gateway's embedded IAM API in its default
	// read-only mode. Most tests need it writable.
	IAMReadOnly bool
	// SelfServiceRequiresGrant sets -s3.iam.selfServiceRequiresGrant=true.
	SelfServiceRequiresGrant bool
	// StandaloneIAM also starts the separate `weed iam` listener on port 8111
	// and publishes it as IAMEndpoint.
	StandaloneIAM bool
	// ExtraArgs are appended to the `weed server` command line.
	ExtraArgs []string
	// StartTimeout bounds how long to wait for the gateway to accept
	// authenticated S3 and IAM requests. Defaults to two minutes.
	StartTimeout time.Duration
}

// Gateway is a running, disposable SeaweedFS S3 gateway.
type Gateway struct {
	// Endpoint is the gateway's base URL, for example http://127.0.0.1:49153.
	Endpoint string
	// IAMEndpoint is the standalone IAM listener when Options.StandaloneIAM is
	// set, and Endpoint otherwise.
	IAMEndpoint string
	// Image is the image reference the container was started from.
	Image string
	// ImageID is the content-addressed ID of that image.
	ImageID string
	// Version is the output of `weed version` inside the container.
	Version string
	// Args is the `weed` command line, which contains no secrets.
	Args []string

	AdminAccessKeyID     string
	AdminSecretAccessKey string

	containerID   string
	standaloneIAM bool
	tb            testing.TB
}

// Start launches a gateway and registers its removal with tb.Cleanup.
//
// It skips the test when Docker is unavailable, unless
// SEAWEEDFS_FIXTURE_REQUIRED is set, in which case it fails instead.
func Start(tb testing.TB, opts Options) *Gateway {
	tb.Helper()
	if err := dockerAvailable(); err != nil {
		if os.Getenv("SEAWEEDFS_FIXTURE_REQUIRED") != "" {
			tb.Fatalf("docker is required: %v", err)
		}
		tb.Skipf("docker unavailable: %v", err)
	}

	image := opts.Image
	if image == "" {
		image = os.Getenv("SEAWEEDFS_IMAGE")
	}
	if image == "" {
		image = DefaultImage
	}
	timeout := opts.StartTimeout
	if timeout == 0 {
		timeout = 2 * time.Minute
	}

	accessKey, err := RandomAccessKeyID()
	if err != nil {
		tb.Fatal(err)
	}
	secretKey, err := RandomSecret(40)
	if err != nil {
		tb.Fatal(err)
	}

	cfgPath, err := writeStaticConfig(tb.TempDir(), accessKey, secretKey)
	if err != nil {
		tb.Fatal(err)
	}

	args := []string{
		"server",
		"-dir=/data",
		"-ip.bind=0.0.0.0",
		"-master.volumeSizeLimitMB=64",
		"-volume.max=16",
		"-filer",
		"-s3",
		"-s3.config=/etc/seaweedfs/s3.json",
		"-s3.port.iceberg=0",
		"-s3.port.lance=0",
		"-webdav=false",
	}
	if !opts.IAMReadOnly {
		args = append(args, "-s3.iam.readOnly=false")
	}
	if opts.SelfServiceRequiresGrant {
		args = append(args, "-s3.iam.selfServiceRequiresGrant=true")
	}
	if opts.StandaloneIAM {
		args = append(args, "-iam", "-iam.port=8111")
	}
	args = append(args, opts.ExtraArgs...)

	runArgs := []string{
		"run", "--detach",
		"--label", ContainerLabel + "=" + sanitizeLabel(tb.Name()),
		// Anonymous volume, removed with the container by `docker rm -v`.
		"--mount", "type=volume,dst=/data",
		"--mount", "type=bind,src=" + cfgPath + ",dst=/etc/seaweedfs/s3.json,readonly",
		// Publish only the S3 port, and only on loopback, with a random host port.
		// The filer's IAM gRPC service is unauthenticated and stays unpublished.
		"--publish", "127.0.0.1::8333",
	}
	if opts.StandaloneIAM {
		runArgs = append(runArgs, "--publish", "127.0.0.1::8111")
	}
	runArgs = append(runArgs, image)
	runArgs = append(runArgs, args...)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	out, err := docker(ctx, runArgs...)
	if err != nil {
		tb.Fatalf("start seaweedfs container: %v", err)
	}
	gw := &Gateway{
		Image:                image,
		Args:                 args,
		AdminAccessKeyID:     accessKey,
		AdminSecretAccessKey: secretKey,
		containerID:          strings.TrimSpace(out),
		standaloneIAM:        opts.StandaloneIAM,
		tb:                   tb,
	}
	tb.Cleanup(gw.remove)

	if err := gw.resolvePorts(ctx); err != nil {
		tb.Fatalf("find published ports: %v", err)
	}

	if id, err := docker(ctx, "inspect", "--format", "{{.Image}}", gw.containerID); err == nil {
		gw.ImageID = strings.TrimSpace(id)
	}
	if v, err := docker(ctx, "exec", gw.containerID, "weed", "version"); err == nil {
		gw.Version = strings.Join(strings.Fields(strings.TrimSpace(v)), " ")
	}

	if err := gw.waitReady(timeout); err != nil {
		gw.dumpLogs()
		tb.Fatalf("seaweedfs gateway did not become ready: %v", err)
	}
	return gw
}

// Secrets returns every secret the fixture generated, for leak checks.
func (g *Gateway) Secrets() []string {
	return []string{g.AdminSecretAccessKey}
}

// Restart stops and starts the container, keeping its data volume, and waits
// until the gateway is ready again. The published port may change.
func (g *Gateway) Restart(timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if _, err := docker(ctx, "restart", "--time", "10", g.containerID); err != nil {
		return err
	}
	if err := g.resolvePorts(ctx); err != nil {
		return err
	}
	return g.waitReady(timeout)
}

func (g *Gateway) resolvePorts(ctx context.Context) error {
	endpoint := func(containerPort string) (string, error) {
		out, err := docker(ctx, "port", g.containerID, containerPort)
		if err != nil {
			return "", err
		}
		hostPort, err := firstIPv4Binding(out)
		if err != nil {
			return "", err
		}
		return "http://" + hostPort, nil
	}
	var err error
	if g.Endpoint, err = endpoint(s3Port); err != nil {
		return err
	}
	g.IAMEndpoint = g.Endpoint
	if g.standaloneIAM {
		if g.IAMEndpoint, err = endpoint(iamPort); err != nil {
			return err
		}
	}
	return nil
}

// Logs returns the container's combined output with fixture secrets redacted.
func (g *Gateway) Logs() string {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := docker(ctx, "logs", g.containerID)
	if err != nil {
		return fmt.Sprintf("<logs unavailable: %v>", err)
	}
	return g.Redact(out)
}

// Redact replaces fixture secrets in s.
func (g *Gateway) Redact(s string) string {
	for _, secret := range g.Secrets() {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[REDACTED]")
		}
	}
	return s
}

func (g *Gateway) dumpLogs() {
	logs := g.Logs()
	const max = 16 << 10
	if len(logs) > max {
		logs = "...\n" + logs[len(logs)-max:]
	}
	g.tb.Logf("seaweedfs container logs (tail):\n%s", logs)
}

func (g *Gateway) remove() {
	if g.tb.Failed() {
		g.dumpLogs()
	}
	if os.Getenv("SEAWEEDFS_FIXTURE_KEEP") != "" {
		g.tb.Logf("keeping container %s (SEAWEEDFS_FIXTURE_KEEP is set)", g.containerID)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := docker(ctx, "rm", "--force", "--volumes", g.containerID); err != nil {
		g.tb.Errorf("remove container %s: %v", g.containerID, err)
	}
}

// waitReady polls until the S3 port answers health checks and an authenticated
// IAM request succeeds, which also proves the filer-backed credential store is up.
func (g *Gateway) waitReady(timeout time.Duration) error {
	client := RestrictedHTTPClient(g.Endpoint)
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		lastErr = g.probe(client)
		if lastErr == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("timed out after %s: %w", timeout, lastErr)
}

func (g *Gateway) probe(client *http.Client) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.Endpoint+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz: HTTP %d", resp.StatusCode)
	}
	status, body, err := SignedIAM(ctx, client, g.Endpoint, "us-east-1", g.AdminAccessKeyID, g.AdminSecretAccessKey,
		url.Values{"Action": {"ListUsers"}, "Version": {"2010-05-08"}})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("ListUsers: HTTP %d: %s", status, truncate(body, 300))
	}
	return nil
}

type staticConfig struct {
	Identities []staticIdentity `json:"identities"`
}

type staticIdentity struct {
	Name        string             `json:"name"`
	Credentials []staticCredential `json:"credentials"`
	Actions     []string           `json:"actions"`
}

type staticCredential struct {
	AccessKey string `json:"accessKey"`
	SecretKey string `json:"secretKey"`
}

func writeStaticConfig(dir, accessKey, secretKey string) (string, error) {
	cfg := staticConfig{Identities: []staticIdentity{{
		Name:        AdminUser,
		Credentials: []staticCredential{{AccessKey: accessKey, SecretKey: secretKey}},
		Actions:     []string{"Admin", "Read", "Write", "List", "Tagging"},
	}}}
	data, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "s3.json")
	// The container runs as an unprivileged user that must be able to read the
	// bind-mounted file. The enclosing test directory is private to this user.
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func dockerAvailable() error {
	if _, err := exec.LookPath("docker"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := docker(ctx, "version", "--format", "{{.Server.Version}}")
	return err
}

func docker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	if args[0] == "logs" {
		return stdout.String() + stderr.String(), nil
	}
	return stdout.String(), nil
}

func firstIPv4Binding(out string) (string, error) {
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		host, port, err := net.SplitHostPort(strings.TrimSpace(line))
		if err != nil {
			continue
		}
		if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
			return net.JoinHostPort(host, port), nil
		}
	}
	return "", fmt.Errorf("no IPv4 port binding in %q", out)
}

func sanitizeLabel(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, s)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

const (
	upperAlnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	alnum      = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	lowerAlnum = "abcdefghijklmnopqrstuvwxyz0123456789"
)

// RandomAccessKeyID returns a random AWS-shaped access key ID.
func RandomAccessKeyID() (string, error) {
	s, err := randomString(16, upperAlnum)
	if err != nil {
		return "", err
	}
	return "AKIA" + s, nil
}

// RandomSecret returns n random alphanumeric characters from crypto/rand.
func RandomSecret(n int) (string, error) {
	return randomString(n, alnum)
}

// RandomName returns prefix followed by n random lowercase alphanumerics,
// suitable for bucket and user names.
func RandomName(prefix string, n int) string {
	s, err := randomString(n, lowerAlnum)
	if err != nil {
		panic(err)
	}
	return prefix + s
}

func randomString(n int, charset string) (string, error) {
	if n <= 0 {
		return "", errors.New("length must be positive")
	}
	b := make([]byte, n)
	max := big.NewInt(int64(len(charset)))
	for i := range b {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = charset[v.Int64()]
	}
	return string(b), nil
}
