# Tests

| Package | Purpose |
| --- | --- |
| `fixture/` | Starts disposable SeaweedFS gateways in Docker. Builds S3 and IAM clients that cannot reach anything except the gateway. |
| `compat/` | API compatibility suite: the S3 and IAM behavior the provider depends on. Results are summarized in [`docs/compatibility.md`](../docs/compatibility.md). |
| `compat/results/` | JSON reports from the last recorded run of each suite and release. These contain no secrets. |
| `provider/` | Provider lifecycle tests: Pulumi YAML and Go programs run with the pinned Pulumi CLI against disposable gateways. Covers every resource, drift, revoked keys, rotation and failed rotation, a lost `CreateAccessKey` response (through a proxy that drops it), concurrent stacks, and gateways the provider must refuse. `TestLanguages` runs the [example](../examples/README.md) in every language against the built SDK packages. |

## Running

Run these commands from the repository root. Docker is required.

```sh
make test-unit                  # fixture and provider unit tests, no Docker needed
make test-provider              # build the provider and run the lifecycle tests
make test-languages             # build every SDK package and run every example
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

## Lifecycle tests

`make test-provider` builds `bin/pulumi-resource-seaweedfs`, installs the pinned Pulumi
CLI and language hosts into `.tools/` (verifying release checksums), and runs
`provider/` except `TestLanguages`. `make test-languages` also packages every SDK with
`make build-sdks` and runs `TestLanguages`, which installs the packages from `build/`,
never from a registry. It needs the toolchains listed in the
[examples](../examples/README.md). Each stack gets its own temporary Pulumi home, local state backend, and
random passphrase. The CLI runs with `SEAWEEDFS_*`, `AWS_*`, and `PULUMI_*` variables
removed from its environment, and with automatic plugin downloads disabled.

Secret configuration is passed on stdin, never in arguments. Every command's output is
checked for registered secrets, and failures are logged with secrets redacted. Secrets
learned later, such as an issued key's secret read with `stack output --show-secrets`, are
checked against every earlier output of that stack at cleanup. One preview runs with
`--debug --logtostderr --logflow -v=9` so provider diagnostics are scanned too. Test state
lives in temporary directories and is never uploaded.
