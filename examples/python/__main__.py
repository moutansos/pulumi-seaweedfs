import json

import pulumi
import pulumi_seaweedfs as seaweedfs

config = pulumi.Config()

bucket = seaweedfs.Bucket("bucket", name=config.get("bucketName") or "example-bucket")
user = seaweedfs.User("user", name=config.get("userName") or "example-user")


def bucket_policy(arn: str) -> str:
    """Grant the user only this bucket, derived from the bucket's ARN."""
    return json.dumps({
        "Version": "2012-10-17",
        "Statement": [
            {
                "Sid": "ListBucket",
                "Effect": "Allow",
                "Action": ["s3:ListBucket", "s3:ListBucketMultipartUploads"],
                "Resource": arn,
            },
            {
                "Sid": "Objects",
                "Effect": "Allow",
                "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject",
                           "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"],
                "Resource": f"{arn}/*",
            },
        ],
    })


policy = seaweedfs.UserPolicy(
    "policy",
    user_name=user.name,
    name="bucket-access",
    policy=bucket.arn.apply(bucket_policy),
)

# Issue the key once the user may use the bucket.
key = seaweedfs.AccessKey(
    "key",
    user_name=user.name,
    opts=pulumi.ResourceOptions(depends_on=[policy]),
)

pulumi.export("bucketName", bucket.name)
pulumi.export("arn", bucket.arn)
pulumi.export("userName", user.name)
pulumi.export("accessKeyId", key.access_key_id)
pulumi.export("secretAccessKey", key.secret_access_key)
