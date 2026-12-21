package client

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

var bucketNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// ValidateBucketName applies the S3 general-purpose bucket naming rules.
// The gateway enforces most of them too, but checking locally lets preview
// report problems without contacting it.
func ValidateBucketName(name string) error {
	switch {
	case len(name) < 3 || len(name) > 63:
		return fmt.Errorf("bucket name %q must be between 3 and 63 characters long", name)
	case !bucketNamePattern.MatchString(name):
		return fmt.Errorf("bucket name %q may contain only lowercase letters, digits, dots, and hyphens, and must begin and end with a letter or digit", name)
	case strings.Contains(name, ".."):
		return fmt.Errorf("bucket name %q must not contain two adjacent dots", name)
	case strings.Contains(name, ".-") || strings.Contains(name, "-."):
		return fmt.Errorf("bucket name %q must not contain a dot next to a hyphen", name)
	case net.ParseIP(name) != nil:
		return fmt.Errorf("bucket name %q must not be formatted as an IP address", name)
	case strings.HasPrefix(name, "xn--"), strings.HasPrefix(name, "sthree-"):
		return fmt.Errorf("bucket name %q must not start with a reserved prefix (xn--, sthree-)", name)
	case strings.HasSuffix(name, "-s3alias"), strings.HasSuffix(name, "--ol-s3"):
		return fmt.Errorf("bucket name %q must not end with a reserved suffix (-s3alias, --ol-s3)", name)
	case name == "filemeta":
		return fmt.Errorf("bucket name %q is reserved by SeaweedFS", name)
	}
	return nil
}

// CreateBucket creates a private bucket. It is never retried: after a lost
// response, a retry would report BucketAlreadyOwnedByYou and the provider
// could not tell its own bucket from someone else's.
func (c *Client) CreateBucket(ctx context.Context, name string) error {
	if err := c.Preflight(ctx); err != nil {
		return err
	}
	_, err := c.s3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(name)}, noRetry)
	return classify(ctx, "CreateBucket", err)
}

// BucketExists reports whether the bucket exists. Only a confirmed 404 is
// reported as absent; access denied and network failures are errors.
func (c *Client) BucketExists(ctx context.Context, name string) (bool, error) {
	if err := c.Preflight(ctx); err != nil {
		return false, err
	}
	_, err := c.s3.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(name)})
	if err = classify(ctx, "HeadBucket", err); err != nil {
		if IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// BucketContents describes what keeps a bucket from being empty.
type BucketContents struct {
	Objects        bool
	Versions       bool
	PendingUploads bool
}

// Empty reports whether nothing was found.
func (b BucketContents) Empty() bool { return !b.Objects && !b.Versions && !b.PendingUploads }

func (b BucketContents) String() string {
	var parts []string
	if b.Objects {
		parts = append(parts, "objects")
	}
	if b.Versions {
		parts = append(parts, "object versions or delete markers")
	}
	if b.PendingUploads {
		parts = append(parts, "incomplete multipart uploads")
	}
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, ", ")
}

// Contents lists at most one entry of each kind. The gateway discards
// incomplete multipart uploads when it deletes a bucket, so they count as
// content.
func (c *Client) Contents(ctx context.Context, name string) (BucketContents, error) {
	var out BucketContents
	objs, err := c.s3.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(name), MaxKeys: aws.Int32(1)})
	if err != nil {
		return out, classify(ctx, "ListObjectsV2", err)
	}
	out.Objects = len(objs.Contents) > 0
	if !out.Objects {
		// Version listings include current objects, so they only reveal
		// noncurrent versions and delete markers when there are none.
		vers, err := c.s3.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String(name), MaxKeys: aws.Int32(1)})
		if err != nil {
			return out, classify(ctx, "ListObjectVersions", err)
		}
		out.Versions = len(vers.Versions) > 0 || len(vers.DeleteMarkers) > 0
	}
	ups, err := c.s3.ListMultipartUploads(ctx, &s3.ListMultipartUploadsInput{Bucket: aws.String(name), MaxUploads: aws.Int32(1)})
	if err != nil {
		return out, classify(ctx, "ListMultipartUploads", err)
	}
	out.PendingUploads = len(ups.Uploads) > 0
	return out, nil
}

// DeleteBucket deletes an empty bucket. A bucket that is already gone counts
// as deleted.
func (c *Client) DeleteBucket(ctx context.Context, name string) error {
	if err := c.Preflight(ctx); err != nil {
		return err
	}
	_, err := c.s3.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(name)})
	if err = classify(ctx, "DeleteBucket", err); IsNotFound(err) {
		return nil
	}
	return err
}
