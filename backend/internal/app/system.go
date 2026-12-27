package app

import (
	"context"
	"os"
	"time"

	"octobucket/backend/internal/rpc"
)

// Name is the backend's name in hello and -version.
const Name = "octod"

// DetailProtocolMismatch is the code of the hello refusal of a client that
// speaks another protocol version; the client shows its own text for it.
const DetailProtocolMismatch = "protocolMismatch"

// StartupFailedMethod is the notification octod sends instead of serving
// when it cannot start; it exits right after.
const StartupFailedMethod = "startupFailed"

const (
	// StartupAlreadyRunning: another octod holds the config directory.
	StartupAlreadyRunning = "alreadyRunning"
	// StartupAgentBusy: it is the backend of an agent, which is working.
	StartupAgentBusy = "agentBusy"
)

// StartupProblems are the codes of StartupFailure.
func StartupProblems() []string { return []string{StartupAlreadyRunning, StartupAgentBusy} }

type StartupFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type HelloParams struct {
	Client          string `json:"client"`
	ProtocolVersion int    `json:"protocolVersion"`
}

func (p *HelloParams) Validate() error {
	if p.ProtocolVersion <= 0 {
		return rpc.InvalidParamsf("protocolVersion is required")
	}
	return nil
}

type HelloResult struct {
	Name            string `json:"name"`
	Version         string `json:"version"`
	ProtocolVersion int    `json:"protocolVersion"`
	PID             int    `json:"pid"`
}

type PingResult struct {
	Pong bool   `json:"pong"`
	Time string `json:"time"`
}

type SleepParams struct {
	MS int `json:"ms"`
}

type SleepResult struct {
	SleptMS int64 `json:"sleptMs"`
}

// Options configures the system methods.
type Options struct {
	// Debug exposes debug.* methods used by tests (never enabled in releases).
	Debug   bool
	Version string
}

// RegisterSystem installs hello/ping/shutdown (+ debug.* when enabled).
func RegisterSystem(s *rpc.Server, opt Options) {
	s.Handle("hello", rpc.Typed(func(_ context.Context, p HelloParams) (HelloResult, error) {
		if p.ProtocolVersion != rpc.ProtocolVersion {
			return HelloResult{}, rpc.Errorf(rpc.KindProtocol,
				"protocol mismatch: client %d, backend %d", p.ProtocolVersion, rpc.ProtocolVersion).
				WithDetail(DetailProtocolMismatch).
				WithParams(map[string]any{"client": p.ProtocolVersion, "backend": rpc.ProtocolVersion})
		}
		return HelloResult{
			Name:            Name,
			Version:         opt.Version,
			ProtocolVersion: rpc.ProtocolVersion,
			PID:             os.Getpid(),
		}, nil
	}))

	s.Handle("ping", rpc.Typed(func(context.Context, rpc.Empty) (PingResult, error) {
		return PingResult{Pong: true, Time: time.Now().UTC().Format(time.RFC3339Nano)}, nil
	}))

	s.Handle("shutdown", rpc.Typed(func(context.Context, rpc.Empty) (rpc.Empty, error) {
		// Serve returns only after this response is written.
		s.Stop()
		return rpc.Empty{}, nil
	}))

	if opt.Debug {
		s.Handle("debug.sleep", rpc.Typed(func(ctx context.Context, p SleepParams) (SleepResult, error) {
			start := time.Now()
			select {
			case <-time.After(time.Duration(p.MS) * time.Millisecond):
				return SleepResult{SleptMS: time.Since(start).Milliseconds()}, nil
			case <-ctx.Done():
				return SleepResult{}, ctx.Err()
			}
		}))
		s.Handle("debug.panic", rpc.Typed(func(context.Context, rpc.Empty) (rpc.Empty, error) {
			panic("debug.panic called")
		}))
	}
}
