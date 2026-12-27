package s3x

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

// DetailBucketNotFound replaces the server's NoSuchBucket code in data.detail:
// the UI tells a bucket deleted elsewhere from a missing key or an empty prefix
// by it.
const DetailBucketNotFound = "bucketNotFound"

var codeKinds = map[string]string{
	"InvalidAccessKeyId":         rpc.KindAuth,
	"SignatureDoesNotMatch":      rpc.KindAuth,
	"ExpiredToken":               rpc.KindAuth,
	"InvalidToken":               rpc.KindAuth,
	"TokenRefreshRequired":       rpc.KindAuth,
	"InvalidClientTokenId":       rpc.KindAuth,
	"InvalidTokenId":             rpc.KindAuth,
	"AccessDenied":               rpc.KindAccessDenied,
	"AllAccessDisabled":          rpc.KindAccessDenied,
	"Forbidden":                  rpc.KindAccessDenied,
	"NoSuchBucket":               rpc.KindNotFound,
	"NoSuchKey":                  rpc.KindNotFound,
	"NotFound":                   rpc.KindNotFound,
	"NoSuchUpload":               rpc.KindNotFound,
	"NoSuchVersion":              rpc.KindNotFound,
	"PreconditionFailed":         rpc.KindConflict,
	"ConditionalRequestConflict": rpc.KindConflict,
	"BucketAlreadyExists":        rpc.KindConflict,
	"BucketAlreadyOwnedByYou":    rpc.KindConflict,
	"BucketNotEmpty":             rpc.KindConflict,
	"OperationAborted":           rpc.KindConflict,
	"NotImplemented":             rpc.KindNotImplemented,
	"XNotImplemented":            rpc.KindNotImplemented,
	"InvalidBucketName":          rpc.KindValidation,
	"KeyTooLongError":            rpc.KindValidation,
	"InvalidObjectName":          rpc.KindValidation,
	"InvalidLocationConstraint":  rpc.KindValidation,
	"InvalidBucketState":         rpc.KindConflict,
	"InvalidArgument":            rpc.KindValidation,
	"ObjectLocked":               rpc.KindLocked,
}

// unknownSDKError is what the AWS SDK puts for a code or message an error
// response did not have.
const unknownSDKError = "UnknownError"

// MapError classifies SDK/network errors into rpc errors the UI understands.
// nil stays nil; context cancellation is passed through for the RPC layer.
func MapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	var re *rpc.Error
	if errors.As(err, &re) {
		return re
	}
	var ce *s3kind.ClassifiedError
	if errors.As(err, &ce) {
		return ce.RPC
	}

	if isTLSError(err) {
		return rpc.Errorf(rpc.KindTLS, "TLS error: %s", rootMessage(err))
	}

	var ae smithy.APIError
	if errors.As(err, &ae) {
		code := ae.ErrorCode()
		msg := ae.ErrorMessage()
		// Hetzner answers with an empty <Message>, which the SDK fills in as
		// "UnknownError": the code says more. An answer the SDK could not
		// read at all has that for its code too; its HTTP status then does.
		if msg == "" || msg == unknownSDKError {
			msg = code
		}
		var hre *awshttp.ResponseError
		if msg == unknownSDKError && errors.As(err, &hre) {
			msg = fmt.Sprintf("%s (HTTP %d)", msg, hre.HTTPStatusCode())
		}
		kind, ok := codeKinds[code]
		if !ok {
			kind, ok = s3kind.ServerErrorKind(code)
		}
		if ok {
			detail := code
			if code == "NoSuchBucket" {
				detail = DetailBucketNotFound
			}
			return withDetail(rpc.Errorf(kind, "%s", msg), detail)
		}
		if errors.As(err, &hre) {
			switch hre.HTTPStatusCode() {
			case 401:
				return withDetail(rpc.Errorf(rpc.KindAuth, "%s", msg), code)
			case 403:
				return withDetail(rpc.Errorf(rpc.KindAccessDenied, "%s", msg), code)
			case 404:
				return withDetail(rpc.Errorf(rpc.KindNotFound, "%s", msg), code)
			case 409, 412:
				return withDetail(rpc.Errorf(rpc.KindConflict, "%s", msg), code)
			case 501:
				return withDetail(rpc.Errorf(rpc.KindNotImplemented, "%s", msg), code)
			}
		}
		return withDetail(rpc.Errorf(rpc.KindInternal, "%s: %s", code, msg), code)
	}

	var (
		ne net.Error
		oe *net.OpError
		de *net.DNSError
	)
	if errors.As(err, &de) || errors.As(err, &oe) || errors.As(err, &ne) {
		return rpc.Errorf(rpc.KindNetwork, "network error: %s", rootMessage(err))
	}
	if msg := err.Error(); strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "no such host") {
		return rpc.Errorf(rpc.KindNetwork, "network error: %s", rootMessage(err))
	}
	return rpc.Errorf(rpc.KindInternal, "%s", err.Error())
}

func withDetail(e *rpc.Error, detail string) *rpc.Error {
	e.Data.Detail = detail
	return e
}

func isTLSError(err error) bool {
	var (
		ua x509.UnknownAuthorityError
		he x509.HostnameError
		ci x509.CertificateInvalidError
		rh tls.RecordHeaderError
		cv *tls.CertificateVerificationError
	)
	switch {
	case errors.As(err, &ua), errors.As(err, &he), errors.As(err, &ci),
		errors.As(err, &rh), errors.As(err, &cv):
		return true
	case strings.Contains(err.Error(), "server gave HTTP response to HTTPS client"):
		return true // https:// endpoint pointing at a plain HTTP port
	}
	return false
}

// rootMessage strips the SDK's "operation error S3: X, https response error ..."
// prefix chain.
func rootMessage(err error) string {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return err.Error()
		}
		err = u
	}
}

// answerBroke reports a request the server accepted (2xx) whose answer could
// not be read to the end, e.g. a stream the server cancelled.
func answerBroke(err error) bool {
	var ae smithy.APIError
	return httpStatus(err)/100 == 2 && !errors.As(err, &ae)
}
