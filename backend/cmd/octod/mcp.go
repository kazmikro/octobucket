package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"octobucket/backend/internal/agentsock"
	"octobucket/backend/internal/app"
	"octobucket/backend/internal/config"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/mcp"
	"octobucket/backend/internal/rpc"
)

const (
	mcpCommand = "mcp"
	// forAgentsFlag starts a backend no application runs: further agents share
	// it, and it makes way for an application.
	forAgentsFlag = "for-agents"

	// takeOverFor stays below what the application waits for hello.
	takeOverFor   = 3 * time.Second
	takeOverEvery = 50 * time.Millisecond
)

// runMCP serves an LLM agent on stdin and stdout until it disconnects.
func runMCP(args []string) int {
	flags := flag.NewFlagSet(mcpCommand, flag.ContinueOnError)
	logLevel := flags.String("log-level", envOr("OCTOD_LOG_LEVEL", "warn"), "debug|info|warn|error")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	log, err := newLogger(*logLevel, creds.NewRedactor())
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid -log-level:", err)
		return 2
	}
	self, err := os.Executable()
	if err != nil {
		log.Error("cannot find the octod executable", "err", err)
		return 1
	}
	dir, err := config.Dir()
	if err != nil {
		log.Error("cannot resolve config dir", "err", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	backend := mcp.NewBackend(dir, version, func() *exec.Cmd {
		cmd := exec.Command(self, "-log-level", *logLevel, "-"+forAgentsFlag)
		cmd.Stderr = os.Stderr
		return cmd
	}, log)
	defer func() {
		if err := backend.Close(); err != nil {
			log.Warn("cannot end the backend", "err", err)
		}
	}()
	err = mcp.New(backend, version, log).Run(ctx, &sdk.StdioTransport{})
	if err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) {
		log.Error("the MCP server failed", "err", err)
		return 1
	}
	return 0
}

// openApp opens the backend for an application. The idle backend of an agent
// leaves the config directory to it; problem is why another one does not.
func openApp(ctx context.Context, srv *rpc.Server, cfg app.Config) (a *app.App, problem string, err error) {
	ctx, cancel := context.WithTimeout(ctx, takeOverFor)
	defer cancel()
	leaving := false
	for {
		a, err = app.New(srv, cfg)
		if !errors.Is(err, config.ErrLocked) {
			return a, "", err
		}
		switch askErr := askToMakeWay(ctx, cfg.ConfigDir); {
		case askErr == nil:
			leaving = true
		case isAgentBusy(askErr):
			return nil, app.StartupAgentBusy, err
		case !leaving:
			return nil, app.StartupAlreadyRunning, err
		}
		select {
		case <-time.After(takeOverEvery):
		case <-ctx.Done():
			return nil, app.StartupAgentBusy, err
		}
	}
}

func askToMakeWay(ctx context.Context, dir string) error {
	conn, err := agentsock.Dial(ctx, dir)
	if err != nil {
		return err
	}
	c := rpc.NewClient(conn, nil)
	defer c.Close()
	return c.Call(ctx, app.MakeWayMethod, nil, nil)
}

func isAgentBusy(err error) bool {
	e, ok := errors.AsType[*rpc.Error](err)
	return ok && e.Data != nil && e.Data.Detail == app.StartupAgentBusy
}

// serveAgent serves one agent on the socket of a running backend.
func serveAgent(srv *rpc.Server, log *slog.Logger) func(context.Context, net.Conn) {
	return func(ctx context.Context, conn net.Conn) {
		log.Info("an agent connected")
		allowed := func(method string) bool { return mcp.Allows(method) || method == app.MakeWayMethod }
		if err := srv.ServeConn(ctx, conn, allowed); err != nil && ctx.Err() == nil {
			log.Warn("lost an agent", "err", err)
		}
	}
}
