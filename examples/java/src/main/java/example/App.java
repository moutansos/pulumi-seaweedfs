package example;

import static com.pulumi.codegen.internal.Serialization.jsonArray;
import static com.pulumi.codegen.internal.Serialization.jsonObject;
import static com.pulumi.codegen.internal.Serialization.jsonProperty;
import static com.pulumi.codegen.internal.Serialization.serializeJson;

import com.pulumi.Pulumi;
import com.pulumi.resources.CustomResourceOptions;
import io.github.moutansos.seaweedfs.AccessKey;
import io.github.moutansos.seaweedfs.AccessKeyArgs;
import io.github.moutansos.seaweedfs.Bucket;
import io.github.moutansos.seaweedfs.BucketArgs;
import io.github.moutansos.seaweedfs.User;
import io.github.moutansos.seaweedfs.UserArgs;
import io.github.moutansos.seaweedfs.UserPolicy;
import io.github.moutansos.seaweedfs.UserPolicyArgs;

public class App {
    public static void main(String[] args) {
        Pulumi.run(ctx -> {
            var config = ctx.config();

            var bucket = new Bucket("bucket", BucketArgs.builder()
                .name(config.get("bucketName").orElse("example-bucket"))
                .build());
            var user = new User("user", UserArgs.builder()
                .name(config.get("userName").orElse("example-user"))
                .build());

            // Grant the user only this bucket, derived from the bucket's ARN.
            var policy = new UserPolicy("policy", UserPolicyArgs.builder()
                .userName(user.name())
                .name("bucket-access")
                .policy(bucket.arn().applyValue(arn -> serializeJson(jsonObject(
                    jsonProperty("Version", "2012-10-17"),
                    jsonProperty("Statement", jsonArray(
                        jsonObject(
                            jsonProperty("Sid", "ListBucket"),
                            jsonProperty("Effect", "Allow"),
                            jsonProperty("Action", jsonArray("s3:ListBucket", "s3:ListBucketMultipartUploads")),
                            jsonProperty("Resource", arn)),
                        jsonObject(
                            jsonProperty("Sid", "Objects"),
                            jsonProperty("Effect", "Allow"),
                            jsonProperty("Action", jsonArray("s3:GetObject", "s3:PutObject", "s3:DeleteObject",
                                "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts")),
                            jsonProperty("Resource", arn + "/*"))))))))
                .build());

            // Issue the key once the user may use the bucket.
            var key = new AccessKey("key", AccessKeyArgs.builder()
                .userName(user.name())
                .build(), CustomResourceOptions.builder().dependsOn(policy).build());

            ctx.export("bucketName", bucket.name());
            ctx.export("arn", bucket.arn());
            ctx.export("userName", user.name());
            ctx.export("accessKeyId", key.accessKeyId());
            ctx.export("secretAccessKey", key.secretAccessKey());
        });
    }
}
