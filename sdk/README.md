# Pulumi provider for SeaweedFS

Manage buckets, users, inline policies, and access keys on an existing
[SeaweedFS](https://github.com/seaweedfs/seaweedfs) S3 gateway with
[Pulumi](https://www.pulumi.com).

This is an independent community project, not affiliated with Pulumi or SeaweedFS.

| Language | Package |
| --- | --- |
| TypeScript and JavaScript | `@moutansos/pulumi-seaweedfs` on npm |
| .NET | `Moutansos.Seaweedfs` on NuGet |
| Go | `github.com/moutansos/pulumi-seaweedfs/sdk/go/seaweedfs` |
| Python | `pulumi-seaweedfs` on PyPI (not published yet) |
| Java | `io.github.moutansos:seaweedfs` on Maven Central (not published yet) |
| Pulumi YAML | no package; use the resource types such as `seaweedfs:index:Bucket` |
| Pulumi HCL | no package; declare `source = "pulumi/moutansos/seaweedfs"` in `required_providers` (see the [HCL notes](https://github.com/moutansos/pulumi-seaweedfs/blob/main/examples/README.md#local-builds) for installing the plugin) |

The Pulumi CLI downloads the provider plugin from the project's GitHub releases the first
time a program uses it.

## Resources

- `seaweedfs:index:Bucket`: a private bucket. Deletion refuses while the bucket holds data.
- `seaweedfs:index:User`: an IAM user with no permissions of its own.
- `seaweedfs:index:UserPolicy`: an inline policy of a user, validated against what
  SeaweedFS can enforce.
- `seaweedfs:index:AccessKey`: an access key whose secret is stored encrypted in Pulumi
  state. Change `rotationId` to rotate it.

## Configuration

```sh
pulumi config set seaweedfs:endpoint https://s3.example.com
pulumi config set --secret seaweedfs:accessKeyId     # reads the value from stdin
pulumi config set --secret seaweedfs:secretAccessKey
```

The gateway must allow IAM writes (`-s3.iam.readOnly=false`), and the credentials need
administrator rights.

See the [repository](https://github.com/moutansos/pulumi-seaweedfs) for the full provider
reference, required gateway configuration, and examples in every supported language.
