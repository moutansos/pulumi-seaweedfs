# Native SeaweedFS provider: implementation plan

## Release goal

A developer can install a versioned package, point it at an existing SeaweedFS S3
gateway, and provision a private bucket with a dedicated user, inline policy, and
access key. A second `pulumi up` makes no changes. Refresh preserves the secret,
and destroy refuses to empty a bucket. Demonstrate this workflow in every
[Pulumi language](https://www.pulumi.com/docs/iac/languages-sdks/).

Start with the four resources below. Cluster installation, object uploads, and
management of the credentials used to bootstrap the provider are outside the first
release. Consider lifecycle rules, versioning, quotas, bucket policies, groups, and
service accounts after the core workflow passes the release tests.

## Architecture

Use the [Pulumi Go Provider SDK](https://www.pulumi.com/docs/iac/guides/building-extending/packages/pulumi-go-provider-sdk/)
and its `infer` package. Build `pulumi-resource-seaweedfs` as a standalone executable.
Keep the full resource lifecycle in Go, with no Terraform runtime or bridge dependency.
Use AWS SDK for Go v2 clients for the compatible S3 and IAM APIs. Isolate any verified
SeaweedFS differences in a small client layer so all languages see the same behavior.

Proposed repository layout:

| Path | Responsibility |
| --- | --- |
| `provider/cmd/pulumi-resource-seaweedfs/` | Plugin entry point and build version |
| `provider/internal/client/` | Endpoint configuration, S3 and IAM calls, error classification and retries |
| `provider/internal/provider/` | Provider configuration, resource types, lifecycle methods and schema annotations |
| `schema.json` | Generated public API, checked into version control for compatibility review |
| `sdk/` | Generated language SDKs and packaging metadata, maintained here for consumers |
| `examples/` | One runnable project per language, each with installation and cleanup instructions |
| `tests/` | Disposable SeaweedFS fixture, Pulumi CLI tests and cross-language assertions |
| `docs/` | Configuration, resource reference, compatibility matrix, imports, rotation and upgrades |

### Provider configuration

- Require an explicit `endpoint`. Default the signing region to `us-east-1` and use
  path-style S3 requests. Point IAM at the same gateway by default; allow an explicit
  `iamEndpoint` for separate listeners. Configure and test signing for both services.
- Accept `accessKeyId` and `secretAccessKey` through secret Pulumi configuration or
  `SEAWEEDFS_ACCESS_KEY_ID` and `SEAWEEDFS_SECRET_ACCESS_KEY`. Explicit arguments take
  precedence. Reject incomplete credential pairs. Support `SEAWEEDFS_ENDPOINT` and
  `SEAWEEDFS_REGION` as configuration defaults. Document required API permissions.
- Scope clients to each provider instance. Disable implicit cloud credential discovery,
  metadata lookups, and endpoint fallback. Test two explicit providers in one stack.
  Reject embedded URL credentials and require TLS verification for HTTPS. Permit HTTP
  only with an explicit opt-in for isolated development environments.
- Propagate cancellation and set bounded timeouts. Retry transient, idempotent requests
  with backoff. Avoid retrying key creation when a timeout leaves the result unknown.
  Redact secrets from diagnostics, logs, examples, test reports, and release artifacts.

## Initial resource contracts

These are proposed public tokens. Confirm the names in each generated SDK before the
first release. Document each import format and test round trips with real resources.

| Pulumi token | Inputs | Physical ID / import | Lifecycle |
| --- | --- | --- | --- |
| `seaweedfs:index:Bucket` | `name` | Bucket name | Create private, replace on rename, refuse deletion when nonempty. |
| `seaweedfs:index:User` | `name` | User name | Replace on rename. Refuse to remove credentials or policies owned outside this resource. |
| `seaweedfs:index:UserPolicy` | `userName`, `name`, `policy` | User name and policy name | Update policy in place. Replace on identity changes. Validate JSON and normalize insignificant whitespace and object key order. |
| `seaweedfs:index:AccessKey` | `userName`, optional `rotationId` | User name and access key ID | Create a key, return `accessKeyId` and secret `secretAccessKey`, replace on user or rotation change, revoke only the tracked key on delete. |

Use a documented, reversible encoding for compound IDs, including names that contain
delimiters. Keep secrets out of IDs. For each resource:

1. Validate inputs and calculate diffs locally. Preserve unknown values during preview.
   Preview must never mutate the gateway or mint credentials.
2. Report name conflicts with import instructions. Never silently adopt an existing
   bucket or overwrite an unmanaged inline policy on create. Document any API limits
   on atomic creation and test the conflict path.
3. Read remote state on refresh. Distinguish missing resources from access denied,
   network errors, and unsupported operations. Only confirmed absence removes state.
   Make deletion of an already absent resource succeed.
4. Ensure dependency ordering through resource outputs. In examples, derive the policy
   from the bucket and user, and create the key after the policy. Document Pulumi's
   `protect` option for persistent buckets.

### Credential lifecycle

Treat key creation as a one-time secret exchange. Mark the secret output in the schema
and verify it remains encrypted in state and downstream outputs. During refresh, retain
the prior secret only if the remote key ID still matches. Imported keys have no
recoverable secret: omit that output and document how to replace the key. Never rotate
as a side effect of import, refresh, or an unchanged update.

Test create-before-delete replacement against the server's key limits. Document a
two-step rotation using two named key resources for consumers that need a transition
period. If key creation succeeds remotely but the response is lost, report the user
and recovery procedure without creating a second key or deleting an unknown key.

## Language and distribution matrix

Generate typed SDKs from the same versioned schema using pinned Pulumi tooling.
Keep generated source in this repository or in release artifacts. Consumers should
only need their normal package dependency and access to the plugin download URL.
Verify package namespace ownership before documenting final install commands.

| Consumer | Distribution | Verification |
| --- | --- | --- |
| Go | Tagged Go module under `sdk/` | Build a separate consumer using the module tag and no local `replace`. |
| TypeScript | npm package with declarations | Type-check a strict project and execute the example. |
| JavaScript | Same npm package | Run a plain JavaScript example without a TypeScript build step. |
| Python | PyPI wheel and source distribution | Install in a fresh virtual environment and run the example. |
| .NET | NuGet package | Build and run a C# example; include an F# compilation check for the shared assembly. |
| Java | Maven Central artifact | Build and run a Java example with the generated JVM SDK. |
| Pulumi YAML | Schema tokens and plugin metadata | Run a YAML stack with an explicit provider version and download URL. |
| Pulumi HCL | Native Pulumi provider source and version | Use `pulumi/seaweedfs` with an exact version. Verify `pulumi install` resolves the native plugin and commit the generated HCL descriptor with the example. |

YAML and HCL use the provider schema directly. Follow the
[HCL native provider rules](https://www.pulumi.com/docs/iac/languages-sdks/hcl/hcl-language-reference/#required-providers)
and test discovery from a clean cache before claiming support. Record minimum CLI,
language runtime, and SDK versions for each example. Include configuration, imports,
secret handling, and cleanup in the documentation for every language.

## Implementation order and acceptance tests

### 1. Verify the API before designing around it

- [x] Start a pinned public SeaweedFS container with temporary storage, random local
  ports, and randomly generated credentials. Block access to external services from
  the test clients. Tear down the fixture on failure as well as success.
- [x] Exercise each required S3 and IAM operation directly. Verify that a new key can
  write, read, list, perform multipart uploads, and delete objects in the intended
  bucket, while access to a second private bucket and IAM administration is denied.
- [x] Check IAM write configuration and `CreateAccessKey` explicitly. Record the exact
  server version, required flags, error codes, and known limitations in the compatibility
  matrix. If a capability fails, reproduce it against a second pinned release and
  resolve or document the blocker before expanding the provider.

### 2. Prove one complete resource

- [x] Scaffold the plugin and provider configuration. Start with `Bucket`. Generate
  the schema and a Go SDK, and exercise the same resource from Go and YAML.
- [x] Test preview, create, no-op update, refresh, import, rename, out-of-band deletion,
  permission errors, and safe destroy. Confirm a failed destroy leaves existing objects
  and the bucket intact. Never add automatic recursive deletion to the test cleanup.
- [x] Verify SDK generation produces a clean diff when repeated with pinned tools.
  Review token names, secret annotations, and replacement behavior before adding IAM.

### 3. Complete the access workflow

- [x] Implement `User`, `UserPolicy`, and `AccessKey` in dependency order. Add unit
  tests for validation, policy normalization, import IDs, diff logic, and redaction.
- [x] Run real Pulumi lifecycle tests against the container. Include policy drift,
  missing and revoked keys, failed rotation, ambiguous responses, concurrent stacks,
  and credential isolation. Confirm an unchanged update preserves the key ID.
- [x] Use synthetic secret markers to check normal state exports, preview output,
  diagnostics, and CI logs for unintended plaintext. Never publish test state.

### 4. Verify every language and ship a release candidate

- [x] Generate and build all five SDK families. Test the same four-resource example
  in every row of the matrix against isolated fixtures. Require a clean second preview,
  successful refresh, correct access boundaries, and clean destroy after removing only
  the test objects the example created.
- [x] Run formatting, Go unit and race tests, schema compatibility checks, codegen
  drift checks, integration tests, and language builds in CI. Keep publishing credentials
  out of pull request jobs. Pin toolchains and check third-party license obligations.
- [x] Before publishing, choose an open-source license, confirm package names, and
  document release ownership, support scope, security reporting, and contribution rules.
- [x] On a semantic version tag, build plugin archives for Linux, macOS, and Windows
  on amd64 and arm64. Publish checksums, schema, and release notes alongside
  `pulumi-resource-seaweedfs-v<version>-<os>-<arch>.tar.gz` assets. Configure
  `pluginDownloadURL` for the release host and verify automatic installation.
- [ ] Publish matching SDK versions using the appropriate Go module tag and package
  registries. Test installation in clean projects outside this checkout, including a
  machine without the plugin cached. Submit the package to the Pulumi Registry.
  Verify discovery for YAML and HCL before promoting the release candidate.
  *Status:* the [release workflow](docs/releasing.md) publishes the Go module tag, npm,
  and NuGet packages and tests them in clean projects with no plugin cached. PyPI (#5),
  Maven Central (#6), and the Pulumi Registry with YAML and HCL discovery (#7) remain.

**First implementation pull request:** deliver the disposable API compatibility test,
its results, and the minimum supported gateway configuration. This establishes the
server behavior that the resource implementations must handle.

## References

- [SeaweedFS](https://github.com/seaweedfs/seaweedfs)
- [Build a Pulumi provider](https://www.pulumi.com/docs/iac/guides/building-extending/providers/build-a-provider/)
- [Executable plugin packaging](https://www.pulumi.com/docs/iac/guides/building-extending/packages/executable-plugin/)
- [Publishing SDKs](https://www.pulumi.com/docs/iac/guides/building-extending/packages/pre-publishing-sdks/)
- [Publishing to the Pulumi Registry](https://www.pulumi.com/docs/iac/guides/building-extending/packages/publishing-packages/)
