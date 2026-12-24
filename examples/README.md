# Examples

Every example creates the same four resources:

1. a private bucket,
2. a user,
3. an inline policy derived from the bucket's ARN that lets the user list, read, write,
   and delete objects in that bucket only, and
4. an access key for the user, issued after the policy exists.

Each one reads the optional `bucketName` and `userName` settings and exports `bucketName`,
`arn`, `userName`, `accessKeyId`, and `secretAccessKey` (a secret).

| Directory | Language | Package | Tested with |
| --- | --- | --- | --- |
| [`yaml`](yaml) | Pulumi YAML | none | pulumi-language-yaml 1.41.0 |
| [`hcl`](hcl) | Pulumi HCL | none | pulumi-language-hcl 0.21.0 |
| [`go`](go) | Go | `github.com/moutansos/pulumi-seaweedfs/sdk` | Go 1.27 (1.26.6 or later required) |
| [`typescript`](typescript) | TypeScript (strict) | `@moutansos/pulumi-seaweedfs` | Node.js 22, TypeScript 5.9 |
| [`javascript`](javascript) | JavaScript, no build step | `@moutansos/pulumi-seaweedfs` | Node.js 22 |
| [`python`](python) | Python | `pulumi-seaweedfs` | Python 3.12 |
| [`csharp`](csharp) | C# | `Moutansos.Seaweedfs` | .NET 10 |
| [`fsharp`](fsharp) | F# | `Moutansos.Seaweedfs` | .NET 10 |
| [`java`](java) | Java | `io.github.moutansos:seaweedfs` | JDK 11, Gradle 8.14 |

All were tested with Pulumi CLI 3.282.0 against SeaweedFS 4.57 and 4.58.

## Packages

Each example pins a released SDK version. On `main` that can be older than the latest
release; for the examples that match a release, browse its tag. With released packages an
example runs as is: `npm install` or `dotnet build`. The Go example's `replace` directive
points at this repository's SDK; to use the released module, run
`go mod edit -dropreplace=github.com/moutansos/pulumi-seaweedfs/sdk && go mod tidy`. The
YAML example uses whatever plugin version is installed; pin one as described in the
[provider reference](../docs/provider.md#installation).

## Local builds

To run an example against the current source instead, or in a language that is not in a
registry yet, build the provider and the SDK packages from the repository root:

```sh
make provider build-sdks      # bin/, build/packages/, build/maven/
```

Then point the example at the local builds:

- Add the plugin to the example's `Pulumi.yaml` (every language):

  ```yaml
  plugins:
    providers:
      - name: seaweedfs
        path: /path/to/pulumi-seaweedfs/bin
  ```

- **TypeScript and JavaScript:** `npm install /path/to/pulumi-seaweedfs/build/packages/moutansos-pulumi-seaweedfs-<version>.tgz`
- **Python:** `python3 -m venv venv`, then
  `venv/bin/pip install /path/to/pulumi-seaweedfs/build/packages/pulumi_seaweedfs-*.whl -r requirements.txt`
- **C# and F#:** add `build/packages` as a package source in a `nuget.config`. NuGet caches
  packages by version in `~/.nuget/packages`, so after rebuilding the SDK without changing
  its version, delete `~/.nuget/packages/moutansos.seaweedfs` before building again.
- **Java:** add `maven { url = uri("/path/to/pulumi-seaweedfs/build/maven") }` to
  `repositories` in `build.gradle`.
- **Go:** `go mod edit -replace=github.com/moutansos/pulumi-seaweedfs/sdk=/path/to/pulumi-seaweedfs/sdk`
- **HCL:** `required_providers` declares the native provider as
  `pulumi/moutansos/seaweedfs`, which does not tell `pulumi install` where to download it.
  Use the local plugin path above. Once the provider is listed in the Pulumi Registry,
  `pulumi package add moutansos/seaweedfs` will record the download location instead.

## Run

The provider's credentials need administrator rights, and the gateway must allow IAM
writes. See the [provider reference](../docs/provider.md#required-permissions).

```sh
cd examples/typescript                               # or any other example
pulumi stack init dev
pulumi config set seaweedfs:endpoint https://s3.example.com
pulumi config set --secret seaweedfs:accessKeyId     # reads the value from stdin
pulumi config set --secret seaweedfs:secretAccessKey
pulumi config set bucketName my-example-bucket       # optional; default example-bucket
pulumi config set userName my-example-user           # optional; default example-user
pulumi up
```

The key's secret is an encrypted output. Read it only where you need it:

```sh
pulumi stack output accessKeyId
pulumi stack output --show-secrets secretAccessKey
```

To rotate the key, add a `rotationId` to the key and change it; the new key is created
before the old one is revoked.

## Clean up

```sh
pulumi destroy
pulumi stack rm dev
```

`destroy` revokes the key, then deletes the policy, the user, and the bucket. It refuses to
delete a bucket that still holds objects, object versions, or incomplete multipart
uploads. Remove them first, or keep the bucket and run `pulumi state delete <urn>` to drop
it from the stack.

## Tests

`make test-languages` builds every SDK package and runs every example against a disposable
gateway. Each one must deploy and issue a key that works on its bucket and nowhere else.
After that, a second preview and a refresh must both report no changes, an unchanged
update must keep the key, and destroy must remove everything.
