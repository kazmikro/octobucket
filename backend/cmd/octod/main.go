// Command octod is the Octobucket backend. The Qt frontend starts it as a child
// process and talks JSON-RPC over stdin/stdout. It exits on stdin EOF, on the
// "shutdown" request, or on SIGINT/SIGTERM. "octod mcp" is a client of it: the
// MCP server for LLM agents.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"octobucket/backend/internal/agentsock"
	"octobucket/backend/internal/app"
	"octobucket/backend/internal/applock/polkit"
	"octobucket/backend/internal/config"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
)

var version = "dev" // overridden with -ldflags "-X main.version=..."

// exitAlreadyRunning is the exit code when another octod holds the config
// directory (docs/rpc.md, Lifecycle).
const exitAlreadyRunning = 3

func main() {
	os.Exit(run())
}

func run() int {
	if code, ok := rclone.Helper(os.Args[1:]); ok {
		return code
	}
	if len(os.Args) > 1 && os.Args[1] == mcpCommand {
		return runMCP(os.Args[2:])
	}
	var (
		showVersion = flag.Bool("version", false, "print version and exit")
		logLevel    = flag.String("log-level", envOr("OCTOD_LOG_LEVEL", "info"),
			"debug|info|warn|error")
		debugAPI = flag.Bool("debug-api", os.Getenv("OCTOD_DEBUG_API") == "1",
			"expose debug.* methods (tests only)")
		agentSocket = flag.Bool("agent-socket", false,
			"also serve agents (octod mcp) on a socket in the config directory")
		forAgents = flag.Bool(forAgentsFlag, false,
			"serve agents only, until an application starts (used by octod mcp)")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println(app.Name, version)
		return 0
	}

	redactor := creds.NewRedactor()
	log, err := newLogger(*logLevel, redactor)
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid -log-level:", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// A write to a closed stdout or stderr (the frontend died) would otherwise
	// kill octod with SIGPIPE before it stops rclone and cleans up; with the
	// signal notified the write fails with EPIPE and stdin EOF ends octod
	// normally. Notify, unlike Ignore, is not inherited by rclone.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)

	self, err := os.Executable()
	if err != nil {
		log.Error("cannot find the octod executable", "err", err)
		return 1
	}

	srv := rpc.NewServer(os.Stdout, rpc.WithLogger(log))
	app.RegisterSystem(srv, app.Options{Debug: *debugAPI, Version: version})

	cfgDir, err := config.Dir()
	if err != nil {
		log.Error("cannot resolve config dir", "err", err)
		return 1
	}
	providers := builtin.Registry()
	if *debugAPI {
		providers = builtin.DebugRegistry(debugFakes()...)
	}
	acfg := app.Config{
		ConfigDir:   cfgDir,
		Providers:   providers,
		Log:         log,
		Redactor:    redactor,
		RclonePath:  os.Getenv("OCTOD_RCLONE"),
		RcloneGuard: self,
		Keyring:     os.Getenv("OCTOD_KEYRING"),
		// Linux only for now; macOS and Windows get their own checks.
		Authenticator: polkit.New(),
		Debug:         *debugAPI,
	}
	if *debugAPI {
		applyDebugKnobs(&acfg)
	}
	var (
		a       *app.App
		problem = app.StartupAlreadyRunning
	)
	if *forAgents {
		a, err = app.New(srv, acfg)
	} else {
		a, problem, err = openApp(ctx, srv, acfg)
	}
	if errors.Is(err, config.ErrLocked) {
		log.Error("another octod uses the config directory", "dir", cfgDir, "err", err)
		_ = srv.Notify(app.StartupFailedMethod,
			app.StartupFailure{Code: problem, Message: err.Error()})
		return exitAlreadyRunning
	}
	if err != nil {
		log.Error("cannot initialise backend", "err", err)
		return 1
	}
	defer a.Close()
	if *forAgents {
		a.ServeMakeWay()
	}
	if *agentSocket || *forAgents {
		// Agents are an extra: without the socket the application still works.
		if l, err := agentsock.Listen(cfgDir, serveAgent(srv, log)); err != nil {
			log.Warn("agents cannot connect", "err", err)
		} else {
			defer l.Close()
		}
	}

	log.Info("octod started", "version", version, "pid", os.Getpid(), "protocol", rpc.ProtocolVersion)
	err = srv.Serve(ctx, os.Stdin)
	switch {
	case err == nil:
		log.Info("octod exiting")
		return 0
	case ctx.Err() != nil:
		log.Info("octod terminated by signal")
		return 0
	default:
		log.Error("octod failed", "err", err)
		return 1
	}
}

func newLogger(level string, redactor *creds.Redactor) (*slog.Logger, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		return nil, err
	}
	// stdout is reserved for the protocol: logs go to stderr only, and
	// without the secrets the backend handles.
	return slog.New(redactor.Handler(
		slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))), nil
}

// applyDebugKnobs reads the test-only knobs from the environment: faster
// progress, slow transfers and copies, a small multipart copy limit.
func applyDebugKnobs(cfg *app.Config) {
	if ms, err := strconv.Atoi(os.Getenv("OCTOD_DEBUG_PROGRESS_MS")); err == nil {
		cfg.ProgressInterval = time.Duration(ms) * time.Millisecond
	}
	if bps, err := strconv.ParseInt(os.Getenv("OCTOD_DEBUG_TRANSFER_BPS"), 10, 64); err == nil {
		cfg.TransferRateLimitBps = bps
	}
	if n, err := strconv.ParseInt(os.Getenv("OCTOD_DEBUG_COPY_LIMIT"), 10, 64); err == nil {
		cfg.CopyLimit = n
	}
	if ms, err := strconv.Atoi(os.Getenv("OCTOD_DEBUG_COPY_DELAY_MS")); err == nil {
		cfg.CopyDelay = time.Duration(ms) * time.Millisecond
	}
}

// debugFakes reads the knobs of the fakes of the debug registry: how long
// the tokens of the fake authorization server live, how long it holds a
// refresh back, and which calls of the test folders are asked to wait.
func debugFakes() []builtin.DebugOption {
	var opts []builtin.DebugOption
	if ms, err := strconv.Atoi(os.Getenv("OCTOD_DEBUG_TOKEN_TTL_MS")); err == nil {
		opts = append(opts, builtin.WithTokenLifetime(time.Duration(ms)*time.Millisecond))
	}
	if ms, err := strconv.Atoi(os.Getenv("OCTOD_DEBUG_TOKEN_DELAY_MS")); err == nil {
		opts = append(opts, builtin.WithTokenDelay(time.Duration(ms)*time.Millisecond))
	}
	if n, err := strconv.Atoi(os.Getenv("OCTOD_DEBUG_THROTTLE")); err == nil {
		opts = append(opts, builtin.WithThrottle(n))
	}
	return opts
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
