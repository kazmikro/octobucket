// Package rpc implements the JSON-RPC 2.0 transport between the Qt frontend
// and the Go backend: one JSON object per line (NDJSON) over stdin/stdout.
//
// Wire rules:
//   - Every message is a single line terminated by '\n'.
//   - Requests carry an "id"; messages without "id" are notifications.
//   - The server pushes notifications (progress, events) at any time.
//   - The client cancels an in-flight request with the notification
//     "$/cancelRequest" {"id": <id>}; the request then fails with CodeCanceled.
//   - stdout carries protocol traffic only; logs go to stderr.
package rpc

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
)

// ProtocolVersion is bumped on every incompatible wire/API change after a
// release (docs/rpc.md, "Protocol version"); the client keeps the same number
// in BackendProcess::ProtocolVersion.
const ProtocolVersion = 1

// Standard JSON-RPC 2.0 error codes plus the application range.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
	CodeCanceled       = -32800 // same value LSP uses for RequestCancelled
	CodeApp            = -32000 // application error; see ErrorData.Kind
)

// Error kinds understood by the frontend (ErrorData.Kind).
const (
	KindParse          = "parse"
	KindInvalidRequest = "invalidRequest"
	KindMethodNotFound = "methodNotFound"
	KindInvalidParams  = "invalidParams"
	KindInternal       = "internal"
	KindCanceled       = "canceled"
	KindProtocol       = "protocol"
	KindAuth           = "auth"
	KindAccessDenied   = "accessDenied"
	KindNotFound       = "notFound"
	KindNotImplemented = "notImplemented"
	KindLocked         = "locked"
	KindNetwork        = "network"
	KindTLS            = "tls"
	KindConflict       = "conflict"
	KindValidation     = "validation"
	// KindKeyRequired means the object is encrypted with a customer key
	// (SSE-C) and the request carried none.
	KindKeyRequired = "keyRequired"
	// KindKeyMismatch means the customer key of the request is not the object's.
	KindKeyMismatch = "keyMismatch"
	// KindUntrusted means the server presented an identity (a host key) the
	// connection does not trust: data.field is the field that pins it,
	// data.params what a client shows and, where it may be trusted, the pin.
	KindUntrusted = "untrusted"
	// KindAppLocked means the application is locked: only unlocking and a
	// few methods that show nothing of the user's data are served.
	KindAppLocked = "appLocked"
)

// Message is the union of request, response and notification as read from the wire.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

type notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// Error is a JSON-RPC error object. It also implements the error interface so
// handlers can return it directly.
type Error struct {
	Code    int        `json:"code"`
	Message string     `json:"message"`
	Data    *ErrorData `json:"data,omitempty"`
}

// ErrorData carries a machine-readable kind for the UI and optional detail.
type ErrorData struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"`
	// Field names the input a coded validation error (Problemf) is about.
	Field string `json:"field,omitempty"`
	// Params are the values the text of the code shows (WithParams), e.g.
	// the bounds of a number.
	Params map[string]any `json:"params,omitempty"`
	// Partial is the result of what the call had done before it failed or
	// was canceled, in the shape of its reply (WithPartial).
	Partial any `json:"partial,omitempty"`
}

func (e *Error) Error() string {
	if e.Data != nil {
		return fmt.Sprintf("rpc %d (%s): %s", e.Code, e.Data.Kind, e.Message)
	}
	return fmt.Sprintf("rpc %d: %s", e.Code, e.Message)
}

// Kind returns the error kind or "" when absent.
func (e *Error) Kind() string {
	if e == nil || e.Data == nil {
		return ""
	}
	return e.Data.Kind
}

func newError(code int, kind, msg string) *Error {
	return &Error{Code: code, Message: msg, Data: &ErrorData{Kind: kind}}
}

// Errorf builds an application error of the given kind.
func Errorf(kind, format string, args ...any) *Error {
	return newError(CodeApp, kind, fmt.Sprintf(format, args...))
}

// Problemf builds a validation error with a code the client translates in
// data.detail and the input field it is about in data.field.
func Problemf(field, code, format string, args ...any) *Error {
	e := Errorf(KindValidation, format, args...)
	e.Data.Detail = code
	e.Data.Field = field
	return e
}

// Untrustedf builds an untrusted error with a code the client translates,
// the field of the pin and the params the text of the code shows.
func Untrustedf(field, code string, params map[string]any, format string, args ...any) *Error {
	e := Errorf(KindUntrusted, format, args...).WithParams(params)
	e.Data.Detail = code
	e.Data.Field = field
	return e
}

// WithDetail sets the code the client translates in data.detail.
func (e *Error) WithDetail(code string) *Error {
	if e.Data == nil {
		e.Data = &ErrorData{}
	}
	e.Data.Detail = code
	return e
}

// WithParams adds the values the client puts into the text of the code.
func (e *Error) WithParams(params map[string]any) *Error {
	if e.Data == nil {
		e.Data = &ErrorData{}
	}
	e.Data.Params = maps.Clone(params)
	return e
}

// WithPartial returns err as an rpc error that also carries partial, the
// result of what the call had done before err. err itself is not changed.
func WithPartial(err error, partial any) *Error {
	e := *AsError(err)
	var data ErrorData
	if e.Data != nil {
		data = *e.Data
	}
	data.Partial = partial
	e.Data = &data
	return &e
}

func InvalidParamsf(format string, args ...any) *Error {
	return newError(CodeInvalidParams, KindInvalidParams, fmt.Sprintf(format, args...))
}

// AsError converts any handler error into a wire error.
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return newError(CodeInternal, KindInternal, err.Error())
}
