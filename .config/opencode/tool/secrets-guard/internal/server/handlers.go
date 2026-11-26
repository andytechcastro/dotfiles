// Package server is the driving adapter: HTTP/1.1 over a unix socket with
// strict JSON contracts. It owns no detection logic — everything funnels
// through engine.Engine — but it DOES own request policy: the reveal
// allowlist (SG-01) and per-connection rate limits (SG-02) are enforced
// here, in the daemon, because the client shim must never be trusted with
// either.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"secrets-guard/internal/engine"
	"secrets-guard/internal/store"
)

// MaxBodyBytes caps request bodies (413 beyond this).
const MaxBodyBytes = 8 << 20 // 8 MiB

// ErrAlreadyRunning signals a live daemon owns the socket.
var ErrAlreadyRunning = errors.New("already running")

// DenialAuditor receives reveal policy refusals. Satisfied by *audit.Writer.
type DenialAuditor interface {
	LogRevealDenied(session, tool, reason string)
}

// NewHandler builds the routed, panic-guarded HTTP handler. denier may be nil.
func NewHandler(eng *engine.Engine, st *store.Store, denier DenialAuditor, version string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, healthResponse{
			OK:      true,
			Version: version,
			Store:   st.Len(),
			Seeds:   eng.SeedCount(),
		})
	})
	mux.HandleFunc("POST /v1/redact", func(w http.ResponseWriter, r *http.Request) {
		var req redactRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		var budget engine.Budget
		if lim := limitsFrom(r.Context()); lim != nil {
			budget = registrationBudget{b: lim.registrations}
		}
		res, err := eng.Redact(req.Session, req.Texts, budget)
		if errors.Is(err, engine.ErrRateLimited) {
			writeError(w, http.StatusTooManyRequests, "rate_limited")
			return
		}
		if err != nil {
			log.Printf("redact: %v", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		dto := redactResponse{Texts: res.Texts, Findings: make([]findingDTO, 0, len(res.Findings))}
		for _, f := range res.Findings {
			dto.Findings = append(dto.Findings, findingDTO{Name: f.Name, Placeholder: f.Placeholder, Count: f.Count})
		}
		writeJSON(w, http.StatusOK, dto)
	})
	mux.HandleFunc("POST /v1/reveal", func(w http.ResponseWriter, r *http.Request) {
		var req revealRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		// Policy first: a denial must not burn rate budget, and must never
		// resolve a placeholder.
		if reason, denied := revealDenial(req.Tool); denied {
			if denier != nil {
				denier.LogRevealDenied(req.Session, req.Tool, reason)
			}
			writeError(w, http.StatusForbidden, "reveal_denied:"+reason)
			return
		}
		// Rate gate (SG-02): charged ONLY on hits — calls that actually
		// rehydrate at least one placeholder for this session. A miss
		// echoes the text back and is information-free, so it must not burn
		// the budget of benign tools; the oracle-valuable response (a real
		// rehydration) stays capped by the same bucket.
		if lim := limitsFrom(r.Context()); lim != nil && st.HasKnown(req.Session, req.Text) && !lim.reveals.allow(1) {
			writeError(w, http.StatusTooManyRequests, "rate_limited")
			return
		}
		res := eng.Reveal(req.Session, req.Tool, req.Text)
		writeJSON(w, http.StatusOK, revealResponse{Text: res.Text, Revealed: res.Revealed})
	})
	return recoverMW(mux)
}

type healthResponse struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
	Store   int    `json:"store"`
	// Seeds is the loaded literal-seed count (R7). Count only — never names,
	// never values. A daemon with Seeds==0 redacts nothing, and that used to be
	// invisible.
	Seeds int `json:"seeds"`
}

type redactRequest struct {
	Session string   `json:"session"`
	Texts   []string `json:"texts"`
}

type findingDTO struct {
	Name        string `json:"name"`
	Placeholder string `json:"placeholder"`
	Count       int    `json:"count"`
}

type redactResponse struct {
	Texts    []string     `json:"texts"`
	Findings []findingDTO `json:"findings"`
}

type revealRequest struct {
	Session string `json:"session"`
	Tool    string `json:"tool"`
	Text    string `json:"text"`
}

type revealResponse struct {
	Text     string   `json:"text"`
	Revealed []string `json:"revealed"`
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds 8MB")
			return false
		}
		writeError(w, http.StatusBadRequest, "malformed JSON body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write response: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "status": status, "error": msg})
}

func recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic recovered: %v", rec)
				writeError(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// Client returns an HTTP client that dials the daemon's unix socket.
func Client(socketPath string, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socketPath)
			},
		},
	}
}

// Health calls GET /v1/health and returns status plus raw body.
func Health(ctx context.Context, socketPath string) (int, []byte, error) {
	c := Client(socketPath, 5*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/v1/health", nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

// ensureSocket applies the single-instance contract: live socket → error
// sentinel; stale (unconnectable) socket → unlink ONLY when the recorded
// daemon is provably dead (SG-08); none → bind.
//
// The dial can fail against a still-booting (or momentarily overloaded)
// daemon while its socket file is perfectly healthy. Unlinking then would
// orphan the real daemon with an unremovable race window, so liveness of the
// PID file owner is checked via signal 0 before any removal.
func ensureSocket(path, pidPath string) error {
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if connectable(path) {
		return ErrAlreadyRunning
	}
	if pidAlive(pidPath) {
		log.Printf("socket %s unresponsive but recorded daemon is alive — refusing to unlink (slow start?)", path)
		return ErrAlreadyRunning
	}
	log.Printf("removing stale socket %s", path)
	return os.Remove(path)
}

func connectable(path string) bool {
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
