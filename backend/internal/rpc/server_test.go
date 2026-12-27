package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type testClient struct {
	in   *io.PipeWriter
	msgs chan Message
	done chan error
	srv  *Server
}

type echoParams struct {
	Text string `json:"text"`
}

func (p *echoParams) Validate() error {
	if p.Text == "invalid" {
		return fmt.Errorf("text must not be %q", p.Text)
	}
	return nil
}

func startServer(t *testing.T, opts ...Option) *testClient {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := NewServer(outW, opts...)
	s.Handle("echo", Typed(func(_ context.Context, p echoParams) (echoParams, error) {
		return p, nil
	}))
	s.Handle("sleep", Typed(func(ctx context.Context, p struct {
		MS int `json:"ms"`
	}) (Empty, error) {
		select {
		case <-time.After(time.Duration(p.MS) * time.Millisecond):
			return Empty{}, nil
		case <-ctx.Done():
			return Empty{}, ctx.Err()
		}
	}))
	s.Handle("stopPartway", Typed(func(ctx context.Context, p struct {
		MS int `json:"ms"`
	}) (Empty, error) {
		select {
		case <-time.After(time.Duration(p.MS) * time.Millisecond):
			return Empty{}, WithPartial(Errorf(KindAccessDenied, "nope"), map[string]int{"done": 1})
		case <-ctx.Done():
			return Empty{}, WithPartial(ctx.Err(), map[string]int{"done": 2})
		}
	}))
	s.Handle("panic", Typed(func(context.Context, Empty) (Empty, error) { panic("boom") }))
	s.Handle("fail", Typed(func(context.Context, Empty) (Empty, error) {
		return Empty{}, Errorf(KindAccessDenied, "nope")
	}))
	s.Handle("notifyMe", Typed(func(context.Context, Empty) (Empty, error) {
		return Empty{}, s.Notify("test.event", map[string]int{"n": 42})
	}))

	c := &testClient{
		in: inW,
		// One slot lets the server write a final reply while a test waits on done.
		msgs: make(chan Message, 1),
		done: make(chan error, 1),
		srv:  s,
	}
	go func() {
		c.done <- s.Serve(context.Background(), inR)
		outW.Close()
	}()
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			var m Message
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("server wrote non-JSON line %q: %v", sc.Text(), err)
				continue
			}
			c.msgs <- m
		}
		close(c.msgs)
	}()
	t.Cleanup(func() {
		// EOF ends Serve, which closes outW and so ends the reader, whose
		// t.Errorf must not run after the test has completed. Draining msgs
		// unblocks the reader when a test stopped early with replies unread.
		inW.Close()
		for range c.msgs {
		}
		<-readDone
	})
	return c
}

func (c *testClient) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func (c *testClient) call(t *testing.T, id any, method string, params any) {
	t.Helper()
	m := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	b, _ := json.Marshal(m)
	c.send(t, string(b))
}

// next returns the next message from the server (5 s timeout).
func (c *testClient) next(t *testing.T) Message {
	t.Helper()
	select {
	case m, ok := <-c.msgs:
		if !ok {
			t.Fatal("server output closed")
		}
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for server message")
	}
	return Message{}
}

func (c *testClient) expectError(t *testing.T, code int, kind string) Message {
	t.Helper()
	m := c.next(t)
	if m.Error == nil {
		t.Fatalf("reply = %+v (result %s), want error %d/%s", m, m.Result, code, kind)
	}
	if m.Error.Code != code || m.Error.Kind() != kind {
		t.Fatalf("reply error = %d/%s (%s), want %d/%s",
			m.Error.Code, m.Error.Kind(), m.Error.Message, code, kind)
	}
	return m
}

// alive verifies the server still answers after an error.
func (c *testClient) alive(t *testing.T) {
	t.Helper()
	c.call(t, "alive", "echo", map[string]string{"text": "still here"})
	m := c.next(t)
	if m.Error != nil {
		t.Fatalf("echo reply error = %+v, want nil: server not alive", m.Error)
	}
	if string(m.ID) != `"alive"` {
		t.Fatalf("echo reply ID = %s, want %q", m.ID, "alive")
	}
}

func TestMalformedInputKeepsServerAlive(t *testing.T) {
	c := startServer(t)

	tests := []struct {
		name     string
		giveLine string
		wantCode int
		wantKind string
		wantID   string
	}{
		{
			name:     "invalid json",
			giveLine: `{"jsonrpc":"2.0","id":1,`,
			wantCode: CodeParseError,
			wantKind: KindParse,
			wantID:   "null",
		},
		{
			name:     "not an object",
			giveLine: `"just a string"`,
			wantCode: CodeParseError,
			wantKind: KindParse,
			wantID:   "null",
		},
		{
			name:     "batch",
			giveLine: `[{"jsonrpc":"2.0","id":1,"method":"echo"}]`,
			wantCode: CodeInvalidRequest,
			wantKind: KindInvalidRequest,
			wantID:   "null",
		},
		{
			name:     "wrong version",
			giveLine: `{"jsonrpc":"1.0","id":7,"method":"echo"}`,
			wantCode: CodeInvalidRequest,
			wantKind: KindInvalidRequest,
			wantID:   "7",
		},
		{
			name:     "missing version",
			giveLine: `{"id":8,"method":"echo"}`,
			wantCode: CodeInvalidRequest,
			wantKind: KindInvalidRequest,
			wantID:   "8",
		},
		{
			name:     "missing method",
			giveLine: `{"jsonrpc":"2.0","id":9}`,
			wantCode: CodeInvalidRequest,
			wantKind: KindInvalidRequest,
			wantID:   "9",
		},
		{
			name:     "object id",
			giveLine: `{"jsonrpc":"2.0","id":{"a":1},"method":"echo"}`,
			wantCode: CodeInvalidRequest,
			wantKind: KindInvalidRequest,
			wantID:   "null",
		},
		{
			name:     "bool id",
			giveLine: `{"jsonrpc":"2.0","id":true,"method":"echo"}`,
			wantCode: CodeInvalidRequest,
			wantKind: KindInvalidRequest,
			wantID:   "null",
		},
		{
			name:     "unknown method",
			giveLine: `{"jsonrpc":"2.0","id":10,"method":"nope.nothing"}`,
			wantCode: CodeMethodNotFound,
			wantKind: KindMethodNotFound,
			wantID:   "10",
		},
		{
			name:     "unknown param field",
			giveLine: `{"jsonrpc":"2.0","id":11,"method":"echo","params":{"text":"x","extra":1}}`,
			wantCode: CodeInvalidParams,
			wantKind: KindInvalidParams,
			wantID:   "11",
		},
		{
			name:     "wrong param type",
			giveLine: `{"jsonrpc":"2.0","id":12,"method":"echo","params":{"text":5}}`,
			wantCode: CodeInvalidParams,
			wantKind: KindInvalidParams,
			wantID:   "12",
		},
		{
			name:     "params array",
			giveLine: `{"jsonrpc":"2.0","id":13,"method":"echo","params":["x"]}`,
			wantCode: CodeInvalidParams,
			wantKind: KindInvalidParams,
			wantID:   "13",
		},
		{
			name:     "validation",
			giveLine: `{"jsonrpc":"2.0","id":14,"method":"echo","params":{"text":"invalid"}}`,
			wantCode: CodeInvalidParams,
			wantKind: KindInvalidParams,
			wantID:   "14",
		},
		{
			name:     "app error",
			giveLine: `{"jsonrpc":"2.0","id":15,"method":"fail"}`,
			wantCode: CodeApp,
			wantKind: KindAccessDenied,
			wantID:   "15",
		},
		{
			name:     "handler panic",
			giveLine: `{"jsonrpc":"2.0","id":16,"method":"panic"}`,
			wantCode: CodeInternal,
			wantKind: KindInternal,
			wantID:   "16",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c.send(t, tt.giveLine)
			m := c.expectError(t, tt.wantCode, tt.wantKind)
			if got := string(m.ID); got != tt.wantID {
				t.Fatalf("error reply ID = %s, want %s", got, tt.wantID)
			}
			c.alive(t)
		})
	}
}

func TestBlankLinesAndNotificationsAreSilent(t *testing.T) {
	c := startServer(t)
	c.send(t, "")
	c.send(t, "   ")
	c.send(t, `{"jsonrpc":"2.0","method":"unknown.notification","params":{}}`)
	c.send(t, `{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":999}}`)
	c.send(t, `{"jsonrpc":"2.0","method":"$/cancelRequest","params":"garbage"}`)
	c.alive(t) // the first message we receive must be the echo reply
}

func TestOversizedLineRejected(t *testing.T) {
	c := startServer(t, WithMaxLine(1024))
	c.call(t, 1, "echo", map[string]string{"text": strings.Repeat("x", 5000)})
	c.expectError(t, CodeParseError, KindParse)
	c.call(t, 2, "echo", map[string]string{"text": strings.Repeat("y", 900)})
	m := c.next(t)
	if m.Error != nil {
		t.Fatalf("near-limit echo error = %+v, want nil", m.Error)
	}
	if string(m.ID) != "2" {
		t.Fatalf("near-limit echo reply ID = %s, want 2", m.ID)
	}
	c.alive(t)
}

func TestSuccessResponseAlwaysHasResult(t *testing.T) {
	c := startServer(t)
	c.send(t, `{"jsonrpc":"2.0","id":"s","method":"sleep","params":{"ms":1}}`)
	m := c.next(t)
	if m.Error != nil {
		t.Fatalf("sleep error = %+v, want nil", m.Error)
	}
	if m.Result == nil {
		t.Fatalf("sleep reply = %+v, want a result member", m)
	}
}

func TestConcurrentRequests(t *testing.T) {
	c := startServer(t)
	const n = 100
	for i := range n {
		if i%2 == 0 {
			c.call(t, i, "echo", map[string]string{"text": fmt.Sprint("n", i)})
		} else {
			c.call(t, fmt.Sprint("s", i), "echo", map[string]string{"text": fmt.Sprint("s", i)})
		}
	}
	seen := make(map[string]bool, n)
	for range n {
		m := c.next(t)
		if m.Error != nil {
			t.Fatalf("echo %s error = %+v, want nil", m.ID, m.Error)
		}
		var res echoParams
		if err := json.Unmarshal(m.Result, &res); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", m.Result, err)
		}
		var want string
		if strings.HasPrefix(string(m.ID), `"`) {
			want = strings.Trim(string(m.ID), `"`)
		} else {
			want = "n" + string(m.ID)
		}
		if res.Text != want {
			t.Fatalf("echo %s = %q, want %q", m.ID, res.Text, want)
		}
		if seen[string(m.ID)] {
			t.Fatalf("got a second reply for ID %s, want one", m.ID)
		}
		seen[string(m.ID)] = true
	}
	if len(seen) != n {
		t.Fatalf("distinct replies = %d, want %d", len(seen), n)
	}
}

func TestDuplicateInflightID(t *testing.T) {
	c := startServer(t)
	c.call(t, 5, "sleep", map[string]int{"ms": 500})
	c.call(t, 5, "echo", map[string]string{"text": "dup"})
	m := c.expectError(t, CodeInvalidRequest, KindInvalidRequest)
	if string(m.ID) != "5" {
		t.Fatalf("duplicate reply ID = %s, want 5", m.ID)
	}
	m = c.next(t)
	if m.Error != nil {
		t.Fatalf("original sleep error = %+v, want nil", m.Error)
	}
	if string(m.ID) != "5" {
		t.Fatalf("original sleep reply ID = %s, want 5", m.ID)
	}
}

func TestServerNotification(t *testing.T) {
	c := startServer(t)
	c.call(t, 1, "notifyMe", nil)
	got := make(map[string]Message, 2)
	for range 2 {
		m := c.next(t)
		if m.ID == nil {
			got["notification"] = m
		} else {
			got["response"] = m
		}
	}
	n, ok := got["notification"]
	if !ok {
		t.Fatalf("notifyMe sent %+v, want a notification and a reply", got)
	}
	if n.Method != "test.event" || string(n.Params) != `{"n":42}` {
		t.Errorf(`notification = %s %s, want test.event {"n":42}`, n.Method, n.Params)
	}
	if r := got["response"]; r.Error != nil {
		t.Errorf("notifyMe error = %+v, want nil", r.Error)
	}
}

// The handlers sleep 30 s of fake time while next() gives up after 5 s, so a
// reply can only arrive in time if the cancellation worked.
func TestCancelRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := startServer(t)
		c.call(t, "long", "sleep", map[string]int{"ms": 30_000})
		c.call(t, 2, "sleep", map[string]int{"ms": 30_000})
		synctest.Wait()
		c.send(t, `{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":"long"}}`)
		m := c.expectError(t, CodeCanceled, KindCanceled)
		if string(m.ID) != `"long"` {
			t.Fatalf("canceled request ID = %s, want %q", m.ID, "long")
		}
		// numeric id cancel works too, and the other request was not affected before that
		c.send(t, `{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":2}}`)
		if m := c.expectError(t, CodeCanceled, KindCanceled); string(m.ID) != "2" {
			t.Fatalf("canceled request ID = %s, want 2", m.ID)
		}
		c.alive(t)
	})
}

// An error that stops a call partway carries what was done before it, also
// when the call was canceled.
func TestErrorCarriesPartialResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := startServer(t)
		c.call(t, 1, "stopPartway", map[string]int{"ms": 10})
		m := c.expectError(t, CodeApp, KindAccessDenied)
		if got, _ := json.Marshal(m.Error.Data.Partial); string(got) != `{"done":1}` {
			t.Errorf("failed call partial = %s, want {\"done\":1}", got)
		}
		c.call(t, 2, "stopPartway", map[string]int{"ms": 30_000})
		synctest.Wait()
		c.send(t, `{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":2}}`)
		m = c.expectError(t, CodeCanceled, KindCanceled)
		if got, _ := json.Marshal(m.Error.Data.Partial); string(got) != `{"done":2}` {
			t.Errorf("canceled call partial = %s, want {\"done\":2}", got)
		}
	})
}

// WithPartial leaves the error it is given as it was.
func TestWithPartialCopies(t *testing.T) {
	base := Errorf(KindConflict, "busy").WithDetail("d")
	got := WithPartial(base, 1)
	if base.Data.Partial != nil {
		t.Errorf("WithPartial changed its argument: partial = %v", base.Data.Partial)
	}
	if got.Kind() != KindConflict || got.Data.Detail != "d" || got.Data.Partial != 1 {
		t.Errorf("WithPartial() = %+v, want kind conflict, detail d, partial 1", got.Data)
	}
}

func TestEOFStopsServerAndCancelsInflight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := startServer(t)
		c.call(t, 1, "sleep", map[string]int{"ms": 30_000})
		synctest.Wait()
		c.in.Close()
		select {
		case err := <-c.done:
			if err != nil {
				t.Fatalf("Serve() = %v, want nil", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Serve did not return after EOF")
		}
		// the in-flight request was answered with "canceled" before Serve returned
		m := c.expectError(t, CodeCanceled, KindCanceled)
		if string(m.ID) != "1" {
			t.Fatalf("canceled request ID = %s, want 1", m.ID)
		}
	})
}

func TestStop(t *testing.T) {
	c := startServer(t)
	c.alive(t)
	c.srv.Stop()
	select {
	case err := <-c.done:
		if err != nil {
			t.Fatalf("Serve() = %v, want nil", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return after Stop")
	}
}

// A request the gate refuses gets the gate's error and its handler does not
// run; requests the gate lets through are served as before.
func TestGateRefusesBeforeTheHandler(t *testing.T) {
	c := startServer(t)
	c.srv.SetGate(func(method string) error {
		if method == "notifyMe" {
			return Errorf(KindAppLocked, "locked").WithDetail("appLocked")
		}
		return nil
	})
	c.call(t, 1, "notifyMe", nil)
	m := c.expectError(t, CodeApp, KindAppLocked)
	if m.Error.Data.Detail != "appLocked" {
		t.Errorf("refused reply detail = %q, want appLocked", m.Error.Data.Detail)
	}
	c.alive(t)

	c.srv.SetGate(nil)
	c.call(t, 2, "notifyMe", nil)
	if m := c.next(t); m.ID != nil || m.Method != "test.event" {
		t.Fatalf("after the gate was removed: got %+v, want the handler's notification", m)
	}
	if m := c.next(t); m.Error != nil {
		t.Fatalf("after the gate was removed: reply error = %+v, want nil", m.Error)
	}
}
