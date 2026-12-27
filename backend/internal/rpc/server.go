package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"runtime/debug"
	"slices"
	"sync"
	"time"
)

// Handler processes one request. params is the raw "params" value (may be nil).
type Handler func(ctx context.Context, params json.RawMessage) (any, error)

// Validator is implemented by param structs that check themselves after decoding.
type Validator interface{ Validate() error }

// Empty is the params/result type for methods without payload.
type Empty struct{}

// Typed adapts a strongly typed function into a Handler; its params are
// decoded by Decode.
func Typed[P any, R any](fn func(context.Context, P) (R, error)) Handler {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		p, err := Decode[P](raw)
		if err != nil {
			return nil, err
		}
		return fn(ctx, p)
	}
}

// Decode decodes params strictly: unknown fields and trailing data are
// rejected as invalid params. Then it calls Validate where P has it.
func Decode[P any](raw json.RawMessage) (P, error) {
	var p P
	if len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), jsonNull) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return p, InvalidParamsf("%v", err)
		}
		if dec.More() {
			return p, InvalidParamsf("trailing data after params")
		}
	}
	if v, ok := any(&p).(Validator); ok {
		if err := v.Validate(); err != nil {
			var e *Error
			if errors.As(err, &e) {
				return p, e
			}
			return p, InvalidParamsf("%v", err)
		}
	}
	return p, nil
}

// Server dispatches JSON-RPC requests read from a stream. Each request runs in
// its own goroutine; responses and notifications share one serialised writer.
// Further clients are served by ServeConn: they share the handlers and the
// gate, but get no notifications.
type Server struct {
	handlers map[string]Handler
	main     *session
	log      *slog.Logger
	maxLine  int

	mu   sync.Mutex
	gate func(method string) error
	// running counts the requests of all clients; none begins once leaving.
	running int
	leaving bool

	stopOnce sync.Once
	stop     chan struct{}
}

// session is one client: its request ids, cancellations and replies are its
// own.
type session struct {
	*Server

	w *LineWriter
	// allow, if set, limits the methods the client may call.
	allow func(method string) bool

	mu       sync.Mutex
	inflight map[string]context.CancelFunc
	wg       sync.WaitGroup
}

type lineResult struct {
	line []byte
	err  error
}

type cancelParams struct {
	ID json.RawMessage `json:"id"`
}

type successResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type errorResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   *Error          `json:"error"`
}

// connCloseGrace is how long the last replies to a client of ServeConn may
// take once the server ends.
const connCloseGrace = 2 * time.Second

var jsonNull = []byte("null")

type Option interface {
	apply(*options)
}

type options struct {
	maxLine int
	log     *slog.Logger
}

type maxLineOption int

func (n maxLineOption) apply(o *options) { o.maxLine = int(n) }

// WithMaxLine sets the maximum accepted inbound message size in bytes.
func WithMaxLine(n int) Option { return maxLineOption(n) }

type loggerOption struct{ log *slog.Logger }

func (l loggerOption) apply(o *options) { o.log = l.log }

// WithLogger sets the logger (defaults to a discard logger).
func WithLogger(l *slog.Logger) Option { return loggerOption{log: l} }

func NewServer(out io.Writer, opts ...Option) *Server {
	o := options{maxLine: DefaultMaxLine, log: slog.New(slog.DiscardHandler)}
	for _, opt := range opts {
		opt.apply(&o)
	}
	s := &Server{
		handlers: make(map[string]Handler),
		log:      o.log,
		maxLine:  o.maxLine,
		stop:     make(chan struct{}),
	}
	s.main = s.newSession(out, nil)
	return s
}

func (s *Server) newSession(out io.Writer, allow func(method string) bool) *session {
	return &session{
		Server:   s,
		w:        NewLineWriter(out),
		allow:    allow,
		inflight: make(map[string]context.CancelFunc),
	}
}

// Handle registers a method. Must be called before Serve.
func (s *Server) Handle(method string, h Handler) { s.handlers[method] = h }

// SetGate sets a check every request passes before its handler runs: an
// error answers the request instead of the handler. Notifications
// ($/cancelRequest) do not pass it.
func (s *Server) SetGate(g func(method string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gate = g
}

func (s *Server) currentGate() func(method string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gate
}

// Methods returns the registered methods, sorted.
func (s *Server) Methods() []string {
	return slices.Sorted(maps.Keys(s.handlers))
}

func (s *Server) Notify(method string, params any) error {
	return s.main.w.Write(notification{JSONRPC: "2.0", Method: method, Params: params})
}

// StopIfIdle stops the server unless busy says no to it or a request other
// than the one that asks for this is running. No request is lost in between.
func (s *Server) StopIfIdle(busy func() bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running > 1 || busy() {
		return false
	}
	s.leaving = true
	s.Stop()
	return true
}

func (s *Server) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.leaving {
		return false
	}
	s.running++
	return true
}

func (s *Server) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running--
}

type furtherClient struct{}

// FromFurtherClient is whether the request of ctx came through ServeConn: the
// main client does not know of it.
func FromFurtherClient(ctx context.Context) bool {
	further, _ := ctx.Value(furtherClient{}).(bool)
	return further
}

// Stop makes Serve return after in-flight requests are cancelled and answered.
func (s *Server) Stop() { s.stopOnce.Do(func() { close(s.stop) }) }

// Serve reads and dispatches messages until EOF, Stop, ctx cancellation or a
// read error. On return all in-flight requests have been cancelled and their
// responses written. EOF and Stop return nil.
//
// The goroutine reading r may stay blocked in a read after Serve returns;
// close r to end it. Serve does not close r itself: closing a pipe does not
// interrupt a blocked read on stdin, so waiting for it could hang the exit.
func (s *Server) Serve(ctx context.Context, r io.Reader) error {
	return s.main.serve(ctx, r)
}

// ServeConn serves one more client on conn until it disconnects, Stop or ctx
// cancellation, and closes conn. Only the methods allow accepts exist for it.
func (s *Server) ServeConn(
	ctx context.Context, conn io.ReadWriteCloser, allow func(method string) bool,
) error {
	defer conn.Close()
	served := make(chan struct{})
	defer close(served)
	// A client that does not read its replies must not hold up the exit.
	go func() {
		select {
		case <-ctx.Done():
		case <-s.stop:
		case <-served:
			return
		}
		select {
		case <-time.After(connCloseGrace):
			_ = conn.Close()
		case <-served:
		}
	}()
	return s.newSession(conn, allow).serve(ctx, conn)
}

func (s *session) serve(ctx context.Context, r io.Reader) error {
	base, cancelAll := context.WithCancel(ctx)
	defer func() {
		cancelAll()
		s.wg.Wait()
	}()

	lr := NewLineReader(r, s.maxLine)
	lines := make(chan lineResult)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			line, err := lr.ReadLine()
			select {
			case lines <- lineResult{line: line, err: err}:
			case <-done:
				return
			}
			if err != nil && !errors.Is(err, ErrLineTooLong) {
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.stop:
			return nil
		case lr := <-lines:
			switch {
			case lr.err == nil:
				s.dispatch(base, lr.line)
			case errors.Is(lr.err, ErrLineTooLong):
				s.log.Warn("rejected oversized message", "limit", s.maxLine)
				s.reply(nil, nil, newError(CodeParseError, KindParse,
					fmt.Sprintf("message exceeds %d bytes", s.maxLine)))
			case errors.Is(lr.err, io.EOF):
				s.log.Info("client closed its stream")
				return nil
			default:
				return lr.err
			}
		}
	}
}

func (s *session) dispatch(ctx context.Context, line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	if line[0] == '[' {
		s.reply(nil, nil, newError(CodeInvalidRequest, KindInvalidRequest,
			"batch requests are not supported"))
		return
	}
	var msg Message
	if err := json.Unmarshal(line, &msg); err != nil {
		s.reply(nil, nil, newError(CodeParseError, KindParse, "invalid JSON: "+err.Error()))
		return
	}
	id := msg.ID
	if id != nil && !validID(id) {
		s.reply(nil, nil, newError(CodeInvalidRequest, KindInvalidRequest,
			"id must be a string or number"))
		return
	}
	if msg.JSONRPC != "2.0" {
		s.reply(id, nil, newError(CodeInvalidRequest, KindInvalidRequest,
			`"jsonrpc" must be "2.0"`))
		return
	}
	if msg.Method == "" {
		if msg.Result != nil || msg.Error != nil {
			s.log.Warn("ignoring unexpected response from client")
			return
		}
		s.reply(id, nil, newError(CodeInvalidRequest, KindInvalidRequest, "missing method"))
		return
	}

	if id == nil {
		s.handleNotification(msg)
		return
	}

	h, ok := s.handlers[msg.Method]
	if !ok || (s.allow != nil && !s.allow(msg.Method)) {
		s.reply(id, nil, newError(CodeMethodNotFound, KindMethodNotFound,
			"unknown method: "+msg.Method))
		return
	}
	if gate := s.currentGate(); gate != nil {
		if err := gate(msg.Method); err != nil {
			s.reply(id, nil, AsError(err))
			return
		}
	}

	key := string(id)
	if s != s.main {
		ctx = context.WithValue(ctx, furtherClient{}, true)
	}
	reqCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	if _, dup := s.inflight[key]; dup {
		s.mu.Unlock()
		cancel()
		s.reply(id, nil, newError(CodeInvalidRequest, KindInvalidRequest,
			"duplicate in-flight id "+key))
		return
	}
	s.inflight[key] = cancel
	s.mu.Unlock()

	if !s.begin() {
		// Unanswered: the connection closes now, and nothing was done.
		cancel()
		return
	}
	s.wg.Go(func() {
		defer s.end()
		s.run(reqCtx, cancel, key, id, msg.Method, h, msg.Params)
	})
}

func (s *session) run(
	ctx context.Context, cancel context.CancelFunc, key string, id json.RawMessage,
	method string, h Handler, params json.RawMessage,
) {
	start := time.Now()
	var (
		res any
		err error
	)
	func() {
		defer func() {
			if p := recover(); p != nil {
				s.log.Error("handler panic",
					"method", method, "panic", p, "stack", string(debug.Stack()))
				err = newError(CodeInternal, KindInternal,
					fmt.Sprintf("internal error in %s", method))
			}
		}()
		res, err = h(ctx, params)
	}()

	s.mu.Lock()
	delete(s.inflight, key)
	s.mu.Unlock()
	canceled := ctx.Err() != nil
	cancel()

	var rerr *Error
	if err != nil {
		if canceled || errors.Is(err, context.Canceled) {
			rerr = newError(CodeCanceled, KindCanceled, "request canceled")
			var e *Error
			if errors.As(err, &e) && e.Data != nil {
				rerr.Data.Partial = e.Data.Partial
			}
		} else {
			rerr = AsError(err)
		}
	}
	s.log.Debug("request", "method", method, "id", key,
		"ms", time.Since(start).Milliseconds(), "err", rerr.Kind())
	s.reply(id, res, rerr)
}

func (s *session) handleNotification(msg Message) {
	switch msg.Method {
	case "$/cancelRequest":
		var p cancelParams
		if err := json.Unmarshal(msg.Params, &p); err != nil || p.ID == nil {
			s.log.Warn("malformed $/cancelRequest")
			return
		}
		s.mu.Lock()
		cancel := s.inflight[string(bytes.TrimSpace(p.ID))]
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	default:
		s.log.Debug("ignoring unknown notification", "method", msg.Method)
	}
}

func (s *session) reply(id json.RawMessage, res any, rerr *Error) {
	if id == nil {
		id = jsonNull
	}
	var err error
	if rerr != nil {
		err = s.w.Write(errorResponse{JSONRPC: "2.0", ID: id, Error: rerr})
	} else {
		if res == nil {
			res = Empty{}
		}
		err = s.w.Write(successResponse{JSONRPC: "2.0", ID: id, Result: res})
	}
	if err != nil {
		s.log.Error("write response failed", "err", err)
	}
}

func validID(id json.RawMessage) bool {
	id = bytes.TrimSpace(id)
	if len(id) == 0 {
		return false
	}
	switch id[0] {
	case '"':
		var s string
		return json.Unmarshal(id, &s) == nil
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var n json.Number
		return json.Unmarshal(id, &n) == nil
	}
	return false
}
