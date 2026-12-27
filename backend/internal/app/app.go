// Package app wires backend services into JSON-RPC methods.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"octobucket/backend/internal/applock"
	"octobucket/backend/internal/applock/screensaver"
	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/config"
	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/encryption"
	"octobucket/backend/internal/jobs"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/oauth"
	"octobucket/backend/internal/objcopy"
	"octobucket/backend/internal/relay"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
	"octobucket/backend/internal/transfer"
)

// Config is how octod sets up the backend from its flags and environment.
type Config struct {
	ConfigDir string
	// Providers are the services connections can be made to.
	Providers *source.Registry
	Log       *slog.Logger
	// Redactor, if set, learns every secret the backend handles (Log should
	// write through it).
	Redactor *creds.Redactor
	// RclonePath overrides the rclone search ($OCTOD_RCLONE).
	RclonePath string
	// RcloneGuard is the octod executable rclone runs through where the
	// kernel cannot stop it with the backend (rclone.Binary.Guarded).
	RcloneGuard string
	// Keyring is "system" (Secret Service), or "memory" / "file:<path>" (tests;
	// both require Debug).
	Keyring string
	// Authenticator checks the user to unlock the application lock; with
	// Debug a test stand-in (debug.setUnlockResult) replaces it.
	Authenticator applock.Authenticator
	Debug         bool
	// Test knobs (honoured with Debug only).
	ProgressInterval     time.Duration
	TransferRateLimitBps int64
	CopyLimit            int64 // multipart copy threshold for promoteVersion and copies
	CopyDelay            time.Duration
}

// App holds the backend services and registers their RPC methods.
type App struct {
	srv       *rpc.Server
	log       *slog.Logger
	providers *source.Registry
	conns     *conn.Manager
	signIns   *oauth.Flows
	keys      *keys.Vault
	catalog   *catalog.Catalog
	checker   *encryption.Checker
	scanner   *encryption.Scanner
	storage   *storage.Opener
	transfers *transfer.Manager
	copies    *objcopy.Manager
	// copyTemp holds the objects copies between connections pass through.
	copyTemp  relay.Dir
	memory    *creds.Memory
	redactor  *creds.Redactor
	copyLimit int64
	jobs      *jobs.Manager
	rclone    string
	lock      *config.DirLock

	appLock     *applock.Lock
	screenWatch *screensaver.Watcher
	screenLock  applock.Availability
	debugAuth   *debugAuthenticator

	calls inFlight

	profilesMu sync.Mutex
	profiles   map[string][]source.Feature // connID/bucket → features of the bucket
}

// maxParallel is how many transfers, jobs and copies run at once.
const maxParallel = 3

// New creates the services and registers their methods on srv; the system
// methods are RegisterSystem's.
func New(srv *rpc.Server, cfg Config) (_ *App, err error) {
	if cfg.Providers == nil {
		return nil, errors.New("no providers")
	}
	a := &App{srv: srv, log: cfg.Log, providers: cfg.Providers}
	if a.log == nil {
		a.log = slog.New(slog.DiscardHandler)
	}
	// Each state file is read once and then rewritten whole: a second backend
	// on the same directory would erase what the other one saved.
	if a.lock, err = config.LockDir(cfg.ConfigDir); err != nil {
		return nil, fmt.Errorf("lock the config directory: %w", err)
	}
	defer func() {
		if err != nil {
			a.Close()
		}
	}()
	store, memory, err := openStore(cfg)
	if err != nil {
		return nil, err
	}
	a.memory = memory
	a.redactor = cfg.Redactor
	if a.redactor == nil {
		a.redactor = creds.NewRedactor()
	}
	store = creds.Tracked(store, a.redactor)
	a.signIns = oauth.NewFlows(cfg.Providers, oauth.WithRedactor(a.redactor))
	m, err := conn.Open(cfg.ConfigDir, store, cfg.Providers, conn.WithLogger(a.log), conn.WithGrants(a.signIns))
	if err != nil {
		return nil, fmt.Errorf("open connections: %w", err)
	}
	a.conns = m
	// The runtimes reach the connections; nothing asks for a runtime before.
	if err := cfg.Providers.Start(source.Env{Registry: cfg.Providers, Conns: m, Secrets: m}); err != nil {
		return nil, fmt.Errorf("start the storage runtimes: %w", err)
	}
	if a.keys, err = keys.Open(cfg.ConfigDir, store); err != nil {
		return nil, fmt.Errorf("open keys: %w", err)
	}
	if err := a.forgetRemovedDefaults(); err != nil {
		a.log.Warn("cannot drop the key defaults of removed connections", "err", err)
	}
	a.storage = storage.NewOpener(m, cfg.Providers)
	if a.catalog, err = catalog.Open(context.Background(), cfg.ConfigDir); err != nil {
		return nil, fmt.Errorf("open catalog: %w", err)
	}
	a.checker = encryption.NewChecker(a.catalog, a.keys, a.head)
	a.profiles = make(map[string][]source.Feature)
	notify := func(method string, params any) { _ = srv.Notify(method, params) }
	a.scanner = encryption.NewScanner(a.checker, a.listAll, notify)
	topts := []transfer.Option{transfer.WithConcurrency(maxParallel)}
	if cfg.Debug {
		topts = append(topts,
			transfer.WithProgressInterval(cfg.ProgressInterval),
			transfer.WithRateLimit(cfg.TransferRateLimitBps))
	}
	a.transfers = transfer.NewManager(notify, topts...)
	copts := []objcopy.Option{objcopy.WithConcurrency(maxParallel)}
	if cfg.Debug {
		copts = append(copts,
			objcopy.WithProgressInterval(cfg.ProgressInterval),
			objcopy.WithCopyDelay(cfg.CopyDelay))
	}
	a.copies = objcopy.NewManager(notify, copts...)
	a.rclone = cfg.RclonePath
	js := jobStore{objects: a.bucketObjects, needingKey: a.checker.NeedingKey}
	a.jobs, err = jobs.Open(cfg.ConfigDir, m, js, cfg.Providers,
		a.keys, notify, jobs.WithLogger(a.log), jobs.WithConcurrency(maxParallel),
		jobs.WithRclonePath(cfg.RclonePath), jobs.WithRcloneGuard(cfg.RcloneGuard),
		jobs.WithWritten(a.jobWrote))
	if err != nil {
		return nil, fmt.Errorf("open jobs: %w", err)
	}
	if cfg.Debug {
		a.copyLimit = cfg.CopyLimit
	}
	if err := a.openLock(cfg.ConfigDir, cfg.Authenticator, cfg.Debug); err != nil {
		return nil, fmt.Errorf("open the application lock: %w", err)
	}
	if err := a.register(cfg.Debug); err != nil {
		return nil, err
	}
	return a, nil
}

func openStore(cfg Config) (creds.Store, *creds.Memory, error) {
	switch {
	case cfg.Keyring == "" || cfg.Keyring == "system":
		return creds.Keyring{}, nil, nil
	case cfg.Keyring == "memory":
		if !cfg.Debug {
			return nil, nil, errors.New("memory keyring is only allowed with -debug-api")
		}
		memory := creds.NewMemory()
		return memory, memory, nil
	case strings.HasPrefix(cfg.Keyring, "file:"):
		if !cfg.Debug {
			return nil, nil, errors.New("file keyring is only allowed with -debug-api")
		}
		f, err := creds.NewFile(strings.TrimPrefix(cfg.Keyring, "file:"))
		if err != nil {
			return nil, nil, fmt.Errorf("open file keyring: %w", err)
		}
		return f, nil, nil
	default:
		return nil, nil, fmt.Errorf("unknown keyring %q", cfg.Keyring)
	}
}

// Close cancels transfers, jobs (their rclone processes), scans and copies
// at once and waits for their cleanup before exit.
func (a *App) Close() {
	a.closeLock()
	var parts []shutdowner
	if a.transfers != nil {
		parts = append(parts, a.transfers)
	}
	if a.jobs != nil {
		parts = append(parts, a.jobs)
	}
	if a.scanner != nil {
		parts = append(parts, a.scanner)
	}
	if a.copies != nil {
		parts = append(parts, a.copies)
	}
	shutdownAll(parts)
	if err := a.copyTemp.Close(); err != nil {
		a.log.Warn("cannot remove the temporary files of copies", "err", err)
	}
	if a.signIns != nil {
		a.signIns.Close()
	}
	if a.providers != nil {
		if err := a.providers.Close(); err != nil {
			a.log.Warn("cannot close the storage runtimes", "err", err)
		}
	}
	if a.catalog != nil {
		if err := a.catalog.Close(); err != nil {
			a.log.Warn("cannot close the catalog", "err", err)
		}
	}
	if a.lock != nil {
		if err := a.lock.Release(); err != nil {
			a.log.Warn("cannot unlock the config directory", "err", err)
		}
		a.lock = nil
	}
}

func (a *App) register(debug bool) error {
	a.registerConnections(debug)
	a.registerSignIn()
	a.registerKeys()
	a.registerEncryption()
	a.registerBuckets()
	a.registerObjects()
	a.registerVersions()
	a.registerSync(debug)
	a.registerTransfers()
	a.registerCopies()
	a.registerActivity()
	a.registerLock(debug)
	return registerKindMethods(a.srv, a.providers, a.conns, a)
}

// progressNotifier throttles operation.progress notifications.
func (a *App) progressNotifier(opID string) func(done, total int) {
	if opID == "" {
		return nil
	}
	var last time.Time
	return func(done, total int) {
		if time.Since(last) < 200*time.Millisecond && done < total {
			return
		}
		last = time.Now()
		_ = a.srv.Notify("operation.progress", opProgress{OpID: opID, Done: done, Total: total})
	}
}

// inObjects adapts a browser method: it gets the objects of the bucket of
// its params, or of the connection itself for a kind with paths (no bucket),
// open for the duration of the call.
func inObjects[P bucketScoped, R any](
	a *App, fn func(ctx context.Context, objs source.Objects, p P) (R, error),
) rpc.Handler {
	return rpc.Typed(func(ctx context.Context, p P) (R, error) {
		r := p.ref()
		objs, err := a.storage.Objects(ctx, r.ConnID, r.Bucket)
		if err != nil {
			var zero R
			return zero, err
		}
		defer objs.Close()
		return fn(ctx, objs, p)
	})
}

// bucketObjects opens the objects of a bucket for what works on buckets
// only (the encryption checks, jobs): a connection without buckets is
// refused as the bucket methods refuse it.
func (a *App) bucketObjects(ctx context.Context, connID, bucket string) (source.Objects, error) {
	b, err := a.storage.Buckets(ctx, connID)
	if err != nil {
		return nil, err
	}
	return b.Objects(ctx, bucket)
}

// customerKeys tells whether the provider of a connection has customer
// keys (sseC): only then do the browser methods choose a key and keep the
// catalog of what was read with one.
func (a *App) customerKeys(connID string) (bool, error) {
	return a.conns.Available(connID, source.FeatureSSEC)
}

// newItems wraps a list result; nil becomes [] (the UI expects an array).
func newItems[T any](list []T) items[T] {
	if list == nil {
		list = []T{}
	}
	return items[T]{Items: list}
}
