---
title: SeaweedFS
meta_desc: Use the Pulumi SeaweedFS provider to manage buckets, users, inline policies, and access keys on an existing SeaweedFS S3 gateway.
layout: package
---

The SeaweedFS provider for Pulumi lets you manage buckets, users, inline policies, and access keys on an existing [SeaweedFS](https://github.com/seaweedfs/seaweedfs) S3 gateway as part of your Pulumi programs. It does not install or operate SeaweedFS itself.

This is an independent community project, not affiliated with Pulumi or SeaweedFS.

## Installation

{{< chooser language "typescript,python,go,csharp,java,yaml,hcl" >}}
{{% choosable language typescript %}}

npm:

```bash
npm install @moutansos/pulumi-seaweedfs
```

Yarn:

```bash
yarn add @moutansos/pulumi-seaweedfs
```

pnpm:

```bash
pnpm add @moutansos/pulumi-seaweedfs
```

Bun:

```bash
bun add @moutansos/pulumi-seaweedfs
```

{{% /choosable %}}
{{% choosable language python %}}

The Python SDK is not on PyPI yet. Run this in your Pulumi project to generate it locally:

```bash
pulumi package add moutansos/seaweedfs
```

{{% /choosable %}}
{{% choosable language go %}}

```bash
go get github.com/moutansos/pulumi-seaweedfs/sdk/go/seaweedfs
```

{{% /choosable %}}
{{% choosable language csharp %}}

```bash
dotnet add package Moutansos.Seaweedfs
```

{{% /choosable %}}
{{% choosable language java %}}

The Java SDK is not on Maven Central yet. Run this in your Pulumi project to generate it locally, then follow the instructions it prints:

```bash
pulumi package add moutansos/seaweedfs
```

{{% /choosable %}}
{{% choosable language yaml %}}

```bash
pulumi package add moutansos/seaweedfs
```

{{% /choosable %}}
{{% choosable language hcl %}}

Add the package to your Pulumi project, which records where to download the provider:

```bash
pulumi package add moutansos/seaweedfs
```

Then declare the provider in your program:

```hcl
terraform {
  required_providers {
    seaweedfs = {
      source  = "pulumi/moutansos/seaweedfs"
      version = "0.1.0-rc.1"
    }
  }
}
```

{{% /choosable %}}
{{< /chooser >}}

## Example Usage

This program creates a private bucket. Choose a bucket name that does not exist on the gateway yet: the provider never adopts an existing bucket.

{{< chooser language "typescript,python,go,csharp,java,yaml,hcl" >}}
{{% choosable language typescript %}}

```typescript
import * as seaweedfs from "@moutansos/pulumi-seaweedfs";

const bucket = new seaweedfs.Bucket("bucket", { name: "example-bucket" });

export const arn = bucket.arn;
```

{{% /choosable %}}
{{% choosable language python %}}

```python
import pulumi
import pulumi_seaweedfs as seaweedfs

bucket = seaweedfs.Bucket("bucket", name="example-bucket")

pulumi.export("arn", bucket.arn)
```

{{% /choosable %}}
{{% choosable language go %}}

```go
package main

import (
	"github.com/moutansos/pulumi-seaweedfs/sdk/go/seaweedfs"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		bucket, err := seaweedfs.NewBucket(ctx, "bucket", &seaweedfs.BucketArgs{
			Name: pulumi.String("example-bucket"),
		})
		if err != nil {
			return err
		}
		ctx.Export("arn", bucket.Arn)
		return nil
	})
}
```

{{% /choosable %}}
{{% choosable language csharp %}}

```csharp
using System.Collections.Generic;
using Pulumi;
using Moutansos.Seaweedfs;

return await Deployment.RunAsync(() =>
{
    var bucket = new Bucket("bucket", new BucketArgs
    {
        Name = "example-bucket",
    });

    return new Dictionary<string, object?>
    {
        ["arn"] = bucket.Arn,
    };
});
```

{{% /choosable %}}
{{% choosable language java %}}

```java
package example;

import com.pulumi.Pulumi;
import io.github.moutansos.seaweedfs.Bucket;
import io.github.moutansos.seaweedfs.BucketArgs;

public class App {
    public static void main(String[] args) {
        Pulumi.run(ctx -> {
            var bucket = new Bucket("bucket", BucketArgs.builder()
                .name("example-bucket")
                .build());

            ctx.export("arn", bucket.arn());
        });
    }
}
```

{{% /choosable %}}
{{% choosable language yaml %}}

```yaml
# Add this to Pulumi.yaml.
resources:
  bucket:
    type: seaweedfs:index:Bucket
    properties:
      name: example-bucket
outputs:
  arn: ${bucket.arn}
```

{{% /choosable %}}
{{% choosable language hcl %}}

```hcl
# Add this below the terraform block from the installation instructions.
resource "seaweedfs_bucket" "bucket" {
  name = "example-bucket"
}

output "arn" {
  value = seaweedfs_bucket.bucket.arn
}
```

{{% /choosable %}}
{{< /chooser >}}

Configure the gateway and an administrator's credentials before running `pulumi up`:

```bash
pulumi config set seaweedfs:endpoint https://s3.example.com
pulumi config set --secret seaweedfs:accessKeyId     # reads the value from stdin
pulumi config set --secret seaweedfs:secretAccessKey
```

The [examples](https://github.com/moutansos/pulumi-seaweedfs/tree/main/examples) add a user limited to the bucket, its policy, and an access key, in every language.

## Configuration

- `endpoint` (Required) - URL of the SeaweedFS S3 gateway, for example `https://s3.example.com`, without credentials, a path, or a query. May also be set with the `SEAWEEDFS_ENDPOINT` environment variable.
- `accessKeyId` (Required, Secret) - Access key ID of a gateway administrator. May also be set with the `SEAWEEDFS_ACCESS_KEY_ID` environment variable. Set it together with `secretAccessKey` and in the same place: if either is in the Pulumi configuration, both must be.
- `secretAccessKey` (Required, Secret) - Secret access key of a gateway administrator. May also be set with the `SEAWEEDFS_SECRET_ACCESS_KEY` environment variable. Set it together with `accessKeyId` and in the same place: if either is in the Pulumi configuration, both must be.
- `iamEndpoint` (Optional) - URL of the IAM API, if the S3 gateway does not serve it itself. Defaults to `endpoint`. The separate listener started by `weed server -iam` is not supported, because it does not enforce authentication.
- `region` (Optional) - SigV4 signing region. May also be set with the `SEAWEEDFS_REGION` environment variable. Defaults to `us-east-1`.
- `allowHttp` (Optional) - Permit `http://` endpoints. Credentials then cross the network unencrypted, so use it only in isolated development environments. Defaults to `false`.
- `requestTimeoutSeconds` (Optional) - Timeout for each HTTP request to the gateway, in seconds. Defaults to `30`.

Pulumi configuration takes precedence over environment variables. The provider never takes credentials, a region, or endpoints from AWS environment variables, and never uses shared AWS configuration files or instance metadata.

## Requirements

- The gateway must enforce authentication, and the configured credentials need administrator rights on it.
- Managing users, policies, and access keys needs a gateway started with `-s3.iam.readOnly=false`. Also set `-s3.iam.selfServiceRequiresGrant=true`, so that issued keys cannot create further keys for their own user. The standalone `weed s3` command names these flags without the `s3.` prefix.

See [gateway setup](https://github.com/moutansos/pulumi-seaweedfs/blob/main/docs/gateway-setup.md) for the full gateway configuration and [compatibility](https://github.com/moutansos/pulumi-seaweedfs/blob/main/docs/compatibility.md) for the tested SeaweedFS releases.

## Resources

- `Bucket`: a private bucket. Deletion is refused while the bucket holds any data.
- `User`: a user with no permissions of its own.
- `UserPolicy`: an inline policy that grants a user access to buckets and objects.
- `AccessKey`: an access key for a user. Its secret is encrypted in Pulumi state. Change `rotationId` to rotate it.

The [provider reference](https://github.com/moutansos/pulumi-seaweedfs/blob/main/docs/provider.md) covers imports, key rotation, required permissions, and the behavior of each resource in detail.
