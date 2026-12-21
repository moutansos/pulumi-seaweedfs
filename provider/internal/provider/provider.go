// Package provider implements the seaweedfs Pulumi provider.
package provider

import (
	"context"

	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/infer"
	"github.com/pulumi/pulumi/sdk/v3/go/common/tokens"
)

const (
	// Name is the Pulumi package name.
	Name = "seaweedfs"
	// Repository is the provider's source repository.
	Repository = "https://github.com/moutansos/pulumi-seaweedfs"
	// PluginDownloadURL is where the Pulumi CLI fetches plugin releases.
	PluginDownloadURL = "github://api.github.com/moutansos/pulumi-seaweedfs"
	// GoImportPath is the import path of the generated Go SDK.
	GoImportPath = "github.com/moutansos/pulumi-seaweedfs/sdk/go/seaweedfs"
)

// New returns the provider.
func New() (p.Provider, error) {
	prov, err := infer.NewProviderBuilder().
		WithDisplayName("SeaweedFS").
		WithDescription("Manage buckets, users, inline policies, and access keys on an existing SeaweedFS S3 gateway.").
		WithKeywords("seaweedfs", "s3", "object storage", "category/infrastructure", "kind/native").
		WithHomepage(Repository).
		WithRepository(Repository).
		WithPublisher("moutansos").
		WithNamespace("moutansos").
		WithPluginDownloadURL(PluginDownloadURL).
		WithGoImportPath(GoImportPath).
		WithConfig(infer.Config(&Config{})).
		WithResources(
			infer.Resource(&Bucket{}),
			infer.Resource(&User{}),
			infer.Resource(&UserPolicy{}),
			infer.Resource(&AccessKey{}),
		).
		WithModuleMap(map[tokens.ModuleName]tokens.ModuleName{
			"provider": "index",
		}).
		Build()
	if err != nil {
		return p.Provider{}, err
	}
	configure := prov.Configure
	prov.Configure = func(ctx context.Context, req p.ConfigureRequest) error {
		if req.Args.HasComputed() {
			// During preview, configuration can depend on outputs that are not
			// known yet. The provider stays unconfigured; previews skip remote
			// checks and every other operation fails closed.
			return nil
		}
		return configure(ctx, req)
	}
	diffConfig := prov.DiffConfig
	prov.DiffConfig = func(ctx context.Context, req p.DiffRequest) (p.DiffResponse, error) {
		resp, err := diffConfig(ctx, req)
		return inPlace(resp), err
	}
	return prov, nil
}

// inPlace turns provider replacements into in-place updates. infer replaces
// the provider on any configuration change, and Pulumi then replaces every
// resource the provider manages. Rotating credentials or changing a timeout
// must not recreate buckets or keys. Pointing a provider at another gateway is
// not a migration either; it needs imports or state moves.
func inPlace(resp p.DiffResponse) p.DiffResponse {
	resp.DeleteBeforeReplace = false
	for k, d := range resp.DetailedDiff {
		switch d.Kind {
		case p.AddReplace:
			d.Kind = p.Add
		case p.DeleteReplace:
			d.Kind = p.Delete
		case p.UpdateReplace:
			d.Kind = p.Update
		}
		resp.DetailedDiff[k] = d
	}
	return resp
}
