# Provider reference

The provider is not published yet. To try it, build it from this repository (see
[Building from source](#building-from-source)).

## Configuration

| Key | Environment variable | Default | Notes |
| --- | --- | --- | --- |
| `seaweedfs:endpoint` | `SEAWEEDFS_ENDPOINT` | none (required) | S3 gateway URL, for example `https://s3.example.com`. No credentials, path, query, or fragment. |
| `seaweedfs:region` | `SEAWEEDFS_REGION` | `us-east-1` | SigV4 signing region: letters, digits, and hyphens. The gateway does not check it. |
| `seaweedfs:accessKeyId` | `SEAWEEDFS_ACCESS_KEY_ID` | none (required) | Secret. Set together with `secretAccessKey`. |
| `seaweedfs:secretAccessKey` | `SEAWEEDFS_SECRET_ACCESS_KEY` | none (required) | Secret. Set together with `accessKeyId`. |
| `seaweedfs:allowHttp` | none | `false` | Permit `http://` endpoints. Credentials then cross the network unencrypted. Use only in isolated development environments. |
| `seaweedfs:requestTimeoutSeconds` | none | `30` | Timeout for each HTTP request. |

```sh
pulumi config set seaweedfs:endpoint https://s3.example.com
pulumi config set --secret seaweedfs:accessKeyId   # reads the value from stdin
pulumi config set --secret seaweedfs:secretAccessKey
```

Explicit configuration takes precedence over environment variables. Credentials always
come as a pair from one source: if either key is configured explicitly, both must be, and
the environment is not consulted for the other. An incomplete pair is an error.

The provider never uses AWS environment variables (credentials, region, or
`AWS_ENDPOINT_URL*`), shared AWS configuration files, or instance metadata. Each provider
instance has its own client, so a stack can use several explicit providers with different
endpoints and credentials. Redirects are never followed.

Proxies come from the standard `HTTPS_PROXY`, `HTTP_PROXY` (for `allowHttp` endpoints),
and `NO_PROXY` variables. TLS certificates are always verified against the system trust
store. For a private certificate authority, point `SSL_CERT_FILE` or `SSL_CERT_DIR` at its
certificate (Linux and other Unix systems; macOS and Windows use the system store).

### Connection check

Before its first call to the gateway, each provider instance checks two things:

1. A request signed with a deliberately wrong secret is rejected. A gateway that accepts
   it is not enforcing authentication, so the provider refuses to manage it.
2. The configured credentials are accepted (`ListBuckets`). A rejected signature or
   unknown key is reported as a credential problem, rather than as the bare `403` that a
   `HEAD` request would return.

### Configuration that depends on other resources

When provider configuration is not known during preview (for example, an endpoint taken
from another resource's output), preview skips the gateway checks described below.
`up` then runs with the resolved values.

### Changing provider configuration

Configuration changes update the provider in place and never replace the resources it
manages, so rotating credentials or changing a timeout leaves buckets untouched.

`pulumi refresh` and `pulumi destroy` configure each provider from the inputs saved in
state by the last update, not from the current stack configuration. After rotating the
provider's credentials, run `pulumi up` before retiring the old key, or use
`pulumi refresh --run-program`.

Changing `endpoint` to a different gateway is not a migration. The provider then looks
for the stack's buckets on the new gateway: refresh drops the ones it cannot find, and
the next update creates them empty there. To move resources between gateways, use
`pulumi state` commands and imports.

## Required permissions

The provider's identity needs administrator rights on the gateway:

| Operation | Gateway action |
| --- | --- |
| Create a bucket | `Admin` (SeaweedFS requires it for `CreateBucket`) |
| Read a bucket (`HeadBucket`) | `Read` on the bucket |
| Check that a bucket is empty before deletion | `List` (objects and versions) and `Read` (multipart uploads) on the bucket |
| Delete a bucket | `DeleteBucket` on the bucket, or `Admin` |

An identity with the `Admin` action, or an IAM policy allowing `s3:*` on `*`, covers
everything. See [gateway setup](gateway-setup.md) for the bootstrap identity.

## `seaweedfs:index:Bucket`

A private bucket. It is created with the gateway's default, owner-only access.

| Property | Kind | Description |
| --- | --- | --- |
| `name` | input, required | Bucket name. 3 to 63 lowercase letters, digits, dots, and hyphens, following the S3 naming rules. Changing it replaces the bucket. |
| `arn` | output | `arn:aws:s3:::<name>`, for use in policy documents. |

Behavior:

- **Preview** never changes the gateway. If the bucket already exists, preview fails with
  import instructions. Lacking permission to check is only a warning.
- **Create** fails if the bucket already exists, including when this identity owns it.
  The provider never adopts an existing bucket; import it instead. `CreateBucket` is
  never retried, because after a lost response a retry could not tell the provider's
  own new bucket from someone else's.
- **Rename** replaces the bucket. The new bucket is created before the old one is
  deleted, so the old bucket must be empty for the replacement to finish.
- **Refresh** removes the bucket from state only if the gateway confirms it is gone
  (`404`). Access denied, credential, and network errors fail the refresh and leave state
  unchanged.
- **Delete** refuses, without changing anything, while the bucket holds objects, object
  versions or delete markers, or incomplete multipart uploads. SeaweedFS discards
  incomplete uploads when it deletes a bucket, so they count as content. The provider
  never empties a bucket. A bucket that is already gone counts as deleted.

  The check and the deletion are separate requests. An object written between them makes
  the deletion fail (`BucketNotEmpty`). A multipart upload started between them is
  discarded with the bucket, because the gateway does not refuse to delete a bucket with
  pending uploads. Stop writers before destroying a bucket.

To keep a bucket even if its resource is removed from the program, use the `protect` or
`retainOnDelete` resource options.

### Import

The import ID is the bucket name:

```sh
pulumi import seaweedfs:index:Bucket my-bucket my-bucket-name
```

Or in a program, with the `import` resource option and the same `name`:

```yaml
resources:
  bucket:
    type: seaweedfs:index:Bucket
    properties:
      name: my-bucket-name
    options:
      import: my-bucket-name
```

Importing a bucket that does not exist fails.

## Building from source

```sh
make provider        # bin/pulumi-resource-seaweedfs
make codegen         # schema.json and the Go SDK, with the pinned Pulumi CLI in .tools/
```

Point a project at the local build in `Pulumi.yaml`:

```yaml
plugins:
  providers:
    - name: seaweedfs
      path: /path/to/pulumi-seaweedfs/bin
```

The [examples](../examples) show a bucket in Pulumi YAML and Go.
