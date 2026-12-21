# Tests

| Package | Purpose |
| --- | --- |
| `fixture/` | Starts disposable SeaweedFS gateways in Docker. Builds S3 and IAM clients that cannot reach anything except the gateway. |
| `compat/` | API compatibility suite: the S3 and IAM behavior the provider depends on. Results are summarized in [`docs/compatibility.md`](../docs/compatibility.md). |
| `compat/results/` | JSON reports from the last recorded run of each suite and release. These contain no secrets. |

## Running

Run these commands from the repository root. Docker is required.

```sh
make test-unit                  # fixture unit tests, no Docker needed
make compat                     # primary pinned release
make compat RELEASE=4.57        # another release from fixture/images.txt
make compat-matrix              # every pinned release; refreshes compat/results/
make compat-diff NEW_RESULTS=…  # compare a run's reports with the committed ones
make fixture-clean              # remove containers left by a killed run
```

| Variable | Effect |
| --- | --- |
| `RELEASE` | Pinned release from `fixture/images.txt`, the single source of image digests. |
| `SEAWEEDFS_IMAGE` | Image to test instead of a pinned release. Pin by digest. |
| `COMPAT_REPORT_DIR` | Directory for JSON reports. If unset when running `go test` directly, no reports are written. |
| `SEAWEEDFS_FIXTURE_REQUIRED` | Fail instead of skipping when Docker is unavailable. `make compat` sets it. |
| `SEAWEEDFS_FIXTURE_KEEP` | Keep containers after a normal exit for debugging. Interrupts and timeouts still remove them. Remove kept containers with `make fixture-clean`. |

## Fixture guarantees

- Each gateway gets an anonymous data volume, a random loopback port, and bootstrap
  credentials from `crypto/rand`. Only the S3 port is published, plus port 8111 for the
  standalone IAM suite.
- The bootstrap configuration is streamed into the container with `docker cp` and is
  never written to the host.
- Containers and volumes are removed in `t.Cleanup`, whether the test passes or fails.
  `fixture.Main` also removes them on SIGINT or SIGTERM and shortly before the
  `-timeout` deadline. Only a `SIGKILL` leaves containers behind. They are labeled
  `dev.pulumi-seaweedfs.fixture`, and `dev.pulumi-seaweedfs.run` holds the process's run ID.
- Clients are built without `config.LoadDefaultConfig`. They ignore AWS environment
  variables, shared configuration, and instance metadata. They also ignore proxy
  settings and refuse to dial any address except the gateway.
- Every secret generated during a run is registered with the fixture. Secrets are
  redacted from container logs dumped on failure and from report details (before
  truncation). Each report is checked for all of them before it is written. In GitHub
  Actions, each secret is also masked in the job log.
- Tests delete only the objects they created. No test cleanup empties a bucket
  recursively.
