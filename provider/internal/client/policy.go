package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// listKeys may hold a string or an array of strings. The gateway returns a
// one-element array as a plain string, so both forms must compare equal.
var listKeys = []string{"Action", "NotAction", "Resource", "NotResource"}

// NormalizePolicy returns a canonical form of a policy document: compact,
// with object keys sorted, a single statement as an array, and the list
// fields of each statement as arrays. Array order is significant and kept.
// URL-encoded documents, as AWS returns them, are decoded first.
func NormalizePolicy(doc string) (string, error) {
	v, err := parsePolicy(doc)
	if err != nil {
		return "", err
	}
	if m, ok := v.(map[string]any); ok {
		if st, ok := m["Statement"]; ok {
			stmts := asList(st)
			for _, s := range stmts {
				if sm, ok := s.(map[string]any); ok {
					for _, k := range listKeys {
						if x, ok := sm[k]; ok {
							sm[k] = asList(x)
						}
					}
				}
			}
			m["Statement"] = stmts
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

// EquivalentPolicies reports whether two documents normalize to the same form.
// Documents that do not parse are equivalent only when byte-for-byte equal.
func EquivalentPolicies(a, b string) bool {
	na, errA := NormalizePolicy(a)
	nb, errB := NormalizePolicy(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return na == nb
}

func parsePolicy(doc string) (any, error) {
	trimmed := strings.TrimSpace(doc)
	if strings.HasPrefix(trimmed, "%7B") || strings.HasPrefix(trimmed, "%7b") {
		if decoded, err := url.QueryUnescape(trimmed); err == nil {
			trimmed = decoded
		}
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("policy is not valid JSON: %w", err)
	}
	if dec.More() {
		return nil, errors.New("policy is not valid JSON: trailing data after the document")
	}
	return v, nil
}

func asList(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return []any{v}
}

// PolicyIssues are the results of ValidatePolicy.
type PolicyIssues struct {
	// Errors make the gateway reject the document, or silently ignore part of
	// it.
	Errors []string
	// Warnings are accepted but probably unintended.
	Warnings []string
}

// ValidatePolicy checks a document against what the gateway accepts:
// statements that allow S3 actions on S3 resources. The gateway rejects Deny
// and NotAction, and silently skips non-S3 actions and resources, so those are
// reported as errors rather than left to do nothing.
func ValidatePolicy(doc string) PolicyIssues {
	var r PolicyIssues
	v, err := parsePolicy(doc)
	if err != nil {
		r.Errors = append(r.Errors, err.Error())
		return r
	}
	m, ok := v.(map[string]any)
	if !ok {
		r.Errors = append(r.Errors, "policy must be a JSON object")
		return r
	}
	if ver, ok := m["Version"]; ok && ver != "2012-10-17" {
		r.Warnings = append(r.Warnings, fmt.Sprintf("policy Version %v is unusual; use \"2012-10-17\"", ver))
	}
	st, ok := m["Statement"]
	if !ok {
		r.Errors = append(r.Errors, "policy needs a Statement")
		return r
	}
	stmts := asList(st)
	if len(stmts) == 0 {
		r.Errors = append(r.Errors, "policy needs at least one statement")
	}
	for i, s := range stmts {
		sm, ok := s.(map[string]any)
		if !ok {
			r.Errors = append(r.Errors, fmt.Sprintf("statement %d must be an object", i))
			continue
		}
		where := fmt.Sprintf("statement %d", i)
		if sid, ok := sm["Sid"].(string); ok && sid != "" {
			where = fmt.Sprintf("statement %q", sid)
		}
		if eff := sm["Effect"]; eff != "Allow" {
			r.Errors = append(r.Errors, fmt.Sprintf("%s: Effect must be \"Allow\"; SeaweedFS does not support %v", where, eff))
		}
		for _, k := range []string{"NotAction", "NotResource", "Principal", "NotPrincipal"} {
			if _, ok := sm[k]; ok {
				r.Errors = append(r.Errors, fmt.Sprintf("%s: %s is not supported in SeaweedFS user policies", where, k))
			}
		}
		actions, aerr := stringList(sm["Action"])
		if aerr != nil || len(actions) == 0 {
			r.Errors = append(r.Errors, fmt.Sprintf("%s: Action must be a non-empty string or list of strings", where))
		}
		resources, rerr := stringList(sm["Resource"])
		if rerr != nil || len(resources) == 0 {
			r.Errors = append(r.Errors, fmt.Sprintf("%s: Resource must be a non-empty string or list of strings", where))
		}
		allActions := false
		for _, a := range actions {
			if !strings.HasPrefix(strings.ToLower(a), "s3:") {
				r.Errors = append(r.Errors, fmt.Sprintf("%s: action %q is not an S3 action; SeaweedFS ignores it", where, a))
			}
			if strings.EqualFold(a, "s3:*") {
				allActions = true
			}
		}
		allResources := false
		for _, res := range resources {
			if res == "*" || res == "arn:aws:s3:::*" {
				allResources = true
				continue
			}
			if !strings.HasPrefix(res, "arn:aws:s3:::") || len(strings.Split(res, ":")) != 6 {
				r.Errors = append(r.Errors, fmt.Sprintf("%s: resource %q is not an S3 ARN like arn:aws:s3:::bucket/*; SeaweedFS ignores it", where, res))
			}
		}
		if allActions && allResources {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s grants s3:* on every resource, which makes the user a SeaweedFS administrator, including IAM: it can create users and keys", where))
		}
	}
	return r
}

func stringList(v any) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	var out []string
	for _, x := range asList(v) {
		s, ok := x.(string)
		if !ok {
			return nil, errors.New("not a string")
		}
		out = append(out, s)
	}
	return out, nil
}
