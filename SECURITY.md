# Security policy

## Reporting a vulnerability

Report vulnerabilities privately through
[GitHub private vulnerability reporting](https://github.com/moutansos/pulumi-seaweedfs/security/advisories/new).
Do not open a public issue, pull request, or discussion.

Include the affected version, how to reproduce the problem, and its impact. Never include
real credentials; use throwaway values.

The maintainer aims to acknowledge reports within 7 days. Fixes are released as a new
patch version, with a GitHub security advisory once users can upgrade. Reporters are
credited unless they prefer otherwise.

## Supported versions

Only the latest release receives security fixes.

## Scope

In scope:

- the provider plugin, including leaking secrets outside encrypted Pulumi state (logs,
  errors, plaintext state, outputs)
- the generated SDKs and the release artifacts
- the provider adopting, overwriting, or deleting resources it does not manage

Vulnerabilities in SeaweedFS or Pulumi themselves belong to those projects. Gateway
configurations that [docs/gateway-setup.md](docs/gateway-setup.md) rules out, such as an
unauthenticated IAM listener, are not vulnerabilities in this provider.
