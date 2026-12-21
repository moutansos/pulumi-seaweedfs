package provider

import (
	"context"
	"errors"
	"fmt"

	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/infer"

	"github.com/moutansos/pulumi-seaweedfs/provider/internal/client"
)

const accessKeyToken = "seaweedfs:index:AccessKey"

// AccessKey is an access key of a user.
type AccessKey struct{}

// AccessKeyArgs are the inputs of an AccessKey.
type AccessKeyArgs struct {
	UserName   string `pulumi:"userName" provider:"replaceOnChanges"`
	RotationID string `pulumi:"rotationId,optional" provider:"replaceOnChanges"`
}

// AccessKeyState is the state of an AccessKey.
type AccessKeyState struct {
	AccessKeyArgs
	AccessKeyID     string  `pulumi:"accessKeyId"`
	SecretAccessKey *string `pulumi:"secretAccessKey,optional" provider:"secret"`
	Status          string  `pulumi:"status"`
}

var (
	_ infer.CustomCheck[AccessKeyArgs]                  = (*AccessKey)(nil)
	_ infer.CustomCreate[AccessKeyArgs, AccessKeyState] = (*AccessKey)(nil)
	_ infer.CustomRead[AccessKeyArgs, AccessKeyState]   = (*AccessKey)(nil)
	_ infer.CustomDelete[AccessKeyState]                = (*AccessKey)(nil)
	_ infer.Annotated                                   = (*AccessKey)(nil)
	_ infer.Annotated                                   = (*AccessKeyArgs)(nil)
	_ infer.Annotated                                   = (*AccessKeyState)(nil)
)

func (k *AccessKey) Annotate(a infer.Annotator) {
	a.Describe(&k, "An access key of a SeaweedFS user.\n\n"+
		"The key is created once and never rotated by refresh, import, or an unchanged update. "+
		"`secretAccessKey` is a secret output, encrypted in state. To rotate, change `rotationId`: "+
		"the new key is created before the old one is revoked. For consumers that need overlap, use two "+
		"`AccessKey` resources and retire one at a time.\n\n"+
		"Deleting the resource revokes only this key.\n\n"+
		"The provider generates the key ID and secret and sends them to the gateway. If a response is lost, "+
		"it checks whether the key was created before retrying with the same ID, so it never creates a second key. "+
		"If it still cannot tell, the error names the key ID to check.\n\n"+
		"## Import\n\n"+
		"The import ID is `<userName>/<accessKeyId>`. The secret of an imported key cannot be recovered, "+
		"so `secretAccessKey` is not set; set `rotationId` to replace the key with one whose secret is known.\n\n"+
		"```sh\npulumi import "+accessKeyToken+" <resource name> <user name>/<access key ID>\n```\n")
}

func (k *AccessKeyArgs) Annotate(a infer.Annotator) {
	a.Describe(&k.UserName, "Name of the user the key belongs to. Changing it replaces the key.")
	a.Describe(&k.RotationID, "Any value. Changing it replaces the key with a new one, created before the old key is revoked.")
}

func (k *AccessKeyState) Annotate(a infer.Annotator) {
	a.Describe(&k.AccessKeyID, "Access key ID.")
	a.Describe(&k.SecretAccessKey, "Secret access key. Not set for imported keys.")
	a.Describe(&k.Status, "Key status reported by the gateway, for example `Active`.")
}

func (*AccessKey) Check(ctx context.Context, req infer.CheckRequest) (infer.CheckResponse[AccessKeyArgs], error) {
	args, failures, err := infer.DefaultCheck[AccessKeyArgs](ctx, req.NewInputs)
	if err != nil {
		return infer.CheckResponse[AccessKeyArgs]{Inputs: args, Failures: failures}, err
	}
	failures = append(failures, checkString(req.NewInputs, "userName", client.ValidateUserName)...)
	return infer.CheckResponse[AccessKeyArgs]{Inputs: args, Failures: failures}, nil
}

// Create mints a key. Preview never does.
func (*AccessKey) Create(ctx context.Context, req infer.CreateRequest[AccessKeyArgs]) (infer.CreateResponse[AccessKeyState], error) {
	if req.DryRun {
		return infer.CreateResponse[AccessKeyState]{Output: AccessKeyState{AccessKeyArgs: req.Inputs}}, nil
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.CreateResponse[AccessKeyState]{}, err
	}
	user := req.Inputs.UserName
	key, err := c.CreateAccessKey(ctx, user)
	if err != nil {
		var amb *client.AmbiguousKeyError
		if errors.As(err, &amb) {
			return infer.CreateResponse[AccessKeyState]{}, err
		}
		return infer.CreateResponse[AccessKeyState]{}, fmt.Errorf("create access key for user %q: %w", user, err)
	}
	secret := key.Secret
	return infer.CreateResponse[AccessKeyState]{
		ID: joinID(user, key.ID),
		Output: AccessKeyState{
			AccessKeyArgs:   req.Inputs,
			AccessKeyID:     key.ID,
			SecretAccessKey: &secret,
			Status:          key.Status,
		},
	}, nil
}

// Read refreshes or imports a key. The secret in state is kept while the
// gateway still lists the key ID; only a confirmed absence removes the key.
func (*AccessKey) Read(ctx context.Context, req infer.ReadRequest[AccessKeyArgs, AccessKeyState]) (infer.ReadResponse[AccessKeyArgs, AccessKeyState], error) {
	user, id, err := splitID(req.ID, "accessKeyId", client.ValidateUserName, client.ValidateAccessKeyID)
	if err != nil {
		return infer.ReadResponse[AccessKeyArgs, AccessKeyState]{}, err
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.ReadResponse[AccessKeyArgs, AccessKeyState]{}, err
	}
	key, found, err := c.GetAccessKey(ctx, user, id)
	if err != nil {
		return infer.ReadResponse[AccessKeyArgs, AccessKeyState]{}, fmt.Errorf("read access key %s of user %q: %w", id, user, err)
	}
	imported := req.State.AccessKeyID == ""
	if !found {
		if imported {
			return infer.ReadResponse[AccessKeyArgs, AccessKeyState]{}, fmt.Errorf("user %q has no access key %s", user, id)
		}
		return infer.ReadResponse[AccessKeyArgs, AccessKeyState]{}, nil
	}
	state := req.State
	if imported || state.AccessKeyID != id {
		state = AccessKeyState{AccessKeyArgs: AccessKeyArgs{UserName: user}, AccessKeyID: id}
	}
	state.UserName = user
	state.Status = key.Status
	return infer.ReadResponse[AccessKeyArgs, AccessKeyState]{ID: req.ID, Inputs: state.AccessKeyArgs, State: state}, nil
}

// Delete revokes only the tracked key and confirms it is gone.
func (*AccessKey) Delete(ctx context.Context, req infer.DeleteRequest[AccessKeyState]) (infer.DeleteResponse, error) {
	user, id := req.State.UserName, req.State.AccessKeyID
	if user == "" || id == "" {
		var err error
		if user, id, err = splitID(req.ID, "accessKeyId", client.ValidateUserName, client.ValidateAccessKeyID); err != nil {
			return infer.DeleteResponse{}, err
		}
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.DeleteResponse{}, err
	}
	if err := c.DeleteAccessKey(ctx, user, id); err != nil {
		return infer.DeleteResponse{}, fmt.Errorf("revoke access key %s of user %q: %w", id, user, err)
	}
	p.GetLogger(ctx).Debugf("revoked access key %s of user %q", id, user)
	return infer.DeleteResponse{}, nil
}
