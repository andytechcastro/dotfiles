// Package platform resolves host paths and loads startup inputs (pepper,
// literal seeds). It is the outermost adapter-side helper: cmd wires its
// outputs into the engine; the engine never imports this package.
package platform

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"secrets-guard/internal/engine"
	"secrets-guard/internal/patterns"
)

// Paths are the daemon's filesystem coordinates, all anchored at a home dir.
type Paths struct {
	Socket string // guard.sock (0600)
	PID    string // guard.pid
	Pepper string // pepper key file (0600)
	Audit  string // audit.jsonl (0600)
}

// DefaultPaths builds the macOS XDG-style layout under home.
func DefaultPaths(home string) Paths {
	cache := filepath.Join(home, "Library", "Caches", "secrets-guard")
	return Paths{
		Socket: filepath.Join(cache, "guard.sock"),
		PID:    filepath.Join(cache, "guard.pid"),
		Pepper: filepath.Join(home, "Library", "Application Support", "secrets-guard", "pepper"),
		Audit:  filepath.Join(home, "Library", "Logs", "secrets-guard", "audit.jsonl"),
	}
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

// LoadSeeds collects literal secrets from process environ plus KEY=VALUE
// files (SECRETS_GUARD_FILES, colon-separated; default $HOME/.secrets_env).
// Name and value rules: name matches patterns.MatchesSecretName, value length
// >= patterns.MinSeedLen. Duplicate values keep their first registration.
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

	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			add(k, v)
		}
	}

	list := os.Getenv("SECRETS_GUARD_FILES")
	if list == "" { // unset or empty → default file
		list = filepath.Join(home, ".secrets_env")
	}
	for _, path := range strings.Split(list, ":") {
		if path == "" {
			continue
		}
		warnIfInsecureSeedFile(path)
		for _, kv := range parseKeyFile(path) {
			add(kv[0], kv[1])
		}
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
