# Subagent Permission Rules — REFERENCE ONLY, NOT DRY (corrected 2026-11-23)

> **This file is documentation. It enforces nothing and no template includes it.**
> The old title claimed "DRY — included by all technical sub-agents": **FALSE**, measured 2026-11-23 —
> `rg --files -g` / `rg '{file:'` over `builder/templates/agent/*.md` shows **zero** `{file:…_subagent_permissions}`
> includes. **Correction 2026-11-23 (ADR 0014 kill-test era):** the older claim that frontmatter
> `permissions:` "does not support `{file:}` includes at all" was FALSE as a mechanism statement — the
> builder splices `{file:}` into frontmatter verbatim (proved in the fragment era:
> `templates/permissions/technical.yaml` round-tripped BYTE-EXACT ×15 into the compiled artifacts).
> The includes are absent because the owner **chose inline ×7** (ADR 0014), retiring the fragment,
> `preflightPermissions` and `TestPermissions`.
> The deny-set is therefore **repeated literally in the 7 technical templates**
> (`PE`, `go_architect`, `python_architect`, `frontend_architect`, `qa_architect`, `security_architect`,
> `doc_architect`) — B4 verified the 7 blocks byte-identical (`diff` = IDENTICAL ×6) and re-applied every
> change **7×** (`docs/evidence/floors-b4-frontmatter.md` §0, §B4b "una juego de filas para las 7").
> **A maintainer who edits this file changes ZERO behaviour.** Correct the law in the 7 templates, then here.

## Engine law (v2.3.0 items measured 2026-11-16; items 6–7 re-measured 2026-11-23)

1. **No matching rule → ALLOW.** There is NO default ask; a headless agent never deadlocks waiting for
   approval. Old claim "global array replaces base → ask" is FALSE and retired.
2. `permissions:` is an ORDERED LIST, **last-match-wins**, inline-flow entries:
   `- { action: shell, resource: "curl*", effect: deny }`. No catch-all allow is needed — the base already
   allows everything the denies don't carve out. **Order trap (proved in this tree):** every deny must sit
   BEFORE any `"*": "deny"`-style catch-all reorganization, and **no allow may follow a deny you mean to be
   final** — with last-match-wins a later allow re-opens exactly the hole the deny closed. B4b: "sin regla
   `allow` compensatoria", because a narrow allow under `*`-crosses-`/` + `..` traversal re-opens the deny.
3. **Docs action names + MCP namespace lane**: `shell`, `subagent`, `webfetch`, `websearch`, `read`, `edit`. The
   `bash:`/`task:` twins are **dead code** (proved at runtime) and have been removed from every template.
   MCP server-name actions (`gcp*`, `google_drive*`, `playwright*`) ARE accepted in frontmatter and by owner
   ruling D-CORTE 2026-11-23 they cut the three egress-capable servers from the 7 technical leaves — the
   catalog-filter EFFECT is documented doctrine from the 2026-11-16 measurements but this machine has only
   **self-report-grade** evidence for namespaces (2026-11-23 kill-test was model-reported, not invocation-
   proved; needs daemon restart + tool-call attempt).
4. A deny is HARD and silent: `shell`-deny produces `Permission denied: shell`, zero prompts, exit without
   execution.
5. Denying `subagent`/`webfetch`/`websearch` also **filters the model tool catalog** — the model literally
   does not see the tool. Stronger than runtime blocking.
6. **Matcher semantics — MEASURED TABLE (replaces the retired "anchored at the path END" sentence, refuted
   as a general law by `docs/evidence/floors-b1-killgate.log` §P2–P6).** All comparisons are case-sensitive
   against the **raw text passed to the tool**: no `~`/`$HOME` expansion, no `realpath`; `*` crosses `/`;
   dots are not special; a bare token with no preceding `/` does not match (`read:*/zzanchor` vs
   `path="zzanchor"` → "File not found", NOT a veto — B1 C3).

   | Lane | What the matcher actually sees | Proof | Consequence |
   |---|---|---|---|
   | `read:` / `edit:` floors | the **passed** path, **END-anchored** by pattern | A3–A5 blocked at 3 depths; A9 relative `canaries/zzanchor` blocked; **A10 mid-path token NOT blocked; A11 child of X NOT blocked; A6 `X.local` NOT blocked; A7 `.X` NOT blocked** | one pattern ≠ coverage: the trio `*/X` + `*/X/*` + `*/X.*` is required (P4) and still misses cwd-relative access |
   | `shell:` floors | **substring of the raw command text** | B7 `echo zzshelltoken done` vetoed; B8 control clean | veta por **mención**, no por ejecución |
   | `grep:` / `glob:` floors | **only `pattern`, NEVER `path`** | P2: `grep(pattern=neutral, path="…/zzgpath")` with floor `grep:*zzgpath*` → **completed**; token moved into `pattern` → vetoed. Same for `glob` | a path floor for search tools is **decorative** — do not write one. **The fix is the `external_directory:` lane, not a better `grep:` pattern** (B11/B13) |
| `external_directory:` floors | the **`path` argument** of grep/glob/read (and the resolved cwd for shell) — and it is evaluated **ONLY outside the project root** | B11 `EXTDIR-CLOSES-GAP`: floor `external_directory:*/zzA/*` blocked the path-bearing search; `*/zzA` and `*/zzA.*` provably do not match that string (trio reproduced at this layer). B13: zero false positives on repo work | **this is how search-by-path is protected at config layer, no plugin.** Residual: inside the project root the lane is not evaluated at all, and shell file arguments are invisible to it |
   | symlink / `cd` + relative | resolved paths are invisible to every lane | P6: `read` through `linkpass` → completed. C1: `cd canaries && cat zzanchor` → completed, **returned the floored content**. B9b: `cat can1/lnk2` → guarded content reached the model; `permission.evaluate` gets **no `cwd`** (`cwd=None`) | not closable at config layer; needs `realpath` + cwd in a plugin |

   **🔑 OPERATIVE GOLDEN RULE FOR AGENTS: a protected literal anywhere in your command text kills the WHOLE
   call — even when the target is innocuous.** `cmd1; echo ok; cmd2` executes **nothing** if any of the
   three segments mentions a vetoed token (B4 §3: 6/6 chained probes returned `Blocked by configuration
   policy`; `docs/evidence/floors-b1-killgate.log` "FRICCIÓN MEDIDA": a command merely *citing* the
   generated-config path, and a `python3 - <<PY` containing `os.environ`, were both vetoed with zero effect
   on disk). That is why probes are **materialized with the `write` tool** and shell only runs the script —
   the file's content never crosses the matcher, and tool **output is never scrubbed** (B4 §4).
7. **Floors**: `experimental.policies` entries `tool.use "<action>:<glob>"` evaluate BEFORE any agent rule
   and emit `Blocked by configuration policy`. Floors cannot express allow-lifts — the `.env` family
   therefore also blocks `.env.example`-shaped reads (accepted cost, defense-in-depth). Attribution is
   **zero**: every veto is that same string, no resource/pattern/action named, and it is absent from
   `--log-level debug` output (B1 §P7). MCP calls may bypass hooks (`plugins/squeez.js:21-22`) — accepted
   control-config. **`experimental.policies` does NOT hot-reload in the live daemon** (B9b Q5b: no hot
   reload; `agent/*.md` do) — after a template change, the config lane reaches the daemon only via rebuild
   + owner-side restart. Config-layer floors are **signalling/telemetry**; resolved-path hermeticity needs
   `realpath` + `cwd`, which lives in the parked `docs/parked/floors.ts`, not in production (ADR 0013).

## Technical sub-agents (PE + 6 architects) — deny-only inline frontmatter

Duplicated literally across the 7 templates (see header). Current shape after B4/B4b — **substring form**,
i.e. veto by mention:

- Destructive: `*rm -rf /*`, `*rm -r -f /*`, `*rm -fr /*`, `*mkfs*`, `*wipefs*`, `*shred*`, `*dd *of=*`,
  `*sudo *`, `*chmod -R 777*`. (`dd` narrowed to `of=*` and `chmod` widened per B4b verdict; `*sudo*`
  deliberately NOT used — it would veto `rg sudo docs/`.)
- Git write-only denies (`git status|diff|log` READ is allowed): `*git add*`, `*git commit*`, `*git push*`,
  `*git pull*`, `*git merge*`, `*git rebase*`, `*git reset*`, `*git checkout*`, `*git stash*`,
  `*git cherry-pick*`.
- Unchanged, still start-anchored (evade by chain — B4 §6 P4): `ln*~/.ssh*`, `ln*~/.gnupg*`, `curl*`,
  `wget*`, `nc*`, `security*`, `sysctl*`.
- Leaf hardening: `subagent * deny`, `webfetch * deny`, `websearch * deny` — each stands alone with **no
  allow behind it**.
- Commander keeps only the destructive denies (it needs git push, curl, subagent spawning).
- Documented residual, **not closed by design** (Commander verdict, B4b): `bash /tmp/g.sh` with the
  git-write inside (P1), `git -C <repo> push` / `git --git-dir=… push` (P3), `sudo;` / `sudo<tab>` (R3).
  Text patterns cannot chase flag forms — that layer is telemetry, not access control.

## Personal agents (7) — remote models, shell sealed at source

- `- { action: shell, resource: "*", effect: deny }` **FIRST** = the load-bearing rule (2026-10-27
  hardening): closes secret-exfil-by-shell against a remote provider. Proved hard-deny, no prompt.
- `subagent * deny`. No edit/read rules at all: base allow covers `~/notas/<agent>/` (writes work —
  measured). Notes-dir discipline is DOCTRINAL, not enforced by frontmatter.
- SEALED group (`finanzas`, `organiza`, `habitos`, `life`): + `webfetch * deny`, `websearch * deny`.
  WEB-OPEN group (`barista`, `coach`, `chef`): deliberately no web denies (explicit user decision
  2026-10-27). **Any NEW personal agent defaults SEALED**; opening web requires a recorded user decision.

## Secret floors (`experimental.policies` template — apply to EVERY agent including Commander)

**Counts are DERIVED, never quoted from this file.** Operative docs do not carry counters that decay
inside the same phase (ADR 0013, design rule). To get the current truth (template is the source of truth,
the generated `opencode.json` is floored and must not be read):

```bash
python3 -c "
import json,collections
p=json.load(open('.config/opencode/builder/templates/config/config.json'))['experimental']['policies']
print('policies', len(p))
print(collections.Counter(x['resource'].split(':')[0] for x in p if x['action']=='tool.use'))
print('provider.use', sum(1 for x in p if x['action']=='provider.use'))"
```

Last recorded (2026-11-23, sha256 `52686e9675baf4aac903cf5fea0dcbdcd4bf31819ca9a0e55add9b06c7d79cde`,
239 lines): **114 policies = 110 `tool.use`** (read 36 · edit 36 · shell 7 · `external_directory` 31 ·
grep 0 · glob 0, **0 markers**) **+ 4 `provider.use`**. Historic figures — "27 live floors",
"44 `tool.use`", "70 `tool.use` / 24 shell / 14 markers" — are all **obsolete**; do not quote them.

Coverage set after B2/B2b/B2c + B13 + M-A: `.ssh` / `.env` (family) / `.secret_envs` / `.netrc` /
`.config/gh/hosts.yml` / `auth.json` / `mcp-auth.json` / `account.json` / `claude-account-source` /
`antigravity-oauth-token` / `opencode.db` / `cli-proxy-api` /
`.config/opencode/opencode.json{,c}` / `/proc/*/environ`, plus the session stores
(`~/.local/share/opencode/log*`, `…/storage*`, `~/.engram/engram.db*`) in all three path lanes.
Deliberately **NOT** floored: `…/tool-output*` — it is the backing store for retrieval of squeez/DCP
elided output, and flooring it breaks context recovery (M-A, `floors-m1-stores.md`). There is also no
`shell:` lane for the stores: `engram`, `sqlite3` and diagnostics run through shell (accepted cost).
Shapes are the anchored trio (`*/X` + `*/X/*` + `*/X.*`) wherever children matter; `grep`/`glob` floors
stay **0** because the matcher never reads their `path` — the `external_directory` lane replaces them (B11).

**Shell lane = exactly 7 tripwires** (SHELL7): `*/.ssh/*` · `*/.secret_envs*` ·
`*/.config/gh/hosts.yml*` · `*/opencode.db*` · `*/.config/opencode/opencode.json*` · `*/proc/*/environ*` ·
`*printenv*`. The 14 `shell:*squeez wrap*…` markers are **retired**: `--no-squeez` made them inert
(ADR 0010 CORRECTIONS) and the substring frontmatter denies now carry the git lane — and a frontmatter
deny at least names the action (`Permission denied: shell`) instead of the floors' anonymous
`Blocked by configuration policy`.

## Audit fingerprints

- `Permission denied: <action>` → frontmatter/policies-array layer.
- `Blocked by configuration policy` → `tool.use` floors layer. **No attribution beyond this string** (B1 P7).
- `session.permission` stays NULL even under active denies — audit from tool-parts `permission.rejected`
  events, never that column.
- A `permission.evaluate` plugin veto reaches the model as its **own** `message`, with `"content":[]`
  proving the tool never ran, and the turn continues (B9b: mutate `e.effect`/`e.message` in place, no throw).
