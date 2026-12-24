# Provider reference

## Installation

Releases are published on [GitHub](https://github.com/moutansos/pulumi-seaweedfs/releases).
Install the SDK for your language; the Pulumi CLI then downloads the matching provider
plugin from the GitHub release by itself.

| Language | Install |
| --- | --- |
| TypeScript, JavaScript | `npm install @moutansos/pulumi-seaweedfs` |
| .NET | `dotnet add package Moutansos.Seaweedfs` |
| Go | `go get github.com/moutansos/pulumi-seaweedfs/sdk` |
| Pulumi YAML | Add `version: <version>` and `pluginDownloadURL: github://api.github.com/moutansos/pulumi-seaweedfs` to a resource's `options`, or run `pulumi plugin install resource seaweedfs <version> --server github://api.github.com/moutansos/pulumi-seaweedfs` |
| Python, Java, Pulumi HCL | Not in their registries yet; build from this repository (see [Building from source](#building-from-source)) |

Release candidates (`X.Y.Z-rc.N`) are not installed by default: name the version, as in
`npm install @moutansos/pulumi-seaweedfs@next` or `dotnet add package Moutansos.Seaweedfs
--prerelease`.

Release archives are not signed; verify them against the SHA-256 sums in each release's
`checksums.txt`. See [releasing](releasing.md) for how releases are made.

## Configuration

| Key | Environment variable | Default | Notes |
| --- | --- | --- | --- |
| `seaweedfs:endpoint` | `SEAWEEDFS_ENDPOINT` | none (required) | S3 gateway URL, for example `https://s3.example.com`. No credentials, path, query, or fragment. |
| `seaweedfs:iamEndpoint` | none | `endpoint` | IAM API URL, if it is not served by the S3 gateway itself. The [connection check](#connection-check) applies to it too, which rules out the [separate listener](compatibility.md#unsupported-separate-iam-listener) started by `weed server -iam`. |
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
endpoints and credentials. Redirects are never followed. Requests carry
`pulumi-seaweedfs/<version>` in their `User-Agent` header.

Proxies come from the standard `HTTPS_PROXY`, `HTTP_PROXY` (for `allowHttp` endpoints),
and `NO_PROXY` variables. TLS certificates are always verified against the system trust
store. For a private certificate authority, point `SSL_CERT_FILE` or `SSL_CERT_DIR` at its
certificate (Linux and other Unix systems; macOS and Windows use the system store).

### Connection check

Before its first S3 call and its first IAM call, each provider instance checks two things
against that endpoint:

1. A request signed with a deliberately wrong secret is rejected. An endpoint that accepts
   it is not enforcing authentication, so the provider refuses to manage it.
2. The configured credentials are accepted (`ListBuckets` for S3, `ListUsers` for IAM). A
   rejected signature or unknown key is reported as a credential problem, rather than as
   the bare `403` that a `HEAD` request would return.

### Configuration that depends on other resources

When provider configuration is not known during preview (for example, an endpoint taken
from another resource's output), preview skips the gateway checks described below.
`up` then runs with the resolved values.

### Changing provider configuration

Configuration changes update the provider in place and never replace the resources it
manages, so rotating credentials or changing a timeout leaves buckets, users, policies,
and keys untouched.

`pulumi refresh` and `pulumi destroy` configure each provider from the inputs saved in
state by the last update, not from the current stack configuration. After rotating the
provider's credentials, run `pulumi up` before retiring the old key, or use
`pulumi refresh --run-program`.

Changing `endpoint` to a different gateway is not a migration. The provider then looks
for the stack's resources on the new gateway: refresh drops the ones it cannot find, and
the next update creates them there, with new keys. To move resources between gateways, use
`pulumi state` commands and imports.

## Required permissions

The provider's identity needs administrator rights on the gateway:

| Operation | Gateway action |
| --- | --- |
| Create a bucket | `Admin` (SeaweedFS requires it for `CreateBucket`) |
| Read a bucket (`HeadBucket`) | `Read` on the bucket |
| Check that a bucket is empty before deletion | `List` (objects and versions) and `Read` (multipart uploads) on the bucket |
| Delete a bucket | `DeleteBucket` on the bucket, or `Admin` |
| Users, inline policies, and access keys | `Admin` (IAM administration) |

An identity with the `Admin` action, or an IAM policy allowing `s3:*` on `*`, covers
everything. See [gateway setup](gateway-setup.md) for the bootstrap identity. IAM writes
also need the gateway started with `-s3.iam.readOnly=false`; otherwise every user, policy,
and key change fails with an error that names the flag.

Start the gateway with `-s3.iam.selfServiceRequiresGrant=true` as well. Without it, every
key the provider issues can mint further keys for its own user, which the provider does not
track and which then block deleting the user.

## Names and import IDs

| Resource | Import ID | Name rules |
| --- | --- | --- |
| `Bucket` | `<name>` | S3 bucket naming rules; `filemeta` is reserved |
| `User` | `<name>` | 1 to 64 letters, digits, and `_+=,.@-` |
| `UserPolicy` | `<userName>/<name>` | Policy name: 1 to 128 letters, digits, and `_+=,.@-` |
| `AccessKey` | `<userName>/<accessKeyId>` | Key IDs are 4 to 128 letters and digits |

None of these names can contain `/`, so compound IDs split unambiguously at it. SeaweedFS
does not validate user names itself (a `/` creates a user it can never find again), so
the provider checks every name during preview.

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

## `seaweedfs:index:User`

A user with no permissions of its own. Grant access with `UserPolicy`.

| Property | Kind | Description |
| --- | --- | --- |
| `name` | input, required | User name. Changing it replaces the user. |
| `arn` | output | ARN reported by the gateway, `arn:aws:iam::<account>:user/<name>`. |

- **Preview** and **create** behave like `Bucket`: an existing user is reported with import
  instructions and never adopted. `CreateUser` is never retried.
- **Delete** refuses while the user has inline policies or access keys, and names them.
  SeaweedFS would otherwise delete inline policies silently with the user, and the provider
  never removes policies or keys that are not managed as resources. In one stack, Pulumi
  deletes a user's `UserPolicy` and `AccessKey` resources first, so this only stops
  deletion when something else added them. A user that is already gone counts as deleted.
  The check and the deletion are separate calls: a policy added between them is deleted
  with the user.
- Do not import the gateway's bootstrap identity from its `-s3.config` file. IAM lists it,
  but it is not an ordinary user.

## `seaweedfs:index:UserPolicy`

An inline policy of a user.

| Property | Kind | Description |
| --- | --- | --- |
| `userName` | input, required | Owner. Changing it replaces the policy. |
| `name` | input, required | Policy name. Changing it replaces the policy. |
| `policy` | input, required | Policy document as a JSON string. Changing it updates the policy in place. |

SeaweedFS accepts only statements that **allow S3 actions on S3 resources**. Preview
rejects `Deny`, `NotAction`, `NotResource`, `Principal`, actions not of the form
`s3:<Name>` (the prefix is case-sensitive), resources other than `*` and
`arn:aws:s3:::<bucket>...`, and fields other than `Version` and `Statement` at the top level
and `Sid`, `Effect`, `Action`, `Resource`, and `Condition` in a statement. `Version` is
required, and condition values must be strings or lists of strings. The gateway would reject
some of these and silently ignore or drop the others. It rejects unknown S3 action names
itself. A statement allowing `s3:*` on every resource (`*` or
`arn:aws:s3:::*`) makes the user a gateway administrator, **including IAM**: it can create
users and keys. Preview warns about it.

- Documents are compared after normalizing whitespace, key order, an empty `Sid`, and
  single values versus one-element lists (`Statement`, `Action`, `Resource`, and condition
  values).
  The gateway returns documents in its own form, so this keeps refresh from reporting
  drift that is not there. List order is significant.
- **Refresh** records the gateway's document when it differs; the next update restores the
  program's document.
- **Create** fails if the user already has an inline policy with this name, and points to
  `pulumi import`. SeaweedFS has no create-only call, so the provider checks and then
  writes: a policy someone else creates in between is overwritten.
- **Delete** removes only this policy. A missing policy or user counts as deleted.

## `seaweedfs:index:AccessKey`

An access key for a user.

| Property | Kind | Description |
| --- | --- | --- |
| `userName` | input, required | Owner. Changing it replaces the key. |
| `rotationId` | input, optional | Any value. Changing it replaces the key. |
| `accessKeyId` | output | Key ID. |
| `secretAccessKey` | output, secret | Secret. Encrypted in state. Not set for imported keys. |
| `status` | output | Status reported by the gateway, for example `Active`. |

- **Preview** never creates a key; its outputs are unknown until `up`.
- **Create** issues the key once. Refresh, import, and unchanged updates never rotate it.
- **Refresh** keeps the secret in state while the gateway still lists the key ID. A key
  that was revoked, or whose user was deleted, is removed from state, and the next update
  issues a new one. The gateway lists no keys for a missing user, so a key counts as gone
  only after `GetUser` has answered too.
- **Delete** revokes only this key, then confirms it is gone. SeaweedFS reports success for
  any key ID, so success alone proves nothing.

### Rotation

Change `rotationId`. The new key is created before the old one is revoked; SeaweedFS
allows more than two keys per user (the compatibility suite checks two, and saw six). If
creating the new key fails, the old key stays in state and keeps working. For consumers
that need time to switch, declare two `AccessKey` resources and change one `rotationId` at
a time.

### Lost responses

The provider generates each key's ID and secret with a cryptographic random generator and
sends them to the gateway (a SeaweedFS extension), so it knows the key ID before the
request. If the response is lost (a timeout, reset connection, `5xx`, or a canceled
operation), it lists the user's keys: a listed key means creation succeeded. Otherwise it
retries with the **same** ID and secret, and lists the keys once more after the last
attempt. If the gateway answers that the ID is taken, which for a fresh random ID means an
earlier or replayed request created it, the listing decides whether the key is the user's.
It never creates a second key or revokes a key it did not create. If the outcome still
cannot be settled, the error names the user and the key ID to check and delete.

### Importing keys

The import ID is `<userName>/<accessKeyId>`. A key's secret cannot be read back, so an
imported key has no `secretAccessKey`. To get one, remove the `import` option from the
program and set `rotationId`: the imported key is replaced by a new key with a known
secret. Pulumi refuses to replace a resource that still declares `import`.

## Building from source

```sh
make provider        # bin/pulumi-resource-seaweedfs
make codegen         # schema.json and every SDK in sdk/, with the pinned Pulumi CLI in .tools/
make build-sdks      # npm, Python, and NuGet packages in build/packages, Java in build/maven
```

Point a project at the local build in `Pulumi.yaml`:

```yaml
plugins:
  providers:
    - name: seaweedfs
      path: /path/to/pulumi-seaweedfs/bin
```

The [examples](../examples/README.md) show the four resources together in every supported
language, and how to use the locally built SDK packages.
