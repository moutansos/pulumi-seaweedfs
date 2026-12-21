package provider

import (
	"context"
	"fmt"

	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/infer"

	"github.com/moutansos/pulumi-seaweedfs/provider/internal/client"
)

const bucketToken = "seaweedfs:index:Bucket"

// Bucket is a private S3 bucket on the gateway.
type Bucket struct{}

// BucketArgs are the inputs of a Bucket.
type BucketArgs struct {
	Name string `pulumi:"name" provider:"replaceOnChanges"`
}

// BucketState is the state of a Bucket.
type BucketState struct {
	BucketArgs
	Arn string `pulumi:"arn"`
}

var (
	_ infer.CustomCheck[BucketArgs]               = (*Bucket)(nil)
	_ infer.CustomCreate[BucketArgs, BucketState] = (*Bucket)(nil)
	_ infer.CustomRead[BucketArgs, BucketState]   = (*Bucket)(nil)
	_ infer.CustomDelete[BucketState]             = (*Bucket)(nil)
	_ infer.Annotated                             = (*Bucket)(nil)
	_ infer.Annotated                             = (*BucketArgs)(nil)
	_ infer.Annotated                             = (*BucketState)(nil)
)

func (b *Bucket) Annotate(a infer.Annotator) {
	a.Describe(&b, "A private bucket on a SeaweedFS S3 gateway.\n\n"+
		"The bucket is created with the gateway's default, owner-only access. "+
		"Changing `name` replaces the bucket. Deleting the resource fails while the bucket holds objects, "+
		"object versions, or incomplete multipart uploads; the provider never empties a bucket. "+
		"Use the `protect` resource option for buckets that must outlive the stack.\n\n"+
		"## Import\n\n"+
		"Import an existing bucket by name:\n\n"+
		"```sh\npulumi import "+bucketToken+" <resource name> <bucket name>\n```\n")
}

func (b *BucketArgs) Annotate(a infer.Annotator) {
	a.Describe(&b.Name, "Name of the bucket. 3 to 63 lowercase letters, digits, dots, and hyphens. Changing it replaces the bucket.")
}

func (b *BucketState) Annotate(a infer.Annotator) {
	a.Describe(&b.Arn, "ARN of the bucket, `arn:aws:s3:::<name>`, for use in policy documents.")
}

func bucketArn(name string) string { return "arn:aws:s3:::" + name }

func importHint(name string) string {
	return fmt.Sprintf("to manage the existing bucket, import it: pulumi import %s <resource name> %s. "+
		"If this stack already manages it and the bucket is being replaced under the same name, "+
		"use the deleteBeforeReplace resource option", bucketToken, name)
}

func (*Bucket) Check(ctx context.Context, req infer.CheckRequest) (infer.CheckResponse[BucketArgs], error) {
	args, failures, err := infer.DefaultCheck[BucketArgs](ctx, req.NewInputs)
	if err != nil {
		return infer.CheckResponse[BucketArgs]{Inputs: args, Failures: failures}, err
	}
	if v, ok := req.NewInputs.GetOk("name"); ok && v.IsString() {
		if verr := client.ValidateBucketName(v.AsString()); verr != nil {
			failures = append(failures, p.CheckFailure{Property: "name", Reason: verr.Error()})
		}
	}
	return infer.CheckResponse[BucketArgs]{Inputs: args, Failures: failures}, nil
}

func (*Bucket) Create(ctx context.Context, req infer.CreateRequest[BucketArgs]) (infer.CreateResponse[BucketState], error) {
	name := req.Inputs.Name
	state := BucketState{BucketArgs: req.Inputs, Arn: bucketArn(name)}
	if req.DryRun {
		return infer.CreateResponse[BucketState]{ID: name, Output: state}, previewCreate(ctx, name)
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.CreateResponse[BucketState]{}, err
	}
	if err := c.CreateBucket(ctx, name); err != nil {
		if client.ClassOf(err) == client.ClassConflict {
			return infer.CreateResponse[BucketState]{}, fmt.Errorf("bucket %q already exists and was not adopted: %w; %s", name, err, importHint(name))
		}
		return infer.CreateResponse[BucketState]{}, fmt.Errorf("create bucket %q: %w", name, err)
	}
	return infer.CreateResponse[BucketState]{ID: name, Output: state}, nil
}

// previewCreate never mutates the gateway. A read-only check reports a name
// clash before `up`. It is skipped when the name or the provider configuration
// is not known yet, and lacking permission to check is only a warning.
func previewCreate(ctx context.Context, name string) error {
	if name == "" {
		return nil
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return nil
	}
	exists, err := c.BucketExists(ctx, name)
	switch {
	case client.ClassOf(err) == client.ClassAccessDenied:
		p.GetLogger(ctx).Warningf("cannot check whether bucket %q already exists: %v", name, err)
		return nil
	case err != nil:
		return fmt.Errorf("check bucket %q: %w", name, err)
	case exists:
		return fmt.Errorf("bucket %q already exists; %s", name, importHint(name))
	}
	return nil
}

// Read refreshes or imports a bucket. Only a confirmed absence removes it from
// state; access denied and network errors fail the refresh.
func (*Bucket) Read(ctx context.Context, req infer.ReadRequest[BucketArgs, BucketState]) (infer.ReadResponse[BucketArgs, BucketState], error) {
	name := req.ID
	if err := client.ValidateBucketName(name); err != nil {
		return infer.ReadResponse[BucketArgs, BucketState]{}, fmt.Errorf("invalid bucket ID: %w", err)
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.ReadResponse[BucketArgs, BucketState]{}, err
	}
	exists, err := c.BucketExists(ctx, name)
	if err != nil {
		return infer.ReadResponse[BucketArgs, BucketState]{}, fmt.Errorf("read bucket %q: %w", name, err)
	}
	if !exists {
		if req.State.Name == "" {
			// Without prior state this is an import, which needs a bucket.
			return infer.ReadResponse[BucketArgs, BucketState]{}, fmt.Errorf("bucket %q does not exist", name)
		}
		return infer.ReadResponse[BucketArgs, BucketState]{}, nil
	}
	args := BucketArgs{Name: name}
	return infer.ReadResponse[BucketArgs, BucketState]{
		ID:     name,
		Inputs: args,
		State:  BucketState{BucketArgs: args, Arn: bucketArn(name)},
	}, nil
}

// Delete removes an empty bucket. It refuses, without changing anything, when
// the bucket has any content, and succeeds when the bucket is already gone.
func (*Bucket) Delete(ctx context.Context, req infer.DeleteRequest[BucketState]) (infer.DeleteResponse, error) {
	name := req.State.Name
	if name == "" {
		name = req.ID
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.DeleteResponse{}, err
	}
	exists, err := c.BucketExists(ctx, name)
	if err != nil {
		return infer.DeleteResponse{}, fmt.Errorf("delete bucket %q: %w", name, err)
	}
	if !exists {
		p.GetLogger(ctx).Warningf("bucket %q was already deleted", name)
		return infer.DeleteResponse{}, nil
	}
	contents, err := c.Contents(ctx, name)
	if err != nil {
		if client.IsNotFound(err) {
			return infer.DeleteResponse{}, nil
		}
		return infer.DeleteResponse{}, fmt.Errorf("delete bucket %q: check contents: %w", name, err)
	}
	if !contents.Empty() {
		return infer.DeleteResponse{}, notEmptyError(name, contents.String())
	}
	if err := c.DeleteBucket(ctx, name); err != nil {
		if client.ClassOf(err) == client.ClassConflict {
			return infer.DeleteResponse{}, notEmptyError(name, "content added after the emptiness check")
		}
		return infer.DeleteResponse{}, fmt.Errorf("delete bucket %q: %w", name, err)
	}
	return infer.DeleteResponse{}, nil
}

func notEmptyError(name, what string) error {
	return fmt.Errorf("bucket %q is not empty (%s); the provider never deletes bucket contents. "+
		"Remove the contents yourself and retry, or keep the bucket and drop it from the stack with "+
		"`pulumi state delete <urn>`", name, what)
}
