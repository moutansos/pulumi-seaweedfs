# Contributing

Thanks for helping. This is a small community project maintained by
[@moutansos](https://github.com/moutansos), who reviews pull requests and owns releases.

## Before you start

- For anything beyond a small fix, open an issue first so the approach can be agreed on.
- Report security problems privately, as described in [SECURITY.md](SECURITY.md), never
  in a public issue.
- Contributions are accepted under the [MIT license](LICENSE).

## Development setup

You need Go (see `provider/go.mod`), Docker, `make`, `curl`, and `jq`. `make tools`
installs the pinned Pulumi CLI and language hosts into `.tools/`, verified against the
checksums in `scripts/pulumi-tools.sha256`.

Building and testing every SDK also needs Node.js 22, Python 3.12, the .NET 10 SDK,
JDK 11, and Gradle 8.14. The [examples](examples/README.md) list the tested versions.

| Command | What it does |
| --- | --- |
| `make provider` | Build the plugin into `bin/` |
| `make codegen` | Regenerate `schema.json` and every SDK in `sdk/` |
| `make lint` | `gofmt`, `go vet`, and `go mod tidy` checks for every Go module |
| `make licenses` | Check the licenses of the Go modules compiled into the plugin |
| `make test-unit` | Unit tests with the race detector |
| `make test-provider` | Pulumi CLI lifecycle tests against a disposable SeaweedFS container |
| `make build-sdks` | Package every SDK into `build/` |
| `make test-languages` | Run every example against the packages from `build-sdks` |
| `make compat` | The SeaweedFS API compatibility suite (see [tests](tests/README.md)) |

## Rules for changes

- **Generated code:** never edit `schema.json` or `sdk/` by hand, except `sdk/go.mod`,
  `sdk/go.sum`, and `sdk/README.md`. Change the provider, run `make codegen`, and commit
  the result. CI fails if they drift.
- **Behavior:** the provider must never adopt, overwrite, or delete anything it did not
  create, and must never write a secret anywhere but encrypted state. Keep those
  guarantees and test them.
- **SeaweedFS behavior:** if a change depends on how SeaweedFS behaves, add a check to
  the compatibility suite and record the result in
  [docs/compatibility.md](docs/compatibility.md).
- **Tests:** add unit tests for logic and lifecycle tests for anything users observe
  through Pulumi. Tests must clean up their containers even when they fail.
- **Docs:** update [docs/provider.md](docs/provider.md) and the examples when behavior or
  configuration changes. [docs/_index.md](docs/_index.md) is the provider's Pulumi Registry
  page, published from each release tag: keep its configuration list current, and use
  absolute URLs in it.
- **Dependencies:** new Go dependencies of the plugin must pass `make licenses`. Pin new
  tools and GitHub Actions to exact versions or commit SHAs.

CI runs all of the above on every pull request. Publishing credentials are never
available to pull request jobs.

## Support scope

- SeaweedFS releases listed in [tests/fixture/images.txt](tests/fixture/images.txt) are
  tested on every change. Other releases may work but are not supported.
- Only the gateway configuration in [docs/gateway-setup.md](docs/gateway-setup.md) is
  supported.
- Fixes go into the latest release only.
- Support is best effort through GitHub issues, with no response-time commitment.
