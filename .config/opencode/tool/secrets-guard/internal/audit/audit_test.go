package audit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line not JSON: %q (%v)", line, err)
		}
		out = append(out, m)
	}
	return out
}

func TestWriterLinesAndPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "audit.jsonl")
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "sk-proj-SUPERSECRETVALUE0123456789"
	w.LogRedact("s1", []string{"env:X", "openai_key"}, 2)
	w.LogReveal("s2", "bash", []string{"__SG_aaaaaaaaaaaa__"})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// Idempotent close.
	if err := w.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("audit mode = %o, want 600", perm)
	}

	lines := readLines(t, path)
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want 2", len(lines))
	}
	r := lines[0]
	if r["type"] != "redact" {
		t.Fatalf("redact line type = %v", r["type"])
	}
	if r["session"] != "s1" || r["changed_texts"].(float64) != 2 {
		t.Fatalf("redact line = %v", r)
	}
	fin, ok := r["findings"].([]any)
	if !ok || len(fin) != 2 || fin[0] != "env:X" {
		t.Fatalf("findings = %v", r["findings"])
	}
	if _, has := r["tool"]; has {
		t.Fatal("redact line must not carry tool field")
	}

	v := lines[1]
	if v["type"] != "reveal" {
		t.Fatalf("reveal line type = %v", v["type"])
	}
	if v["session"] != "s2" || v["tool"] != "bash" || v["revealed"].(float64) != 1 {
		t.Fatalf("reveal line = %v", v)
	}
	ph, ok := v["placeholders"].([]any)
	if !ok || ph[0] != "__SG_aaaaaaaaaaaa__" {
		t.Fatalf("placeholders = %v", v["placeholders"])
	}
	if _, has := v["findings"]; has {
		t.Fatal("reveal line must not carry findings field")
	}

	// RFC3339 ts present on both lines.
	for _, l := range lines {
		ts, ok := l["ts"].(string)
		if !ok || ts == "" {
			t.Fatalf("missing ts: %v", l)
		}
	}

	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), secret) {
		t.Fatal("secret value leaked into audit log")
	}
}

// SG-01: policy refusals land as typed audit events with reason, metadata only.
func TestLogRevealDenied(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	w.LogRevealDenied("sess-9", "mcp__jira__get_issue", "mcp_denied")
	w.LogRevealDenied("sess-9", "", "tool_not_allowed")
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	lines := readLines(t, path)
	if len(lines) != 2 {
		t.Fatalf("lines = %d", len(lines))
	}
	l0 := lines[0]
	if l0["type"] != "reveal_denied" || l0["session"] != "sess-9" ||
		l0["tool"] != "mcp__jira__get_issue" || l0["reason"] != "mcp_denied" {
		t.Fatalf("denied line = %v", l0)
	}
	if lines[1]["reason"] != "tool_not_allowed" {
		t.Fatalf("second denied line = %v", lines[1])
	}
}

// SG-04: exceeding the size cap shifts generations (.1→.2…), the live file
// restarts empty, and the oldest generation falls off the end. With a 1-byte
// cap every write trips rotation, making generation bookkeeping exact.
func TestRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	w, err := OpenWithRotation(path, 1, 5)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		w.LogReveal(fmt.Sprintf("s%d", i), "bash", []string{"__SG_aaaaaaaaaaaa__"})
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	if live := readLines(t, path); len(live) != 0 {
		t.Fatalf("live file should be empty right after rotate, has %d lines", len(live))
	}
	// Newest first: .1 holds s29, .2 holds s28, …, .5 holds s25; s24 and
	// earlier are gone; no .6 may exist.
	for gen, wantSession := range map[string]string{
		".1": "s29", ".2": "s28", ".3": "s27", ".4": "s26", ".5": "s25",
	} {
		lines := readLines(t, path+gen)
		if len(lines) != 1 || lines[0]["session"] != wantSession {
			t.Fatalf("generation %s = %v, want single line session=%s", gen, lines, wantSession)
		}
		if fi, err := os.Stat(path + gen); err != nil {
			t.Fatal(err)
		} else if fi.Mode().Perm() != 0o600 {
			t.Fatalf("rotated mode = %o", fi.Mode().Perm())
		}
	}
	if _, err := os.Lstat(path + ".6"); !os.IsNotExist(err) {
		t.Fatalf("generation .6 exceeds the 5-generation cap: %v", err)
	}
}

// Reopen after restart must count existing bytes, not rotate from zero.
func TestRotationSizeResumesAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	w, err := OpenWithRotation(path, 1<<30, 5) // huge cap: no rotation
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		w.LogRedact("s", []string{"openai_key"}, 1)
	}
	w.Close()
	fi, _ := os.Stat(path)

	w2, err := OpenWithRotation(path, fi.Size()+1, 5)
	if err != nil {
		t.Fatal(err)
	}
	if w2.size != fi.Size() {
		t.Fatalf("resumed size = %d, want %d", w2.size, fi.Size())
	}
	w2.LogRedact("s", []string{"openai_key"}, 1) // tips over the cap
	w2.Close()
	if _, err := os.Lstat(path + ".1"); err != nil {
		t.Fatalf("expected rotation right after threshold crossed: %v", err)
	}
}
