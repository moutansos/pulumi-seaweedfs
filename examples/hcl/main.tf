terraform {
  required_providers {
    seaweedfs = {
      source  = "pulumi/moutansos/seaweedfs"
      version = "0.0.1-alpha.0"
    }
  }
}

variable "bucketName" {
  type    = string
  default = "example-bucket"
}

variable "userName" {
  type    = string
  default = "example-user"
}

resource "seaweedfs_bucket" "bucket" {
  name = var.bucketName
}

resource "seaweedfs_user" "user" {
  name = var.userName
}

# Grant the user only this bucket, derived from the bucket's ARN.
resource "seaweedfs_user_policy" "policy" {
  user_name = seaweedfs_user.user.name
  name      = "bucket-access"
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid      = "ListBucket"
        Effect   = "Allow"
        Action   = ["s3:ListBucket", "s3:ListBucketMultipartUploads"]
        Resource = seaweedfs_bucket.bucket.arn
      },
      {
        Sid    = "Objects"
        Effect = "Allow"
        Action = ["s3:GetObject", "s3:PutObject", "s3:DeleteObject",
        "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"]
        Resource = "${seaweedfs_bucket.bucket.arn}/*"
      },
    ]
  })
}

# Issue the key once the user may use the bucket.
resource "seaweedfs_access_key" "key" {
  user_name  = seaweedfs_user.user.name
  depends_on = [seaweedfs_user_policy.policy]
}

output "bucketName" {
  value = seaweedfs_bucket.bucket.name
}

output "arn" {
  value = seaweedfs_bucket.bucket.arn
}

output "userName" {
  value = seaweedfs_user.user.name
}

output "accessKeyId" {
  value = seaweedfs_access_key.key.access_key_id
}

output "secretAccessKey" {
  value     = seaweedfs_access_key.key.secret_access_key
  sensitive = true
}
