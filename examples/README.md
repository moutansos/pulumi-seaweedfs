# Examples

Both examples create the same four resources:

1. a private bucket,
2. a user,
3. an inline policy derived from the bucket's ARN that lets the user list, read, write,
   and delete objects in that bucket only, and
4. an access key for the user, issued after the policy exists.

| Directory | Language |
| --- | --- |
| [`yaml`](yaml) | Pulumi YAML |
| [`go`](go) | Go, using the generated SDK in [`sdk/`](../sdk) |

The provider is not published yet. Build it with `make provider` from the repository
root, then add the local plugin to the example's `Pulumi.yaml`:

```yaml
plugins:
  providers:
    - name: seaweedfs
      path: /path/to/pulumi-seaweedfs/bin
```

The Go example builds against the SDK in this repository through a `replace` directive
in its `go.mod`, until the SDK is tagged.

## Run

The provider's credentials need administrator rights, and the gateway must allow IAM
writes. See the [provider reference](../docs/provider.md#required-permissions).

```sh
cd examples/yaml                                    # or examples/go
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

Both examples are deployed, checked (the key can use its bucket and nothing else), updated
with no changes, and destroyed by `make test-provider`.
