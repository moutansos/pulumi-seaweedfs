# Pulumi provider for SeaweedFS

**Status: design stage.** This repository contains the [implementation plan](PLAN.md).
There is no installable provider or SDK yet.

The goal is to manage buckets, users, access policies, and credentials on an existing
[SeaweedFS](https://github.com/seaweedfs/seaweedfs) deployment from Pulumi. The provider
will be a native Go plugin with a single schema for Go, TypeScript, JavaScript, Python,
.NET, Java, Pulumi YAML, and Pulumi HCL.

The first end-to-end example will create a private bucket, grant a user access to just
that bucket, and issue an access key whose secret stays encrypted in Pulumi state.

This is an independent community project.
