package provider

import (
	"context"
	"fmt"
	"strings"

	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/infer"

	"github.com/moutansos/pulumi-seaweedfs/provider/internal/client"
)

const userToken = "seaweedfs:index:User"

// User is an IAM user on the gateway.
type User struct{}

// UserArgs are the inputs of a User.
type UserArgs struct {
	Name string `pulumi:"name" provider:"replaceOnChanges"`
}

// UserState is the state of a User.
type UserState struct {
	UserArgs
	Arn string `pulumi:"arn"`
}

var (
	_ infer.CustomCheck[UserArgs]             = (*User)(nil)
	_ infer.CustomCreate[UserArgs, UserState] = (*User)(nil)
	_ infer.CustomRead[UserArgs, UserState]   = (*User)(nil)
	_ infer.CustomDelete[UserState]           = (*User)(nil)
	_ infer.Annotated                         = (*User)(nil)
	_ infer.Annotated                         = (*UserArgs)(nil)
	_ infer.Annotated                         = (*UserState)(nil)
)

func (u *User) Annotate(a infer.Annotator) {
	a.Describe(&u, "A user on a SeaweedFS S3 gateway, with no permissions of its own.\n\n"+
		"Grant access with `UserPolicy` and issue credentials with `AccessKey`. Changing `name` replaces the user. "+
		"Deleting the resource fails while the user still has inline policies or access keys, "+
		"because SeaweedFS would silently delete the policies with the user.\n\n"+
		"## Import\n\n"+
		"Import an existing user by name. Do not import the gateway's bootstrap identity from its `-s3.config` file.\n\n"+
		"```sh\npulumi import "+userToken+" <resource name> <user name>\n```\n")
}

func (u *UserArgs) Annotate(a infer.Annotator) {
	a.Describe(&u.Name, "Name of the user: 1 to 64 letters, digits, and `_+=,.@-`. Changing it replaces the user.")
}

func (u *UserState) Annotate(a infer.Annotator) {
	a.Describe(&u.Arn, "ARN of the user, as reported by the gateway.")
}

func userImportHint(name string) string {
	return fmt.Sprintf("to manage the existing user, import it: pulumi import %s <resource name> %s", userToken, name)
}

func (*User) Check(ctx context.Context, req infer.CheckRequest) (infer.CheckResponse[UserArgs], error) {
	args, failures, err := infer.DefaultCheck[UserArgs](ctx, req.NewInputs)
	if err != nil {
		return infer.CheckResponse[UserArgs]{Inputs: args, Failures: failures}, err
	}
	failures = append(failures, checkString(req.NewInputs, "name", client.ValidateUserName)...)
	return infer.CheckResponse[UserArgs]{Inputs: args, Failures: failures}, nil
}

func (*User) Create(ctx context.Context, req infer.CreateRequest[UserArgs]) (infer.CreateResponse[UserState], error) {
	name := req.Inputs.Name
	if req.DryRun {
		return infer.CreateResponse[UserState]{ID: name, Output: UserState{UserArgs: req.Inputs}}, previewUser(ctx, name)
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.CreateResponse[UserState]{}, err
	}
	u, err := c.CreateUser(ctx, name)
	if err != nil {
		if client.ClassOf(err) == client.ClassConflict {
			return infer.CreateResponse[UserState]{}, fmt.Errorf("user %q already exists and was not adopted: %w; %s", name, err, userImportHint(name))
		}
		return infer.CreateResponse[UserState]{}, fmt.Errorf("create user %q: %w", name, err)
	}
	return infer.CreateResponse[UserState]{ID: name, Output: UserState{UserArgs: req.Inputs, Arn: u.Arn}}, nil
}

func previewUser(ctx context.Context, name string) error {
	c, err := clientFrom(ctx)
	if err != nil || name == "" {
		return nil
	}
	_, found, err := c.GetUser(ctx, name)
	switch {
	case client.ClassOf(err) == client.ClassAccessDenied:
		p.GetLogger(ctx).Warningf("cannot check whether user %q already exists: %v", name, err)
		return nil
	case err != nil:
		return fmt.Errorf("check user %q: %w", name, err)
	case found:
		return fmt.Errorf("user %q already exists; %s", name, userImportHint(name))
	}
	return nil
}

// Read refreshes or imports a user. Only a confirmed absence removes it.
func (*User) Read(ctx context.Context, req infer.ReadRequest[UserArgs, UserState]) (infer.ReadResponse[UserArgs, UserState], error) {
	name := req.ID
	if err := client.ValidateUserName(name); err != nil {
		return infer.ReadResponse[UserArgs, UserState]{}, fmt.Errorf("invalid user ID: %w", err)
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.ReadResponse[UserArgs, UserState]{}, err
	}
	u, found, err := c.GetUser(ctx, name)
	if err != nil {
		return infer.ReadResponse[UserArgs, UserState]{}, fmt.Errorf("read user %q: %w", name, err)
	}
	if !found {
		if req.State.Name == "" {
			return infer.ReadResponse[UserArgs, UserState]{}, fmt.Errorf("user %q does not exist", name)
		}
		return infer.ReadResponse[UserArgs, UserState]{}, nil
	}
	args := UserArgs{Name: name}
	return infer.ReadResponse[UserArgs, UserState]{ID: name, Inputs: args, State: UserState{UserArgs: args, Arn: u.Arn}}, nil
}

// Delete refuses while the user has inline policies or access keys, since the
// gateway would delete the policies silently. A missing user counts as deleted.
func (*User) Delete(ctx context.Context, req infer.DeleteRequest[UserState]) (infer.DeleteResponse, error) {
	name := req.State.Name
	if name == "" {
		name = req.ID
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.DeleteResponse{}, err
	}
	if _, found, err := c.GetUser(ctx, name); err != nil {
		return infer.DeleteResponse{}, fmt.Errorf("delete user %q: %w", name, err)
	} else if !found {
		p.GetLogger(ctx).Warningf("user %q was already deleted", name)
		return infer.DeleteResponse{}, nil
	}
	att, err := c.Attachments(ctx, name)
	if err != nil {
		return infer.DeleteResponse{}, fmt.Errorf("delete user %q: list policies and keys: %w", name, err)
	}
	if !att.Empty() {
		var parts []string
		if len(att.Policies) > 0 {
			parts = append(parts, "inline policies "+strings.Join(att.Policies, ", "))
		}
		if len(att.AccessKeys) > 0 {
			parts = append(parts, "access keys "+strings.Join(att.AccessKeys, ", "))
		}
		return infer.DeleteResponse{}, fmt.Errorf("user %q still has %s; the provider never removes policies or keys it does not manage as resources. "+
			"Delete them (or their UserPolicy and AccessKey resources) first", name, strings.Join(parts, " and "))
	}
	if err := c.DeleteUser(ctx, name); err != nil {
		return infer.DeleteResponse{}, fmt.Errorf("delete user %q: %w", name, err)
	}
	return infer.DeleteResponse{}, nil
}
