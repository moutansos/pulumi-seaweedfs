package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

var (
	userNamePattern   = regexp.MustCompile(`^[A-Za-z0-9_+=,.@-]{1,64}$`)
	policyNamePattern = regexp.MustCompile(`^[A-Za-z0-9_+=,.@-]{1,128}$`)
	accessKeyPattern  = regexp.MustCompile(`^[A-Za-z0-9]{4,128}$`)
)

// ValidateUserName applies the AWS user-name rules. The gateway validates
// nothing: a "/" creates a user it can never find again.
func ValidateUserName(name string) error {
	if !userNamePattern.MatchString(name) {
		return fmt.Errorf("user name %q must be 1 to 64 characters from letters, digits, and _+=,.@-", name)
	}
	return nil
}

// ValidatePolicyName applies the AWS inline-policy-name rules.
func ValidatePolicyName(name string) error {
	if !policyNamePattern.MatchString(name) {
		return fmt.Errorf("policy name %q must be 1 to 128 characters from letters, digits, and _+=,.@-", name)
	}
	return nil
}

// ValidateAccessKeyID checks the shape of an access key ID.
func ValidateAccessKeyID(id string) error {
	if !accessKeyPattern.MatchString(id) {
		return fmt.Errorf("access key ID %q must be 4 to 128 letters and digits", id)
	}
	return nil
}

// User is an IAM user.
type User struct {
	Name string
	Arn  string
}

// CreateUser creates a user. It is never retried: after a lost response a
// retry would report EntityAlreadyExists for the provider's own user.
func (c *Client) CreateUser(ctx context.Context, name string) (User, error) {
	if err := c.PreflightIAM(ctx); err != nil {
		return User{}, err
	}
	out, err := c.iam.CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String(name)}, noIAMRetry)
	if err != nil {
		return User{}, classify(ctx, "CreateUser", err)
	}
	return userFrom(name, out.User.Arn), nil
}

// GetUser returns the user, or found=false if the gateway confirms it is absent.
func (c *Client) GetUser(ctx context.Context, name string) (u User, found bool, err error) {
	if err := c.PreflightIAM(ctx); err != nil {
		return User{}, false, err
	}
	out, err := c.iam.GetUser(ctx, &iam.GetUserInput{UserName: aws.String(name)})
	if err = classify(ctx, "GetUser", err); err != nil {
		if IsNotFound(err) {
			return User{}, false, nil
		}
		return User{}, false, err
	}
	return userFrom(name, out.User.Arn), true, nil
}

func userFrom(name string, arn *string) User {
	u := User{Name: name, Arn: aws.ToString(arn)}
	if u.Arn == "" {
		u.Arn = "arn:aws:iam:::user/" + name
	}
	return u
}

// UserAttachments lists what keeps a user from being deleted.
type UserAttachments struct {
	Policies   []string
	AccessKeys []string
}

// Empty reports whether the user has no inline policies or access keys.
func (a UserAttachments) Empty() bool { return len(a.Policies) == 0 && len(a.AccessKeys) == 0 }

// Attachments lists the user's inline policies and access keys. The gateway
// deletes inline policies silently with their user, so callers must check
// before DeleteUser.
func (c *Client) Attachments(ctx context.Context, name string) (UserAttachments, error) {
	var a UserAttachments
	pols, err := c.iam.ListUserPolicies(ctx, &iam.ListUserPoliciesInput{UserName: aws.String(name)})
	if err != nil {
		return a, classify(ctx, "ListUserPolicies", err)
	}
	a.Policies = pols.PolicyNames
	keys, err := c.listAccessKeys(ctx, name)
	if err != nil {
		return a, err
	}
	for _, k := range keys {
		a.AccessKeys = append(a.AccessKeys, k.ID)
	}
	return a, nil
}

// DeleteUser deletes a user. A user that is already gone counts as deleted.
func (c *Client) DeleteUser(ctx context.Context, name string) error {
	if err := c.PreflightIAM(ctx); err != nil {
		return err
	}
	_, err := c.iam.DeleteUser(ctx, &iam.DeleteUserInput{UserName: aws.String(name)})
	if err = classify(ctx, "DeleteUser", err); IsNotFound(err) {
		return nil
	}
	return err
}

// GetUserPolicy returns an inline policy document, or found=false if the
// policy or its user is confirmed absent.
func (c *Client) GetUserPolicy(ctx context.Context, user, name string) (doc string, found bool, err error) {
	if err := c.PreflightIAM(ctx); err != nil {
		return "", false, err
	}
	out, err := c.iam.GetUserPolicy(ctx, &iam.GetUserPolicyInput{UserName: aws.String(user), PolicyName: aws.String(name)})
	if err = classify(ctx, "GetUserPolicy", err); err != nil {
		if IsNotFound(err) {
			return "", false, nil
		}
		return "", false, err
	}
	doc = aws.ToString(out.PolicyDocument)
	if decoded, derr := url.QueryUnescape(doc); derr == nil && len(decoded) > 0 && decoded[0] == '{' && doc[0] == '%' {
		doc = decoded
	}
	return doc, true, nil
}

// PutUserPolicy creates or replaces an inline policy. It is idempotent.
func (c *Client) PutUserPolicy(ctx context.Context, user, name, doc string) error {
	if err := c.PreflightIAM(ctx); err != nil {
		return err
	}
	_, err := c.iam.PutUserPolicy(ctx, &iam.PutUserPolicyInput{
		UserName: aws.String(user), PolicyName: aws.String(name), PolicyDocument: aws.String(doc),
	})
	return classify(ctx, "PutUserPolicy", err)
}

// DeleteUserPolicy deletes an inline policy. A policy or user that is already
// gone counts as deleted.
func (c *Client) DeleteUserPolicy(ctx context.Context, user, name string) error {
	if err := c.PreflightIAM(ctx); err != nil {
		return err
	}
	_, err := c.iam.DeleteUserPolicy(ctx, &iam.DeleteUserPolicyInput{UserName: aws.String(user), PolicyName: aws.String(name)})
	if err = classify(ctx, "DeleteUserPolicy", err); IsNotFound(err) {
		return nil
	}
	return err
}

// AccessKey is an access key. Secret is set only when the key was just created.
type AccessKey struct {
	ID     string
	Secret string
	Status string
}

func (c *Client) listAccessKeys(ctx context.Context, user string) ([]AccessKey, error) {
	var keys []AccessKey
	p := iam.NewListAccessKeysPaginator(c.iam, &iam.ListAccessKeysInput{UserName: aws.String(user)})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, classify(ctx, "ListAccessKeys", err)
		}
		for _, k := range page.AccessKeyMetadata {
			keys = append(keys, AccessKey{ID: aws.ToString(k.AccessKeyId), Status: string(k.Status)})
		}
	}
	return keys, nil
}

// GetAccessKey looks up a key of user. found=false means the gateway confirms
// the key is gone, either revoked or deleted with its user.
//
// The gateway lists no keys for a missing user rather than failing, so a key
// counts as gone only after GetUser has also answered.
func (c *Client) GetAccessKey(ctx context.Context, user, id string) (k AccessKey, found bool, err error) {
	if err := c.PreflightIAM(ctx); err != nil {
		return AccessKey{}, false, err
	}
	keys, err := c.listAccessKeys(ctx, user)
	if err != nil {
		return AccessKey{}, false, err
	}
	if i := slices.IndexFunc(keys, func(k AccessKey) bool { return k.ID == id }); i >= 0 {
		return keys[i], true, nil
	}
	if _, _, err := c.GetUser(ctx, user); err != nil {
		return AccessKey{}, false, err
	}
	return AccessKey{}, false, nil
}

// DeleteAccessKey revokes one key of user and confirms it is gone. The
// gateway reports success for any key and user, so success alone proves
// nothing. A key that is already gone counts as deleted.
func (c *Client) DeleteAccessKey(ctx context.Context, user, id string) error {
	if err := c.PreflightIAM(ctx); err != nil {
		return err
	}
	_, err := c.iam.DeleteAccessKey(ctx, &iam.DeleteAccessKeyInput{UserName: aws.String(user), AccessKeyId: aws.String(id)})
	if err = classify(ctx, "DeleteAccessKey", err); err != nil && !IsNotFound(err) {
		return err
	}
	if _, found, err := c.GetAccessKey(ctx, user, id); err != nil {
		return fmt.Errorf("confirm deletion of access key %s: %w", id, err)
	} else if found {
		return fmt.Errorf("access key %s of user %q is still present after DeleteAccessKey", id, user)
	}
	return nil
}

// AmbiguousKeyError means CreateAccessKey's outcome could not be determined.
// The key may exist on the gateway. It names the key ID, never the secret.
type AmbiguousKeyError struct {
	User string
	ID   string
	Err  error
}

func (e *AmbiguousKeyError) Error() string {
	return fmt.Sprintf("could not confirm whether access key %s was created for user %q: %v. "+
		"No second key was created. Check the user's keys (aws iam list-access-keys --user-name %s against the gateway) "+
		"and delete key %s if it is present, then retry", e.ID, e.User, e.Err, e.User, e.ID)
}

func (e *AmbiguousKeyError) Unwrap() error { return e.Err }

// CreateAccessKey creates a key for user.
//
// The ID and secret are generated here and sent to the gateway, a SeaweedFS
// extension. The ID is known before the request, so when a response is lost
// the outcome can be settled: the key is listed (created), or retrying with
// the same ID either creates it or fails with EntityAlreadyExists because the
// earlier attempt did. A second key is never created, and when the outcome
// stays unknown, AmbiguousKeyError names the key to check.
func (c *Client) CreateAccessKey(ctx context.Context, user string) (AccessKey, error) {
	if err := c.PreflightIAM(ctx); err != nil {
		return AccessKey{}, err
	}
	id, err := randomString(16, upperAlnum)
	if err != nil {
		return AccessKey{}, err
	}
	key := AccessKey{ID: "AKIA" + id, Status: "Active"}
	if key.Secret, err = randomString(40, alnum); err != nil {
		return AccessKey{}, err
	}

	// settle looks for the key, even after the caller's context has ended,
	// because an earlier attempt may have created it.
	settle := func(cause error) (AccessKey, error) {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if _, found, err := c.GetAccessKey(sctx, user, key.ID); err == nil && found {
			return key, nil
		}
		return AccessKey{}, &AmbiguousKeyError{User: user, ID: key.ID, Err: cause}
	}

	var lastErr error
	for attempt := 0; attempt < c.settings.MaxAttempts; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, time.Duration(attempt)*time.Second); err != nil {
				return settle(lastErr)
			}
			// Settle the previous attempt before trying again.
			if _, found, err := c.GetAccessKey(ctx, user, key.ID); err == nil && found {
				return key, nil
			} else if err != nil && !retryable(err) {
				return settle(err)
			}
		}
		_, err := c.iam.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{UserName: aws.String(user)},
			noIAMRetry, withSuppliedKey(key.ID, key.Secret))
		err = classify(ctx, "CreateAccessKey", err)
		switch {
		case err == nil:
			return key, nil
		case attempt == 0 && errorCode(err) == "LimitExceeded":
			// A definite answer to the only request: nothing was created.
			return AccessKey{}, err
		case ClassOf(err) == ClassConflict, ClassOf(err) == ClassCanceled:
			// The ID is taken, which with a fresh random ID means a replayed
			// or earlier request created it; or the request may have reached
			// the gateway. Either way, the key is ours only if the user lists it.
			return settle(err)
		case !retryable(err) && attempt == 0:
			// The gateway answered the only request: nothing was created.
			return AccessKey{}, err
		case !retryable(err):
			return settle(err)
		}
		lastErr = err
	}
	// The last attempt's response may have been lost too.
	return settle(lastErr)
}

// retryable reports whether err leaves an operation's outcome unknown.
func retryable(err error) bool {
	switch ClassOf(err) {
	case ClassServer, ClassUnknown:
		return true
	}
	return false
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// withSuppliedKey adds AccessKeyId and SecretAccessKey to a CreateAccessKey
// request body before it is signed.
func withSuppliedKey(id, secret string) func(*iam.Options) {
	return func(o *iam.Options) {
		o.APIOptions = append(o.APIOptions, func(stack *middleware.Stack) error {
			return stack.Build.Add(middleware.BuildMiddlewareFunc("SeaweedFSSuppliedAccessKey",
				func(ctx context.Context, in middleware.BuildInput, next middleware.BuildHandler) (middleware.BuildOutput, middleware.Metadata, error) {
					req, ok := in.Request.(*smithyhttp.Request)
					if !ok {
						return middleware.BuildOutput{}, middleware.Metadata{}, errors.New("unexpected request type")
					}
					body, err := io.ReadAll(req.GetStream())
					if err != nil {
						return middleware.BuildOutput{}, middleware.Metadata{}, err
					}
					body = append(body, '&')
					body = append(body, url.Values{"AccessKeyId": {id}, "SecretAccessKey": {secret}}.Encode()...)
					if req, err = req.SetStream(bytes.NewReader(body)); err != nil {
						return middleware.BuildOutput{}, middleware.Metadata{}, err
					}
					req.ContentLength = int64(len(body))
					in.Request = req
					return next.HandleBuild(ctx, in)
				}), middleware.Before)
		})
	}
}

const (
	upperAlnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	alnum      = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
)

func randomString(n int, charset string) (string, error) {
	b := make([]byte, n)
	max := big.NewInt(int64(len(charset)))
	for i := range b {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = charset[v.Int64()]
	}
	return string(b), nil
}

// errorCode returns the gateway error code of a classified error.
func errorCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}
