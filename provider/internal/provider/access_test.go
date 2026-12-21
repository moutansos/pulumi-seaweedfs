package provider

import (
	"encoding/json"
	"strings"
	"testing"

	p "github.com/pulumi/pulumi-go-provider"
	presource "github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/property"

	"github.com/moutansos/pulumi-seaweedfs/provider/internal/client"
)

const (
	userURN   = presource.URN("urn:pulumi:test::test::seaweedfs:index:User::u")
	policyURN = presource.URN("urn:pulumi:test::test::seaweedfs:index:UserPolicy::p")
	keyURN    = presource.URN("urn:pulumi:test::test::seaweedfs:index:AccessKey::k")
)

func strMap(kv ...string) property.Map {
	m := map[string]property.Value{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = property.New(kv[i+1])
	}
	return property.NewMap(m)
}

func TestCompoundIDs(t *testing.T) {
	user, name, err := splitID(joinID("a+b=c,d.e@f-g_h", "pol.1"), "policyName", client.ValidateUserName, client.ValidatePolicyName)
	if err != nil || user != "a+b=c,d.e@f-g_h" || name != "pol.1" {
		t.Fatalf("round trip: %q %q %v", user, name, err)
	}
	for _, id := range []string{"", "alice", "alice/", "/pol", "alice/pol/x", "al ice/pol", "alice/p ol"} {
		if _, _, err := splitID(id, "policyName", client.ValidateUserName, client.ValidatePolicyName); err == nil {
			t.Errorf("%q accepted", id)
		}
	}
	if _, _, err := splitID("alice/AKIA/x", "accessKeyId", client.ValidateUserName, client.ValidateAccessKeyID); err == nil {
		t.Error("key ID with a separator accepted")
	}
}

func TestUserCheck(t *testing.T) {
	s := server(t)
	for name, bad := range map[string]bool{"alice": false, "a/b": true, "a/../b": true, strings.Repeat("u", 65): true} {
		resp, err := s.Check(p.CheckRequest{Urn: userURN, Inputs: strMap("name", name)})
		if err != nil {
			t.Fatal(err)
		}
		if (len(resp.Failures) > 0) != bad {
			t.Errorf("%q: failures %v", name, resp.Failures)
		}
	}
}

func TestUserPolicyCheck(t *testing.T) {
	s := server(t)
	good := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}]}`
	resp, err := s.Check(p.CheckRequest{Urn: policyURN, Inputs: strMap("userName", "alice", "name", "read", "policy", good)})
	if err != nil || len(resp.Failures) != 0 {
		t.Fatalf("valid policy: %v %v", resp.Failures, err)
	}
	resp, err = s.Check(p.CheckRequest{Urn: policyURN, Inputs: strMap("userName", "a/b", "name", "x y",
		"policy", `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"s3:*","Resource":"*"}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	props := map[string]bool{}
	for _, f := range resp.Failures {
		props[f.Property] = true
	}
	if !props["userName"] || !props["name"] || !props["policy"] {
		t.Errorf("failures: %v", resp.Failures)
	}
}

func TestUserPolicyDiff(t *testing.T) {
	s := server(t)
	state := strMap("userName", "alice", "name", "read",
		"policy", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject"],"Resource":["arn:aws:s3:::a/*"]}]}`)
	diff := func(inputs property.Map) p.DiffResponse {
		t.Helper()
		resp, err := s.Diff(p.DiffRequest{ID: "alice/read", Urn: policyURN, State: state, Inputs: inputs})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	reformatted := `{ "Statement": { "Resource": "arn:aws:s3:::a/*", "Action": "s3:GetObject", "Effect": "Allow" }, "Version": "2012-10-17" }`
	if d := diff(strMap("userName", "alice", "name", "read", "policy", reformatted)); d.HasChanges {
		t.Errorf("equivalent document reported as a change: %+v", d)
	}
	changed := strings.Replace(reformatted, "s3:GetObject", "s3:PutObject", 1)
	d := diff(strMap("userName", "alice", "name", "read", "policy", changed))
	if !d.HasChanges || d.DetailedDiff["policy"].Kind != p.Update {
		t.Errorf("policy change is not an in-place update: %+v", d)
	}
	d = diff(strMap("userName", "bob", "name", "read", "policy", reformatted))
	if d.DetailedDiff["userName"].Kind != p.UpdateReplace {
		t.Errorf("user change is not a replacement: %+v", d)
	}
	d = diff(strMap("userName", "alice", "name", "write", "policy", reformatted))
	if d.DetailedDiff["name"].Kind != p.UpdateReplace {
		t.Errorf("name change is not a replacement: %+v", d)
	}
}

func TestAccessKeyDiff(t *testing.T) {
	s := server(t)
	state := property.NewMap(map[string]property.Value{
		"userName":        property.New("alice"),
		"accessKeyId":     property.New("AKIAAAAAAAAAAAAAAAAA"),
		"secretAccessKey": property.New("s").WithSecret(true),
		"status":          property.New("Active"),
	})
	diff := func(inputs property.Map) p.DiffResponse {
		t.Helper()
		resp, err := s.Diff(p.DiffRequest{ID: "alice/AKIAAAAAAAAAAAAAAAAA", Urn: keyURN, State: state, Inputs: inputs})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if d := diff(strMap("userName", "alice")); d.HasChanges {
		t.Errorf("unchanged inputs would rotate the key: %+v", d)
	}
	for name, in := range map[string]property.Map{
		"rotationId set": strMap("userName", "alice", "rotationId", "2"),
		"user changed":   strMap("userName", "bob"),
	} {
		d := diff(in)
		replaced := false
		for _, pd := range d.DetailedDiff {
			replaced = replaced || strings.Contains(string(pd.Kind), "replace")
		}
		if !replaced {
			t.Errorf("%s: not a replacement: %+v", name, d)
		}
	}
}

// Preview must never mint a key, so it must not need a configured provider.
func TestAccessKeyPreviewMintsNothing(t *testing.T) {
	s := server(t)
	resp, err := s.Create(p.CreateRequest{Urn: keyURN, Properties: strMap("userName", "alice"), DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if v := resp.Properties.Get("secretAccessKey"); v.IsString() && v.AsString() != "" {
		t.Errorf("preview produced a secret")
	}
}

func TestAccessSchema(t *testing.T) {
	s := server(t)
	resp, err := s.GetSchema(p.GetSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	type prop struct {
		Secret           bool `json:"secret"`
		ReplaceOnChanges bool `json:"replaceOnChanges"`
	}
	var schema struct {
		Resources map[string]struct {
			Properties      map[string]prop `json:"properties"`
			InputProperties map[string]prop `json:"inputProperties"`
			Required        []string        `json:"required"`
			RequiredInputs  []string        `json:"requiredInputs"`
		} `json:"resources"`
	}
	if err := json.Unmarshal([]byte(resp.Schema), &schema); err != nil {
		t.Fatal(err)
	}
	key := schema.Resources[accessKeyToken]
	if !key.Properties["secretAccessKey"].Secret {
		t.Error("AccessKey.secretAccessKey is not secret")
	}
	for _, r := range key.Required {
		if r == "secretAccessKey" {
			t.Error("secretAccessKey must be optional: imported keys have none")
		}
	}
	for tok, inputs := range map[string][]string{
		userToken:       {"name"},
		userPolicyToken: {"userName", "name"},
		accessKeyToken:  {"userName", "rotationId"},
	} {
		for _, in := range inputs {
			if !schema.Resources[tok].InputProperties[in].ReplaceOnChanges {
				t.Errorf("%s.%s does not replace on change", tok, in)
			}
		}
	}
	if schema.Resources[userPolicyToken].InputProperties["policy"].ReplaceOnChanges {
		t.Error("UserPolicy.policy must update in place")
	}
}
