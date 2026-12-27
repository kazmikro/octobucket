package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"

	"octobucket/backend/internal/rpc"
)

func TestHelloProtocolVersion(t *testing.T) {
	tests := []struct {
		name           string
		giveParams     string
		wantKind       string
		wantParamsJSON string
	}{
		{"same version", fmt.Sprintf(`{"client":"t","protocolVersion":%d}`, rpc.ProtocolVersion), "", ""},
		{
			"newer client", fmt.Sprintf(`{"client":"t","protocolVersion":%d}`, rpc.ProtocolVersion+1),
			rpc.KindProtocol,
			fmt.Sprintf(`{"backend":%d,"client":%d}`, rpc.ProtocolVersion, rpc.ProtocolVersion+1),
		},
		{"zero version", `{"client":"t","protocolVersion":0}`, rpc.KindInvalidParams, ""},
		{"no version", `{"client":"t"}`, rpc.KindInvalidParams, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reqR, reqW := io.Pipe()
			resR, resW := io.Pipe()
			srv := rpc.NewServer(resW)
			RegisterSystem(srv, Options{})
			served := make(chan struct{})
			go func() {
				defer close(served)
				_ = srv.Serve(context.Background(), reqR)
			}()
			t.Cleanup(func() {
				_ = reqW.Close()
				<-served
				_ = resW.Close()
			})
			line := `{"jsonrpc":"2.0","id":1,"method":"hello","params":` + tt.giveParams + "}\n"
			if _, err := reqW.Write([]byte(line)); err != nil {
				t.Fatalf("write hello: %v", err)
			}
			answer, err := bufio.NewReader(resR).ReadBytes('\n')
			if err != nil {
				t.Fatalf("read hello answer: %v", err)
			}
			var resp struct {
				Error *rpc.Error `json:"error"`
			}
			if err := json.Unmarshal(answer, &resp); err != nil {
				t.Fatalf("json.Unmarshal(%s): %v", answer, err)
			}
			if got := resp.Error.Kind(); got != tt.wantKind {
				t.Fatalf("hello(%s) error kind = %q, want %q (%s)", tt.giveParams, got, tt.wantKind, answer)
			}
			if tt.wantKind != rpc.KindProtocol {
				return
			}
			if resp.Error.Data.Detail != DetailProtocolMismatch {
				t.Errorf("detail = %q, want %q", resp.Error.Data.Detail, DetailProtocolMismatch)
			}
			got, err := json.Marshal(resp.Error.Data.Params)
			if err != nil {
				t.Fatalf("json.Marshal(params): %v", err)
			}
			if string(got) != tt.wantParamsJSON {
				t.Errorf("params = %s, want %s", got, tt.wantParamsJSON)
			}
		})
	}
}
