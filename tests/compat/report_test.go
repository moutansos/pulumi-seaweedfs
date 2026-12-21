package compat

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"

	"github.com/moutansos/pulumi-seaweedfs/tests/fixture"
)

// Observation is one recorded gateway behavior. Required observations encode
// behavior the provider depends on and fail the test when they do not match.
// Informational observations only describe the server.
type Observation struct {
	Check      string `json:"check"`
	Required   bool   `json:"required"`
	Expected   string `json:"expected,omitempty"`
	Outcome    string `json:"outcome"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
	ErrorCode  string `json:"errorCode,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Pass       bool   `json:"pass"`
}

// Report is written to $COMPAT_REPORT_DIR when that variable is set.
type Report struct {
	Suite        string        `json:"suite"`
	Image        string        `json:"image"`
	ImageID      string        `json:"imageId"`
	Version      string        `json:"version"`
	GatewayArgs  []string      `json:"gatewayArgs"`
	StartedAt    time.Time     `json:"startedAt"`
	Observations []Observation `json:"observations"`
}

type recorder struct {
	t       *testing.T
	gw      *fixture.Gateway
	mu      sync.Mutex
	cur     *testing.T // the running subtest; failures are reported on it
	report  Report
	secrets []string
}

func newRecorder(t *testing.T, suite string, gw *fixture.Gateway) *recorder {
	r := &recorder{
		t:  t,
		gw: gw,
		report: Report{
			Suite:       suite,
			Image:       gw.Image,
			ImageID:     gw.ImageID,
			Version:     gw.Version,
			GatewayArgs: gw.Args,
			StartedAt:   time.Now().UTC().Truncate(time.Second),
		},
		secrets: gw.Secrets(),
	}
	t.Cleanup(r.write)
	return r
}

// secret registers a value that must never appear in the report or test output.
func (r *recorder) secret(s string) {
	if s == "" {
		return
	}
	r.mu.Lock()
	r.secrets = append(r.secrets, s)
	r.mu.Unlock()
	r.gw.AddSecret(s)
}

// within runs fn as subtest name and reports failures on that subtest. It
// returns false if the subtest failed.
func (r *recorder) within(t *testing.T, name string, fn func(t *testing.T)) bool {
	return t.Run(name, func(t *testing.T) {
		r.mu.Lock()
		prev := r.cur
		r.cur = t
		r.mu.Unlock()
		defer func() {
			r.mu.Lock()
			r.cur = prev
			r.mu.Unlock()
		}()
		fn(t)
	})
}

func (r *recorder) target() *testing.T {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil {
		return r.cur
	}
	return r.t
}

func (r *recorder) add(o Observation) {
	// Redact before truncating so a secret cut at the boundary cannot survive.
	// Notes are evidence and stay whole; server error messages are shortened.
	o.Detail = r.redact(o.Detail)
	if o.Outcome == "error" {
		o.Detail = truncate(o.Detail, 300)
	}
	r.mu.Lock()
	r.report.Observations = append(r.report.Observations, o)
	r.mu.Unlock()
	status := "PASS"
	if !o.Pass {
		status = "FAIL"
	}
	if !o.Required {
		status = "INFO"
	}
	msg := fmt.Sprintf("%s %s: %s", status, o.Check, o.Outcome)
	if o.ErrorCode != "" || o.HTTPStatus != 0 {
		msg += fmt.Sprintf(" (HTTP %d %s)", o.HTTPStatus, o.ErrorCode)
	}
	if o.Detail != "" {
		msg += " — " + o.Detail
	}
	t := r.target()
	t.Helper()
	if o.Required && !o.Pass {
		t.Errorf("%s; expected %s", msg, o.Expected)
	} else {
		t.Log(msg)
	}
}

// ok requires err to be nil.
func (r *recorder) ok(check string, err error) bool {
	o := observation(check, err)
	o.Required = true
	o.Expected = "success"
	o.Pass = err == nil
	r.add(o)
	return o.Pass
}

// fails requires err to carry one of codes. HTTP status is checked when status is nonzero.
func (r *recorder) fails(check string, err error, status int, codes ...string) bool {
	o := observation(check, err)
	o.Required = true
	o.Expected = "error " + strings.Join(codes, " or ")
	if status != 0 {
		o.Expected = fmt.Sprintf("HTTP %d %s", status, o.Expected)
	}
	o.Pass = err != nil && slices.Contains(codes, o.ErrorCode) && (status == 0 || o.HTTPStatus == status)
	r.add(o)
	return o.Pass
}

// require records a required condition that is not a single API call.
func (r *recorder) require(check string, cond bool, detail string) bool {
	outcome := "ok"
	if !cond {
		outcome = "violated"
	}
	r.add(Observation{Check: check, Required: true, Expected: "condition holds", Outcome: outcome, Detail: detail, Pass: cond})
	return cond
}

// observe records the result of an API call without asserting on it.
func (r *recorder) observe(check string, err error, detail string) {
	o := observation(check, err)
	if detail != "" {
		if o.Detail != "" {
			o.Detail = detail + "; " + o.Detail
		} else {
			o.Detail = detail
		}
	}
	o.Pass = true
	r.add(o)
}

// note records an informational fact.
func (r *recorder) note(check, detail string) {
	r.add(Observation{Check: check, Outcome: "noted", Detail: detail, Pass: true})
}

func observation(check string, err error) Observation {
	o := Observation{Check: check, Outcome: "ok"}
	if err == nil {
		return o
	}
	o.Outcome = "error"
	o.HTTPStatus, o.ErrorCode = errorInfo(err)
	var ae smithy.APIError
	if errors.As(err, &ae) {
		o.Detail = ae.ErrorMessage()
	} else {
		o.Detail = err.Error()
	}
	return o
}

func errorInfo(err error) (int, string) {
	var status int
	var code string
	var re *awshttp.ResponseError
	if errors.As(err, &re) {
		status = re.HTTPStatusCode()
	}
	var ae smithy.APIError
	if errors.As(err, &ae) {
		code = ae.ErrorCode()
	}
	var he *httpError
	if errors.As(err, &he) {
		status, code = he.status, he.code
	}
	return status, code
}

// httpError describes a raw HTTP response that is not a success.
type httpError struct {
	status int
	code   string
	msg    string
}

func (e *httpError) Error() string { return fmt.Sprintf("HTTP %d %s: %s", e.status, e.code, e.msg) }

var (
	xmlCode    = regexp.MustCompile(`<Code>([^<]*)</Code>`)
	xmlMessage = regexp.MustCompile(`<Message>([^<]*)</Message>`)
)

func rawResult(status int, body string, err error) error {
	if err != nil {
		return err
	}
	if status >= 200 && status < 300 {
		return nil
	}
	he := &httpError{status: status}
	if m := xmlCode.FindStringSubmatch(body); m != nil {
		he.code = m[1]
	}
	if m := xmlMessage.FindStringSubmatch(body); m != nil {
		he.msg = m[1]
	}
	return he
}

func (r *recorder) redact(s string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, secret := range r.secrets {
		s = strings.ReplaceAll(s, secret, "[REDACTED]")
	}
	return s
}

func (r *recorder) write() {
	dir := os.Getenv("COMPAT_REPORT_DIR")
	if dir == "" {
		return
	}
	r.mu.Lock()
	data, err := json.MarshalIndent(r.report, "", "  ")
	secrets := slices.Clone(r.secrets)
	r.mu.Unlock()
	if err != nil {
		r.t.Errorf("marshal report: %v", err)
		return
	}
	for _, s := range secrets {
		if s != "" && strings.Contains(string(data), s) {
			r.t.Errorf("report for %s contains a secret; not writing it", r.report.Suite)
			return
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		r.t.Errorf("create report dir: %v", err)
		return
	}
	name := fmt.Sprintf("%s-%s.json", imageTag(r.report.Image), r.report.Suite)
	if err := os.WriteFile(filepath.Join(dir, name), append(data, '\n'), 0o644); err != nil {
		r.t.Errorf("write report: %v", err)
	}
}

func imageTag(image string) string {
	if rel := fixture.ReleaseOf(image); rel != "" {
		return rel
	}
	if _, digest, ok := strings.Cut(image, "@sha256:"); ok && len(digest) >= 12 {
		return "sha256-" + digest[:12]
	}
	return "untagged"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
