// Package service owns Comms process lifecycle, SQLite ownership, and listeners.
package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/marcus/comms/internal/app"
	"github.com/marcus/comms/internal/domain"
	"github.com/marcus/comms/internal/httpapi"
	"github.com/marcus/comms/internal/store"
)

const shutdownTimeout = 10 * time.Second

type Config struct {
	DatabasePath string
	SocketPath   string
	Listen       string
	ReadPoolSize int
	WriterQueue  int
	LaunchMode   LaunchMode
	// AutoPurge is the automatic purge policy. The zero value is disabled;
	// `comms serve` fills it from the environment.
	AutoPurge app.AutoPurgePolicy
	// Log receives background maintenance reports. Nil means os.Stderr, which
	// a CLI-managed daemon redirects to server.log.
	Log io.Writer
}

func ResolveSocketPath(create bool) (string, error) {
	if explicit := os.Getenv("COMMS_SOCKET"); explicit != "" {
		if create {
			if err := os.MkdirAll(filepath.Dir(explicit), 0o700); err != nil {
				return "", err
			}
		}
		return explicit, nil
	}
	if runtimeDir := os.Getenv("XDG_RUNTIME_DIR"); runtimeDir != "" {
		dir := filepath.Join(runtimeDir, "comms")
		if create {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return "", err
			}
		}
		return filepath.Join(dir, "comms.sock"), nil
	}
	database, err := store.ResolveStatePath(create)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(database), "comms.sock"), nil
}

func Run(ctx context.Context, cfg Config) error {
	cfg, err := resolveConfig(cfg)
	if err != nil {
		return err
	}
	life, err := newController(cfg)
	if err != nil {
		return err
	}
	if err = refuseInstalledSupervisor(cfg); err != nil {
		return err
	}
	if cfg.LaunchMode != LaunchModeForeground {
		if err = rememberSupervision(cfg); err != nil {
			return err
		}
	}

	adapter, err := store.Open(ctx, store.Options{Path: cfg.DatabasePath, ReadConnections: cfg.ReadPoolSize, QueueDepth: cfg.WriterQueue})
	if err != nil {
		return err
	}
	defer func() { _ = adapter.Close() }()
	// Recheck after acquiring ownership: a supervisor may have declared intent
	// while an already-spawned auto child was opening the store.
	if cfg.LaunchMode != LaunchModeSupervised {
		if err = refuseInstalledSupervisor(cfg); err != nil {
			return err
		}
		if err = rememberSupervision(cfg); err != nil {
			return err
		}
	}

	application := app.NewService(adapter, domain.UTCClock{})
	// The recorder must drain before the store closes, so every return path
	// closes the application first.
	defer func() { _ = application.Close() }()
	if err = application.SetAutoPurgePolicy(cfg.AutoPurge); err != nil {
		return err
	}
	var handler http.Handler
	if cfg.Listen != "" {
		handler = httpapi.NewTCPHandler(application, life)
	} else {
		handler = httpapi.NewUnixHandler(application, life)
	}
	// Long-polling wait handlers block until their predicate, deadline, or
	// request context ends. Serving them from a server-lifetime context lets
	// shutdown cancel them instead of waiting out the shutdown budget while
	// the store closes underneath them.
	serving, stopServing := context.WithCancel(context.Background())
	defer stopServing()
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return serving },
	}
	listener, cleanup, err := listen(cfg)
	if err != nil {
		return err
	}
	defer func() {
		_ = application.Close()
		_ = adapter.Close()
		cleanup()
	}()

	// Deferred after the close above, so on every return path the purge loop
	// has stopped before the application and store close underneath it.
	stopAutoPurge := startAutoPurge(application, cfg)
	defer stopAutoPurge()

	life.ready.Store(true)
	serveResult := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveResult <- err
	}()
	select {
	case err := <-serveResult:
		return err
	case <-ctx.Done():
	case <-life.Done():
	}
	life.stopping.Store(true)
	stopAutoPurge()
	stopServing()
	shutdownContext, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	shutdownErr := server.Shutdown(shutdownContext)
	if shutdownErr != nil {
		_ = server.Close()
	}
	serveErr := <-serveResult
	return errors.Join(shutdownErr, serveErr)
}

// startAutoPurge runs the automatic purge for the life of the service: one
// pass right away, then one per interval. A failed pass is logged and retried
// at the next tick; it never stops the service. The returned stop function
// cancels an in-flight pass, waits for the loop to exit, and is idempotent.
func startAutoPurge(application *app.Service, cfg Config) func() {
	if !cfg.AutoPurge.Enabled() {
		return func() {}
	}
	logTo := cfg.Log
	if logTo == nil {
		logTo = os.Stderr
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(cfg.AutoPurge.Interval)
		defer ticker.Stop()
		for {
			run, purged, err := application.AutoPurge(ctx)
			switch {
			case ctx.Err() != nil:
				return
			case err != nil:
				_, _ = fmt.Fprintf(logTo, "comms: automatic purge failed: %s\n", app.PublicErrorMessage(err))
			case purged:
				_, _ = fmt.Fprintf(logTo, "comms: automatic purge removed %d expired messages\n", run.RemovedMessages)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}

func refuseInstalledSupervisor(cfg Config) error {
	if cfg.Listen != "" || cfg.LaunchMode == LaunchModeSupervised {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	installed, err := InstalledSupervisor(cfg.SocketPath, cfg.DatabasePath, home)
	if err != nil {
		return err
	}
	if !installed {
		return nil
	}
	if err = RememberSupervisor(cfg.SocketPath); err != nil {
		return err
	}
	return fmt.Errorf("%w: an installed supervisor owns this service; use brew services start/restart comms", app.ErrUnavailable)
}

func resolveConfig(cfg Config) (Config, error) {
	switch cfg.LaunchMode {
	case "":
		cfg.LaunchMode = LaunchModeForeground
	case LaunchModeAuto, LaunchModeForeground, LaunchModeSupervised:
	default:
		return cfg, fmt.Errorf("unknown launch mode %q", cfg.LaunchMode)
	}
	if cfg.DatabasePath == "" {
		path, err := store.ResolveStatePath(true)
		if err != nil {
			return cfg, err
		}
		cfg.DatabasePath = path
	}
	if cfg.Listen == "" && cfg.SocketPath == "" {
		path, err := ResolveSocketPath(true)
		if err != nil {
			return cfg, err
		}
		cfg.SocketPath = path
	}
	return cfg, nil
}

func listen(cfg Config) (net.Listener, func(), error) {
	if cfg.Listen != "" {
		host, _, err := net.SplitHostPort(cfg.Listen)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid listen address: %w", err)
		}
		if host == "" {
			host = "127.0.0.1"
			cfg.Listen = net.JoinHostPort(host, strings.TrimPrefix(cfg.Listen, ":"))
		}
		if host != "127.0.0.1" && host != "::1" && host != "localhost" {
			return nil, nil, fmt.Errorf("refusing non-loopback listen address %q", cfg.Listen)
		}
		listener, err := net.Listen("tcp", cfg.Listen)
		return listener, func() {}, err
	}
	path := cfg.SocketPath
	if path == "" {
		var err error
		path, err = ResolveSocketPath(true)
		if err != nil {
			return nil, nil, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, err
	}
	if _, err := os.Lstat(path); err == nil {
		connection, dialErr := net.DialTimeout("unix", path, 250*time.Millisecond)
		if dialErr == nil {
			_ = connection.Close()
			return nil, nil, fmt.Errorf("%w: another service is listening on %s", app.ErrUnavailable, path)
		}
		if err := os.Remove(path); err != nil {
			return nil, nil, fmt.Errorf("remove stale socket: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		_ = os.Remove(path)
		return nil, nil, err
	}
	return listener, func() { _ = listener.Close(); _ = os.Remove(path) }, nil
}
