import * as pulumi from "@pulumi/pulumi";
import * as seaweedfs from "@moutansos/pulumi-seaweedfs";

const config = new pulumi.Config();

const bucket = new seaweedfs.Bucket("bucket", {
    name: config.get("bucketName") ?? "example-bucket",
});
const user = new seaweedfs.User("user", {
    name: config.get("userName") ?? "example-user",
});

// Grant the user only this bucket, derived from the bucket's ARN.
const policy = new seaweedfs.UserPolicy("policy", {
    userName: user.name,
    name: "bucket-access",
    policy: bucket.arn.apply(arn => JSON.stringify({
        Version: "2012-10-17",
        Statement: [
            {
                Sid: "ListBucket",
                Effect: "Allow",
                Action: ["s3:ListBucket", "s3:ListBucketMultipartUploads"],
                Resource: arn,
            },
            {
                Sid: "Objects",
                Effect: "Allow",
                Action: ["s3:GetObject", "s3:PutObject", "s3:DeleteObject",
                    "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"],
                Resource: `${arn}/*`,
            },
        ],
    })),
});

// Issue the key once the user may use the bucket.
const key = new seaweedfs.AccessKey("key", { userName: user.name }, { dependsOn: [policy] });

export const bucketName = bucket.name;
export const arn = bucket.arn;
export const userName = user.name;
export const accessKeyId = key.accessKeyId;
export const secretAccessKey = key.secretAccessKey;
