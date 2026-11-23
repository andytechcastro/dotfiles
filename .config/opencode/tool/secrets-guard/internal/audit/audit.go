// Package audit writes the append-only JSONL trail. Lines carry timestamps,
// session/tool metadata, pattern names and placeholder tokens — never secret
// values. Writes are best-effort: a failure logs to stderr but must not fail
// the request path.
//
// The log rotates by size: once audit.jsonl exceeds MaxBytes, generations
// shift (.1→.2 … up to Generations), the current file becomes .1 and a fresh
// file starts. Rotation is checked inline on write — no fs watcher.
package audit

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// DefaultMaxBytes is the rotation threshold for the live log (10 MiB).
	DefaultMaxBytes = 10 << 20
	// DefaultGenerations is how many rotated files (.1 … .5) are kept.
	DefaultGenerations = 5
)

type redactLine struct {
	TS           string   `json:"ts"`
	Type         string   `json:"type"`
	Session      string   `json:"session"`
	Findings     []string `json:"findings"`
	ChangedTexts int      `json:"changed_texts"`
}

type revealLine struct {
	TS           string   `json:"ts"`
	Type         string   `json:"type"`
	Session      string   `json:"session"`
	Tool         string   `json:"tool"`
	Revealed     int      `json:"revealed"`
	Placeholders []string `json:"placeholders"`
}

type revealDeniedLine struct {
	TS      string `json:"ts"`
	Type    string `json:"type"`
	Session string `json:"session"`
	Tool    string `json:"tool"`
	Reason  string `json:"reason"`
}

// Writer appends JSON lines behind a mutex, buffered with per-line flush,
// rotating the underlying file by size.
type Writer struct {
	mu          sync.Mutex
	path        string
	f           *os.File
	bw          *bufio.Writer
	size        int64
	maxBytes    int64
	generations int
}

// Open creates the parent directory (0700) and the log (0600, append) with
// production rotation defaults.
func Open(path string) (*Writer, error) {
	return OpenWithRotation(path, DefaultMaxBytes, DefaultGenerations)
}

// OpenWithRotation is Open with explicit rotation knobs (tests + tuning).
func OpenWithRotation(path string, maxBytes int64, generations int) (*Writer, error) {
	if err := os.MkdirAll(dirOf(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		f.Close()
		return nil, err
	}
	var size int64
	if fi, err := f.Stat(); err == nil {
		size = fi.Size()
	}
	return &Writer{
		path:        path,
		f:           f,
		bw:          bufio.NewWriter(f),
		size:        size,
		maxBytes:    maxBytes,
		generations: generations,
	}, nil
}

// LogRedact implements engine.Auditor.
func (w *Writer) LogRedact(session string, names []string, changedTexts int) {
	if names == nil {
		names = []string{}
	}
	w.write(redactLine{
		TS:           stamp(),
		Type:         "redact",
		Session:      session,
		Findings:     names,
		ChangedTexts: changedTexts,
	})
}

// LogReveal implements engine.Auditor.
func (w *Writer) LogReveal(session, tool string, placeholders []string) {
	if placeholders == nil {
		placeholders = []string{}
	}
	w.write(revealLine{
		TS:           stamp(),
		Type:         "reveal",
		Session:      session,
		Tool:         tool,
		Revealed:     len(placeholders),
		Placeholders: placeholders,
	})
}

// LogRevealDenied records a daemon-side policy refusal (SG-01). Metadata
// only — never the request text.
func (w *Writer) LogRevealDenied(session, tool, reason string) {
	w.write(revealDeniedLine{
		TS:      stamp(),
		Type:    "reveal_denied",
		Session: session,
		Tool:    tool,
		Reason:  reason,
	})
}

func (w *Writer) write(v any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		// Audit must never break the request path.
		return
	}
	b = append(b, '\n')
	if _, err := w.bw.Write(b); err != nil {
		return
	}
	if err := w.bw.Flush(); err != nil {
		return
	}
	w.size += int64(len(b))
	if w.size > w.maxBytes {
		w.rotateLocked()
	}
}

// rotateLocked shifts rotated generations and starts a fresh live file.
// Caller holds w.mu.
func (w *Writer) rotateLocked() {
	_ = w.bw.Flush()
	_ = w.f.Close()
	for i := w.generations - 1; i >= 1; i-- {
		// Rename onto an existing generation replaces it (POSIX), so the
		// oldest generation falls off the end.
		if err := os.Rename(genPath(w.path, i), genPath(w.path, i+1)); err != nil && !os.IsNotExist(err) {
			log.Printf("audit rotate shift %s: %v", genPath(w.path, i), err)
		}
	}
	if err := os.Rename(w.path, genPath(w.path, 1)); err != nil {
		log.Printf("audit rotate rename live: %v", err)
	}
	f, err := os.OpenFile(w.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		log.Printf("audit reopen: %v", err)
		w.f = nil
		w.bw = bufio.NewWriter(nil)
		return
	}
	_ = os.Chmod(w.path, 0o600)
	w.f = f
	w.bw = bufio.NewWriter(f)
	w.size = 0
}

// Flush pushes buffered lines to disk.
func (w *Writer) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	return w.bw.Flush()
}

// Close flushes and releases the file. Idempotent.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.bw.Flush()
	if cerr := w.f.Close(); err == nil {
		err = cerr
	}
	w.f = nil
	return err
}

func stamp() string { return time.Now().UTC().Format(time.RFC3339) }

func genPath(path string, gen int) string { return fmt.Sprintf("%s.%d", path, gen) }

func dirOf(path string) string { return filepath.Dir(path) }
