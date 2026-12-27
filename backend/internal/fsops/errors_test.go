package fsops

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"os"
	"syscall"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3x"
	"octobucket/backend/internal/source"
)

// The errors of moving data come out as the transfers and copies of files
// have always reported them, through RPCError and then s3x.MapError: the
// engines can stop calling s3x.MapError without a change on the wire.
func TestDataError(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	// Its text is the standard library's and differs between Go versions
	// (1.27 quotes the message).
	reply := &textproto.Error{Code: 451, Msg: "local error"}
	tests := []struct {
		name     string
		giveErr  error
		wantKind string
		wantMsg  string
	}{
		{name: "not found", giveErr: fmt.Errorf("%w: 550 gone", source.ErrNotFound),
			wantKind: rpc.KindNotFound, wantMsg: "not found: 550 gone"},
		{name: "exists", giveErr: fmt.Errorf("x is a file: %w", source.ErrExists),
			wantKind: rpc.KindConflict, wantMsg: "x is a file: already exists"},
		{name: "not empty", giveErr: source.ErrNotEmpty,
			wantKind: rpc.KindConflict, wantMsg: "folder is not empty"},
		{name: "permission", giveErr: fmt.Errorf("%w: 530 not logged in", source.ErrPermission),
			wantKind: rpc.KindAccessDenied, wantMsg: "permission denied: 530 not logged in"},
		{name: "outside", giveErr: source.ErrPathOutside,
			wantKind: rpc.KindInvalidParams, wantMsg: "path is outside the connection's root"},
		{name: "rpc error", giveErr: rpc.Errorf(rpc.KindAuth, "the server refused the user"),
			wantKind: rpc.KindAuth, wantMsg: "the server refused the user"},
		{name: "connection refused", giveErr: fmt.Errorf("connect to h:21: %w", refused),
			wantKind: rpc.KindNetwork, wantMsg: "network error: connection refused"},
		{name: "dns", giveErr: fmt.Errorf("connect: %w", &net.DNSError{Err: "no such host", Name: "nohost"}),
			wantKind: rpc.KindNetwork, wantMsg: "network error: lookup nohost: no such host"},
		{name: "timeout", giveErr: fmt.Errorf("read: %w", context.DeadlineExceeded),
			wantKind: rpc.KindNetwork, wantMsg: "network error: context deadline exceeded"},
		{name: "reset as text", giveErr: errors.New("write: connection refused by peer"),
			wantKind: rpc.KindNetwork, wantMsg: "network error: write: connection refused by peer"},
		{name: "unknown certificate", giveErr: fmt.Errorf("AUTH TLS: %w", x509.UnknownAuthorityError{}),
			wantKind: rpc.KindTLS, wantMsg: "TLS error: x509: certificate signed by unknown authority"},
		{name: "not TLS", giveErr: fmt.Errorf("handshake: %w", tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}),
			wantKind: rpc.KindTLS, wantMsg: "TLS error: tls: first record does not look like a TLS handshake"},
		{name: "server reply", giveErr: reply, wantKind: rpc.KindInternal, wantMsg: reply.Error()},
		{name: "other", giveErr: errors.New("short write"),
			wantKind: rpc.KindInternal, wantMsg: "short write"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := rpc.AsError(DataError(tt.giveErr))
			if got.Kind() != tt.wantKind || got.Message != tt.wantMsg {
				t.Errorf("DataError(%v) = %s %q, want %s %q",
					tt.giveErr, got.Kind(), got.Message, tt.wantKind, tt.wantMsg)
			}
			want := rpc.AsError(s3x.MapError(RPCError(tt.giveErr)))
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("DataError(%v) differs from s3x.MapError(RPCError()) (-want +got):\n%s",
					tt.giveErr, diff)
			}
		})
	}
}

func TestDataErrorKeepsCancel(t *testing.T) {
	tests := []struct {
		name    string
		giveErr error
	}{
		{name: "nil"},
		{name: "canceled", giveErr: context.Canceled},
		{name: "canceled with the network error it caused",
			giveErr: errors.Join(context.Canceled, &net.OpError{Op: "read", Err: errors.New("i/o timeout")})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DataError(tt.giveErr); got != tt.giveErr {
				t.Errorf("DataError(%v) = %v, want it as it is", tt.giveErr, got)
			}
		})
	}
}
