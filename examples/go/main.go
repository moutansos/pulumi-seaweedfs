package main

import (
	"encoding/json"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi/config"

	"github.com/moutansos/pulumi-seaweedfs/sdk/go/seaweedfs"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		bucketName := config.Get(ctx, "bucketName")
		if bucketName == "" {
			bucketName = "example-bucket"
		}
		userName := config.Get(ctx, "userName")
		if userName == "" {
			userName = "example-user"
		}

		bucket, err := seaweedfs.NewBucket(ctx, "bucket", &seaweedfs.BucketArgs{
			Name: pulumi.String(bucketName),
		})
		if err != nil {
			return err
		}
		user, err := seaweedfs.NewUser(ctx, "user", &seaweedfs.UserArgs{
			Name: pulumi.String(userName),
		})
		if err != nil {
			return err
		}

		// Grant the user only this bucket, derived from the bucket's ARN.
		document := bucket.Arn.ApplyT(func(arn string) (string, error) {
			doc, err := json.Marshal(map[string]any{
				"Version": "2012-10-17",
				"Statement": []map[string]any{
					{
						"Sid":      "ListBucket",
						"Effect":   "Allow",
						"Action":   []string{"s3:ListBucket", "s3:ListBucketMultipartUploads"},
						"Resource": arn,
					},
					{
						"Sid":    "Objects",
						"Effect": "Allow",
						"Action": []string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject",
							"s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"},
						"Resource": arn + "/*",
					},
				},
			})
			return string(doc), err
		}).(pulumi.StringOutput)
		policy, err := seaweedfs.NewUserPolicy(ctx, "policy", &seaweedfs.UserPolicyArgs{
			UserName: user.Name,
			Name:     pulumi.String("bucket-access"),
			Policy:   document,
		})
		if err != nil {
			return err
		}

		// Issue the key once the user may use the bucket.
		key, err := seaweedfs.NewAccessKey(ctx, "key", &seaweedfs.AccessKeyArgs{
			UserName: user.Name,
		}, pulumi.DependsOn([]pulumi.Resource{policy}))
		if err != nil {
			return err
		}

		ctx.Export("bucketName", bucket.Name)
		ctx.Export("arn", bucket.Arn)
		ctx.Export("userName", user.Name)
		ctx.Export("accessKeyId", key.AccessKeyId)
		ctx.Export("secretAccessKey", key.SecretAccessKey)
		return nil
	})
}
