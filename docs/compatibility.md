# SeaweedFS API compatibility

This page records how the SeaweedFS S3 gateway behaves for each operation the provider
depends on. The results come from the disposable compatibility suite in
[`tests/compat`](../tests/compat). Machine-readable results for every run are in
[`tests/compat/results`](../tests/compat/results). The gateway settings these results
assume are described in [gateway-setup.md](gateway-setup.md).

## Test environment

| | |
| --- | --- |
| Run date | 2026-12-20 |
| Primary release | `chrislusf/seaweedfs:4.58@sha256:f26673b1a6c7545d8b68f70513ebe07b71d2c5d1173357039e5b679bcb5ea168` (`version 30GB 4.58 de24ffb09 linux amd64`) |
| Secondary release | `chrislusf/seaweedfs:4.57@sha256:ac75168c58bd25cb9a01ae7e41647373c53a20894ed5696f3aa2d17f12a29e6f` (`version 30GB 4.57 7ccf7eddd linux amd64`) |
| Topology | Single container: `weed server -filer -s3`, `filer_etc` credential store, plain HTTP on loopback. The bootstrap `s3.json` is streamed into the container with `docker cp`. |
| Client | AWS SDK for Go v2: core v1.51.1, `service/s3` v1.119.2, `service/iam` v1.72.2. SDK default checksum settings. |
| Toolchain | Go 1.27.4, Docker 29.1.3 |

The client was configured by hand rather than through `config.LoadDefaultConfig`, so no
environment variables, shared configuration files, or metadata endpoints were consulted.
Its HTTP transport ignores proxy settings and can dial only the fixture's address.

## Summary

Each suite runs against its own gateway:

| Suite | Gateway flags beyond the base | 4.58 | 4.57 |
| --- | --- | --- | --- |
| `writable` | `-s3.iam.readOnly=false` | Pass (237 required checks) | Pass (237) |
| `iam-readonly-default` | none | Pass | Pass |
| `self-service-requires-grant` | `-s3.iam.readOnly=false -s3.iam.selfServiceRequiresGrant=true` | Pass | Pass |
| `standalone-iam` | `-s3.iam.readOnly=false -iam` (informational only) | See [unsupported](#unsupported-separate-iam-listener) | Same |

Every provider requirement holds on both releases, so nothing blocks the provider. The
only behavioral difference between the releases is that `GetAccessKeyLastUsed` returns
`InvalidAction` on 4.57. The provider does not use it.

Several behaviors differ from AWS. The provider must handle them in its client layer.
See [deviations from AWS](#deviations-from-aws-and-required-provider-handling).

## Operations and error codes

"Required" rows fail the suite when the gateway's behavior changes.

### Authentication

| Case | Result | Required |
| --- | --- | --- |
| S3 and IAM requests with the bootstrap key | Success | yes |
| S3, wrong secret | 403 `SignatureDoesNotMatch` | yes |
| S3, unknown key | 403 `InvalidAccessKeyId` | yes |
| IAM, wrong secret | 403 `SignatureDoesNotMatch` | yes |
| IAM, unknown key | 403 `InvalidClientTokenId` | yes |
| Signing region `eu-central-1` (S3 and IAM) | Success: the region is not checked | no |
| Anonymous `ListBuckets` / `ListObjects` | 403 `AccessDenied` | `ListObjects`: yes |

### Buckets

| Case | Result | Required |
| --- | --- | --- |
| `CreateBucket` | Success | yes |
| `CreateBucket`, name exists, same owner | 409 `BucketAlreadyOwnedByYou` | yes (or `BucketAlreadyExists`) |
| `HeadBucket`, missing | 404 `NotFound` (no body) | yes |
| `GetBucketAcl` on a new bucket | Owner `FULL_CONTROL` only, no public grants | yes |
| `GetBucketPolicy` on a new bucket | 404 `NoSuchBucketPolicy` | no |
| `DeleteBucket`, contains an object | 409 `BucketNotEmpty`; object and bucket kept | yes |
| `DeleteBucket`, contains **only an incomplete multipart upload** | **Success: the upload is discarded** | no |
| `DeleteBucket`, missing | 404 `NoSuchBucket` | yes |
| `ListObjectsV2`, `ListMultipartUploads`, `ListObjectVersions`, `GetBucketVersioning` | Success | first two: yes |
| Names with uppercase, `_`, fewer than 3 or more than 63 characters | 400 `InvalidBucketName` | no |
| Names with dots | Accepted | no |

### Users

| Case | Result | Required |
| --- | --- | --- |
| `CreateUser`, `GetUser`, `ListUsers` | Success | yes |
| `CreateUser`, existing | 409 `EntityAlreadyExists` | yes |
| `GetUser` / `DeleteUser`, missing | 404 `NoSuchEntity` | yes |
| `DeleteUser` with an access key | 409 `DeleteConflict` | yes |
| `DeleteUser` with an inline policy | **Success; the policy is deleted with the user** | no |
| Static `-s3.config` identity | Listed by `ListUsers`, readable by `GetUser` and `ListAccessKeys` | no |
| Name with AWS-allowed punctuation `+=,.@-_` | Accepted | no |
| 66-character name, a name containing a space, a non-ASCII name | **Accepted** (AWS limits names to 64 characters from `[\w+=,.@-]`) | no |
| Name containing `/` | **Created, then `GetUser` and `DeleteUser` return `NoSuchEntity`** and the user is missing from `ListUsers` | no |
| Name containing `/../` | 500 `ServiceFailure` | no |

### Inline user policies

| Case | Result | Required |
| --- | --- | --- |
| `PutUserPolicy`, `GetUserPolicy`, `ListUserPolicies`, `DeleteUserPolicy` | Success | yes |
| `PutUserPolicy` with an identical document | Success | yes |
| `PutUserPolicy`, missing user | 404 `NoSuchEntity` | yes |
| `PutUserPolicy`, invalid JSON | 400 `MalformedPolicyDocument` | yes |
| `Deny`, `NotAction`, only non-S3 actions (e.g. `iam:CreateUser`), unknown S3 action, empty `Statement` | 400 `MalformedPolicyDocument` | no |
| `GetUserPolicy`, unknown policy, or user without policies | 404 `NoSuchEntity` | yes |
| `ListUserPolicies`, user without policies | Empty list | yes |
| `ListUserPolicies`, missing user | 404 `NoSuchEntity` | no |
| `DeleteUserPolicy`, missing user | 404 `NoSuchEntity` | yes |
| `DeleteUserPolicy`, **missing policy** | **Success** (AWS: `NoSuchEntity`) | no |
| `GetUserPolicy` document encoding | Plain JSON, **not URL-encoded** (AWS URL-encodes it) | no |
| `GetUserPolicy` document form | Re-serialized: key order `Version`, `Statement`, `Sid`, `Effect`, `Action`, `Resource`; whitespace removed; **one-element arrays become strings**, including condition values. A missing `Version` comes back as `""`; an empty `Sid`, a top-level `Id`, and other fields the gateway does not model are dropped. Array order and condition operators and keys are preserved. | Equivalent after normalization: yes |

### Access keys

| Case | Result | Required |
| --- | --- | --- |
| `CreateAccessKey` | 20-character ID with an `AKIA` prefix, 40-character secret, status `Active` | yes |
| `CreateAccessKey`, missing user | 404 `NoSuchEntity` | yes |
| `ListAccessKeys` | Lists IDs and status. The raw response contains no secret and no `SecretAccessKey` element. | yes |
| `ListAccessKeys`, **missing user** | **Success with an empty list** (0 keys; AWS: `NoSuchEntity`) | no |
| Keys per user | At least 6 accepted (AWS limit: 2). The probe stops at 6. | 2 or more: yes |
| `DeleteAccessKey`, **unknown key, missing user, or another user's key** | **Success, no change.** Another user's key is kept. | key kept: yes |
| `UpdateAccessKey` to `Inactive` | Key is rejected with `InvalidAccessKeyId` on the first attempt | no |
| Caller-supplied `AccessKeyId` and `SecretAccessKey` (SeaweedFS extension) | Accepted; the key authenticates. Reusing the ID returns 409 `EntityAlreadyExists` and adds no key. An ID alone returns 400 `InvalidInput`. | yes, except the ID-only case: the provider depends on it |

### Access boundaries of an issued key

These checks use a key whose user has the example policy: list and multipart listing on
bucket A, plus object read, write, delete, abort, and part listing on `A/*`.

| Case | Result | Required |
| --- | --- | --- |
| Put, get, head, list, copy within A, `DeleteObject`, `DeleteObjects` in A | Success | yes |
| Multipart upload in A: create, upload two parts (5 MiB + 4 B), list parts, list uploads, complete, abort | Success; object size correct | yes |
| `DeleteObject` of a missing key in A | Success | yes |
| List, get, put, multipart create, `DeleteObject`, `DeleteBucket` in bucket B | 403 `AccessDenied` | yes |
| `HeadObject` in B | 403 `Forbidden` (no body) | yes |
| `DeleteObjects` in B | 200 with a per-key `AccessDenied` error; object kept | yes |
| `CopyObject` from B into A | 403 `AccessDenied` | yes |
| `DeleteBucket`, `PutBucketPolicy`, `PutBucketAcl` on A; `CreateBucket` | 403 `AccessDenied` | yes |
| `ListBuckets` | Success; lists exactly A | yes |
| IAM: `CreateUser`, `ListUsers`, `GetUser` (other user), `PutUserPolicy` / `DeleteUserPolicy` / `DeleteUser` (self), `CreateAccessKey` / `DeleteAccessKey` / `ListAccessKeys` (other user) | 403 `AccessDenied` | yes |
| IAM: `CreateAccessKey` / `ListAccessKeys` for **its own user** | **Success by default**; 403 `AccessDenied` with `-s3.iam.selfServiceRequiresGrant=true` | flag: yes |

### Policy enforcement

These rows are informational. They show that the gateway evaluates inline policies at
the granularity of individual actions, resources, and conditions:

| Policy | Allowed | Denied |
| --- | --- | --- |
| `s3:GetObject` on `A/*` | Get | Put, list, delete |
| `s3:GetObject`, `s3:PutObject` on `A/team/*` | Put under `team/` | Get or put at the root, list, delete |
| `s3:ListBucket` on `A` | List | Get, put, delete |
| Allow list/get/put on A with `aws:SecureTransport = true`, over HTTP | none | All |
| `s3:*` on `A` and `A/*` | All object operations in A | Bucket B; IAM `CreateUser` |
| **`s3:*` on `*`** | All buckets **and IAM administration: `CreateUser` succeeded** | none observed |

### Propagation, persistence, concurrency

| Case | Result | Required |
| --- | --- | --- |
| New key accepted | On the first attempt | within 15 s: yes |
| Deleted key rejected with `InvalidAccessKeyId` | On the first attempt | within 15 s: yes |
| Removed policy produces `AccessDenied` | On the first attempt | within 15 s: yes |
| Users, policies, keys, buckets, and objects after a container restart | All present; the key still works | yes |
| 6 parallel `CreateAccessKey`, 6 parallel `PutUserPolicy`, 6 parallel `CreateUser` | All succeed; no lost updates | yes |

These results come from one gateway process. Propagation across several gateways that
share a filer has not been tested.

### IAM read-only default

With `-s3.iam.readOnly` unset, `ListUsers` succeeds. `CreateUser`, `CreateAccessKey`, and
`PutUserPolicy` fail with 403 `AccessDenied` and the message `IAM write operations are
disabled on this server`. Bucket creation and deletion still work.

### Unsupported: separate IAM listener

With `weed server -iam`, the separate IAM listener on port 8111 does not load the
`-s3.config` identities. The suite probed it twice: before the filer credential store held
any identity, and again after a user and key had been added to the store through the
embedded API. Both times the listener accepted:

- requests signed with an unknown key or a wrong secret,
- **unsigned** `ListUsers` and `CreateUser` requests, and
- `CreateUser` and `CreateAccessKey` from a store user with no policy at all.

Authentication was never enforced, even after the listener had itself handled writes.
The cause has not been established. The listener does contain an "authentication
disabled while no identities are loaded" path (`isEnabled` in
`weed/s3api/auth_credentials.go`), but that alone does not explain these results. Users
and keys created there were visible to, and usable on, the S3 port. `weed filer
-iam` and the standalone `weed iam` command were not tested. Upstream has deprecated
`weed iam`. The provider does not support these listeners. Its preflight check must
reject any IAM endpoint that accepts an invalid signature.

## Deviations from AWS and required provider handling

| # | Behavior | Provider handling |
| --- | --- | --- |
| 1 | `DeleteAccessKey` succeeds for unknown keys, missing users, and wrong owners. | Never infer absence from `DeleteAccessKey`. Read with `ListAccessKeys` and match the tracked ID. Treat a missing ID on delete as success. |
| 2 | `ListAccessKeys` returns an empty list for a missing user. | Confirm the user with `GetUser` before concluding a key is gone. A missing user means the key is gone too. |
| 3 | `DeleteUserPolicy` succeeds for a missing policy. | Read with `GetUserPolicy`, which returns `NoSuchEntity` reliably. |
| 4 | `DeleteUser` silently deletes inline policies. AWS refuses with `DeleteConflict`. | Before `DeleteUser`, call `ListUserPolicies` and `ListAccessKeys`. Refuse while either is nonempty, naming the owners to remove first. |
| 5 | `GetUserPolicy` returns re-serialized, non-URL-encoded JSON and collapses one-element arrays. | Before diffing, normalize both documents: whitespace, key order, and scalar vs. one-element array for `Action`, `NotAction`, `Resource`, `NotResource`, and `Statement`. Decode URL encoding if present. Do not reorder arrays. |
| 6 | Only `Allow` statements with S3 actions are accepted. | Reject `Deny`, `NotAction`, non-S3-only documents, and empty statements during `check`, so preview fails before any API call. Document the limitation. |
| 7 | `s3:*` on `*` confers gateway administration, including IAM. | Document prominently. Emit a warning during `check` for policies that grant `s3:*` on `*` or `arn:aws:s3:::*`. |
| 8 | No server-side user-name validation. A `/` creates an unreachable user, and `/../` causes a 500. | Validate `^[\w+=,.@-]{1,64}$` locally for every user name and every `userName` input. |
| 9 | Bucket names are validated by the server. | Validate S3 bucket naming rules locally as well, so preview reports errors. |
| 10 | `DeleteBucket` discards incomplete multipart uploads. | Before deleting, refuse if `ListObjectsV2`, `ListObjectVersions`, or `ListMultipartUploads` returns anything. Document the remaining race between the check and the delete. |
| 11 | `CreateBucket` on an existing name returns `BucketAlreadyOwnedByYou` for the same identity. | Treat it and `BucketAlreadyExists` as conflicts with import instructions. Never retry `CreateBucket`, because a retry after a lost response also returns `BucketAlreadyOwnedByYou`. |
| 12 | The static bootstrap identity is visible through IAM. | Document that it must not be imported. A later release may add an explicit deny list. |
| 13 | Self-service key management is on by default. | Recommend `-s3.iam.selfServiceRequiresGrant=true`. The resource docs explain the risk. |
| 14 | No two-key limit. | Create-before-delete replacement works. Two-step rotation with two named `AccessKey` resources also works. |
| 15 | Caller-supplied key IDs are supported. | Implemented: the provider generates each key's ID and secret, settles a lost response with `ListAccessKeys`, and retries with the same ID, so it never creates a second key. See `AccessKey` in the [provider reference](provider.md#lost-responses). |
| 16 | The signing region is not checked. | Keep the `us-east-1` default. A region mismatch cannot reveal a misconfigured endpoint. |
| 17 | The IAM read-only default fails with `AccessDenied`. | When `AccessDenied` carries `IAM write operations are disabled`, report a configuration error that names `-s3.iam.readOnly=false`. |
| 18 | `HeadBucket` and `HeadObject` errors have no body: codes `NotFound` and `Forbidden`. | Classify HEAD responses by HTTP status. |

### Error classification for the client layer

| Class | Codes observed | Effect on refresh / delete |
| --- | --- | --- |
| Confirmed absent | `NoSuchEntity`, `NoSuchBucket`, `NotFound` (HEAD 404) | Refresh removes state. Delete succeeds. |
| Conflict | `EntityAlreadyExists`, `BucketAlreadyOwnedByYou`, `BucketAlreadyExists`, `DeleteConflict`, `BucketNotEmpty` | Fail with guidance. Never adopt or force. |
| Access denied | `AccessDenied`, `Forbidden` (HEAD 403) | Fail. Never removes state. |
| Credentials | `InvalidAccessKeyId`, `InvalidClientTokenId`, `SignatureDoesNotMatch` | Fail with a provider configuration error. |
| Invalid input | `MalformedPolicyDocument`, `InvalidInput`, `InvalidBucketName` | Fail. Most of these should be caught during `check`. |
| Server | `ServiceFailure`, HTTP 5xx, network errors | Retry idempotent reads and deletes with bounded backoff, then report the failure. Some 500s are deterministic, for example the `/../` user name. Never retry `CreateAccessKey` or `CreateBucket`. |
| Unsupported | `InvalidAction` (4.57 `GetAccessKeyLastUsed`) | Fail and report the server version. |

## Not yet covered

- HTTPS with certificate verification. The fixture uses plain HTTP on loopback.
- `weed s3`, `weed filer -s3`, and `weed mini` launch modes. The flags were read from
  the source but not exercised.
- Credential stores other than `filer_etc`, and several gateways sharing one filer.
- A least-privilege bootstrap identity without `Admin`.
- Policy documents containing `Principal`, `NotResource`, or policy variables.

## Reproducing

```sh
make compat                    # primary pin, writes tests/compat/results/4.58-*.json
make compat-matrix             # both pins
make compat SEAWEEDFS_IMAGE=chrislusf/seaweedfs:<tag>@sha256:<digest>
make fixture-clean             # remove containers left by an interrupted run
```

The suite requires Docker. Each suite starts its own container with an anonymous data
volume, a random loopback port, and random bootstrap credentials. Containers and volumes
are removed after the test, whether it passes or fails, and also on SIGINT, SIGTERM, or
shortly before the `-timeout` deadline. Set `SEAWEEDFS_FIXTURE_KEEP=1`
to keep them for debugging. The report writer refuses to write a report that contains
any secret generated during the run.
