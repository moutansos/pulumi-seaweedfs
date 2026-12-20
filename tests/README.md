# Tests

| Package | Purpose |
| --- | --- |
| `fixture/` | Starts disposable SeaweedFS gateways in Docker. Builds S3 and IAM clients that cannot reach anything except the gateway. |
| `compat/` | API compatibility suite: the S3 and IAM behavior the provider depends on. Results are summarized in [`docs/compatibility.md`](../docs/compatibility.md). |
| `compat/results/` | JSON reports from the last recorded run of each suite and release. These contain no secrets. |

## Running

Run these commands from the repository root. Docker is required.

```sh
make compat          # primary pinned release
make compat-matrix   # both pinned releases; refreshes compat/results/
make fixture-clean   # remove containers left by an interrupted run
```

| Variable | Effect |
| --- | --- |
| `SEAWEEDFS_IMAGE` | Image to test. Pin by digest. |
| `COMPAT_REPORT_DIR` | Directory for JSON reports. If unset when running `go test` directly, no reports are written. |
| `SEAWEEDFS_FIXTURE_REQUIRED` | Fail instead of skipping when Docker is unavailable. `make compat` sets it. |
| `SEAWEEDFS_FIXTURE_KEEP` | Keep containers after the test for debugging. Remove them later with `make fixture-clean`. |

## Fixture guarantees

- Each gateway gets an anonymous data volume, a random loopback port, and bootstrap
  credentials from `crypto/rand`. Only the S3 port is published.
- Containers and volumes are removed in `t.Cleanup`, whether the test passes or fails.
  Interrupted runs leave containers labeled `dev.pulumi-seaweedfs.fixture`.
- Clients are built without `config.LoadDefaultConfig`. They ignore AWS environment
  variables, shared configuration, and instance metadata. They also ignore proxy
  settings and refuse to dial any address except the gateway.
- Container logs dumped on failure have the bootstrap secret redacted. Reports are
  checked for every secret generated during the run before they are written.
- Tests delete only the objects they created. No test cleanup empties a bucket
  recursively.
