# secrets-guard (`secrets-guardd`)

Resident secrets-redaction daemon for OpenCode. Redacts secrets from prompts
and tool output before they reach external LLM providers, and rehydrates them
on demand. An OpenCode TS shim plugin talks to this daemon over a unix socket;
**all logic AND all request policy (detection, placeholder minting, reveal
allowlisting, rate limiting, audit) live here** — the shim is a dumb pipe and
is never trusted for policy enforcement.

Stdlib-only Go (net, http, regexp/RE2, crypto/hmac, crypto/rand, encoding/json).
No third-party dependencies.

## Build

```bash
cd .config/opencode/tool/secrets-guard
go build -o ~/.local/bin/secrets-guardd ./cmd/secrets-guardd
```

Requires Go ≥ 1.22 (ServeMux method patterns). Developed on go1.27.1.

## Test

```bash
go test ./... -race
```

## Run

```bash
~/.local/bin/secrets-guardd serve     # foreground daemon
~/.local/bin/secrets-guardd health    # ping running daemon, print JSON, exit 0/1
~/.local/bin/secrets-guardd version   # 0.2.1
```

`serve` is idempotent single-instance: a live socket makes it print
`already running` and exit 0; a stale socket is unlinked and rebound **only
when the recorded daemon PID is provably dead** (see `ensureSocket`, SG-08) —
a slow-but-alive daemon keeps its socket file. Graceful shutdown on
SIGTERM/SIGINT unlinks the socket, removes the PID file, and flushes the
audit log.

## Filesystem

| Path | Mode | Purpose |
|---|---|---|
| Path | Mode | Purpose |
|---|---|---|
| `$XDG_RUNTIME_DIR/secrets-guard/guard.sock` (Linux) | 0600 (dir chmod **0700 before bind**) | HTTP/1.1 unix socket, primary |
| `$HOME/.cache/secrets-guard/guard.sock` | 0600 (dir 0700) | persistent socket used when XDG is absent, over `sun_path` (>107), or unbindable |
| `$HOME/.local/state/secrets-guard/guard.pid` | 0600 | PID of serving daemon |
| `$HOME/.local/state/secrets-guard/pepper` | 0600 | 32 random bytes, hex-encoded; auto-created on first run |
| `$HOME/.local/state/secrets-guard/audit.jsonl` | 0600 | append-only; pattern names + placeholders, **never secret values** |
| `$HOME/Library/{Caches,Application Support,Logs}/secrets-guard/…` | as above | **non-Linux (macOS) layout, unchanged** |

**Environment contract (single source of truth — the client shim MUST re-read these, never hardcode a path):**

| Var | Effect |
|---|---|
| `SECRETS_GUARD_SOCK` | socket path outright; disables the fallback |
| `SECRETS_GUARD_STATE` | state dir for pepper + audit + pid |
| `SECRETS_GUARD_FILES` | colon- **or** comma-separated seed files; unset/empty → the plural dotfile in `$HOME` (`DefaultSeedFile`) |
| `SECRETS_GUARD_MODE` | shim side only: `off` \| `open` (default) \| `strict` |

Seed provenance is deliberately observable now: startup logs `seeds: N literal(s) loaded (environ=…, seed-file=…)`, a missing seed file logs `seeds=0: no seed file at …`, and `GET /v1/health` returns `seeds` (count only, never values). **The `environ` half is whatever the daemon's PARENT process carries** — the shim spawns it detached, so a systemd unit must set `Environment=` explicitly if it owns the daemon; do not assume an interactive shell's exports are visible.

**Accepted residual (peer identity, not implemented by owner decision):** the daemon does not attest the connecting process (`SO_PEERCRED`), so `session` and `tool` are self-declared claims in the request body and the reveal allowlist is only as trustworthy as the socket's 0600/0700 file permissions. Any process running as the same uid can therefore ask for plaintext — and any such process can already read the seed file directly, which is why this is accepted rather than mitigated: the daemon's job is LLM-egress redaction, not local forensics.

| `…audit.jsonl.1 … .5` | 0600 | rotated generations (see Audit rotation) |

At startup every seeded file (`SECRETS_GUARD_FILES`, default
`$HOME/.secrets_env`) is checked; any group/other permission bit produces a
stderr warning naming **path and mode only** — never contents (SG-03b).

## Placeholders: session-salted tokens

Format (frozen contract, parsed by the TS shim): `__SG_` + 12 lowercase hex
chars + `__`. The token payload is

```
hex( HMAC-SHA256(pepper, session || 0x1f || value) [0:6] )
```

Session salting rationale (SG-02 + SG-07):

* **No cross-session reuse.** The store is keyed `(session, token) → value`;
  a placeholder minted in session A is inert in session B — it doesn't even
  hash to the same token. Stealing a placeholder from other sessions'
  transcript output reveals nothing.
* **The HMAC oracle stops being a cross-session oracle.** Anyone able to
  drive `/v1/redact` can already mint tokens for values in *their own*
  session for free; salting means their guesses can never land on another
  session's real placeholder.
* The `0x1f` separator makes the (session, value) concatenation
  unambiguous — `("ab","c")` and `("a","bc")` can't collide.
* Collisions inside one session keep the first value (reported as a
  `collision` finding), same as before.

Values live in memory only — a daemon restart drops the map and old
placeholders stop rehydrating (unknown tokens are always left untouched).

## Detection

1. **Literal pass** (exact substring match, longest-first so overlapping
   seeds claim the longer span): seeds are every env var whose name matches
   the **segment-anchored** secret regex — value length ≥ 16; reported as
   `env:<VARNAME>`. A term (optionally plural, D-2) must occupy a whole `_`-
   delimited segment (`ATLASSIAN_API_TOKEN` ✓, `DB_CREDENTIALS` ✓,
   `APIFY_LOG_LEVEL` ✗) or end the identifier as a camelCase suffix
   (`EncryptionKey` ✓, `dbTokens` ✓). Terms:
   `token(s), secret(s), key(s), password(s), passwd(s), api(s), cookie(s),
   credential(s), authorization(s), auth(s)`. Plus `KEY=VALUE` lines from the colon-separated
   file list in `SECRETS_GUARD_FILES` (unset/empty → `$HOME/.secrets_env`;
   missing files skipped; `#` comments and blank lines ignored; `export `
   prefix and surrounding quotes stripped; same name/length rules).
   Seeds are registered into the store **lazily per session** on first
   sighting, keeping tokens session-scoped.
2. **Regex pass** (separate compiled RE2 regexes, applied in order):
   `private_key_block`, `atlassian_token`, `github_token` (covers both
   `gh[pousr]_…` and `github_pat_…`), `aws_access_key`, `google_api_key`,
   `anthropic_key`, `openai_key`, `slack_token`, `jwt`, `bearer_token`
   (replaces only the credential, keeps the literal `Bearer `), and
   `generic_assignment` (replaces only the value group, keeps name +
   separator). `generic_assignment` names cover
   `password(s)|secret(s)|token(s)|api_key(s)|key(s)|cookie(s)|credential(s)|authorization(s)|auth`
   (SG-05, bare `key` added with D-3) — including JSON-style `"cookie": "…"`
   keys. Since D-3 the term may sit anywhere in an underscore/dash-separated
   identifier: an optional non-capturing prefix `(?:[A-Za-z0-9]+[_-])*`
   consumes leading segments, so `DB_PASSWORD=`, `GITHUB_TOKEN=`,
   `MY_SECRET=`, `AUTH_KEY=`, `OPENAI_API_KEY=` etc. are caught — RE2's `\b`
   treats `_` as a word char and could not otherwise start a match
   mid-identifier. Regex-detected values are stored too, so `/v1/reveal`
   can rehydrate them. Spans that already look like placeholder tokens are
   never re-wrapped — the check also sees **through a quote wrapping**
   (`token="sk-ant-…"` keeps `"<PH>"` intact so ONE reveal pass restores the
   original exactly; D-1).

**Why bare `session` is NOT a secret term (deliberate tradeoff):** session
ids and trace ids legitimately carry `SESSION` in their names everywhere
(OTLP / W3C trace headers, framework env vars like `SESSION_ID`, cache keys).
Seeding them would redact benign telemetry, break tools that round-trip
session ids, and blow up the false-positive blast radius. The credential
families that motivated the audit (`cookie`, `authorization`, `auth`,
`credential`) are covered instead; a secret *value* sitting in a
`*_SESSION=` assignment is still caught when the name side carries any of
the covered terms.

## API policy (enforced in the daemon, not the shim)

### Reveal allowlist (SG-01)

`/v1/reveal` is refused with **403** + audit event
`{"type":"reveal_denied","session","tool","reason"}` unless `tool` is one of:

```
bash, shell, edit, write, apply_patch, multiedit
```

* Any `mcp__*` tool is **hard-denied** (reason `mcp_denied`) — MCP servers
  cross trust boundaries; their outputs must never see plaintext.
* Unknown, absent, or case-mismatched tools are denied (`tool_not_allowed`).
* The client shim mirrors this list as a convenience fast-path; the daemon
  is the enforcement point.

### Per-connection rate limiting (SG-02)

One HTTP connection on a unix socket is one client, so buckets are keyed per
connection (`http.Server.ConnContext`), stdlib token buckets:

| Endpoint | Charged unit | Burst | Refill |
|---|---|---|---|
| `/v1/redact` | each **NEW** placeholder registration (re-redacting known values is free) | 512 | 20/s |
| `/v1/reveal` | each **HIT** — calls that rehydrate ≥1 known placeholder of the session; misses (information-free echoes) are free | 60 | 10/s |

**Redact burst 512 (v0.2.1, was 200):** the shim batches up to `CHUNK=500`
texts per redact call on one connection. If the burst sat below the chunk
size, a fresh connection's very first full chunk could 429 — and in the
shim's `open` mode a 429 redact passes the **whole chunk through
unredacted**. 512 > 500 guarantees a full chunk fits a fresh bucket, while
sustained registration floods still hit the 20/s ceiling.

**Budget exhaustion is always an honest 429:** a request that outgrows the
bucket fails as a whole (`{"ok":false,"error":"rate_limited"}` — no `texts`
payload, no silent partial-200). Conversely, a large batch with *nothing to
redact* never touches the registration budget and returns an honest 200
with `findings:[]` — the limiter counts **new registrations**, not texts.

Exceeding the bucket returns **429** `{"ok":false,"error":"rate_limited"}`
(plus `status`). Note the shim's failure modes under overload: in `open` mode
a 429 redact passes text through with a rate-limited warning (recover
`SECRETS_GUARD_MODE=strict` if you prefer fail-closed), and a 429 reveal
leaves placeholders in place — commands then see tokens, which fails safe
(no leak) but fails loudly. Sustained floods are the only realistic trigger;
legit traffic (≈16 seed mints + a handful of regex hits per session) never
notices. Policy denials run **before** the limiter, so probing refused
tools can't burn your budget, and reveal misses never charge it.

## Audit rotation (SG-04)

Inline size check on write (no fs watcher): when `audit.jsonl` exceeds
**10 MiB**, generations shift `.1→.2 … .4→.5` (oldest falls off), the live
file is renamed `.1`, and a fresh `audit.jsonl` starts. All files stay 0600.
On daemon restart the live file's existing size is honoured, so rotation
can't be evaded by restarts.

## API (HTTP/1.1 over the unix socket, bodies `application/json`)

- `GET /v1/health` → `{"ok":true,"version":"0.2.1","store":<int>}`
  (`store` = total registrations across all sessions)
- `POST /v1/redact` `{"session":"s","texts":["…","…"]}` →
  `{"texts":["…"],"findings":[{"name":"openai_key","placeholder":"__SG_…__","count":1}]}`
  — findings aggregated across all texts; may be `[]`, never `null`.
- `POST /v1/reveal` `{"session":"s","tool":"bash","text":"…__SG_…__…"}` →
  `{"text":"<restored>","revealed":["__SG_…__"]}` — unknown and
  foreign-session `__SG_…__` tokens left untouched. Successful reveals
  (and redacts, and denials) append audit lines.

Errors: `400` malformed JSON, `403` reveal policy denial, `405`/`404`
routing, `413` body > 8 MB, `429` rate_limited, `500` recovered panic.
Read timeouts 5 s.

Manual check without the shim:

```bash
python3 - <<'EOF'
import http.client, json, os, socket
SOCK = os.path.expanduser("~/Library/Caches/secrets-guard/guard.sock")
class C(http.client.HTTPConnection):
    def connect(self):
        s = socket.socket(socket.AF_UNIX); s.connect(SOCK); self.sock = s
c = C("unix")
c.request("POST", "/v1/redact", json.dumps({"session": "cli", "texts": ["AKIAIOSFODNN7EXAMPLE"]}),
          {"Content-Type": "application/json"})
print(c.getresponse().read().decode())
EOF
```

## Threat model

What the daemon defends against:

* **LLM providers / transcript storage** — plaintext never leaves; only
  placeholders appear in prompts, tool output, titles and compaction
  summaries.
* **Other sessions on this daemon** (SG-07) — session-salted tokens make
  placeholders inert outside their minting session.
* **Online HMAC guessing** (SG-02) — tokens are keyed with a 32-byte pepper
  that never leaves the daemon, and are session-scoped, so `/v1/redact` is
  never an oracle for *other* sessions' values. Per-conn rate limiting caps
  guess throughput.
* **A lying client shim** (SG-01) — reveal allowlisting + `mcp__*` denial
  are enforced daemon-side; declaring `tool:"bash"` in a JSON body is not a
  grant, it's a claim checked against the fixed table.
* **Audit unboundedness** (SG-04) — size-capped rotation, 5 generations.

Known, accepted residual risks (documented deliberately):

* **Same-uid attacker + pepper offline brute (SG-11).** Everything here is
  single-uid defence-in-depth, not a sandbox. A process running as *you* can
  read `pepper` (0600 only stops *other* users) and then brute-force
  captured `__SG_…__` tokens offline against candidate secrets (wordlists,
  values visible in your own env/repo). Salting doesn't stop it either —
  the attacker can mint their own session's tokens to test guesses. What it
  *does* stop is passive cross-session guessing without your pepper. A
  same-uid process can also simply read `~/.secrets_env`, your shell
  environ, or drive the socket with your own `tool:"bash"` claims. Against
  that adversary this daemon offers **nothing** — it is guardrails against
  egress to LLM providers and *cross*-session accidents, not a secrets
  vault. Multi-uid/sandboxed adversaries are out of scope.
* Values are in memory only — they never hit disk, but a debugger/swap
  attached to the daemon process can read them (same-uid again).
* Redaction is best-effort pattern matching; novel secret shapes can slip
  through until the detector table learns them.

## Layout (Clean Architecture)

```
cmd/secrets-guardd/   CLI (serve | health | version) — wiring only
internal/engine/      redact/reveal core (no net/http); Budget port for
                      registration throttling lives here
internal/patterns/    detection policy (RE2 table, segment-anchored seed names)
internal/store/       session-salted placeholder minting + per-session value maps
internal/audit/       JSONL writer + size rotation (driven adapter, best-effort)
internal/server/      unix-socket HTTP driven adapter: reveal policy, per-conn
                      token buckets, lifecycle
internal/platform/    paths, pepper bootstrap, seed loading + mode warnings
internal/version/     version constant
```

Layer rules verified by `hex_check.go`: `net/http` appears only in the
`server` adapter; engine/patterns/store/audit/platform stay transport-free.

## Shim compatibility notes (frozen contract)

* Placeholder wire shape unchanged: `__SG_<12 hex>__` (prefix gate parsing in
  the TS shim still works; only the payload *derivation* changed).
* `findings` is always an array, `revealed` always an array of names.
* Redact/reveal success bodies unchanged; `403`/`429` are additive error
  statuses alongside existing `400`/`413`/`404`/`405`/`500`.
* The shim sends the OpenCode session id for both redact and reveal, which
  is what makes session scoping round-trip correctly end to end.

## Changelog

### 0.2.1 (QA regression remediation)
* **D-3 (SEV-1)**: `generic_assignment` detection hole — RE2 `\b` treats `_`
  as a word char, so `\b(token|secret|…)\b` could never START mid-identifier:
  `DB_PASSWORD=`, `GITHUB_TOKEN=`, `MY_SECRET=`, `AUTH_KEY=`,
  `OPENAI_API_KEY=`, `SESSION_TOKEN=`, `access_token=` were live-probed
  UNREDACTED. Fixed with an optional non-capturing identifier prefix
  `(?:[A-Za-z0-9]+[_-])*` ahead of the term group (value group stays #2),
  plus bare `key(s)` in the term table so `X_KEY=` matches its seed-name
  twin. Benign names (`PATH=`, `HOME=`, `monkey=`) untouched — leading `\b`
  still anchors whole identifiers.
* **D-2 (SEV-3)**: seed `nameRE` lacked the optional plurals
  `generic_assignment` already had — `DB_CREDENTIALS=`, `AUTHORIZATIONS=`,
  `TOKENS=`, `dbTokens` unseeded. Aligned: `s?` on every term in both
  branches; the two gates are now plural-symmetric.
* **D-1 (SEV-2)**: quoted-placeholder re-wrap — for `token="sk-ant-…"` the
  named pass minted `PH` and the generic pass captured `"PH"` **with**
  quotes, registering a ghost store entry whose single reveal left the
  inner token unresolved (the shim does exactly one pass). The
  anti-recursion skip now sees through a matching quote pair:
  `"<PH>"` stays verbatim and ONE reveal restores the original
  byte-for-byte, quotes included. No value ever leaked in either state.
* **Batch honesty pinned by tests**: >burst new registrations in ONE
  redact → 429 with no `texts` payload (never a silent partial-200); a
  large clean batch → 200 `findings:[]`.
* **Redact registration burst 200→512**: above the shim's `CHUNK=500`, so a
  fresh connection's first full chunk always fits — in `open` mode a 429
  forwards the WHOLE chunk unredacted, so a sub-chunk burst was a leak
  amplifier. Sustained ceiling (20/s) unchanged.
* **Reveal charges only on HITS** (misses echo the text information-free —
  they no longer burn budget; the oracle-valuable response stays capped at
  60/10s per connection).

### 0.2.0 (security audit remediation)
* SG-01: daemon-side reveal allowlist + `mcp__*` hard-deny + 403 +
  `reveal_denied` audit events.
* SG-02/SG-07: session-salted placeholder derivation, per-session stores,
  per-connection token-bucket rate limits (redact registrations, reveals).
* SG-03b: startup warnings for permissive seed-file modes (path+mode only).
* SG-04: audit log size rotation (10 MiB × 5 generations).
* SG-05: cookie/credential/authorization/auth coverage in the seed name
  regex and `generic_assignment` (bare `session` deliberately excluded —
  see Detection).
* SG-08: `ensureSocket` refuses to unlink an unconnectable socket while the
  recorded daemon PID is alive.
* SG-10: seed names matched by whole identifier segments (APIFY_* noise fix).
* SG-11: threat model documented (this section).
