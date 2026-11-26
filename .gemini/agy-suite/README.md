# .gemini/agy-suite/ — agy port of the OpenCode roster (source of truth)

opencode → Antigravity CLI (`/usr/bin/agy`) port. Named `.gemini/agy-suite/` (not
`.gemini/antigravity/`) to avoid colliding with Antigravity IDE's reserved `~/.gemini/antigravity/`
runtime directory. Ships two agy **plugins** + global rules (`../GEMINI.md` → `~/.gemini/GEMINI.md`,
mode `600`, hash-checked by `verify.sh` with sandbox-ro `WARN`). Installs land in
`~/.gemini/config/plugins/` and `~/.gemini/config/agents/` (discovery roots confirmed live).
`.gitignore` enforces a strict `.gemini/*` whitelist (tracks only `.gemini/GEMINI.md` and
`.gemini/agy-suite/`, re-ignoring `dist/`, `dist.stage/`, `dotagents/`, plus external stores
`.config/antigravity/`, `.antigravity-cli/`, `.agy-audit/`, `**/plugin-secrets.json`,
`**/credential-user-scope`, `__pycache__/`). GitOps direction: edit here, never in `~/.gemini`.

| Plugin | Source tree | Content |
|---|---|---|
| `opencode-suite` | `suite/opencode-suite/` | technical roster (commander, PE, architects) |
| `opencode-personal` | `personal/opencode-personal/` | personal agents (finanzas, life, coach, chef, barista, habitos, organiza) |

## Workflow

```bash
./build.sh            # sources -> dist/ (+ flatten + size guards + dist/manifest.sha256). Fail-closed.
DRY_RUN=1 ./sync.sh   # rsync -n: shows the plan, writes NOTHING. Always dry-run first.
./sync.sh             # live install into ~/.gemini/config/plugins/ (F6+; nothing under ~/.gemini until then)
./verify.sh           # read-only: manifest drift (dist + installed), plugin.json parse, layout. Warnings OK pre-F4/F5.
./sync-pi.sh          # Pi (homesrv) pipeline: preflight + backup + rsync fuentes + build REMOTO + ag arm64
./sync-pi.sh --dry-run  # 7 pasos sin escribir nada (pasos 1-2 reales, rsync -n, show-plan 3/5/6)
./sync-pi.sh --check    # solo verify remoto + certificación por versión → exit 0 / 3 / verify-rc
```

Enable/disable is **agy-side** and never automated by `sync.sh`: state lives in
`~/.gemini/config/config.json` → `plugins.<dirname>.enabled`, written by `agy plugin install`
or the customizations UI (deep-links:
`customization://opencode-suite` · `customization://opencode-personal` — formato
SKILL.md §Step 4; verificación viva del toggle queda para el F0 re-run). `config.json`/global `mcp_config.json` are hard-refused in dist (see GUARD in `sync.sh`).

### Sync a homesrv (Pi — `sync-pi.sh`)

Pipeline de 7 pasos que replica el port en la Pi: preflight local (ssh BatchMode + validación
SEC-07 del HOME remoto) → preflight de deps/espacio → backup `tar.gz`+sha256 en
`~/backups/agy-sync/` (root exclusivo, nunca `~/backups/oc-sync`; prune keep=5) → `rsync -az
--delete --delete-excluded` de las **fuentes** al **layout espejo** `~/agy/GEMINI.md` +
`~/agy/agy-suite/` (obligatorio: el `sync.sh` remoto resuelve `../GEMINI.md`; roto el espejo,
cada arranque de `ag` muere) → `build.sh && sync.sh && verify.sh` **en la Pi** bajo `bash -lc`
(build.sh hornea rutas `$HOME` absolutas: el `dist/` de laptop no es input remoto legítimo) →
cross-compile local `linux/arm64` del binario `ag`, deploy tmp+mv (evita ETXTBSY) a
`~/agy/agy-suite/bin/ag/ag` + symlink `~/.local/bin/ag` (WARN y skip si existe apuntando a otra
parte) → resumen con línea de certificación.

- **Exit 3 = UNCERTIFIED**: sync y verify OK pero `agy --version` de la Pi ∉ tabla re-test
  (p. ej. 1.5.13). El PASS del `verify.sh` remoto dice «confirmed active on agy 1.5.17» — es
  texto hardcodeado, **no** certificación en la Pi. No se propaga como PASS.
- **Certificar de verdad**: correr `./probe.sh` interactivo en la Pi (requiere login del owner,
  F0 K3) y añadir la fila a la tabla de arriba; hasta entonces, operar con WARN.
- **Rollback manual** (misma postura que `oc --sync`: sin auto-rollback): desde
  `~/backups/agy-sync/agy-sync-<ts>.tar.gz` → `tar -tzf` + sidecar `.sha256` para verificar, y
  extraer con `tar -C "$HOME" -xzf` sobre `~/.gemini`.
- **`ag --sync`** (flag en `bin/ag/main.go`): delega en este script tras localizar la suite,
  bajo su propio `flock` (`sync-pi.lock`); passthrough de `--dry-run`/`--check`, fail-closed.
  Flags parciales (`--agents-only`) rechazados: el build del suite es monolítico.

## Drift model

`dist/` is disposable (gitignored; rebuild via `./build.sh`). `dist/manifest.sha256` hashes every
synced file; `./verify.sh` checks dist against the manifest and the installed trees against the
same manifest. The installed plugin dirs must only ever be a copy — hand-edits there = drift = FAIL.

## Re-test gate after `yay` upgrades

F0 hypothesis: the v1.5.12 update wiped agy auth; same class of update can break hooks/discovery.
After any OS/`yay` upgrade touching agy:
1. `agy --version` vs the last verified row below;
2. `./verify.sh`;
3. `./probe.sh` (needs the owner's interactive login; F0 K3).
Frozen sync until 1–3 pass.

| agy version | verified | evidence |
|---|---|---|
| 1.5.12 | doc/static + live-kit (2026-11-20) | `../../docs/evidence/agy-probes.md` |
| 1.5.17 | live (2026-11-26, `agy-opt-20261126`) | SessionStart + PreToolUse + PostToolUse active |

## Uninstall

`agy plugin uninstall/remove <name>` (exact verb confirmed at F6), or manual floor:

```bash
rm -rf ~/.gemini/config/plugins/opencode-suite ~/.gemini/config/plugins/opencode-personal
```

Then clear the two `plugins.<dirname>.enabled` entries from `~/.gemini/config/config.json` (or via
the customizations UI). Repo sources stay; `dist/` is disposable.

## Contract notes (F1 findings — flagged to Commander)

- `plugins.md` documents manifest fields `name/author/homepage/repository` + `disabled`. The plan's
  `description`/`version` are **undocumented extras** — RESOLVED at F2a: `migrate-agent-settings/SKILL.md` lists
  name/displayName/version/description as known manifest fields and states unknown fields are
  silently dropped. Files are kept valid pure JSON (JSONC-superset safe; no doc evidence comments
  are accepted).
- `agents/` is **not** a documented plugin surface (contract has `rules/`, `skills/`, root
  `hooks.json`, `mcp_config.json`). RESOLVED at F2a — plugin `agents/<name>.md` (flat; YAML
  frontmatter `name`/`description`/`subagent: true`/`mainAgent: false`/`tools:`) IS a documented
  surface per `migrate-agent-settings/SKILL.md` §Step 3; 7 technical agents staged in
  `suite/opencode-suite/agents/`.
- Budgets + `{{INCLUDE:key}}` convention: see `includes/README.md`. Enforced by `build.sh`.

## Layout

```text
.gemini/
├── GEMINI.md            # personal global rules -> ~/.gemini/GEMINI.md (mode 600)
└── agy-suite/
    ├── suite/opencode-suite/{plugin.json,agents/,rules/,skills/,hooks/,hooks.json,mcp_config.json}
    ├── personal/opencode-personal/{plugin.json,agents/,rules/,skills/}
    ├── includes/        # {{INCLUDE:key}} fragments, floors.txt, contracto.md, personal-shared.md
    ├── build.sh sync.sh verify.sh probe.sh live-kit.sh
    └── {dist,dist.stage,dotagents}/   # gitignored build/staging outputs + manifests
```

## Extension points

- **Remote sync (homesrv Pi)**: implementado como pipeline propio → **`./sync-pi.sh`** (ver
  «Sync a homesrv» arriba). El punto de extensión `AGY_SYNC_TARGET=host:path ./sync.sh` sigue
  cerrándose con exit 2 a propósito: el pipeline del Pi tiene backup-root, gates y layout
  (`~/agy/`) propios que no pertenecen al sync local.
- `probe.sh` — F0 checklist re-run once agy is authenticated; appends to `../../docs/evidence/agy-probes-live.md`.

## Agents staging (F2a) — TODO-LIVE

- **Global agents discovery dir UNCONFIRMED**: `~/.gemini/config/agents/` vs workspace
  `.agents/agents/` vs plugin `agents/` (SKILL.md confirms only `~/.gemini/config/plugins/<p>/agents/<name>.md`
  as a write target). Settles with the F0 re-run (probe) once agy is authenticated.
- `invoke_subagent` appears in the F-plan tool list but is **absent from every builtin doc**
  (SKILL.md tools: read_file, edit_file, write_file, run_command, manage_task, search_web).
  Deny-subagents is implemented as **omission** from `tools:`; native deny flag (if any) TODO-LIVE.
- Capability consequences encoded in bodies: security-architect has NO `write_file` (reports via
  final message / edits only); doc-architect has NO `run_command` (git/graphify/test execution is
  caller-supplied — bodies instruct emitting exact commands).

## Personal agents staging (F2b)

7 agentes personales en `personal/opencode-personal/agents/` (misma convención F2a; bodies en
castellano, fuente `prompts/<agent>_behavior.md` + `personal_identity.md`). Compartido vía
`includes/personal-shared.md` + token `{{INCLUDE:personal-shared}}` (identidad Socio Estratégico,
Veto 4 pasos, ISO/notas, sello). Agrupación web = **roster vivo** (dotfiles AGENTS.md / ADR-0004). El flip coach↔habitos de la
tabla del ticket F2b fue error del ticket; revertido 2026-11-20 por orden directa:
SELLADOS `finanzas, life, habitos, organiza` = `[read_file, edit_file, write_file]`;
WEB-OPEN `coach, chef, barista` = `+ search_web`. Ninguno con `run_command`/`manage_task`.
`plugin.json` intacto — el contrato de SKILL.md no tiene campo de surfaces; los 7 ya figuraban
en `description`.

- **Desviaciones/port notes**: `mode: primary` (opencode) → `subagent: true` en agy (convención
  F2a); Engram MCP eliminado — los ficheros `~/notas/<agent>/` son la única memoria; el routing
  por modelo: **SUPERFICIE MEDIDA 2026-11-26** — el frontmatter agy SÍ parsea `model:`
  (valores `flash`/`inherit`); `agy models` emite ids validables y **`--model` GANA al
  frontmatter** (evidencia: log «Propagating selected model override» con
  `--agent pe --model gemini-4-hydrogen-low`); id inválido ⇒ agy sale 1 listando el
  catálogo. El pinning por sesión vive en el launcher `ag` + `model_profiles.json`
  (§ag — launcher). Routing ADR 0008 argon/luna/mimo portado por perfiles, no por
  frontmatter (SKILL ordena dropping `model`). ADR-0004
  cross-isolation de notas queda como **doctrina en body** (agy tools allow-list no expresan
  paths) — coach/chef/barista (los web-open) con finanzas+life vetados en body.

## Rules + Skills (F3)

- `suite/rules/AGENTS.md`: hechos máquina-wide únicamente — binarios verificados
  (`command -v`+versión, 2026-11-26, `agy 1.5.17`), tool paths horneados, presupuestos de prompt
  (24 KB/fichero, 20k tokens agregado), cero secretos, **cero persona** (vive en `agents/`).
- `personal/rules/`: vacío (`.gitkeep`) — el bloque de idioma ya entra vía `suite/rules/AGENTS.md`
  y cada agente personal lleva el idioma castellano fijado en `includes/personal-shared.md`
  (evita inyectar el mismo bloque ×2 en cada turno; cambio `agy-opt-20261126`).
- Skills del suite (formato `skills.md`: frontmatter `name`==folder + `description` what/when):
  `hexagonal-architect` (REWRITE real → `go run <abs>/tool/hex_check.go` desde raíz del proyecto,
  condicional para repos con validator propio) · `infra-security-check` **FUSIONADO** con el
  antiguo command `/infra-scan` (misma semántica; un solo skill; sintaxis opencode `!cmd`/$1
  eliminada) · `k8s-doctor` (wrapper `node --experimental-strip-types` sobre
  `tool/k8s-pod-doctor.ts`; node v26 — sin bun/deno).
- **DROP**: `production-log-analyzer` no se porta — dependía del MCP Datadog de opencode, que no
  existe en el roster agy (F5 no lo contempla). Si algún día hace falta, primero mcp_config.
- Cero mcp_config hasta F5; **hooks añadidos después en F4** (ver sección Safety gate F4).
  `sync.sh` no ejecutado (F6); `build.sh` sí como validación
  de flatten+guards (dist/ regenerable, gitignored).

## MCP servers (F5) — `suite/opencode-suite/mcp_config.json`

Fuente de verdad: `builder/templates/config/config.json` → `mcp.servers.*` (leída 2026-11-20; el
`opencode.json` generado no se toca). Formato agy: un solo mapa `mcpServers`, claves permitidas
`command,args,env,cwd,url,headers,disabled,variables`; campos opencode (`type`, `timeout`,
`oauth`, `_requires_env`) descartados por el contrato (SKILL.md §Step 3).

| MCP | Transporte | Estado en plugin | Nota |
|---|---|---|---|
| context7 | remote Streamable-HTTP `https://mcp.context7.com/mcp` | ✅ | url exacta plantilla |
| gh_grep | remote `https://mcp.grep.app` | ✅ | url exacta plantilla |
| gcp | remote `https://run.googleapis.com/mcp` | ⏸ `disabled: true` | Desactivado por decisión del dueño (`agy-opt-20261126`): evitamos errores `OAuth setup failed` al arranque cuando no se usa |
| engram | local `/home/andres/.local/bin/engram mcp --tools=agent` | ✅ | binario verificado `which`; SQLite local `~/.engram`, cero env requeridos |
| codebase-memory-mcp | local `/home/andres/.local/bin/codebase-memory-mcp` | ✅ | binario verificado `which`; sin args |
| google_drive | remote + `oauth ${GOOGLE_CLIENT_ID}/${GOOGLE_CLIENT_SECRET}` | ⛔ OMITIDO | decisión del dueño; además intraducible limpia: placeholders `${ENV}` no los expande agy (SO env no aplica) y declarar `variables` **deshabilita el plugin** hasta rellenar el formulario — trampa evitada |
| playwright | local `npx -y @playwright/mcp@0.0.83` | ⛔ OMITIDO | decisión del dueño (npx sin pin en runtime remoto; reintroducir solo con decisión explícita) |

Modos: staged `chmod 600` y propagación verificada — `build.sh` usa `cp -a` (conserva modo →
`dist/.../mcp_config.json` 600) y `sync.sh` usa `rsync -a` (conserva). Guard de `sync.sh`:
`mcp_config.json` en raíz de plugin es legítimo (plugins.md) y pasa; solo se rechaza
`config.json` o `mcp_config.json` en raíz de dist.

**Delta conocido del port — scope de MCPs:** en opencode la visibilidad de tools MCP se afinaba
por agente (policies/injection en prompts); en agy los servers del `mcp_config.json` de un plugin
habilitado son **globales para todos los agentes** (no scopeables por agente). Consecuencia de
diseño: el plugin técnico `opencode-suite` es el único que declara MCPs; los agentes personales
(sin shell, sellados) comparten ese plano global — el aislamiento personal queda relegado a la
doctrina de bodies hasta que exista surface de scoping (TODO-LIVE: verificar en F0 re-run si agy
ofrece algo más que `disabled` por server).

## Safety gate + auditoría (F4) — `suite/opencode-suite/hooks.json`

**Verificado en vivo (`agy 1.5.17`, 2026-11-20 + 2026-11-26, cambio `agy-opt-20261126`):** los 3 hooks
(`SessionStart`, `PreToolUse`, `PostToolUse`) disparan en vivo con schema camelCase y args PascalCase
(`read_file`/`write_file`/`edit_file` → `Path`; `run_command` → `CommandLine`).

- **3 hooks**: `SessionStart` → `./hooks/session-start.sh` (inyecta `includes/contracto.md` vía
  `injectSteps[].systemMessage.systemMessage`); `PreToolUse` matcher `*` → `./hooks/gate.sh`;
  `PostToolUse` matcher `*` → `./hooks/audit.sh`.
- **gate.sh**: POSIX sh, `set -u`, **fail-closed total**. Inspecciona **solo `Path`** en file-ops
  (nunca `Content`/`Replacement`), **`CommandLine`** en shell-ops (comandos destructivos + tokens de
  ruta con matching consciente de basename cuando `"/" not in pat` para dotfiles ocultos sin falsos
  positivos en código JS/TS), y deja pasar tools de orquestación (`invoke_subagent`, `send_message`,
  `ask_question`, etc.). Precedencia de floors: `AGY_FLOORS_FILE` → `$PLUGIN_ROOT/hooks/floors.txt`
  → ruta horneada → `$0`-dir.
- **audit.sh**: JSONL append-only a `~/.agy-audit/agy-audit.jsonl` (**solo metadatos**: nunca guarda
  `Content`, `Replacement`, `Message`, `Prompt` ni `lastUserInput`), `umask 077` + `chmod 700/600`
  y rotación automática a 5 MiB (`agy-audit.jsonl.1`). **Fail-open deliberado**.
- **floors**: `includes/floors.txt` (**27 patrones**: 22 rutas sensibles espejo de opencode +
  credenciales/configs `.config/antigravity`, `.antigravity-cli`, `oauth_creds.json`,
  `google_accounts.json`, `.gemini/config/{mcp_config,config}.json`, `trustedFolders.json` +
  5 destructivos). Los literales viven SOLO ahí — nunca inline en comandos shell (los floors del
  daemon matchean texto crudo). Copiado a `dist/.../hooks/` por `build.sh`; `sync.sh` instala
  `hooks/*.sh` a 755 (resto 600).
- **timeout 5 s** en los tres handlers (hooks son síncronos y bloquean el loop — hooks.md limitations).
- **verify.sh** ya no WARN-ea hooks: asserts reales (hooks.json presente+parsea+3 eventos,
  scripts `-x`, floors ≥25, contracto ≤4 KB, `dotagents/` + `../GEMINI.md` hash check con WARN en
  sandbox read-only) + **12 dry-tests locales** (`t1`–`t12`, **8 deny / 4 allow**): 8 deny
  (`.ssh-canary`, `rm -rf /`, stdin roto, `.gemini/oauth_creds.json`, `.gemini/config/mcp_config.json`,
  `.config/antigravity/plugin-secrets.json`, `.antigravity-cli/antigravity-oauth-token`,
  `oauth_creds.json.bak`) + 4 allow (`echo hola` y 3 canarios negativos anti-autobrick:
  `.gemini/GEMINI.md`, `suite/opencode-suite/mcp_config.json`, `~/.gemini/antigravity-cli/brain/...`).
- No hay evidencia de que un error de agy al parsear la salida del hook bloquee o deje pasar
  (P6 NOT-DONE) — por eso cada script empite SIEMPRE una línea JSON válida y sale 0.

## F4.1 — live-kit (captura del schema en vivo, 1 comando)

En el **terminal autenticado de Tony** (el daemon opencode NO puede autenticar agy — F0 K3):

```bash
bash ~/Proyectos/dotfiles/.gemini/agy-suite/live-kit.sh
```

Auto-instala en `/tmp/opencode/agy-livekit/`, monta un workspace probe con
`.agents/hooks.json` de 5 eventos (dump crudo del stdin de cada evento a `dumps/NNN.json`,
Pre/PostToolUse con matcher `*`), lanza `agy` interactivo con 3 turnos inocuos guiados
(leer canary.txt, `echo hola`, escribir probe.txt), y al salir imprime la tabla resumen:
eventos capturados, tool names observados, keys de args por tool, y si el matcher `*` disparó.
Los dumps quedan en `/tmp` para análisis del Commander (`ANALISIS.md` junto a ellos).
Idempotente: dumps previos rotados, nunca borrados.

## Runbook (F6) — instalar / actualizar / deshacer

**Instalar o actualizar** (mismos cuatro pasos siempre; `dist/` es derivado, gitignored):

```bash
cd ~/Proyectos/dotfiles/.gemini/agy-suite
./build.sh            # sources → dist/ + manifest (flatten + guards, fail-closed)
DRY_RUN=1 ./sync.sh   # plan visible — escribe CERO
./sync.sh             # LIVE: rsync -a --delete --no-perms + chmod dirs 700 / files 600
./verify.sh           # dist↔manifest e INSTALADOS↔manifest (--strict); hand-edits = FAIL
```

- La instalación vive en `~/.gemini/config/plugins/opencode-{suite,personal}/` (modos 700/600
  forzosos — los modos los manda `sync.sh`, no el staging), `~/.gemini/config/agents/` (15 agentes)
  y `~/.gemini/GEMINI.md` (mode 600, desde `../GEMINI.md`).
- Idempotencia probada: segunda pasada con `--no-perms -c --itemize` = vacío;
  `sha256sum --strict -c manifest` contra instalados = 0 diffs.
- Activación/visibility agy: `agy plugin list` + `customization://opencode-suite` ·
  `customization://opencode-personal` — requiere sesión autenticada (F0 K3): los 15
  agents/skills/mcp quedan EN STAGING-VIVO hasta que los probes confirman discovery.
- **Undo**: `rm -rf ~/.gemini/config/plugins/opencode-suite ~/.gemini/config/plugins/opencode-personal`
  (o toggle off en la UI). `config.json`/`mcp_config.json` globales nunca los toca `sync.sh`
  (guard + `--no-perms` no altera ese contrato); limpiar el mapa `plugins.<dir>.enabled` si
  agy llegó a escribirlo.
- **Re-test gate tras `yay`**: `agy --version` vs tabla ↑ → `./verify.sh` → `./probe.sh`
  (con auth). Cualquier FAIL: congelar `./sync.sh` hasta re-certificar.

## Trust & modos globales (F7)

| Store | Entry | Antes | Después |
|---|---|---|---|
| `~/.gemini/antigravity-cli/settings.json` (`trustedWorkspaces`) | `/home/andres` (HOME entero — genérico NO declarado en el ticket, descubierto midiendo) | TRUST | **RETIRADO** |
| idem | `Proyectos/dotfiles` · `Projects/server` · `Projects/server/health-sync` | TRUST | TRUST (per-repo, EXISTS verificado) |
| `~/.gemini/trustedFolders.json` | `/home/andres/Proyectos` (todos los repos del padre) | TRUST_FOLDER | **RETIRADO** |
| idem | `/home/andres/Proyectos/dotfiles` | TRUST_FOLDER | TRUST_FOLDER |

Backups previos: `/tmp/opencode/settings.json.bak-agyport` · `/tmp/opencode/trustedFolders.json.bak-agyport`
(no junto al original, por diseño). JSON re-parseado post-edit ✓. `~/.gemini/config/config.json` no
se tocó (jamás). `~/.gemini/config/mcp_config.json`: **solo chmod 644→600** — sha256 idéntico
pre/post (`e57d5875…c20aa2`), contenido inmutable. **Recordatorio: los instaladores de agy pueden
regenerar ese fichero con 644 — re-aplicar `chmod 600` tras cada upgrade** (dentro del re-test gate).

**Gate F4 en STAGING (post-F4):** `hooks.json` + gate/audit/contracto existen y pasan
`verify.sh` (dry-test local 12 pruebas: 8 deny / 4 allow), pero la propiedad de seguridad sigue
**sin certificar en vivo** hasta `live-kit.sh` en terminal autenticado (K1: ¿disparan los
hooks? P6: ¿fail-open o fail-closed de agy ante hook roto?). Mientras tanto, el diseño
fail-closed del gate es la hipótesis defensiva, y la enforcement REAL sigue siendo:
trust por-repo ↑ + allow-list `tools:` + exebox default-deny. ADR 0012 documenta los deltas.

## Distribución global sin duplicados (`agy-opt-20261126` + `agy-cmd-20261126` + `agy-dot-20261126`)

La distribución antigua a `<repo>/.agents/` (F8) se **retiró** porque duplicaba ×2 las skills en
el system prompt (`.agents/skills/` + `~/.gemini/config/plugins/opencode-suite/skills/`). Ahora
`sync.sh` sincroniza únicamente los tres destinos globales limpios:
1. `~/.gemini/config/plugins/opencode-{suite,personal}/` (rules, skills, hooks, MCPs, plugin metadata).
2. `~/.gemini/config/agents/` (pasada aditiva de los **15 agentes** desde `dotagents/agents/`, sin `--delete`, validada por `verify.sh`).
3. `~/.gemini/GEMINI.md` (desde `../GEMINI.md`, mode `600`, con WARN explícito si `~/.gemini` es read-only en sandbox).

### Modelo de visibilidad y modelos (`agy-cmd-20261126`, corregido por medicion 2026-11-26)
- **`commander`** (`mainAgent: true`, `subagent: false`, `inheritMcp: true`): orquestador puro (**sin** `edit_file`/`write_file`). Es el agente por defecto del launcher `ag` (`agy --agent commander`; los subcomandos `plugin`/`agent`/`models`/`acp` pasan intactos). La antigua función `agy()` de `.zshrc` fue retirada — `ag` es la capa única.
- **7 subagentes técnicos** (`mainAgent: false`, `subagent: true`, `inheritMcp: true`): **visibles** en `/agents` y `agy agent` por diseño — `sync.sh` los publica como agentes GLOBAles (F8b) para que el commander los vea desde cualquier cwd; `mainAgent: false` NO los oculta en agy 1.5.17 (medido: `agy agent` lista los 15). El flujo previsto sigue siendo la invocación del commander vía `invoke_subagent`:
  - `go-architect`, `python-architect`, `frontend-architect`, `security-architect` → `model: inherit` (heredan el modelo de la sesión llamante cuando van por `invoke_subagent`).
  - `pe`, `qa-architect`, `doc-architect` → `model: flash` (escalables a `inherit`/`pro` puntualmente en `invoke_subagent`).
- **7 agentes personales** (`mainAgent: true`, `subagent: false`, `inheritMcp: false`): visibles en `/agents`, sellados sin shell ni MCPs técnicos, sin `model:` en frontmatter.
- ⚠ **El modelo es un eje independiente de la sesión**: cambiar de agente intra-sesión con `/agents` NO re-resuelve el modelo (ni el `model:` del frontmatter ni el roster del perfil — el frontmatter `model:` solo aplica a subagentes vía `invoke_subagent`, y `--model` CLI gana a todo, medido). Para agente+modelo correctos, relánzalo: `ag --profile optimus --agent chef "…"` (el perfil inyecta `--model gemini-4-neon` al launch).

## Global agents (F8b) — `~/.gemini/config/agents/`

Segundo target de `sync.sh` (medido en vivo, dos sondas diferenciales): agy descubre agentes SOLO
en el directorio GLOBAL (visible desde cualquier cwd); plugin `agents/` se cuenta pero no se
registra; `~/.agents` bajo HOME NO participa. Pasada aditiva **sin `--delete`**: los `.md` ajenos
del target se REPORTAN y no se tocan (pre F8b no había ninguno). Modos: dir 700, nuestros 15 600.

**Filtro medido y RESUELTO (F8c, histórico pre-`agy-cmd-20261126`):** el catálogo (`agy agent`, `--agent`, picker `/agents`) expone
SOLO main-capables. En F8c los 14 iniciales iban main-capable; con `agy-cmd-20261126` ↑ se añadió `commander`
(15 total) y los 7 subagentes técnicos volvieron a `mainAgent: false, subagent: true`. **Delegación-from-default (que el
agente main invoque subagentes) = NO PROBADO — TODO-LIVE para la certificación: un turno real
«usa go-architect para …», anotar resultado en `../../docs/evidence/`.**

Sondas del experimento de descubrimiento (`probe-flat.md`, `probe-nested/`) eliminadas del
directorio global tras confirmar el mecanismo — `ls ~/.gemini/config/agents` = exactamente los
15 portados. Uninstall invariante: los mismos 15 nombres.

## ag — launcher (`bin/ag/`)

Equivalente en Go (stdlib-only) a `oc` para opencode: capa única que sustituye a la
función `agy()` retirada de `~/.zshrc` (2026-11-26). Cada arranque ejecuta
`build.sh + sync.sh` **incondicionales** bajo `flock`
(`$XDG_STATE_HOME/agy-port/build.lock`, timeout 120 s) y luego
`syscall.Exec(/usr/bin/agy, argv)`. Machine-scoped: **linux/amd64** (Arch); sin
cross-compile soportado — homesrv (aarch64) no usa `ag`.

```bash
# instalación (NUNCA construir dentro del repo):
cd ~/Proyectos/dotfiles/.gemini/agy-suite/bin/ag
go build -o ~/.local/bin/ag .
~/.local/bin/ag --build   # 1ª vez desde el repo: siembra la raíz del suite
                          # en $XDG_STATE_HOME/agy-port/suite-root

# uso diario:
ag                        # build+sync + agy --agent commander (interactivo)
ag "hola"                 # prompt con el agente/modelo del perfil
ag --profile flash "hola" # + --model gemini-3.8-flash-medium
ag --profile flash --agent pe "hola"   # modelo por clave de agente del perfil
ag models                 # subcomando agy → CERO inyección (tabla espejo zshrc)
ag --plugin x             # -- termina el parseo de ag; literal a agy
ag --check / --dry-run / --no-rebuild / --build / --version / --help
```

Semántica de inyección: perfil `optimus` = **no pasa `--model`** para commander y
los 8 técnicos (cadena vacía), pero SÍ inyecta el modelo bare del roster personal de
Tony a los 7 personales (`finanzas`/`life`/`coach`→`gemini-4-argon`,
`organiza`→`gemini-4-hydrogen`, `habitos`/`barista`/`chef`→`gemini-4-neon`; ids bare
validados en `--model` 2026-11-26); el perfil por defecto de arranque puede
sobrescribirse por máquina con `$XDG_STATE_HOME/agy-port/default-profile` (primera
línea no vacía) o `AGY_DEFAULT_PROFILE` — precedencia: env > state file > JSON
`default_profile` (que en repo es `flash`; `sync-pi.sh` escribe `optimus` en la Pi en
cada sync); el nombre viejo `default` se retiró por confuso;
`flash` = keyword de tier `"flash"` en las 15 claves + `model` global — resuelta al
launch contra el catálogo vivo de `agy models` (formato medido 2026-11-26: TSV
`id\tdisplay` por línea, ~1.6 s ⇒ caché `$XDG_STATE_HOME/agy-port/flash-resolved.txt`
keyed por `agy --version`), eligiendo la mayor familia `gemini-N.N-flash-*` con
variante `medium` preferida (hoy: `gemini-3.8-flash-medium`; sube a 3.9/4.x sola
cuando agy los publique). Un valor id-concreto sigue siendo passthrough literal;
keyword desconocida ⇒ `unknown model keyword 'X' (supported: flash)` y muerte
(fail-closed: nunca se pasa `--model banana`). El id ya codifica la variante —
**no** se inyecta `--effort`. `--agent`/`--model` explícitos del usuario suprimen
esa inyección/resolución. `model_profiles.json` (aquí, formato
`{default_profile, profiles}`) resuelve: `profiles[<agente-usado>]` no vacío gana
al `model` global. `ag --check` imprime la resolución vigente de la keyword.

Errores/contrato (diseño Phase 1.5 aprobado): `agy` ausente ⇒ exit 127; JSON roto
o perfil desconocido ⇒ die + lista; **fallo de build.sh o sync.sh ⇒ muerte con el
exit code del script** (no se lanza agy con dist/ sin validar o instalación a
medias — P6 hook roto sigue sin certificar); Ctrl+C durante build/sync ⇒ no lanza.

Residuales documentados: hand-edits en `~/.gemini` quedan **reparados por el sync
incondicional** de cada arranque (ya no pueden sobreviver a un lanzamiento); la
trampa «mtimes preservados» del oráculo de staleness queda **disuelta** por la
incondicionalidad (no hay oráculo condicional); zombis de agentes
(producidos antes, ausentes hoy en `dist/*/agents/`) ⇒ **WARN-only** con línea
`agy agent delete <stem>`, nunca borra; upgrade de agy detectado vs
`$XDG_STATE_HOME/agy-port/agy-version` ⇒ WARN grande de re-certificación
(§Re-test gate) — el freeze post-upgrade es disciplina del owner, `ag` solo avisa.
La primera ejecución con `agy --version` OK siembra el fichero sin avisar.
