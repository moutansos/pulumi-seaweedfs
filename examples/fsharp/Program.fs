open System.Collections.Generic
open System.Text.Json
open Pulumi
open Pulumi.FSharp
open Moutansos.Seaweedfs

// Grant the user only this bucket, derived from the bucket's ARN.
let bucketPolicy (arn: string) =
    JsonSerializer.Serialize(
        {| Version = "2012-10-17"
           Statement =
            [| box
                   {| Sid = "ListBucket"
                      Effect = "Allow"
                      Action = [| "s3:ListBucket"; "s3:ListBucketMultipartUploads" |]
                      Resource = arn |}
               box
                   {| Sid = "Objects"
                      Effect = "Allow"
                      Action =
                       [| "s3:GetObject"; "s3:PutObject"; "s3:DeleteObject"
                          "s3:AbortMultipartUpload"; "s3:ListMultipartUploadParts" |]
                      Resource = arn + "/*" |} |] |}
    )

let infra () =
    let config = Pulumi.Config()
    let orDefault fallback (value: string) = if isNull value then fallback else value

    let bucket =
        Bucket("bucket", BucketArgs(Name = input (config.Get "bucketName" |> orDefault "example-bucket")))

    let user =
        User("user", UserArgs(Name = input (config.Get "userName" |> orDefault "example-user")))

    let policy =
        UserPolicy(
            "policy",
            UserPolicyArgs(
                UserName = io user.Name,
                Name = input "bucket-access",
                Policy = io (bucket.Arn.Apply bucketPolicy)
            )
        )

    // Issue the key once the user may use the bucket.
    let options = CustomResourceOptions()
    options.DependsOn.Add(input (policy :> Resource))
    let key = AccessKey("key", AccessKeyArgs(UserName = io user.Name), options)

    dict
        [ "bucketName", bucket.Name :> obj
          "arn", bucket.Arn :> obj
          "userName", user.Name :> obj
          "accessKeyId", key.AccessKeyId :> obj
          "secretAccessKey", key.SecretAccessKey :> obj ]

[<EntryPoint>]
let main _ =
    Deployment.RunAsync(infra) |> Async.AwaitTask |> Async.RunSynchronously
