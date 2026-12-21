# Pulumi provider for SeaweedFS

**Status: early development.** Nothing is published yet. The
[implementation plan](PLAN.md) describes the design. So far:

1. A disposable compatibility suite verifies the SeaweedFS S3 and IAM behavior the
   provider needs.
2. The provider plugin manages buckets, users, inline policies, and access keys, with a
   generated schema and Go SDK and lifecycle tests run through the Pulumi CLI. SDKs for
   the other languages and a first release come next.

- [Provider reference](docs/provider.md): configuration, required permissions, and the
  `Bucket`, `User`, `UserPolicy`, and `AccessKey` resources
- [Examples](examples/README.md): a private bucket, a user limited to it, and an access
  key, in Pulumi YAML and Go
- [SeaweedFS API compatibility](docs/compatibility.md): tested releases, error codes,
  deviations from AWS, and how the provider must handle them
- [Minimum supported gateway configuration](docs/gateway-setup.md): required flags and
  bootstrap identity
- [Tests](tests/README.md): how to run the compatibility suite and lifecycle tests

The goal is to manage buckets, users, access policies, and credentials on an existing
[SeaweedFS](https://github.com/seaweedfs/seaweedfs) deployment from Pulumi. The provider
will be a native Go plugin with a single schema for Go, TypeScript, JavaScript, Python,
.NET, Java, Pulumi YAML, and Pulumi HCL.

This is an independent community project.
