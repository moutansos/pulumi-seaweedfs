# Pulumi provider for SeaweedFS

**Status: early development, before 1.0.** Breaking changes are possible in minor
releases. See the [provider reference](docs/provider.md#installation) for installation. The
[implementation plan](PLAN.md) describes the design. So far:

1. A disposable compatibility suite verifies the SeaweedFS S3 and IAM behavior the
   provider needs.
2. The provider plugin manages buckets, users, inline policies, and access keys, with
   lifecycle tests run through the Pulumi CLI.
3. SDKs are generated for Go, TypeScript and JavaScript, Python, .NET, and Java, and the
   same example runs in every language, including Pulumi YAML and HCL.
4. An automated release workflow publishes the plugin to GitHub releases and the SDKs to
   npm and NuGet, then verifies installation from them on a clean machine.

- [Provider reference](docs/provider.md): configuration, required permissions, and the
  `Bucket`, `User`, `UserPolicy`, and `AccessKey` resources
- [Examples](examples/README.md): a private bucket, a user limited to it, and an access
  key, in every supported language
- [SeaweedFS API compatibility](docs/compatibility.md): tested releases, error codes,
  deviations from AWS, and how the provider must handle them
- [Minimum supported gateway configuration](docs/gateway-setup.md): required flags and
  bootstrap identity
- [Tests](tests/README.md): how to run the compatibility suite and lifecycle tests
- [Contributing](CONTRIBUTING.md): development setup, rules for changes, and support scope
- [Releasing](docs/releasing.md): how releases are cut and published
- [Security policy](SECURITY.md): how to report a vulnerability privately

The goal is to manage buckets, users, access policies, and credentials on an existing
[SeaweedFS](https://github.com/seaweedfs/seaweedfs) deployment from Pulumi. The provider
is a native Go plugin with a single schema for Go, TypeScript, JavaScript, Python, .NET,
Java, Pulumi YAML, and Pulumi HCL.

This is an independent community project, not affiliated with Pulumi or SeaweedFS,
maintained by [@moutansos](https://github.com/moutansos). It is released under the
[MIT license](LICENSE).
