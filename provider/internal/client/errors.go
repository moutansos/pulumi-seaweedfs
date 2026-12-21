package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
)

// Class groups gateway errors by what the provider should do about them.
type Class int

const (
	ClassUnknown Class = iota
	// ClassNotFound means the gateway confirmed the resource does not exist.
	ClassNotFound
	// ClassConflict means the request conflicts with existing state.
	ClassConflict
	// ClassAccessDenied means the credentials lack permission.
	ClassAccessDenied
	// ClassCredentials means the credentials were rejected.
	ClassCredentials
	// ClassInvalidInput means the gateway rejected the request's content.
	ClassInvalidInput
	// ClassServer means a server-side or network failure.
	ClassServer
	// ClassUnsupported means the gateway does not implement the operation.
	ClassUnsupported
	// ClassIAMReadOnly means IAM writes are disabled on the gateway.
	ClassIAMReadOnly
	// ClassCanceled means the caller canceled the request or its deadline passed.
	ClassCanceled
)

func (c Class) String() string {
	switch c {
	case ClassNotFound:
		return "not found"
	case ClassConflict:
		return "conflict"
	case ClassAccessDenied:
		return "access denied"
	case ClassCredentials:
		return "credentials rejected"
	case ClassInvalidInput:
		return "invalid input"
	case ClassServer:
		return "server error"
	case ClassUnsupported:
		return "unsupported"
	case ClassIAMReadOnly:
		return "IAM read-only"
	case ClassCanceled:
		return "canceled"
	}
	return "unknown"
}

// Error is a classified gateway error.
type Error struct {
	Class  Class
	Op     string // operation, for example "CreateBucket"
	Code   string // gateway error code, if any
	Status int    // HTTP status, if any
	Server string // the response's Server header, which names the SeaweedFS version
	Err    error
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Op)
	b.WriteString(": ")
	switch {
	case e.Code != "" && e.Status != 0:
		fmt.Fprintf(&b, "%s (HTTP %d)", e.Code, e.Status)
	case e.Code != "":
		b.WriteString(e.Code)
	case e.Status != 0:
		fmt.Fprintf(&b, "HTTP %d", e.Status)
	default:
		b.WriteString(e.Class.String())
	}
	if msg := message(e.Err); msg != "" && msg != e.Code {
		b.WriteString(": ")
		b.WriteString(msg)
	}
	switch e.Class {
	case ClassIAMReadOnly:
		b.WriteString(". The gateway's IAM API is read-only; start it with -s3.iam.readOnly=false (or -iam.readOnly=false for `weed s3`)")
	case ClassCredentials:
		b.WriteString(". Check the provider's accessKeyId and secretAccessKey")
	case ClassAccessDenied:
		b.WriteString(". The provider's credentials lack permission for this operation")
	case ClassUnsupported:
		server := e.Server
		if server == "" {
			server = "version unknown"
		}
		fmt.Fprintf(&b, ". The gateway (%s) does not support this operation; see docs/compatibility.md for tested releases", server)
	}
	return b.String()
}

func (e *Error) Unwrap() error { return e.Err }

func message(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorMessage()
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

// ClassOf returns the class of err, or ClassUnknown if err is not a classified error.
func ClassOf(err error) Class {
	var e *Error
	if errors.As(err, &e) {
		return e.Class
	}
	return ClassUnknown
}

// IsNotFound reports whether err is a confirmed absence.
func IsNotFound(err error) bool { return ClassOf(err) == ClassNotFound }

// classify wraps err from operation op, called with ctx. It returns nil for a
// nil err.
func classify(ctx context.Context, op string, err error) error {
	if err == nil {
		return nil
	}
	e := &Error{Op: op, Err: err}
	var re *awshttp.ResponseError
	if errors.As(err, &re) {
		e.Status = re.HTTPStatusCode()
		if re.Response != nil {
			e.Server = re.Response.Header.Get("Server")
		}
	}
	var ae smithy.APIError
	if errors.As(err, &ae) {
		e.Code = ae.ErrorCode()
	}
	e.Class = classOf(ctx, err, e.Code, e.Status, message(err))
	return e
}

func classOf(ctx context.Context, err error, code string, status int, msg string) Class {
	if ctx.Err() != nil {
		return ClassCanceled
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		// The caller's context is live, so the HTTP client's own request or
		// dial timeout fired: the gateway did not answer in time.
		return ClassServer
	}
	switch code {
	case "NoSuchEntity", "NoSuchBucket", "NoSuchKey", "NoSuchUpload":
		return ClassNotFound
	case "NotFound":
		if status == 404 {
			return ClassNotFound
		}
	case "EntityAlreadyExists", "BucketAlreadyOwnedByYou", "BucketAlreadyExists", "DeleteConflict", "BucketNotEmpty", "LimitExceeded":
		return ClassConflict
	case "AccessDenied", "Forbidden":
		if strings.Contains(msg, "IAM write operations are disabled") {
			return ClassIAMReadOnly
		}
		return ClassAccessDenied
	case "InvalidAccessKeyId", "InvalidClientTokenId", "SignatureDoesNotMatch", "IncompleteSignature", "ExpiredToken", "RequestTimeTooSkewed":
		return ClassCredentials
	case "MalformedPolicyDocument", "InvalidInput", "InvalidBucketName", "ValidationError", "InvalidArgument", "InvalidRequest":
		return ClassInvalidInput
	case "InvalidAction", "NotImplemented":
		return ClassUnsupported
	case "ServiceFailure", "InternalError", "ServiceUnavailable", "SlowDown", "RequestTimeout":
		return ClassServer
	}
	switch {
	case status == 404 && code == "":
		// HEAD responses carry no body, so only the status is available.
		return ClassNotFound
	case status == 403 && code == "":
		return ClassAccessDenied
	case status >= 500:
		return ClassServer
	case status == 0:
		var ne net.Error
		var oe *net.OpError
		if errors.As(err, &ne) || errors.As(err, &oe) {
			return ClassServer
		}
	}
	return ClassUnknown
}
