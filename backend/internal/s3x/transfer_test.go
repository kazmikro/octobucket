package s3x

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type countingMeter struct {
	sent int
	err  error
}

func (m *countingMeter) Sent(_ context.Context, n int) error {
	m.sent += n
	return m.err
}

// drainClient reads the whole request body, as sending it would.
type drainClient struct{}

func (drainClient) Do(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		if _, err := io.Copy(io.Discard, req.Body); err != nil {
			return nil, err
		}
	}
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
}

func TestSendCounter(t *testing.T) {
	stop := errors.New("stop")
	tests := []struct {
		name       string
		giveMethod string
		giveErr    error
		wantSent   int
		wantErr    error
	}{
		{name: "put body", giveMethod: http.MethodPut, wantSent: 5},
		{name: "get is not counted", giveMethod: http.MethodGet, wantSent: 0},
		{name: "meter stops the body", giveMethod: http.MethodPut, giveErr: stop, wantSent: 5, wantErr: stop},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &countingMeter{err: tt.giveErr}
			req, err := http.NewRequestWithContext(t.Context(), tt.giveMethod, "http://x/b/k",
				strings.NewReader("hello"))
			if err != nil {
				t.Fatal(err)
			}
			_, err = (&sendCounter{base: drainClient{}, m: m}).Do(req)
			if m.sent != tt.wantSent || !errors.Is(err, tt.wantErr) {
				t.Errorf("Do(%s) = %v after %d bytes counted, want %v after %d",
					tt.giveMethod, err, m.sent, tt.wantErr, tt.wantSent)
			}
		})
	}
}
