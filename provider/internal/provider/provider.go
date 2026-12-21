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
	// LogoURL is the package icon, at a fixed commit because SDK generation
	// downloads it.
	LogoURL = "https://raw.githubusercontent.com/moutansos/pulumi-seaweedfs/072bdd5a845e285e5054435df5893a9b232fcc25/docs/images/logo.png"
	// JavaSDKVersion is the com.pulumi:pulumi version the Java SDK builds
	// against, matching the pinned Java language host.
	JavaSDKVersion = "1.40.7"
	// GoImportPath is the import path of the generated Go SDK.
	GoImportPath = "github.com/moutansos/pulumi-seaweedfs/sdk/go/seaweedfs"
	// NodePackage, PythonPackage, DotnetNamespace, and JavaPackage name the
	// SDK packages. They avoid the pulumi and com.pulumi namespaces, which
	// belong to Pulumi.
	NodePackage     = "@moutansos/pulumi-seaweedfs"
	PythonPackage   = "pulumi_seaweedfs"
	DotnetNamespace = "Moutansos"
	JavaPackage     = "io.github.moutansos"
)

// languages is the schema's per-language SDK settings.
func languages() map[string]any {
	return map[string]any{
		"go": map[string]any{
			"generateResourceContainerTypes": true,
			"respectSchemaVersion":           true,
		},
		"nodejs": map[string]any{
			"packageName":          NodePackage,
			"respectSchemaVersion": true,
			// Exact build tool versions, so building the SDK is repeatable.
			"typescriptVersion": "5.9.3",
			"devDependencies":   map[string]any{"@types/node": "22.20.8"},
		},
		"python": map[string]any{
			"packageName":          PythonPackage,
			"respectSchemaVersion": true,
			"pyproject":            map[string]any{"enabled": true},
		},
		"csharp": map[string]any{
			"rootNamespace":        DotnetNamespace,
			"respectSchemaVersion": true,
		},
		"java": map[string]any{
			"basePackage":  JavaPackage,
			"buildFiles":   "gradle",
			"dependencies": map[string]any{"com.pulumi:pulumi": JavaSDKVersion},
		},
	}
}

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
		WithLicense("MIT").
		WithLogoURL(LogoURL).
		WithPluginDownloadURL(PluginDownloadURL).
		WithLanguageMap(languages()).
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
