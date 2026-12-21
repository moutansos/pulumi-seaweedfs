package main

import (
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi/config"

	"github.com/moutansos/pulumi-seaweedfs/sdk/go/seaweedfs"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		name := config.Get(ctx, "bucketName")
		if name == "" {
			name = "example-bucket"
		}
		bucket, err := seaweedfs.NewBucket(ctx, "bucket", &seaweedfs.BucketArgs{
			Name: pulumi.String(name),
		})
		if err != nil {
			return err
		}
		ctx.Export("bucketName", bucket.Name)
		ctx.Export("arn", bucket.Arn)
		return nil
	})
}
