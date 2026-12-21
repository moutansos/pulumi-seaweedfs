// Package fixture starts disposable SeaweedFS gateways for integration tests.
//
// Each gateway runs in its own Docker container with an anonymous data volume,
// a randomly assigned loopback port, and randomly generated bootstrap
// credentials. The bootstrap configuration is streamed into the container and
// never written to the host. Containers are removed, along with their volumes,
// when the test finishes, whether it passes or fails. Packages that use the
// fixture should call Main from TestMain so that interrupts and test timeouts
// also remove them.
package fixture

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// ContainerLabel marks every container this package starts, so that leftovers
// from an interrupted run can be found with `docker ps -a --filter label=...`.
const ContainerLabel = "dev.pulumi-seaweedfs.fixture"

// RunLabel carries the ID of the test process that started a container.
const RunLabel = "dev.pulumi-seaweedfs.run"

// AdminUser is the name of the static identity the gateway is bootstrapped with.
const AdminUser = "fixture-admin"

const (
	s3Port  = "8333/tcp"
	iamPort = "8111/tcp"
)

//go:embed images.txt
var imagesFile string

// Image is a pinned SeaweedFS release.
type Image struct {
	Release string
	Ref     string
}

// Images returns the pinned releases from images.txt, primary first.
func Images() []Image {
	var out []Image
	sc := bufio.NewScanner(strings.NewReader(imagesFile))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) == 2 {
			out = append(out, Image{Release: f[0], Ref: f[1]})
		}
	}
	return out
}

// DefaultImage is the primary pinned release.
func DefaultImage() string {
	return Images()[0].Ref
}

// ReleaseOf returns the tag of an image reference, or "" if it has none.
func ReleaseOf(ref string) string {
	name, _, _ := strings.Cut(ref, "@")
	if i := strings.LastIndex(name, ":"); i >= 0 && !strings.Contains(name[i:], "/") {
		return name[i+1:]
	}
	return ""
}

// RunID identifies this test process in container labels.
var RunID = RandomName("", 10)

var registry = struct {
	sync.Mutex
	names map[string]struct{}
	kept  map[string]struct{} // kept by SEAWEEDFS_FIXTURE_KEEP; spared on normal exit
}{names: map[string]struct{}{}, kept: map[string]struct{}{}}

// lifecycle tracks docker commands that create or start containers, so that
// shutdown can wait for them before removing what they made.
var lifecycle = struct {
	sync.Mutex
	inflight     sync.WaitGroup
	active       int
	shuttingDown bool
	ctx          context.Context
	cancel       context.CancelFunc
}{}

func init() {
	lifecycle.ctx, lifecycle.cancel = context.WithCancel(context.Background())
}

// shutdown serializes removeAll calls and remembers, across them, whether any
// call aborted or found commands in flight. The signal handler and Main may
// both sweep; the later sweep must be at least as thorough as the earlier one.
var shutdown = struct {
	sync.Mutex
	aborted    bool
	cancelled  bool
	signalCode int
}{}

// beginLifecycle registers an in-flight create or start. It fails once
// shutdown has begun.
func beginLifecycle() (context.Context, func(), error) {
	lifecycle.Lock()
	defer lifecycle.Unlock()
	if lifecycle.shuttingDown {
		return nil, nil, errors.New("fixture: shutting down")
	}
	lifecycle.inflight.Add(1)
	lifecycle.active++
	return lifecycle.ctx, func() {
		lifecycle.Lock()
		lifecycle.active--
		lifecycle.Unlock()
		lifecycle.inflight.Done()
	}, nil
}

// Main runs the tests and removes every container this process started, even
// when the run is interrupted by SIGINT or SIGTERM or is about to hit the
// -test.timeout deadline. Call it from TestMain.
func Main(m *testing.M) {
	flag.Parse()

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	go func() {
		sig := <-sigs
		code := 130
		if sig == syscall.SIGTERM {
			code = 143
		}
		shutdown.Lock()
		shutdown.signalCode = code
		shutdown.Unlock()
		fmt.Fprintf(os.Stderr, "fixture: received %s, removing containers\n", sig)
		removeAll(true)
		os.Exit(code)
	}()

	if f := flag.Lookup("test.timeout"); f != nil {
		if d, err := time.ParseDuration(f.Value.String()); err == nil && d > 0 {
			margin := min(15*time.Second, d/10)
			time.AfterFunc(d-margin, func() {
				fmt.Fprintln(os.Stderr, "fixture: test timeout is near, removing containers")
				removeAll(true)
			})
		}
	}

	code := m.Run()
	// If a signal arrived, this waits for its sweep and then repeats it as an abort.
	removeAll(false)
	shutdown.Lock()
	if shutdown.signalCode != 0 {
		code = shutdown.signalCode
	}
	shutdown.Unlock()
	os.Exit(code)
}

func register(name string) {
	registry.Lock()
	registry.names[name] = struct{}{}
	registry.Unlock()
}

func unregister(name string) {
	registry.Lock()
	delete(registry.names, name)
	registry.Unlock()
}

func keep(name string) {
	registry.Lock()
	delete(registry.names, name)
	registry.kept[name] = struct{}{}
	registry.Unlock()
}

// removeAll stops new containers from being created, cancels and waits for
// in-flight create and start commands, then removes every container that
// carries this process's run label. On a normal exit (abort false) it spares
// containers kept with SEAWEEDFS_FIXTURE_KEEP.
func removeAll(abort bool) {
	shutdown.Lock()
	defer shutdown.Unlock()
	if shutdown.signalCode != 0 {
		abort = true
	}
	abort = abort || shutdown.aborted
	shutdown.aborted = abort

	lifecycle.Lock()
	lifecycle.shuttingDown = true
	if lifecycle.active > 0 {
		shutdown.cancelled = true
	}
	lifecycle.Unlock()
	lifecycle.cancel()

	done := make(chan struct{})
	go func() {
		lifecycle.inflight.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		fmt.Fprintln(os.Stderr, "fixture: docker commands still running after 30s; removing what exists")
	}
	if shutdown.cancelled {
		// A create request the daemon received before its client was killed
		// may still be completing.
		time.Sleep(time.Second)
	}

	registry.Lock()
	registry.names = map[string]struct{}{}
	kept := make(map[string]struct{}, len(registry.kept))
	for n := range registry.kept {
		kept[n] = struct{}{}
	}
	registry.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := docker(ctx, nil, "ps", "--all", "--filter", "label="+RunLabel+"="+RunID, "--format", "{{.ID}} {{.Names}}")
	if err != nil {
		fmt.Fprintf(os.Stderr, "fixture: list containers: %v\n", err)
		return
	}
	if ids := sweepTargets(out, kept, abort); len(ids) > 0 {
		if _, err := docker(ctx, nil, append([]string{"rm", "--force", "--volumes"}, ids...)...); err != nil {
			fmt.Fprintf(os.Stderr, "fixture: remove containers: %v\n", err)
		}
	}
}

// sweepTargets parses `docker ps --format "{{.ID}} {{.Names}}"` output and
// returns the IDs to remove: all of them when aborting, otherwise all except
// kept names.
func sweepTargets(psOutput string, kept map[string]struct{}, abort bool) []string {
	var ids []string
	for _, line := range strings.Split(strings.TrimSpace(psOutput), "\n") {
		id, name, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		if _, isKept := kept[name]; isKept && !abort {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// Options control how the gateway is started.
type Options struct {
	// Image overrides SEAWEEDFS_IMAGE and DefaultImage.
	Image string
	// IAMReadOnly leaves the gateway's embedded IAM API in its default
	// read-only mode. Most tests need it writable.
	IAMReadOnly bool
	// SelfServiceRequiresGrant sets -s3.iam.selfServiceRequiresGrant=true.
	SelfServiceRequiresGrant bool
	// StandaloneIAM also starts the separate IAM listener on port 8111 and
	// publishes it as IAMEndpoint.
	StandaloneIAM bool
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

	name          string
	standaloneIAM bool
	tb            testing.TB

	mu      sync.Mutex
	secrets []string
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
		image = DefaultImage()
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
	config, err := staticConfigArchive(accessKey, secretKey)
	if err != nil {
		tb.Fatal(err)
	}

	args := []string{
		"server",
		"-dir=/data",
		"-ip.bind=0.0.0.0",
		"-master.volumeSizeLimitMB=64",
		// Each new bucket grows 7 volumes. Tests run many buckets at once,
		// and running out answers writes with 500 InternalError. Volume
		// files are sparse, so the cap costs no disk.
		"-volume.max=128",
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

	gw := &Gateway{
		Image:                image,
		Args:                 args,
		AdminAccessKeyID:     accessKey,
		AdminSecretAccessKey: secretKey,
		name:                 "pulumi-sw-" + RandomName("", 12),
		standaloneIAM:        opts.StandaloneIAM,
		tb:                   tb,
	}
	gw.AddSecret(secretKey)

	createArgs := []string{
		"create",
		"--name", gw.name,
		"--label", ContainerLabel + "=" + sanitizeLabel(tb.Name()),
		"--label", RunLabel + "=" + RunID,
		// Anonymous volume, removed with the container by `docker rm -v`.
		"--mount", "type=volume,dst=/data",
		// Publish only the gateway ports, only on loopback, with random host ports.
		// The filer's IAM gRPC service is unauthenticated and stays unpublished.
		"--publish", "127.0.0.1::8333",
	}
	if opts.StandaloneIAM {
		createArgs = append(createArgs, "--publish", "127.0.0.1::8111")
	}
	createArgs = append(createArgs, image)
	createArgs = append(createArgs, args...)

	// Register before creating: a create that fails or times out may still
	// leave a container behind under this name. Shutdown waits for these
	// commands and then removes containers by run label.
	register(gw.name)
	tb.Cleanup(gw.remove)
	if err := gw.create(createArgs, config); err != nil {
		tb.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	if err := gw.resolvePorts(ctx); err != nil {
		tb.Fatalf("find published ports: %v", err)
	}
	id, err := docker(ctx, nil, "inspect", "--format", "{{.Image}}", gw.name)
	if err != nil {
		tb.Fatalf("inspect image: %v", err)
	}
	gw.ImageID = strings.TrimSpace(id)
	v, err := docker(ctx, nil, "exec", gw.name, "weed", "version")
	if err != nil {
		tb.Fatalf("read server version: %v", err)
	}
	gw.Version = strings.Join(strings.Fields(v), " ")
	if want := versionFromTag(ReleaseOf(image)); want != "" && !strings.Contains(gw.Version, " "+want+" ") {
		tb.Fatalf("image %s reports version %q, which does not match its tag", image, gw.Version)
	}

	if err := gw.waitReady(timeout); err != nil {
		tb.Fatalf("seaweedfs gateway did not become ready: %v", err)
	}
	return gw
}

// create runs docker create, copies the bootstrap configuration in, and starts
// the container, as one unit that shutdown waits for.
func (g *Gateway) create(createArgs []string, config []byte) error {
	base, done, err := beginLifecycle()
	if err != nil {
		return err
	}
	defer done()
	ctx, cancel := context.WithTimeout(base, 5*time.Minute)
	defer cancel()
	if _, err := docker(ctx, nil, createArgs...); err != nil {
		return fmt.Errorf("create seaweedfs container: %w", err)
	}
	// Stream the bootstrap configuration into the container so the secret
	// never touches the host file system.
	if _, err := docker(ctx, bytes.NewReader(config), "cp", "-", g.name+":/etc/seaweedfs/"); err != nil {
		return fmt.Errorf("copy bootstrap configuration: %w", err)
	}
	if _, err := docker(ctx, nil, "start", g.name); err != nil {
		return fmt.Errorf("start seaweedfs container: %w", err)
	}
	return nil
}

var versionTag = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+$`)

// versionFromTag returns the version an image tag names, such as 4.58 for
// 4.58 or 4.58_large_disk, or "" for tags like latest that name none.
func versionFromTag(tag string) string {
	v, _, _ := strings.Cut(tag, "_")
	if versionTag.MatchString(v) {
		return v
	}
	return ""
}

// AddSecret registers a value that must be redacted from fixture output. In
// GitHub Actions it is also masked in the job log.
func (g *Gateway) AddSecret(s string) {
	if s == "" {
		return
	}
	g.mu.Lock()
	g.secrets = append(g.secrets, s)
	g.mu.Unlock()
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		fmt.Printf("::add-mask::%s\n", s)
	}
}

// Secrets returns every secret registered with the gateway, for leak checks.
func (g *Gateway) Secrets() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.secrets...)
}

// Redact replaces registered secrets in s.
func (g *Gateway) Redact(s string) string {
	for _, secret := range g.Secrets() {
		s = strings.ReplaceAll(s, secret, "[REDACTED]")
	}
	return s
}

// Restart stops and starts the container, keeping its data volume, and waits
// until the gateway is ready again. The published ports may change.
func (g *Gateway) Restart(timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if _, err := docker(ctx, nil, "restart", "--time", "10", g.name); err != nil {
		return err
	}
	if err := g.resolvePorts(ctx); err != nil {
		return err
	}
	return g.waitReady(timeout)
}

// Logs returns the container's combined output with registered secrets redacted.
func (g *Gateway) Logs() string {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := docker(ctx, nil, "logs", g.name)
	if err != nil {
		return fmt.Sprintf("<logs unavailable: %v>", err)
	}
	return g.Redact(out)
}

func (g *Gateway) remove() {
	if g.tb.Failed() {
		logs := g.Logs()
		const max = 16 << 10
		if len(logs) > max {
			logs = "...\n" + logs[len(logs)-max:]
		}
		g.tb.Logf("seaweedfs container logs (tail):\n%s", logs)
	}
	if os.Getenv("SEAWEEDFS_FIXTURE_KEEP") != "" {
		keep(g.name)
		g.tb.Logf("keeping container %s (SEAWEEDFS_FIXTURE_KEEP is set; interrupts still remove it)", g.name)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := docker(ctx, nil, "rm", "--force", "--volumes", g.name); err != nil && !strings.Contains(err.Error(), "No such container") {
		g.tb.Errorf("remove container %s: %v", g.name, err)
		return
	}
	unregister(g.name)
}

func (g *Gateway) resolvePorts(ctx context.Context) error {
	endpoint := func(containerPort string) (string, error) {
		out, err := docker(ctx, nil, "port", g.name, containerPort)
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
	status, body, err := SignedIAM(ctx, client, g.Endpoint, DefaultRegion, g.AdminAccessKeyID, g.AdminSecretAccessKey,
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

// staticConfigArchive returns a tar stream holding s3.json, for `docker cp -`.
func staticConfigArchive(accessKey, secretKey string) ([]byte, error) {
	cfg := staticConfig{Identities: []staticIdentity{{
		Name:        AdminUser,
		Credentials: []staticCredential{{AccessKey: accessKey, SecretKey: secretKey}},
		Actions:     []string{"Admin", "Read", "Write", "List", "Tagging"},
	}}}
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	// The server runs as an unprivileged user inside the container and must be
	// able to read the file. It never exists outside the container.
	if err := tw.WriteHeader(&tar.Header{Name: "s3.json", Mode: 0o644, Size: int64(len(data)), ModTime: time.Now()}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(data); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func dockerAvailable() error {
	if _, err := exec.LookPath("docker"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := docker(ctx, nil, "version", "--format", "{{.Server.Version}}")
	return err
}

func docker(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdin = stdin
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
