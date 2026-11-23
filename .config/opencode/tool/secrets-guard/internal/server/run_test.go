package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"secrets-guard/internal/audit"
	"secrets-guard/internal/engine"
	"secrets-guard/internal/patterns"
	"secrets-guard/internal/store"
)

// writeTestPID drops a pid file with an arbitrary value.
func writeTestPID(t *testing.T, path string, pid int) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// shortTempDir gives sockets room under macOS' 104-byte sun_path cap even
// with long per-test prefixes (see main_test.go for the base redirection).
func shortTempDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "x")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestEnsureSocket(t *testing.T) {
	t.Run("missing path binds clean", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "guard.sock")
		if err := ensureSocket(p, filepath.Join(dir, "guard.pid")); err != nil {
			t.Fatalf("ensureSocket = %v", err)
		}
	})

	t.Run("stale regular file unlinked (no pid file)", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "guard.sock")
		if err := os.WriteFile(p, []byte("junk"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := ensureSocket(p, filepath.Join(dir, "guard.pid")); err != nil {
			t.Fatalf("ensureSocket = %v", err)
		}
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale file survived: %v", err)
		}
		// Rebind must now succeed.
		ln, err := net.Listen("unix", p)
		if err != nil {
			t.Fatal(err)
		}
		ln.Close()
	})

	t.Run("live socket reports already running", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "guard.sock")
		ln, err := net.Listen("unix", p)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		if err := ensureSocket(p, filepath.Join(dir, "guard.pid")); !errors.Is(err, ErrAlreadyRunning) {
			t.Fatalf("ensureSocket = %v, want ErrAlreadyRunning", err)
		}
	})

	// SG-08: dial failed BUT the recorded daemon process is alive → the
	// socket is probably just slow to accept; the file must survive so the
	// live daemon keeps its address.
	t.Run("live pid refuses unlink", func(t *testing.T) {
		dir := shortTempDir(t)
		p := filepath.Join(dir, "s")
		pidPath := filepath.Join(dir, "p")
		// A non-socket file at the path ⇒ Lstat sees it, dial fails — the
		// exact predicate SG-08 guards (e.g. daemon mid-bind or overloaded).
		if err := os.WriteFile(p, []byte("pending"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeTestPID(t, pidPath, os.Getpid()) // self ⇒ alive
		if err := ensureSocket(p, pidPath); !errors.Is(err, ErrAlreadyRunning) {
			t.Fatalf("ensureSocket = %v, want ErrAlreadyRunning", err)
		}
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("socket unlinked despite live daemon pid: %v", err)
		}
	})

	// Dead owner (pid file points at a non-existent process) → stale unlink.
	t.Run("unresponsive socket with dead pid is unlinked", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "guard.sock")
		pidPath := filepath.Join(dir, "guard.pid")
		if err := os.WriteFile(p, []byte("junk"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeTestPID(t, pidPath, 4194304) // beyond macOS maxpid ⇒ ESRCH
		if err := ensureSocket(p, pidPath); err != nil {
			t.Fatalf("ensureSocket = %v", err)
		}
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("socket with dead owner survived")
		}
	})

	t.Run("garbage pid file treated as dead", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "guard.sock")
		pidPath := filepath.Join(dir, "guard.pid")
		if err := os.WriteFile(p, []byte("junk"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pidPath, []byte("not-a-pid"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := ensureSocket(p, pidPath); err != nil {
			t.Fatalf("ensureSocket = %v", err)
		}
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("socket survived garbage pid file")
		}
	})
}

// TestRunLifecycle exercises the full serve path: bind with modes, PID file,
// live health check, stale takeover rejection, graceful shutdown with socket
// unlink and audit flush.
func TestRunLifecycle(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "guard.sock")
	pidPath := filepath.Join(dir, "guard.pid")
	auditPath := filepath.Join(dir, "logs", "audit.jsonl")

	aw, err := audit.Open(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	st := store.New([]byte("pepper"))
	eng := engine.New(st, nil, patterns.Detectors, aw)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			Eng: eng, Store: st, Audit: aw, Version: "test",
			SocketPath: sock, PIDPath: pidPath,
		})
	}()

	// Wait for bind.
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Lstat(sock); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("socket never appeared")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if fi, err := os.Stat(sock); err != nil {
		t.Fatal(err)
	} else if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket mode = %o, want 600", perm)
	}
	pidRaw, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	if pid, err := strconv.Atoi(strings.TrimSpace(string(pidRaw))); err != nil || pid != os.Getpid() {
		t.Fatalf("pid file = %q (self %d)", pidRaw, os.Getpid())
	}

	// Real request through the socket.
	status, body, err := Health(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	if status != 200 || !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("health: %d %s", status, body)
	}

	// Second instance must refuse to bind.
	if err := ensureSocket(sock, pidPath); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second instance: %v", err)
	}

	// Redact over HTTP so the audit trail gets a line.
	c := Client(sock, 5*time.Second)
	reqBody, _ := json.Marshal(map[string]any{"session": "lc", "texts": []string{"aws AKIAIOSFODNN7EXAMPLE"}})
	resp, err := c.Post("http://unix/v1/redact", "application/json", strings.NewReader(string(reqBody)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit after cancel")
	}

	if _, err := os.Lstat(sock); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("socket not unlinked on shutdown")
	}
	if _, err := os.Lstat(pidPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("pid file not removed on shutdown")
	}
	raw, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"session":"lc"`) {
		t.Fatalf("audit line missing: %s", raw)
	}
	if strings.Contains(string(raw), "AKIAIOSFODNN7EXAMPLE") {
		t.Fatal("secret value leaked into audit")
	}
}
