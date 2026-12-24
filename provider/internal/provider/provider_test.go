package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/blang/semver"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/integration"
	presource "github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

const bucketURN = presource.URN("urn:pulumi:test::test::seaweedfs:index:Bucket::b")

func server(t *testing.T) integration.Server {
	t.Helper()
	prov, err := New()
	if err != nil {
		t.Fatal(err)
	}
	s, err := integration.NewServer(t.Context(), Name, semver.MustParse("0.0.1"), integration.WithProvider(prov))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSettingsPrecedence(t *testing.T) {
	env := map[string]string{
		EnvEndpoint:        "https://env.example.com",
		EnvRegion:          "env-region",
		EnvAccessKeyID:     "ENVKEY",
		EnvSecretAccessKey: "envsecret",
	}
	getenv := func(k string) string { return env[k] }

	s, err := (&Config{}).settings(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if s.Endpoint != "https://env.example.com" || s.Region != "env-region" || s.AccessKeyID != "ENVKEY" || s.SecretAccessKey != "envsecret" {
		t.Errorf("environment not used: %+v", s)
	}

	s, err = (&Config{Endpoint: "https://cfg.example.com", Region: "cfg", AccessKeyID: "CFGKEY", SecretAccessKey: "cfgsecret"}).settings(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if s.Endpoint != "https://cfg.example.com" || s.Region != "cfg" || s.AccessKeyID != "CFGKEY" || s.SecretAccessKey != "cfgsecret" {
		t.Errorf("explicit configuration did not win: %+v", s)
	}

	// An explicit key ID never pairs with a secret from the environment.
	if _, err := (&Config{AccessKeyID: "CFGKEY"}).settings(getenv); err == nil || !strings.Contains(err.Error(), "secretAccessKey") {
		t.Errorf("mixed-source credentials accepted: %v", err)
	}
	delete(env, EnvSecretAccessKey)
	if _, err := (&Config{}).settings(getenv); err == nil || !strings.Contains(err.Error(), "must be set together") {
		t.Errorf("incomplete environment pair accepted: %v", err)
	}
	if _, err := (&Config{AccessKeyID: "K", SecretAccessKey: "S", RequestTimeoutSeconds: -1}).settings(getenv); err == nil {
		t.Error("negative timeout accepted")
	}
}

func TestBucketCheck(t *testing.T) {
	s := server(t)
	for name, wantFailure := range map[string]bool{
		"good-bucket": false,
		"Bad_Bucket":  true,
		"ab":          true,
	} {
		resp, err := s.Check(p.CheckRequest{
			Urn:    bucketURN,
			Inputs: property.NewMap(map[string]property.Value{"name": property.New(name)}),
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := len(resp.Failures) > 0; got != wantFailure {
			t.Errorf("%s: failures %v", name, resp.Failures)
		}
	}

	resp, err := s.Check(p.CheckRequest{Urn: bucketURN, Inputs: property.NewMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Failures) == 0 {
		t.Error("missing name accepted")
	}

	// Unknown names are left to the engine during preview.
	resp, err = s.Check(p.CheckRequest{
		Urn:    bucketURN,
		Inputs: property.NewMap(map[string]property.Value{"name": property.New(property.Computed)}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Failures) != 0 {
		t.Errorf("unknown name rejected: %v", resp.Failures)
	}
}

func TestBucketDiff(t *testing.T) {
	s := server(t)
	state := property.NewMap(map[string]property.Value{
		"name": property.New("one"),
		"arn":  property.New("arn:aws:s3:::one"),
	})
	same, err := s.Diff(p.DiffRequest{ID: "one", Urn: bucketURN, State: state,
		Inputs: property.NewMap(map[string]property.Value{"name": property.New("one")})})
	if err != nil {
		t.Fatal(err)
	}
	if same.HasChanges {
		t.Errorf("unchanged name reported changes: %+v", same)
	}
	renamed, err := s.Diff(p.DiffRequest{ID: "one", Urn: bucketURN, State: state,
		Inputs: property.NewMap(map[string]property.Value{"name": property.New("two")})})
	if err != nil {
		t.Fatal(err)
	}
	if !renamed.HasChanges || renamed.DetailedDiff["name"].Kind != p.UpdateReplace {
		t.Errorf("rename is not a replacement: %+v", renamed)
	}
}

func TestUnconfiguredProviderFailsClosed(t *testing.T) {
	s := server(t)
	_, err := s.Create(p.CreateRequest{
		Urn:        bucketURN,
		Properties: property.NewMap(map[string]property.Value{"name": property.New("good-bucket")}),
	})
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Errorf("create without configuration: %v", err)
	}
}

func TestUnknownConfigurationPreviews(t *testing.T) {
	s := server(t)
	err := s.Configure(p.ConfigureRequest{Args: property.NewMap(map[string]property.Value{
		"endpoint":        property.New(property.Computed),
		"accessKeyId":     property.New("K").WithSecret(true),
		"secretAccessKey": property.New("S").WithSecret(true),
	})})
	if err != nil {
		t.Fatalf("configure with unknown endpoint: %v", err)
	}
	props := property.NewMap(map[string]property.Value{"name": property.New("good-bucket")})
	resp, err := s.Create(p.CreateRequest{Urn: bucketURN, Properties: props, DryRun: true})
	if err != nil {
		t.Fatalf("preview create: %v", err)
	}
	if got := resp.Properties.Get("name"); !got.IsString() || got.AsString() != "good-bucket" {
		t.Errorf("preview name: %v", got)
	}
	if _, err := s.Create(p.CreateRequest{Urn: bucketURN, Properties: props}); err == nil {
		t.Error("create with unknown configuration succeeded")
	}
}

func TestInvalidConfigurationFails(t *testing.T) {
	s := server(t)
	err := s.Configure(p.ConfigureRequest{Args: property.NewMap(map[string]property.Value{
		"endpoint":        property.New("http://127.0.0.1:1"),
		"accessKeyId":     property.New("K"),
		"secretAccessKey": property.New("S"),
	})})
	if err == nil || !strings.Contains(err.Error(), "allowHttp") {
		t.Errorf("plain HTTP without opt-in: %v", err)
	}
}

func TestRequestsCarryThePluginVersion(t *testing.T) {
	agents := make(chan string, 1)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case agents <- r.UserAgent():
		default:
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(gw.Close)
	s := server(t)
	err := s.Configure(p.ConfigureRequest{Args: property.NewMap(map[string]property.Value{
		"endpoint":        property.New(gw.URL),
		"allowHttp":       property.New(true),
		"accessKeyId":     property.New("K").WithSecret(true),
		"secretAccessKey": property.New("S").WithSecret(true),
	})})
	if err != nil {
		t.Fatal(err)
	}
	// The gateway refuses everything; only the request matters.
	_, _ = s.Read(p.ReadRequest{ID: "good-bucket", Urn: bucketURN})
	select {
	case ua := <-agents:
		if !strings.Contains(ua, "pulumi-seaweedfs/0.0.1") {
			t.Errorf("User-Agent %q lacks the plugin version", ua)
		}
	default:
		t.Fatal("no request reached the gateway")
	}
}

// Changing provider configuration must update the provider in place. A
// replacement would make Pulumi replace every resource the provider manages.
func TestConfigChangesNeverReplaceTheProvider(t *testing.T) {
	s := server(t)
	cfg := func(key, secret string, timeout float64, endpoint string) property.Map {
		return property.NewMap(map[string]property.Value{
			"endpoint":              property.New(endpoint),
			"accessKeyId":           property.New(key).WithSecret(true),
			"secretAccessKey":       property.New(secret).WithSecret(true),
			"requestTimeoutSeconds": property.New(timeout),
		})
	}
	old := cfg("K1", "S1", 30, "https://a.example.com")
	for name, news := range map[string]property.Map{
		"credentials": cfg("K2", "S2", 30, "https://a.example.com"),
		"timeout":     cfg("K1", "S1", 45, "https://a.example.com"),
		"endpoint":    cfg("K1", "S1", 30, "https://b.example.com"),
		"removed":     property.NewMap(map[string]property.Value{"endpoint": property.New("https://a.example.com")}),
	} {
		resp, err := s.DiffConfig(p.DiffRequest{Urn: "urn:pulumi:test::test::pulumi:providers:seaweedfs::default", State: old, Inputs: news})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !resp.HasChanges {
			t.Errorf("%s: no changes reported", name)
		}
		for k, d := range resp.DetailedDiff {
			if strings.Contains(string(d.Kind), "replace") {
				t.Errorf("%s: %s would replace the provider (%s)", name, k, d.Kind)
			}
		}
		if resp.DeleteBeforeReplace {
			t.Errorf("%s: deleteBeforeReplace set", name)
		}
	}
}

func TestSchemaSecretsAndTokens(t *testing.T) {
	s := server(t)
	resp, err := s.GetSchema(p.GetSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Config struct {
			Variables map[string]struct {
				Secret bool `json:"secret"`
			} `json:"variables"`
		} `json:"config"`
		Resources map[string]struct {
			InputProperties map[string]struct {
				ReplaceOnChanges bool `json:"replaceOnChanges"`
			} `json:"inputProperties"`
			RequiredInputs []string `json:"requiredInputs"`
		} `json:"resources"`
	}
	if err := json.Unmarshal([]byte(resp.Schema), &schema); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"accessKeyId", "secretAccessKey"} {
		if !schema.Config.Variables[k].Secret {
			t.Errorf("config %s is not secret", k)
		}
	}
	for _, k := range []string{"endpoint", "region", "allowHttp", "requestTimeoutSeconds"} {
		if _, ok := schema.Config.Variables[k]; !ok {
			t.Errorf("config %s missing", k)
		}
	}
	bucket, ok := schema.Resources[bucketToken]
	if !ok {
		t.Fatalf("schema lacks %s", bucketToken)
	}
	if !bucket.InputProperties["name"].ReplaceOnChanges {
		t.Error("Bucket.name does not replace on change")
	}
	if len(bucket.RequiredInputs) != 1 || bucket.RequiredInputs[0] != "name" {
		t.Errorf("Bucket required inputs: %v", bucket.RequiredInputs)
	}
}
