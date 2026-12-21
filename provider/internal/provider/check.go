package provider

import (
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// checkString validates a string input when it is known. Unknown values are
// left for the engine to resolve.
func checkString(inputs property.Map, key string, valid func(string) error) []p.CheckFailure {
	v, ok := inputs.GetOk(key)
	if !ok || !v.IsString() {
		return nil
	}
	if err := valid(v.AsString()); err != nil {
		return []p.CheckFailure{{Property: key, Reason: err.Error()}}
	}
	return nil
}
