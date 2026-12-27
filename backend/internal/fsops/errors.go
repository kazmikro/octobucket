package fsops

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"strings"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// RPCError gives an error of source.Files the kind clients act on; errors
// that are rpc errors already, and unknown ones, pass as they are.
func RPCError(err error) error {
	var re *rpc.Error
	switch {
	case err == nil, errors.As(err, &re):
		return err
	case errors.Is(err, source.ErrLinkedFolder):
		return rpc.Errorf(rpc.KindConflict, "%v", err).WithDetail(source.ProblemFolderLinked)
	case errors.Is(err, source.ErrNotFound):
		return rpc.Errorf(rpc.KindNotFound, "%v", err)
	case errors.Is(err, source.ErrExists), errors.Is(err, source.ErrNotEmpty):
		return rpc.Errorf(rpc.KindConflict, "%v", err)
	case errors.Is(err, source.ErrPermission):
		return rpc.Errorf(rpc.KindAccessDenied, "%v", err)
	case errors.Is(err, source.ErrPathOutside):
		return rpc.InvalidParamsf("%v", err)
	}
	return err
}

// DataError is RPCError for the errors of moving data (uploads, downloads,
// copies, moves). It also classifies what RPCError leaves as it is, the way
// the transfers and copies always have (s3x.MapError): TLS errors, network
// errors (timeouts included) and the rest as internal. A canceled context
// stays as it is.
func DataError(err error) error {
	err = RPCError(err)
	var re *rpc.Error
	switch {
	case err == nil, errors.Is(err, context.Canceled), errors.As(err, &re):
		return err
	case isTLSError(err):
		return rpc.Errorf(rpc.KindTLS, "TLS error: %s", rootMessage(err))
	case isNetworkError(err):
		return rpc.Errorf(rpc.KindNetwork, "network error: %s", rootMessage(err))
	}
	return rpc.Errorf(rpc.KindInternal, "%s", err.Error())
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
		return true
	}
	return false
}

// isNetworkError includes context.DeadlineExceeded: it is a net.Error.
func isNetworkError(err error) bool {
	var (
		ne net.Error
		oe *net.OpError
		de *net.DNSError
	)
	if errors.As(err, &de) || errors.As(err, &oe) || errors.As(err, &ne) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "connection refused") || strings.Contains(msg, "no such host")
}

// rootMessage is the message of the innermost wrapped error.
func rootMessage(err error) string {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return err.Error()
		}
		err = u
	}
}
