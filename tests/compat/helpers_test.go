package compat

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/moutansos/pulumi-seaweedfs/tests/fixture"
)

func credsOf(out *iam.CreateAccessKeyOutput) fixture.Credentials {
	return fixture.Credentials{
		AccessKeyID:     aws.ToString(out.AccessKey.AccessKeyId),
		SecretAccessKey: aws.ToString(out.AccessKey.SecretAccessKey),
	}
}

func keyIDs(out *iam.ListAccessKeysOutput) []string {
	ids := make([]string, 0, len(out.AccessKeyMetadata))
	for _, k := range out.AccessKeyMetadata {
		ids = append(ids, aws.ToString(k.AccessKeyId))
	}
	return ids
}

func userNames(out *iam.ListUsersOutput) []string {
	names := make([]string, 0, len(out.Users))
	for _, u := range out.Users {
		names = append(names, aws.ToString(u.UserName))
	}
	return names
}

func bucketNames(buckets []s3types.Bucket) []string {
	names := make([]string, 0, len(buckets))
	for _, b := range buckets {
		names = append(names, aws.ToString(b.Name))
	}
	return names
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

func describeGrants(grants []s3types.Grant) string {
	parts := make([]string, 0, len(grants))
	for _, g := range grants {
		who := "?"
		if g.Grantee != nil {
			switch {
			case g.Grantee.URI != nil:
				who = aws.ToString(g.Grantee.URI)
			case g.Grantee.ID != nil:
				who = "id:" + aws.ToString(g.Grantee.ID)
			}
		}
		parts = append(parts, fmt.Sprintf("%s=%s", who, g.Permission))
	}
	return strings.Join(parts, ",")
}

func hasPublicGrant(grants []s3types.Grant) bool {
	for _, g := range grants {
		if g.Grantee != nil && g.Grantee.URI != nil {
			uri := aws.ToString(g.Grantee.URI)
			if strings.HasSuffix(uri, "/AllUsers") || strings.HasSuffix(uri, "/AuthenticatedUsers") {
				return true
			}
		}
	}
	return false
}

// decodePolicy undoes the URL encoding AWS applies to policy documents in IAM
// responses, if present, and reports whether it was present.
func decodePolicy(doc string) (string, bool) {
	if strings.HasPrefix(strings.TrimSpace(doc), "{") {
		return doc, false
	}
	decoded, err := url.QueryUnescape(doc)
	if err != nil {
		return doc, false
	}
	return decoded, true
}

// semanticallyEqual compares two JSON documents ignoring whitespace and object key order.
func semanticallyEqual(a, b string) (bool, string) {
	var va, vb any
	if err := json.Unmarshal([]byte(a), &va); err != nil {
		return false, "first document: " + err.Error()
	}
	if err := json.Unmarshal([]byte(b), &vb); err != nil {
		return false, "second document: " + err.Error()
	}
	if reflect.DeepEqual(va, vb) {
		return true, ""
	}
	ca, _ := json.Marshal(va)
	cb, _ := json.Marshal(vb)
	return false, fmt.Sprintf("sent %s, got %s", ca, cb)
}

// equivalentPolicies additionally treats a scalar and a one-element array as
// equal for Action, NotAction, Resource, NotResource and Statement, and
// ignores the order of actions and resources. This is the normalization the
// provider must apply before diffing a desired policy against a read one.
func equivalentPolicies(a, b string) (bool, string) {
	na, err := normalizePolicy(a)
	if err != nil {
		return false, "first document: " + err.Error()
	}
	nb, err := normalizePolicy(b)
	if err != nil {
		return false, "second document: " + err.Error()
	}
	if na == nb {
		return true, ""
	}
	return false, fmt.Sprintf("sent %s, got %s", na, nb)
}

func normalizePolicy(doc string) (string, error) {
	var v map[string]any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		return "", err
	}
	stmts := v["Statement"]
	if m, ok := stmts.(map[string]any); ok {
		stmts = []any{m}
	}
	list, _ := stmts.([]any)
	for _, s := range list {
		m, ok := s.(map[string]any)
		if !ok {
			continue
		}
		for _, k := range []string{"Action", "NotAction", "Resource", "NotResource"} {
			switch x := m[k].(type) {
			case string:
				m[k] = []any{x}
			case []any:
				slices.SortFunc(x, func(a, b any) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
			}
		}
	}
	v["Statement"] = list
	out, err := json.Marshal(v)
	return string(out), err
}
