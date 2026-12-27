package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

// connect serves one more client of the server of c.
func connect(t *testing.T, s *Server, allow func(string) bool) (*Client, <-chan error) {
	t.Helper()
	near, far := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- s.ServeConn(context.Background(), far, allow) }()
	c := NewClient(near, func(method string, _ json.RawMessage) {
		t.Errorf("a second client got the notification %s", method)
	})
	t.Cleanup(func() { _ = c.Close() })
	return c, done
}

func TestServeConnHasItsOwnRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := startServer(t)
		second, _ := connect(t, first.srv, nil)

		// Both use id 1; canceling the one must leave the other alone.
		first.call(t, 1, "sleep", map[string]int{"ms": 1000})
		ctx, cancel := context.WithCancel(context.Background())
		res := make(chan error, 1)
		go func() { res <- second.Call(ctx, "sleep", map[string]int{"ms": 60_000}, nil) }()
		time.Sleep(10 * time.Millisecond)
		cancel()

		var e *Error
		if err := <-res; !errors.As(err, &e) || e.Kind() != KindCanceled {
			t.Fatalf("canceled call of the second client = %v, want %s", err, KindCanceled)
		}
		if m := first.next(t); m.Error != nil || string(m.ID) != "1" {
			t.Fatalf("reply to the first client = %+v, want the result of 1", m)
		}
	})
}

func TestServeConnNotifiesOnlyTheMainClient(t *testing.T) {
	first := startServer(t)
	second, _ := connect(t, first.srv, nil)
	res := make(chan error, 1)
	go func() { res <- second.Call(context.Background(), "notifyMe", nil, nil) }()
	if m := first.next(t); m.Method != "test.event" {
		t.Fatalf("main client got %+v, want test.event", m)
	}
	if err := <-res; err != nil {
		t.Fatal(err)
	}
}

func TestServeConnRefusesOtherMethodsAndPassesTheGate(t *testing.T) {
	first := startServer(t)
	second, _ := connect(t, first.srv, func(m string) bool { return m == "echo" })
	kindOf := func(method string) string {
		var e *Error
		if errors.As(second.Call(context.Background(), method, nil, nil), &e) {
			return e.Kind()
		}
		return ""
	}
	if got := kindOf("fail"); got != KindMethodNotFound {
		t.Errorf("a method not allowed = %q, want %s", got, KindMethodNotFound)
	}
	if got := kindOf("echo"); got != "" {
		t.Errorf("an allowed method = %q, want a result", got)
	}
	first.srv.SetGate(func(string) error { return Errorf(KindAppLocked, "locked") })
	if got := kindOf("echo"); got != KindAppLocked {
		t.Errorf("an allowed method while locked = %q, want %s", got, KindAppLocked)
	}
}

func TestServeConnEndsAlone(t *testing.T) {
	first := startServer(t)
	second, done := connect(t, first.srv, nil)
	res := make(chan error, 1)
	go func() {
		res <- second.Call(context.Background(), "sleep", map[string]int{"ms": 60_000}, nil)
	}()
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-res; !errors.Is(err, ErrClosed) {
		t.Errorf("call on a closed connection = %v, want ErrClosed", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ServeConn did not return after the client left")
	}
	first.alive(t)
}

func TestServeConnEndsWithAClientThatDoesNotRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := startServer(t)
		near, far := net.Pipe()
		defer near.Close()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- first.srv.ServeConn(ctx, far, nil) }()
		if _, err := near.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"echo"}` + "\n")); err != nil {
			t.Fatal(err)
		}
		synctest.Wait() // the reply is stuck in the pipe
		cancel()
		select {
		case <-done:
		case <-time.After(time.Minute):
			t.Fatal("ServeConn waits for a client that does not read")
		}
	})
}

func TestStopIfIdle(t *testing.T) {
	s := NewServer(io.Discard)
	idle := func() bool { return false }
	if !s.begin() || !s.begin() {
		t.Fatal("requests are refused before anything stopped")
	}
	if s.StopIfIdle(idle) {
		t.Fatal("stopped with another request running")
	}
	s.end()
	if s.StopIfIdle(func() bool { return true }) {
		t.Fatal("stopped although busy")
	}
	if !s.StopIfIdle(idle) {
		t.Fatal("did not stop with nothing else running")
	}
	if s.begin() {
		t.Error("a request began after the stop")
	}
}
