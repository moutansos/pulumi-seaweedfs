package client

import (
	"net/url"
	"strings"
	"testing"
)

const examplePolicy = `{
  "Version": "2012-10-17",
  "Statement": [
    {"Effect": "Allow", "Action": ["s3:ListBucket"], "Resource": ["arn:aws:s3:::a"]},
    {"Sid": "Objects", "Effect": "Allow", "Action": ["s3:GetObject", "s3:PutObject"], "Resource": "arn:aws:s3:::a/*",
     "Condition": {"Bool": {"aws:SecureTransport": "true"}}}
  ]
}`

// The gateway's GetUserPolicy form: compact, reordered keys, one-element
// arrays collapsed. Recorded in docs/compatibility.md.
const gatewayForm = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListBucket","Resource":"arn:aws:s3:::a"},` +
	`{"Sid":"Objects","Effect":"Allow","Action":["s3:GetObject","s3:PutObject"],"Resource":"arn:aws:s3:::a/*","Condition":{"Bool":{"aws:SecureTransport":"true"}}}]}`

func TestEquivalentPolicies(t *testing.T) {
	if !EquivalentPolicies(examplePolicy, gatewayForm) {
		t.Error("gateway reformatting reported as a difference")
	}
	if !EquivalentPolicies(examplePolicy, url.QueryEscape(gatewayForm)) {
		t.Error("URL-encoded document not decoded")
	}
	single := `{"Version":"2012-10-17","Statement":{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}}`
	list := `{"Statement":[{"Resource":["arn:aws:s3:::a/*"],"Action":["s3:GetObject"],"Effect":"Allow"}],"Version":"2012-10-17"}`
	if !EquivalentPolicies(single, list) {
		t.Error("single statement vs list of one")
	}
	for name, other := range map[string]string{
		"action added":     strings.Replace(gatewayForm, `"s3:ListBucket"`, `["s3:ListBucket","s3:GetObject"]`, 1),
		"order changed":    strings.Replace(gatewayForm, `["s3:GetObject","s3:PutObject"]`, `["s3:PutObject","s3:GetObject"]`, 1),
		"condition change": strings.Replace(gatewayForm, `"true"`, `"false"`, 1),
		"resource change":  strings.Replace(gatewayForm, `arn:aws:s3:::a/*`, `arn:aws:s3:::b/*`, 1),
	} {
		if EquivalentPolicies(examplePolicy, other) {
			t.Errorf("%s: reported as equivalent", name)
		}
	}
	if EquivalentPolicies("{", "{ ") || !EquivalentPolicies("{", "{") {
		t.Error("unparsable documents compare byte for byte")
	}
}

// The gateway's PolicyDocument struct collapses condition values, always
// writes Version, and omits an empty Sid.
func TestEquivalentToGatewayForms(t *testing.T) {
	for name, tc := range map[string][2]string{
		"condition list of one": {
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListBucket","Resource":"arn:aws:s3:::a","Condition":{"StringLike":{"s3:prefix":["home/"]}}}]}`,
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListBucket","Resource":"arn:aws:s3:::a","Condition":{"StringLike":{"s3:prefix":"home/"}}}]}`,
		},
		"missing version": {
			`{"Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}]}`,
			`{"Version":"","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}]}`,
		},
		"null sid": {
			`{"Version":"2012-10-17","Statement":[{"Sid":null,"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}]}`,
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}]}`,
		},
		"null version": {
			`{"Version":null,"Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}]}`,
			`{"Version":"","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}]}`,
		},
		"empty condition": {
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*","Condition":{}}]}`,
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}]}`,
		},
		"empty sid": {
			`{"Version":"2012-10-17","Statement":[{"Sid":"","Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}]}`,
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}]}`,
		},
	} {
		if !EquivalentPolicies(tc[0], tc[1]) {
			t.Errorf("%s: reported as drift", name)
		}
	}
	// Multi-valued conditions keep their order and content.
	a := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListBucket","Resource":"arn:aws:s3:::a","Condition":{"StringLike":{"s3:prefix":["a/","b/"]}}}]}`
	if EquivalentPolicies(a, strings.Replace(a, `["a/","b/"]`, `["b/","a/"]`, 1)) || EquivalentPolicies(a, strings.Replace(a, `["a/","b/"]`, `"a/"`, 1)) {
		t.Error("different condition values reported as equivalent")
	}
}

func TestNormalizePolicyIsStable(t *testing.T) {
	n, err := NormalizePolicy(examplePolicy)
	if err != nil {
		t.Fatal(err)
	}
	again, err := NormalizePolicy(n)
	if err != nil || again != n {
		t.Fatalf("not idempotent:\n%s\n%s", n, again)
	}
	if strings.Contains(n, "\\u0026") || strings.Contains(n, " ") {
		t.Errorf("not compact or escapes HTML: %s", n)
	}
	if _, err := NormalizePolicy(`{"a":1} {"b":2}`); err == nil {
		t.Error("trailing data accepted")
	}
}

func TestValidatePolicy(t *testing.T) {
	if r := ValidatePolicy(examplePolicy); len(r.Errors) != 0 || len(r.Warnings) != 0 {
		t.Fatalf("example: %+v", r)
	}
	errs := map[string]string{
		"no version":        `{"Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}]}`,
		"top-level id":      `{"Version":"2012-10-17","Id":"x","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}]}`,
		"unknown field":     `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*","Extra":1}]}`,
		"uppercase prefix":  `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["S3:GetObject","s3:PutObject"],"Resource":"*"}]}`,
		"two colons":        `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:Get:Object","Resource":"*"}]}`,
		"bool condition":    `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*","Condition":{"Bool":{"aws:SecureTransport":true}}}]}`,
		"condition not map": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*","Condition":{"Bool":"x"}}]}`,
		"empty bucket":      `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::/x"}]}`,
		"no bucket":         `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::"}]}`,
		"null version":      `{"Version":null,"Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}]}`,
		"number version":    `{"Version":1,"Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}]}`,
		"not json":          `{`,
		"not object":        `[]`,
		"no statement":      `{"Version":"2012-10-17"}`,
		"empty":             `{"Version":"2012-10-17","Statement":[]}`,
		"deny":              `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"s3:*","Resource":"*"}]}`,
		"not action":        `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","NotAction":"s3:PutObject","Resource":"*"}]}`,
		"principal":         `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"*"}]}`,
		"iam action":        `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject","iam:CreateUser"],"Resource":"*"}]}`,
		"no action":         `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Resource":"*"}]}`,
		"no resource":       `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject"}]}`,
		"other resource":    `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:sqs:::q"}]}`,
		"number action":     `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":[1],"Resource":"*"}]}`,
	}
	for name, doc := range errs {
		// Exactly one error, so a fixture cannot pass for an unrelated reason.
		if r := ValidatePolicy(doc); len(r.Errors) != 1 {
			t.Errorf("%s: got errors %q; want one", name, r.Errors)
		}
	}
	for _, doc := range []string{
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`,
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:*"],"Resource":["arn:aws:s3:::*"]}]}`,
	} {
		r := ValidatePolicy(doc)
		if len(r.Errors) != 0 || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "administrator") {
			t.Errorf("%s: %+v", doc, r)
		}
	}
}
