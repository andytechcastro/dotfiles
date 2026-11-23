package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"secrets-guard/internal/audit"
	"secrets-guard/internal/engine"
	"secrets-guard/internal/store"
)

// Config carries everything Run needs, wired at the composition root.
type Config struct {
	Eng        *engine.Engine
	Store      *store.Store
	Audit      *audit.Writer
	Version    string
	SocketPath string
	PIDPath    string
}

// Run binds the unix socket, serves until ctx is cancelled, then shuts down
// gracefully: listener closed, socket unlinked, PID removed, audit flushed.
// Returns ErrAlreadyRunning when a live daemon owns the socket.
func Run(ctx context.Context, cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(cfg.SocketPath), 0o700); err != nil {
		return fmt.Errorf("create socket dir: %w", err)
	}
	if err := ensureSocket(cfg.SocketPath, cfg.PIDPath); err != nil {
		return err
	}

	ln, err := net.Listen("unix", cfg.SocketPath)
	if err != nil {
		return fmt.Errorf("bind %s: %w", cfg.SocketPath, err)
	}
	if err := os.Chmod(cfg.SocketPath, 0o600); err != nil {
		ln.Close()
		return fmt.Errorf("chmod socket: %w", err)
	}
	if err := writePID(cfg.PIDPath); err != nil {
		ln.Close()
		os.Remove(cfg.SocketPath)
		return err
	}

	srv := &http.Server{
		Handler:           NewHandler(cfg.Eng, cfg.Store, denialAuditor(cfg.Audit), cfg.Version),
		ConnContext:       withConnLimits,
		ReadTimeout:       5 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
	}()
	log.Printf("serving on %s (pid %d)", cfg.SocketPath, os.Getpid())

	select {
	case <-ctx.Done():
	case err := <-serveErr:
		cleanup(cfg)
		return fmt.Errorf("serve: %w", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	ln.Close()
	cleanup(cfg)
	return nil
}

func cleanup(cfg Config) {
	if err := os.Remove(cfg.SocketPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("unlink socket: %v", err)
	}
	if err := os.Remove(cfg.PIDPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("remove pid: %v", err)
	}
	if cfg.Audit != nil {
		if err := cfg.Audit.Close(); err != nil {
			log.Printf("close audit: %v", err)
		}
	}
}

func writePID(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create pid dir: %w", err)
	}
	payload := strconv.Itoa(os.Getpid()) + "\n"
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		return fmt.Errorf("write pid: %w", err)
	}
	return os.Chmod(path, 0o600)
}

// denialAuditor avoids a non-nil interface wrapping a nil *audit.Writer.
func denialAuditor(w *audit.Writer) DenialAuditor {
	if w == nil {
		return nil
	}
	return w
}

// pidAlive reports whether the PID recorded in path refers to a live
// process (signal 0 probe). Missing/garbage pid files count as dead.
func pidAlive(pidPath string) bool {
	b, err := os.ReadFile(pidPath)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}
