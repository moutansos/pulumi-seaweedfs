# Pulumi provider for SeaweedFS

**Status: API verification.** There is no installable provider or SDK yet. The
[implementation plan](PLAN.md) describes the design. The first phase is complete: a
disposable compatibility suite verifies the SeaweedFS S3 and IAM behavior the provider
needs.

- [SeaweedFS API compatibility](docs/compatibility.md): tested releases, error codes,
  deviations from AWS, and how the provider must handle them
- [Minimum supported gateway configuration](docs/gateway-setup.md): required flags and
  bootstrap identity
- [Tests](tests/README.md): how to run the compatibility suite

The goal is to manage buckets, users, access policies, and credentials on an existing
[SeaweedFS](https://github.com/seaweedfs/seaweedfs) deployment from Pulumi. The provider
will be a native Go plugin with a single schema for Go, TypeScript, JavaScript, Python,
.NET, Java, Pulumi YAML, and Pulumi HCL.

The first end-to-end example will create a private bucket, grant a user access to just
that bucket, and issue an access key whose secret stays encrypted in Pulumi state.

This is an independent community project.
