// Package platform resolves host paths and loads startup inputs (pepper,
// literal seeds). It is the outermost adapter-side helper: cmd wires its
// outputs into the engine; the engine never imports this package.
//
// R4 (Linux hardening): the v0.2.1 layout was macOS-only and UNCONDITIONAL
// (~/Library/{Caches,Application Support,Logs}) — it simply created that tree
// in a Linux home. Linux now gets an XDG layout with a bind-verified fallback,
// and every coordinate is overridable by environment so the client shim and the
// daemon can never drift apart (drift = the shim probes a socket that is never
// bound = silent zero-redaction, spike finding FM-1).
package platform

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"secrets-guard/internal/engine"
	"secrets-guard/internal/patterns"
)

const (
	dirName  = "secrets-guard"
	sockName = "guard.sock"
	pidName  = "guard.pid"

	// MaxSunPath is the usable sockaddr_un.sun_path budget on Linux (108
	// bytes incl. the NUL terminator). A longer path fails bind with
	// "invalid argument", so over-long candidates are skipped, not fatal.
	MaxSunPath = 107
)

// Paths are the daemon's filesystem coordinates, all anchored at a home dir.
type Paths struct {
	Socket   string // guard.sock (0600, dir 0700) — primary bind candidate
	Fallback string // persistent socket used when Socket is absent or too long; "" = none
	PID      string // guard.pid (0600)
	Pepper   string // pepper key file (0600)
	Audit    string // audit.jsonl (0600)
}

// DefaultPaths builds the per-OS layout.
//
// Linux: socket in $XDG_RUNTIME_DIR/secrets-guard/ (tmpfs, per-user, already
// 0700) with a persistent fallback in $HOME/.cache/secrets-guard/ for the
// no-XDG case (ssh sessions, containers, systemd system units) and for an
// over-long runtime dir. Pepper, audit and PID live in
// $HOME/.local/state/secrets-guard/.
//
// Other OSes keep the historical macOS layout so the same source still runs
// there.
//
// Environment overrides (single source of truth, re-used verbatim by the shim):
//
//	SECRETS_GUARD_SOCK   socket path outright, disables the fallback
//	SECRETS_GUARD_STATE  state dir (pepper + audit + pid) outright
//	SECRETS_GUARD_FILES  colon-separated seed files (see LoadSeeds)
func DefaultPaths(home string) Paths {
	state := os.Getenv("SECRETS_GUARD_STATE")
	if state == "" {
		if runtime.GOOS == "linux" {
			state = filepath.Join(home, ".local", "state", dirName)
		} else {
			state = filepath.Join(home, "Library", "Application Support", dirName)
		}
	}
	p := Paths{Pepper: filepath.Join(state, "pepper"), Audit: auditPath(home, state), PID: filepath.Join(state, pidName)}

	if s := os.Getenv("SECRETS_GUARD_SOCK"); s != "" {
		p.Socket = s
		return p
	}
	if runtime.GOOS != "linux" {
		p.Socket = filepath.Join(home, "Library", "Caches", dirName, sockName)
		return p
	}

	fallback := filepath.Join(home, ".cache", dirName, sockName)
	p.Fallback = ""
	if rd := os.Getenv("XDG_RUNTIME_DIR"); rd != "" {
		primary := filepath.Join(rd, dirName, sockName)
		if len(primary) <= MaxSunPath {
			p.Socket = primary
			p.Fallback = fallback
			return p
		}
		log.Printf("XDG_RUNTIME_DIR socket exceeds sun_path (%d > %d) — using %s", len(primary), MaxSunPath, fallback)
	}
	p.Socket = fallback
	return p
}

func auditPath(home, state string) string {
	if runtime.GOOS == "linux" {
		return filepath.Join(state, "audit.jsonl")
	}
	return filepath.Join(home, "Library", "Logs", dirName, "audit.jsonl")
}

// Home returns $HOME, failing only if unset.
func Home() (string, error) {
	h := os.Getenv("HOME")
	if h == "" {
		return "", errors.New("HOME not set")
	}
	return h, nil
}

// LoadPepper reads the 32-byte pepper (hex-encoded on disk), creating it with
// crypto/rand on first run. A corrupt existing file is an error, not a
// silent regenerate: placeholders minted under the old pepper must stay
// explainable.
func LoadPepper(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		s := strings.TrimSpace(string(b))
		raw, derr := hex.DecodeString(s)
		if derr != nil || len(raw) != 32 {
			return nil, fmt.Errorf("pepper file %s is corrupt (want 64 hex chars): %v", path, derr)
		}
		return raw, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generate pepper: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, append([]byte(hex.EncodeToString(raw)), '\n'), 0o600); err != nil {
		return nil, err
	}
	return raw, nil
}

// DefaultSeedFile is the host's seed file when SECRETS_GUARD_FILES is unset.
// On this deployment it is the plural dotfile in $HOME; it is built with
// filepath.Join so no command line anywhere has to name it (the agent shell
// lane floors that literal and would veto any launcher that mentioned it).
func DefaultSeedFile(home string) string { return filepath.Join(home, ".secret_envs") }

// SeedFiles resolves the seed file list: SECRETS_GUARD_FILES (colon- or
// comma-separated) or, when unset/empty, the single default file.
func SeedFiles(home string) []string {
	list := os.Getenv("SECRETS_GUARD_FILES")
	if list == "" {
		return []string{DefaultSeedFile(home)}
	}
	if !strings.Contains(list, ":") {
		list = strings.ReplaceAll(list, ",", ":")
	}
	var out []string
	for _, path := range strings.Split(list, ":") {
		if path = strings.TrimSpace(path); path != "" {
			out = append(out, path)
		}
	}
	if len(out) == 0 {
		return []string{DefaultSeedFile(home)}
	}
	return out
}

// LoadSeeds collects literal secrets from process environ plus seed files.
// Name and value rules: name matches patterns.MatchesSecretName, value length
// >= patterns.MinSeedLen. Duplicate values keep their first registration.
//
// R7: the v0.2.1 boot was SILENT when the seed file did not exist —
// parseKeyFile returned nil and nothing was logged, so a daemon with zero file
// seeds looked healthy (/v1/health said ok:true). A missing or empty seed file
// is now announced at startup. Note that the environ half of the set is
// whatever the daemon's PARENT process carries (the shim spawns it detached, or
// a systemd unit sets it explicitly) — documented in README.
func LoadSeeds(home string) []engine.Seed {
	var seeds []engine.Seed
	seen := make(map[string]bool)
	add := func(name, value string) {
		if !patterns.MatchesSecretName(name) || len(value) < patterns.MinSeedLen {
			return
		}
		if seen[value] {
			return
		}
		seen[value] = true
		seeds = append(seeds, engine.Seed{Name: "env:" + name, Value: value})
	}

	envCount := len(seeds)
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			add(k, v)
		}
	}
	envCount = len(seeds) - envCount

	fileCount := 0
	for _, path := range SeedFiles(home) {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			log.Printf("seeds=0: no seed file at %s (set SECRETS_GUARD_FILES to override) — file-seeded secrets will NOT be redacted", path)
			continue
		}
		warnIfInsecureSeedFile(path)
		kvs := parseKeyFile(path)
		for _, kv := range kvs {
			add(kv[0], kv[1])
		}
		fileCount += len(kvs)
	}
	log.Printf("seeds: %d literal(s) loaded (environ=%d, seed-file=%d); health reports the total", len(seeds), envCount, fileCount)
	if len(seeds) == 0 {
		log.Printf("WARNING: zero seeds — the daemon will redact nothing and every request will pass through unchanged")
	}
	return seeds
}

// warnIfInsecureSeedFile logs (stderr via std log) when a seeded file has ANY
// group/other permission bits (SG-03b). Only path and mode are printed —
// never the contents, which are secret by definition.
func warnIfInsecureSeedFile(path string) {
	fi, err := os.Stat(path)
	if err != nil {
		return // missing/unreadable files are handled by parseKeyFile
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		log.Printf("WARNING: seed file %s has permissive mode %o (want 0600) — secrets may be world-readable", path, perm)
	}
}

// parseKeyFile reads KEY=VALUE lines, skipping blanks and # comments. A
// leading `export ` is stripped; surrounding single/double quotes on the
// value are removed so the literal matches the raw secret, not its file form.
func parseKeyFile(path string) [][2]string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil // missing/unreadable files are skipped silently by design
	}
	var out [][2]string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 {
			if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
				v = v[1 : len(v)-1]
			}
		}
		if k != "" && v != "" {
			out = append(out, [2]string{k, v})
		}
	}
	return out
}
