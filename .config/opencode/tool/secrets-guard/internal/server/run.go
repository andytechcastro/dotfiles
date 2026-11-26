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

// maxSunPath is the usable sockaddr_un.sun_path budget on Linux (108 bytes
// including the NUL). Candidates longer than this fail bind with
// "invalid argument", so they are skipped with a log line instead of being
// fatal — the persistent fallback usually fits.
const maxSunPath = 107

// Config carries everything Run needs, wired at the composition root.
type Config struct {
	Eng        *engine.Engine
	Store      *store.Store
	Audit      *audit.Writer
	Version    string
	SocketPath string
	// SocketFallback is tried when SocketPath is over-long, unbindable, or its
	// directory cannot be created. Empty = no fallback. platform.DefaultPaths
	// decides the order; the shim re-reads the same environment.
	SocketFallback string
	PIDPath        string
}

// Run binds the unix socket, serves until ctx is cancelled, then shuts down
// gracefully: listener closed, socket unlinked, PID removed, audit flushed.
// Returns ErrAlreadyRunning when a live daemon owns the socket.
func Run(ctx context.Context, cfg Config) error {
	ln, bound, err := bindCandidates(cfg)
	if err != nil {
		return err
	}
	// cleanup() and the shutdown path must unlink the socket that was actually
	// bound, which may be the fallback rather than the primary.
	cfg.SocketPath = bound

	if err := os.Chmod(bound, 0o600); err != nil {
		ln.Close()
		os.Remove(bound)
		return fmt.Errorf("chmod socket: %w", err)
	}
	if err := writePID(cfg.PIDPath); err != nil {
		ln.Close()
		os.Remove(bound)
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
	log.Printf("serving on %s (pid %d)", bound, os.Getpid())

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

// bindCandidates tries primary then fallback, and aborts loudly when neither
// can be bound.
//
// R4 hardening, two parts:
//   - the socket directory is created 0700 AND chmod'd 0700 unconditionally
//     BEFORE bind. net.Listen creates the socket inode with 0777&~umask and
//     only afterwards did we chmod it to 0600, leaving a window in which
//     another user could connect; with a 0700 directory that user cannot
//     traverse into it, so the window is closed by construction rather than by
//     ordering luck (spike finding 8). The explicit chmod is what makes it
//     unconditional: MkdirAll alone masks the mode with umask.
//   - over-long candidates are skipped, not fatal, because a Linux bind on a
//     sun_path > 107 bytes fails with "invalid argument".
func bindCandidates(cfg Config) (net.Listener, string, error) {
	var tried []string
	for _, path := range []string{cfg.SocketPath, cfg.SocketFallback} {
		if path == "" {
			continue
		}
		if len(path) > maxSunPath {
			log.Printf("skipping socket %s: sun_path %d > %d", path, len(path), maxSunPath)
			tried = append(tried, path+" (too long)")
			continue
		}
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			log.Printf("socket dir %s: %v", dir, err)
			tried = append(tried, path+" (dir)")
			continue
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			lnErr := fmt.Errorf("chmod socket dir %s: %w", dir, err)
			tried = append(tried, path+" (chmod)")
			log.Printf("%v", lnErr)
			continue
		}
		if err := ensureSocket(path, cfg.PIDPath); err != nil {
			return nil, "", err
		}
		ln, err := net.Listen("unix", path)
		if err != nil {
			log.Printf("bind %s failed: %v", path, err)
			tried = append(tried, path+" (bind)")
			continue
		}
		if path != cfg.SocketPath && cfg.SocketPath != "" {
			log.Printf("bound fallback socket %s (primary %s unusable)", path, cfg.SocketPath)
		}
		return ln, path, nil
	}
	return nil, "", fmt.Errorf("cannot bind any unix socket (tried: %s) — set SECRETS_GUARD_SOCK to a path under %d bytes on a traversable directory",
		strings.Join(tried, ", "), maxSunPath)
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
