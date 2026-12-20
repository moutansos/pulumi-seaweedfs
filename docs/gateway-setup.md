# Minimum supported gateway configuration

The provider manages buckets, users, inline policies, and access keys through a SeaweedFS
S3 gateway's S3 API and its **embedded IAM API**. Both are served on the same port. This
page describes the gateway configuration the provider supports. The settings were verified
by the [API compatibility suite](compatibility.md).

## Supported releases

| SeaweedFS | Status |
| --- | --- |
| 4.58 | Tested (primary pin) |
| 4.57 | Tested (secondary pin) |
| Earlier releases | Not tested. Not supported. |

## Required settings

`weed server`, `weed filer`, and `weed mini` use an `s3.` prefix for these flags. The
standalone `weed s3` command does not.

| Setting | `weed server` / `weed filer` / `weed mini` | `weed s3` | Default | Required value |
| --- | --- | --- | --- | --- |
| Bootstrap identity file | `-s3.config` | `-config` | none | Path to a file with an identity that has the `Admin` action (see below) |
| Embedded IAM API | `-s3.iam` | `-iam` | `true` | `true` |
| IAM writes | `-s3.iam.readOnly` | `-iam.readOnly` | **`true`** | **`false`** |

The IAM API is **read-only by default**. While it is read-only, every write the provider
makes fails with `AccessDenied` and the message `IAM write operations are disabled on this
server`. Bucket operations still work, so the problem shows up only when IAM resources
are created.

## Recommended settings

| Setting | `weed server` / `weed filer` / `weed mini` | `weed s3` | Default | Recommended | Why |
| --- | --- | --- | --- | --- | --- |
| Self-service key management | `-s3.iam.selfServiceRequiresGrant` | `-iam.selfServiceRequiresGrant` | `false` | `true` | With the default, **any key the provider issues can create, list, and delete further keys for its own user**. Those extra keys are invisible to Pulumi. |
| Recursive bucket deletion | `-s3.allowDeleteBucketNotEmpty` | `-allowDeleteBucketNotEmpty` | `false` | `false` | Keeps the server's own refusal to delete nonempty buckets. The provider checks emptiness as well. |
| Transport | `-s3.port.https` and certificates | `-port.https` | HTTP only | HTTPS | The provider will accept plain HTTP only with an explicit opt-in. |

## Unsupported configurations

- **The separate IAM listener (`weed server -iam`, `weed filer -iam`, `weed iam`, port 8111).**
  It does not read the identities from `-s3.config`. In the tested configuration, it
  accepted **unsigned** requests and created users for them. Do not expose it. The
  provider's planned `iamEndpoint` option is for listeners that enforce authentication.
  The provider design includes a preflight check that refuses any endpoint accepting a
  request with an invalid signature.
- Exposed filer, master, or volume server ports. The filer logs a warning that its IAM
  gRPC service is unauthenticated unless `jwt.filer_signing.key` is set in
  `security.toml`. Publish only the S3 port to clients.
- `-s3.allowDeleteBucketNotEmpty=true`.

## Bootstrap identity

The provider authenticates with an access key that is configured outside Pulumi.
The provider does not manage that key. The tested setup uses a static identity in
the `-s3.config` file:

```json
{
  "identities": [
    {
      "name": "pulumi-admin",
      "credentials": [
        { "accessKey": "<generated access key ID>", "secretKey": "<generated secret>" }
      ],
      "actions": ["Admin", "Read", "Write", "List", "Tagging"]
    }
  ]
}
```

Generate both values with a cryptographically secure generator. Store the file with
permissions that only the SeaweedFS process user can read.

### Required permissions

The provider needs the `Admin` action. The gateway grants IAM management to admin
identities only. An inline policy cannot grant `iam:*` actions: the gateway rejects
policies that contain only non-S3 actions. No smaller permission set has been verified
yet.

The provider is not implemented yet. This table lists the calls the design depends on.
The compatibility suite exercises each of them.

| Provider operation | Planned API calls |
| --- | --- |
| Bucket create / read / delete | `CreateBucket`, `HeadBucket`, `GetBucketAcl`, `ListObjectsV2`, `ListObjectVersions`, `ListMultipartUploads`, `DeleteBucket` |
| User create / read / delete | `CreateUser`, `GetUser`, `ListAccessKeys`, `ListUserPolicies`, `DeleteUser` |
| UserPolicy create / read / update / delete | `GetUser`, `GetUserPolicy`, `ListUserPolicies`, `PutUserPolicy`, `DeleteUserPolicy` |
| AccessKey create / read / delete | `GetUser`, `CreateAccessKey`, `ListAccessKeys`, `DeleteAccessKey` |

### Static identities are visible through IAM

The identity from `-s3.config` appears in `ListUsers`, `GetUser`, and `ListAccessKeys`
like any other user. The API cannot tell a static identity from a managed one. Do not
import the bootstrap identity into a `User` or `AccessKey` resource. According to the
SeaweedFS source, changes to static identities are not saved to the credential store.
This has not been tested.

## Signing

- Sign S3 requests as service `s3` with path-style addressing.
- Sign IAM requests as service `iam`. Send them as `POST /` form requests to the same
  host and port.
- The gateway does not check the signing region. Both `us-east-1` and `eu-central-1`
  were accepted. The provider defaults to `us-east-1`.

## Example: single-node development gateway

This is the shape the compatibility fixture runs. It publishes only the S3 port, and only
on loopback:

```sh
docker run --detach \
  --mount type=volume,dst=/data \
  --mount type=bind,src="$PWD/s3.json",dst=/etc/seaweedfs/s3.json,readonly \
  --publish 127.0.0.1:8333:8333 \
  chrislusf/seaweedfs:4.58@sha256:f26673b1a6c7545d8b68f70513ebe07b71d2c5d1173357039e5b679bcb5ea168 \
  server -dir=/data -ip.bind=0.0.0.0 -filer -s3 \
    -s3.config=/etc/seaweedfs/s3.json \
    -s3.iam.readOnly=false \
    -s3.iam.selfServiceRequiresGrant=true \
    -s3.port.iceberg=0 -s3.port.lance=0 -webdav=false
```

This exposes plain HTTP and is for isolated development only.
