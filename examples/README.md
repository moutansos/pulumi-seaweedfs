# Examples

| Directory | Language | What it does |
| --- | --- | --- |
| [`bucket-yaml`](bucket-yaml) | Pulumi YAML | Creates one private bucket. |
| [`bucket-go`](bucket-go) | Go | The same bucket, using the generated Go SDK in [`sdk/`](../sdk). |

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

```sh
cd examples/bucket-yaml          # or bucket-go
pulumi stack init dev
pulumi config set seaweedfs:endpoint https://s3.example.com
pulumi config set --secret seaweedfs:accessKeyId     # reads the value from stdin
pulumi config set --secret seaweedfs:secretAccessKey
pulumi config set bucketName my-example-bucket       # optional; default example-bucket
pulumi up
```

See the [provider reference](../docs/provider.md) for all settings and the permissions
the credentials need.

## Clean up

```sh
pulumi destroy
pulumi stack rm dev
```

`destroy` refuses to delete a bucket that still holds objects, object versions, or
incomplete multipart uploads. Remove them first, or keep the bucket and run
`pulumi state delete <urn>` to drop it from the stack.

Both examples are deployed, updated with no changes, and destroyed by
`make test-provider`.
