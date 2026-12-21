package provider

import (
	"context"
	"fmt"
	"strings"

	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/infer"

	"github.com/moutansos/pulumi-seaweedfs/provider/internal/client"
)

const userPolicyToken = "seaweedfs:index:UserPolicy"

// UserPolicy is an inline policy of a user.
type UserPolicy struct{}

// UserPolicyArgs are the inputs of a UserPolicy.
type UserPolicyArgs struct {
	UserName string `pulumi:"userName" provider:"replaceOnChanges"`
	Name     string `pulumi:"name" provider:"replaceOnChanges"`
	Policy   string `pulumi:"policy"`
}

// UserPolicyState is the state of a UserPolicy.
type UserPolicyState struct {
	UserPolicyArgs
}

var (
	_ infer.CustomCheck[UserPolicyArgs]                   = (*UserPolicy)(nil)
	_ infer.CustomDiff[UserPolicyArgs, UserPolicyState]   = (*UserPolicy)(nil)
	_ infer.CustomCreate[UserPolicyArgs, UserPolicyState] = (*UserPolicy)(nil)
	_ infer.CustomUpdate[UserPolicyArgs, UserPolicyState] = (*UserPolicy)(nil)
	_ infer.CustomRead[UserPolicyArgs, UserPolicyState]   = (*UserPolicy)(nil)
	_ infer.CustomDelete[UserPolicyState]                 = (*UserPolicy)(nil)
	_ infer.Annotated                                     = (*UserPolicy)(nil)
	_ infer.Annotated                                     = (*UserPolicyArgs)(nil)
)

func (u *UserPolicy) Annotate(a infer.Annotator) {
	a.Describe(&u, "An inline policy of a SeaweedFS user.\n\n"+
		"SeaweedFS accepts only `Allow` statements with S3 actions (`s3:...`) on S3 resources "+
		"(`arn:aws:s3:::...` or `*`). `Deny`, `NotAction`, `NotResource`, and `Principal` are rejected during preview. "+
		"A statement allowing `s3:*` on every resource makes the user a gateway administrator, including IAM; "+
		"preview warns about it.\n\n"+
		"Changing `policy` updates it in place. Documents are compared after normalizing whitespace, key order, and "+
		"single values versus one-element lists, so the gateway's reformatting is not reported as drift. "+
		"Changing `userName` or `name` replaces the policy. Creating the resource fails if the user already has an "+
		"inline policy with this name.\n\n"+
		"## Import\n\n"+
		"The import ID is `<userName>/<name>`:\n\n"+
		"```sh\npulumi import "+userPolicyToken+" <resource name> <user name>/<policy name>\n```\n")
}

func (u *UserPolicyArgs) Annotate(a infer.Annotator) {
	a.Describe(&u.UserName, "Name of the user the policy belongs to. Changing it replaces the policy.")
	a.Describe(&u.Name, "Name of the policy: 1 to 128 letters, digits, and `_+=,.@-`. Changing it replaces the policy.")
	a.Describe(&u.Policy, "Policy document as a JSON string, for example from `JSON.stringify` or `fn::toJSON`.")
}

func policyImportHint(user, name string) string {
	return fmt.Sprintf("to manage the existing policy, import it: pulumi import %s <resource name> %s", userPolicyToken, joinID(user, name))
}

func (*UserPolicy) Check(ctx context.Context, req infer.CheckRequest) (infer.CheckResponse[UserPolicyArgs], error) {
	args, failures, err := infer.DefaultCheck[UserPolicyArgs](ctx, req.NewInputs)
	if err != nil {
		return infer.CheckResponse[UserPolicyArgs]{Inputs: args, Failures: failures}, err
	}
	failures = append(failures, checkString(req.NewInputs, "userName", client.ValidateUserName)...)
	failures = append(failures, checkString(req.NewInputs, "name", client.ValidatePolicyName)...)
	if v, ok := req.NewInputs.GetOk("policy"); ok && v.IsString() {
		issues := client.ValidatePolicy(v.AsString())
		for _, e := range issues.Errors {
			failures = append(failures, p.CheckFailure{Property: "policy", Reason: e})
		}
		for _, w := range issues.Warnings {
			p.GetLogger(ctx).Warning(w)
		}
	}
	return infer.CheckResponse[UserPolicyArgs]{Inputs: args, Failures: failures}, nil
}

// Diff compares documents semantically and replaces only on identity changes.
func (*UserPolicy) Diff(ctx context.Context, req infer.DiffRequest[UserPolicyArgs, UserPolicyState]) (infer.DiffResponse, error) {
	diff := map[string]p.PropertyDiff{}
	if req.Inputs.UserName != req.State.UserName {
		diff["userName"] = p.PropertyDiff{Kind: p.UpdateReplace, InputDiff: true}
	}
	if req.Inputs.Name != req.State.Name {
		diff["name"] = p.PropertyDiff{Kind: p.UpdateReplace, InputDiff: true}
	}
	if !client.EquivalentPolicies(req.Inputs.Policy, req.State.Policy) {
		diff["policy"] = p.PropertyDiff{Kind: p.Update, InputDiff: true}
	}
	return infer.DiffResponse{HasChanges: len(diff) > 0, DetailedDiff: diff}, nil
}

func (*UserPolicy) Create(ctx context.Context, req infer.CreateRequest[UserPolicyArgs]) (infer.CreateResponse[UserPolicyState], error) {
	in := req.Inputs
	id := joinID(in.UserName, in.Name)
	state := UserPolicyState{UserPolicyArgs: in}
	c, err := clientFrom(ctx)
	if req.DryRun {
		if err == nil && in.UserName != "" && in.Name != "" {
			err = previewPolicy(ctx, c, in.UserName, in.Name)
		} else {
			err = nil
		}
		return infer.CreateResponse[UserPolicyState]{ID: id, Output: state}, err
	}
	if err != nil {
		return infer.CreateResponse[UserPolicyState]{}, err
	}
	// The gateway has no create-only call: PutUserPolicy overwrites. Check
	// first so an unmanaged policy is never replaced; a policy created by
	// someone else between the check and the put is overwritten.
	if _, found, err := c.GetUserPolicy(ctx, in.UserName, in.Name); err != nil {
		return infer.CreateResponse[UserPolicyState]{}, fmt.Errorf("create policy %q of user %q: %w", in.Name, in.UserName, err)
	} else if found {
		return infer.CreateResponse[UserPolicyState]{}, fmt.Errorf("user %q already has an inline policy %q, which was not adopted; %s",
			in.UserName, in.Name, policyImportHint(in.UserName, in.Name))
	}
	if err := c.PutUserPolicy(ctx, in.UserName, in.Name, in.Policy); err != nil {
		return infer.CreateResponse[UserPolicyState]{}, fmt.Errorf("create policy %q of user %q: %w", in.Name, in.UserName, err)
	}
	return infer.CreateResponse[UserPolicyState]{ID: id, Output: state}, nil
}

func previewPolicy(ctx context.Context, c *client.Client, user, name string) error {
	_, found, err := c.GetUserPolicy(ctx, user, name)
	switch {
	case client.ClassOf(err) == client.ClassAccessDenied:
		p.GetLogger(ctx).Warningf("cannot check whether user %q already has policy %q: %v", user, name, err)
		return nil
	case err != nil:
		return fmt.Errorf("check policy %q of user %q: %w", name, user, err)
	case found:
		return fmt.Errorf("user %q already has an inline policy %q; %s", user, name, policyImportHint(user, name))
	}
	return nil
}

func (*UserPolicy) Update(ctx context.Context, req infer.UpdateRequest[UserPolicyArgs, UserPolicyState]) (infer.UpdateResponse[UserPolicyState], error) {
	state := UserPolicyState{UserPolicyArgs: req.Inputs}
	if req.DryRun {
		return infer.UpdateResponse[UserPolicyState]{Output: state}, nil
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.UpdateResponse[UserPolicyState]{}, err
	}
	if err := c.PutUserPolicy(ctx, req.Inputs.UserName, req.Inputs.Name, req.Inputs.Policy); err != nil {
		return infer.UpdateResponse[UserPolicyState]{}, fmt.Errorf("update policy %q of user %q: %w", req.Inputs.Name, req.Inputs.UserName, err)
	}
	return infer.UpdateResponse[UserPolicyState]{Output: state}, nil
}

// Read refreshes or imports a policy. When the gateway's document is
// equivalent to the one in state, the state's formatting is kept, so
// refresh reports no change. Otherwise the gateway's document is recorded
// and the next update restores the program's.
func (*UserPolicy) Read(ctx context.Context, req infer.ReadRequest[UserPolicyArgs, UserPolicyState]) (infer.ReadResponse[UserPolicyArgs, UserPolicyState], error) {
	user, name, err := splitID(req.ID, "policyName", client.ValidateUserName, client.ValidatePolicyName)
	if err != nil {
		return infer.ReadResponse[UserPolicyArgs, UserPolicyState]{}, err
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.ReadResponse[UserPolicyArgs, UserPolicyState]{}, err
	}
	doc, found, err := c.GetUserPolicy(ctx, user, name)
	if err != nil {
		return infer.ReadResponse[UserPolicyArgs, UserPolicyState]{}, fmt.Errorf("read policy %q of user %q: %w", name, user, err)
	}
	if !found {
		if req.State.Name == "" {
			return infer.ReadResponse[UserPolicyArgs, UserPolicyState]{}, fmt.Errorf("user %q has no inline policy %q", user, name)
		}
		return infer.ReadResponse[UserPolicyArgs, UserPolicyState]{}, nil
	}
	if req.State.Policy != "" && client.EquivalentPolicies(doc, req.State.Policy) {
		doc = req.State.Policy
	} else if pretty, err := client.NormalizePolicy(doc); err == nil {
		doc = pretty
	}
	args := UserPolicyArgs{UserName: user, Name: name, Policy: strings.TrimSpace(doc)}
	return infer.ReadResponse[UserPolicyArgs, UserPolicyState]{ID: req.ID, Inputs: args, State: UserPolicyState{UserPolicyArgs: args}}, nil
}

// Delete removes the policy. A missing policy or user counts as deleted.
func (*UserPolicy) Delete(ctx context.Context, req infer.DeleteRequest[UserPolicyState]) (infer.DeleteResponse, error) {
	user, name := req.State.UserName, req.State.Name
	if user == "" || name == "" {
		var err error
		if user, name, err = splitID(req.ID, "policyName", client.ValidateUserName, client.ValidatePolicyName); err != nil {
			return infer.DeleteResponse{}, err
		}
	}
	c, err := clientFrom(ctx)
	if err != nil {
		return infer.DeleteResponse{}, err
	}
	if err := c.DeleteUserPolicy(ctx, user, name); err != nil {
		return infer.DeleteResponse{}, fmt.Errorf("delete policy %q of user %q: %w", name, user, err)
	}
	return infer.DeleteResponse{}, nil
}
