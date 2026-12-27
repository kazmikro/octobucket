package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// ErrClosed means the backend went away: whether a request under way was
// carried out is not known.
var ErrClosed = errors.New("rpc: the connection to the backend is closed")

const clientMaxLine = 64 << 20

// Client calls a Server over a stream. Safe for concurrent use.
type Client struct {
	conn   io.ReadWriteCloser
	w      *LineWriter
	notify func(method string, params json.RawMessage)

	mu      sync.Mutex
	nextID  int64
	pending map[string]chan Message

	done chan struct{}
}

// NewClient starts reading conn. notify, if set, gets the notifications, in
// order, on the reading goroutine.
func NewClient(
	conn io.ReadWriteCloser, notify func(method string, params json.RawMessage),
) *Client {
	c := &Client{
		conn:    conn,
		w:       NewLineWriter(conn),
		notify:  notify,
		pending: make(map[string]chan Message),
		done:    make(chan struct{}),
	}
	go c.read()
	return c
}

// Done is closed when the backend is gone or the client was closed.
func (c *Client) Done() <-chan struct{} { return c.done }

// Close closes the stream and waits for the reader.
func (c *Client) Close() error {
	err := c.conn.Close()
	<-c.done
	return err
}

func (c *Client) read() {
	defer close(c.done)
	lr := NewLineReader(c.conn, clientMaxLine)
	for {
		line, err := lr.ReadLine()
		if err != nil {
			return
		}
		var m Message
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		if m.ID == nil {
			if m.Method != "" && c.notify != nil {
				c.notify(m.Method, m.Params)
			}
			continue
		}
		c.mu.Lock()
		ch := c.pending[string(m.ID)]
		delete(c.pending, string(m.ID))
		c.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
}

type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type cancelNote struct {
	ID int64 `json:"id"`
}

// Call sends a request and decodes its result into out (nil: ignored). An
// error the backend answered is an *Error. When ctx ends first, the request
// is canceled in the backend and its answer awaited: it tells what was done.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ch := make(chan Message, 1)
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	key := strconv.FormatInt(id, 10)
	c.pending[key] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
	}()

	if err := c.w.Write(request{JSONRPC: "2.0", ID: id, Method: method, Params: params}); err != nil {
		return fmt.Errorf("%s: %w (%v)", method, ErrClosed, err)
	}
	canceled := ctx.Done()
	for {
		select {
		case m := <-ch:
			return decodeReply(m, out)
		case <-canceled:
			canceled = nil
			_ = c.w.Write(notification{JSONRPC: "2.0", Method: "$/cancelRequest", Params: cancelNote{ID: id}})
		case <-c.done:
			// The answer may have come right before the end.
			select {
			case m := <-ch:
				return decodeReply(m, out)
			default:
				return fmt.Errorf("%s: %w", method, ErrClosed)
			}
		}
	}
}

func decodeReply(m Message, out any) error {
	if m.Error != nil {
		return m.Error
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(m.Result, out); err != nil {
		return fmt.Errorf("decode the reply: %w", err)
	}
	return nil
}
