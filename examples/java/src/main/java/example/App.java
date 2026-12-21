package example;

import com.google.gson.Gson;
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
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

public class App {
    /** A JSON object that keeps its keys in the order given. */
    private static Map<String, Object> object(Object... keysAndValues) {
        var map = new LinkedHashMap<String, Object>();
        for (int i = 0; i < keysAndValues.length; i += 2) {
            map.put((String) keysAndValues[i], keysAndValues[i + 1]);
        }
        return map;
    }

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
                .policy(bucket.arn().applyValue(arn -> new Gson().toJson(object(
                    "Version", "2012-10-17",
                    "Statement", List.of(
                        object(
                            "Sid", "ListBucket",
                            "Effect", "Allow",
                            "Action", List.of("s3:ListBucket", "s3:ListBucketMultipartUploads"),
                            "Resource", arn),
                        object(
                            "Sid", "Objects",
                            "Effect", "Allow",
                            "Action", List.of("s3:GetObject", "s3:PutObject", "s3:DeleteObject",
                                "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"),
                            "Resource", arn + "/*"))))))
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
