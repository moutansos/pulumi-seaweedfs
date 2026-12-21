using System.Collections.Generic;
using System.Text.Json;
using Pulumi;
using Moutansos.Seaweedfs;

return await Deployment.RunAsync(() =>
{
    var config = new Pulumi.Config();

    var bucket = new Bucket("bucket", new BucketArgs
    {
        Name = config.Get("bucketName") ?? "example-bucket",
    });
    var user = new User("user", new UserArgs
    {
        Name = config.Get("userName") ?? "example-user",
    });

    // Grant the user only this bucket, derived from the bucket's ARN.
    var policy = new UserPolicy("policy", new UserPolicyArgs
    {
        UserName = user.Name,
        Name = "bucket-access",
        Policy = bucket.Arn.Apply(arn => JsonSerializer.Serialize(new
        {
            Version = "2012-10-17",
            Statement = new object[]
            {
                new
                {
                    Sid = "ListBucket",
                    Effect = "Allow",
                    Action = new[] { "s3:ListBucket", "s3:ListBucketMultipartUploads" },
                    Resource = arn,
                },
                new
                {
                    Sid = "Objects",
                    Effect = "Allow",
                    Action = new[]
                    {
                        "s3:GetObject", "s3:PutObject", "s3:DeleteObject",
                        "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts",
                    },
                    Resource = $"{arn}/*",
                },
            },
        })),
    });

    // Issue the key once the user may use the bucket.
    var key = new AccessKey("key", new AccessKeyArgs
    {
        UserName = user.Name,
    }, new CustomResourceOptions { DependsOn = { policy } });

    return new Dictionary<string, object?>
    {
        ["bucketName"] = bucket.Name,
        ["arn"] = bucket.Arn,
        ["userName"] = user.Name,
        ["accessKeyId"] = key.AccessKeyId,
        ["secretAccessKey"] = key.SecretAccessKey,
    };
});
