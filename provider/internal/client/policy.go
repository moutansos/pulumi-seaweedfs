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
// with object keys sorted, a single statement as an array, and every value
// that may be a string or a list (statement list fields and condition values)
// as a list. As in the gateway's stored form, a missing or null Version is
// empty, and a null or empty Sid and an empty Condition are dropped. Array
// order is significant and kept. URL-encoded documents, as AWS returns them,
// are decoded first.
func NormalizePolicy(doc string) (string, error) {
	v, err := parsePolicy(doc)
	if err != nil {
		return "", err
	}
	if m, ok := v.(map[string]any); ok {
		// The gateway always returns Version, empty when it was missing.
		if ver := m["Version"]; ver == nil || ver == "" {
			m["Version"] = ""
		}
		if st, ok := m["Statement"]; ok {
			stmts := asList(st)
			for _, s := range stmts {
				sm, ok := s.(map[string]any)
				if !ok {
					continue
				}
				for _, k := range listKeys {
					if x, ok := sm[k]; ok {
						sm[k] = asList(x)
					}
				}
				if sid, ok := sm["Sid"]; ok && (sid == nil || sid == "") {
					delete(sm, "Sid")
				}
				if cond, ok := sm["Condition"].(map[string]any); ok && len(cond) == 0 {
					delete(sm, "Condition")
				}
				if cond, ok := sm["Condition"].(map[string]any); ok {
					for _, op := range cond {
						if keys, ok := op.(map[string]any); ok {
							for k, x := range keys {
								keys[k] = asList(x)
							}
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
// and NotAction, and silently skips non-S3 actions and resources and drops
// fields it does not model, so those are reported as errors rather than left
// to do nothing or to show up as drift. Unknown S3 action names are left to
// the gateway, which rejects them.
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
	switch ver, ok := m["Version"]; {
	case !ok:
		r.Errors = append(r.Errors, `policy needs "Version": "2012-10-17"`)
	case !isString(ver):
		r.Errors = append(r.Errors, `policy Version must be a string such as "2012-10-17"`)
	case ver != "2012-10-17":
		r.Warnings = append(r.Warnings, fmt.Sprintf("policy Version %v is unusual; use \"2012-10-17\"", ver))
	}
	for k := range m {
		if k != "Version" && k != "Statement" {
			r.Errors = append(r.Errors, fmt.Sprintf("top-level field %q is not supported; SeaweedFS drops it", k))
		}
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
		for k := range sm {
			switch k {
			case "Sid", "Effect", "Action", "Resource", "Condition":
			case "NotAction", "NotResource", "Principal", "NotPrincipal":
				r.Errors = append(r.Errors, fmt.Sprintf("%s: %s is not supported in SeaweedFS user policies", where, k))
			default:
				r.Errors = append(r.Errors, fmt.Sprintf("%s: field %q is not supported; SeaweedFS drops it", where, k))
			}
		}
		if cond, ok := sm["Condition"]; ok {
			if msg := conditionProblem(cond); msg != "" {
				r.Errors = append(r.Errors, fmt.Sprintf("%s: %s", where, msg))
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
			// The gateway matches the prefix exactly: "S3:GetObject" is ignored.
			if parts := strings.Split(a, ":"); len(parts) != 2 || parts[0] != "s3" || parts[1] == "" {
				r.Errors = append(r.Errors, fmt.Sprintf("%s: action %q is not an S3 action like s3:GetObject; SeaweedFS ignores it", where, a))
			}
			if a == "s3:*" {
				allActions = true
			}
		}
		allResources := false
		for _, res := range resources {
			if res == "*" || res == "arn:aws:s3:::*" {
				allResources = true
				continue
			}
			path, isARN := strings.CutPrefix(res, "arn:aws:s3:::")
			if !isARN || strings.Contains(path, ":") || path == "" || strings.HasPrefix(path, "/") {
				r.Errors = append(r.Errors, fmt.Sprintf("%s: resource %q is not an S3 ARN like arn:aws:s3:::bucket/*; SeaweedFS ignores it", where, res))
			}
		}
		if allActions && allResources {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s grants s3:* on every resource, which makes the user a SeaweedFS administrator, including IAM: it can create users and keys", where))
		}
	}
	return r
}

func isString(v any) bool {
	_, ok := v.(string)
	return ok
}

// conditionProblem checks the shape the gateway accepts: operators mapping
// condition keys to a string or a list of strings.
func conditionProblem(v any) string {
	ops, ok := v.(map[string]any)
	if !ok {
		return "Condition must be an object of operators"
	}
	for op, keys := range ops {
		km, ok := keys.(map[string]any)
		if !ok {
			return fmt.Sprintf("Condition operator %q must map condition keys to values", op)
		}
		for k, x := range km {
			if _, err := stringList(x); err != nil || x == nil {
				return fmt.Sprintf("Condition %s %q must be a string or a list of strings; write true as \"true\"", op, k)
			}
		}
	}
	return ""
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
