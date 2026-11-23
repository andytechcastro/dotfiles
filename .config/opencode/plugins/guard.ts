/**
 * guard — redacts credential VALUES from the text that leaves this machine to the
 * model provider; the session keeps working through reversible placeholders.
 *
 * Layers (v1, all measured on 2.3.2): `session.hook("context")` and
 * `session.hook("title")` = outgoing system/title text (context is PROVEN to reach
 * the provider); `session.hook("prompt")` = outgoing user text (hook fires, its
 * mutation is NOT yet measured — kept, verified by probe (a));
 * `tool.hook("execute.after")` = tool output; `tool.hook("execute.before")` =
 * reveal for REVEAL_ALLOW tools, deny for writers. `generate` is deliberately
 * unused: it links but never fires in a non-interactive run.
 *
 * Leaf map differs per tool (measured): shell carries the text in
 * `output.output` + `content[0].text`; read in `output.content` (raw) +
 * `content[0].text` (line-prefixed, and THIS is what travels); grep in
 * `output[i].text` + `content[0].text`. Only `content[0].text` is proven to reach
 * the wire, and `frozenResult:false` so in-place edit is enough — therefore this
 * plugin walks EVERY string leaf instead of trusting a path, so no sibling plugin
 * or local store can read an unredacted copy out of the same object.
 *
 * HONEST LIMITATIONS (v1, by design):
 *  1. Exact literals only. Derived forms escape: base64/hex of a value, case or
 *     whitespace changes, and ONE VALUE SPLIT ACROSS TWO LINES (no literal spans
 *     the newline). Corrected 2026-11-23 after QA measurement: the `N: ` line
 *     prefixes that read/webfetch render do NOT break the match — a contiguous
 *     value inside prefixed lines is still redacted (`contiguous redacted=true`,
 *     `prefix-not-adjacent redacted=true`); only the line-split halves escaped
 *     (`halves_left_in_clear=true`).
 *  2. No daemon, no pepper: the seed list IS this process's environment and the
 *     placeholder table is in-memory; anyone who can read the process env (or
 *     knows the variable names) reverses the map by dictionary. Placeholder ids
 *     come from Math.random + a counter — NOT a CSPRNG — and rehydrate only in the
 *     process that minted them, for the session that saw them (forged ids from
 *     another session or an older process stay red; no crypto claim is made).
 *  3. Nothing read FROM disk or web is redacted beyond the tool result itself:
 *     the tool-output* backing store, webfetch retrieval bodies and MCP results
 *     are out of reach (upstream sst/opencode#2319: MCP may not fire these hooks).
 *  RISK, not a bug: `session.hook("context")` is an ungated injection surface into
 *  the system context — any file dropped in a plugins/ directory can add text the
 *  model treats as legitimate. That is why plugins/ is review-gated, not a dropbox.
 *
 * INVARIANT — INV-HEADER · provider-header-immune: *no seed value that belongs to
 * the transport configuration (headers / provider.options / endpoint) can be
 * redacted, substituted or consulted by the guard.* Measured cause of the 401
 * (2026-11-23, /tmp/opencode/guardfix): the gateway credential reaches the provider
 * from THIS process's environment, so it IS one of the guard's own seeds, and the
 * `title` hook walked the whole event (`options` included) while `context`/`prompt`
 * fell back to `?? event` — masking `options.headers.*` / `options.apiKey` in place
 * killed every request. Enforcement is structural, not by value: only TEXT_ROOTS are
 * entered and TRANSPORT_KEYS are never descended at any depth. The credential that
 * travels in the transport config stays in clear ON PURPOSE — it is not model-visible
 * text. Deliberately NOT covered by this invariant: a seed literal that the model
 * itself puts into a header via a tool is the tool's business, not the guard's.
 *
 * KILL SWITCHES (fail-open = open): GUARD_MODE=off (inert: registers zero hooks —
 * measured) · open (default: redact + reveal `bash|shell` + deny writer tools; every
 * hook body is never-propagate, precedent docs/parked/floors.ts) · strict (redact +
 * never reveal + FAIL CLOSED on its own hooks: a throwing hook propagates, so the
 * turn dies instead of shipping unredacted text — that is ALL strict buys; it adds no
 * network-level block, does not touch event.env, and cannot stop a value that never
 * passes through a hook). A credential value is never logged, written or echoed —
 * names, counts, lengths only.
 *
 * GAPS DECLARED (accepted, not fixed here):
 *  · WALK_CAP=4000 nodes / MAX_DEPTH=8: past either limit the walk STOPS and the
 *    remaining leaves stay in clear; a value-free `WARN walk-cap` line is logged when
 *    that happens (silently skipping was the pre-fix behaviour — bug 2026-11-23).
 *  · Line prefix is NOT a gap (measured: contiguous value inside `N: `-prefixed
 *    output is redacted). Accepted gap: one value split across two lines matches no
 *    literal; no normalisation is attempted.
 *  · INV-A writer gate is a FULL-DEPTH scan (`edit`/`write`/`apply_patch`/`multiedit`),
 *    sharing MAX_DEPTH=8 / WALK_CAP=4000 and the INV-HEADER TRANSPORT_KEYS skip, so a
 *    placeholder inside a nested list (`edits[].newText`) is denied too. Two accepted
 *    residuals, each now logged (value-free) and not fixed here: a writer whose
 *    payload does not arrive as an `input` OBJECT (e.g. under `args`) cannot be
 *    inspected — `WARN … no object input` and the write proceeds; and if the scan
 *    hits the cap, the unseen tail is flagged `WALK-CAP-hit(unseen-tail)`. JSON
 *    embedded inside a string leaf is NOT parsed (reveal never did either).
 *  · `title` redacts the TITLE REQUEST (its system/messages text); the title STRING
 *    the model returns is never mutated and can still be persisted verbatim.
 *  · `prompt` is a redacted text root, but the placeholder→value table is in-process,
 *    so a prompt that leaves this daemon with a placeholder cannot be reversed there.
 */
import { Plugin } from "@opencode/plugin"

const SEED_NAME = /(API_KEY|SECRET|TOKEN|PASSWORD|CREDENTIAL)$/i
const MIN_LEN = 6
const PFX = "[guard:ph:"
const PH_RE = /\[guard:ph:[0-9a-z]+\]/g
const REVEAL_ALLOW = new Set(["bash", "shell"])
const DENY = new Set(["edit", "write", "apply_patch", "multiedit"])
const WALK_CAP = 4000
const MAX_DEPTH = 8
// INV-HEADER: subtrees the transport (or the host) consumes — never entered, never read.
const TRANSPORT_KEYS = new Set(["options", "headers", "auth", "apikey", "api_key", "baseurl", "base_url", "endpoint", "config", "env", "provider", "client", "sdk", "metadata", "credentials"])
// INV-HEADER: the only event fields that carry model-visible text.
const TEXT_ROOTS = ["system", "messages", "prompt", "parts", "text"]

const log = (m: string) => { try { console.error("[guard]", m) } catch {} }
log("module loaded") // proves discovery by the host; no values

export default Plugin.define({
  id: "guard",
  async setup(ctx) {
    let mode = "open"
    try {
      mode = (process.env.GUARD_MODE ?? "open").toLowerCase()
      if (mode === "off") { log("mode=off — inert"); return }
    } catch { return }

    const table = new Map<string, { v: string; s: string }>()
    const minted = new Map<string, string>()
    const base = Math.random().toString(36).slice(2, 8) // not a CSPRNG — see header
    let seq = 0

    // Seeds = literal values of env vars whose NAME looks like a credential.
    const seeds: string[] = []
    try {
      for (const [k, v] of Object.entries(process.env)) {
        if (typeof v === "string" && v.length >= MIN_LEN && SEED_NAME.test(k)) seeds.push(v)
      }
    } catch { /* empty list is reported, never fatal */ }
    seeds.sort((a, b) => b.length - a.length)
    if (!seeds.length) log("WARN seeds=0 — no env NAME matched " + SEED_NAME + " → redaction is a no-op")
    else log("armed mode=" + mode + " seeds=" + seeds.length)

    const mint = (value: string, session: string) => {
      let id = minted.get(value)
      if (!id || !table.has(id)) { id = base + (seq++).toString(36); minted.set(value, id); table.set(id, { v: value, s: session }) }
      return PFX + id + "]"
    }
    const redact = (text: string, session: string) => {
      let out = text, n = 0
      for (const s of seeds) if (out.includes(s)) { out = out.split(s).join(mint(s, session)); n++ }
      return { out, n }
    }
    const reveal = (text: string, session: string) => {
      let out = text, n = 0, m: RegExpExecArray | null
      PH_RE.lastIndex = 0
      while ((m = PH_RE.exec(text))) {
        const e = table.get(m[0].slice(PFX.length, -1))
        if (!e || e.s !== session) continue // unknown / forged / other session: stays red
        out = out.split(m[0]).join(e.v); n++
      }
      return { out, n }
    }
    // Every string leaf under a TEXT root, any shape. Transport subtrees are never
    // entered (INV-HEADER). A visit that changes nothing mutates nothing, so ids and
    // paths are untouched by construction.
    const walk = (node: unknown, visit: (s: string) => string, depth = 0, cap = { left: WALK_CAP, hit: false }) => {
      if (!node || typeof node !== "object") return cap
      if (depth > MAX_DEPTH) { cap.hit = true; return cap }
      if (cap.left-- <= 0) { cap.hit = true; return cap }
      const box = node as Record<string | number, unknown>
      const arr = Array.isArray(box)
      const keys: Array<string | number> = arr ? box.map((_, i) => i) : Object.keys(box)
      for (const k of keys) {
        if (!arr && TRANSPORT_KEYS.has(String(k).toLowerCase())) continue // INV-HEADER
        const v = box[k]
        if (typeof v === "string") { const next = visit(v); if (next !== v) box[k] = next }
        else walk(v, visit, depth + 1, cap)
      }
      return cap
    }
    const warnCap = (where: string, cap: { hit: boolean }) => {
      if (cap.hit) log("WARN " + where + " hit WALK_CAP=" + WALK_CAP + "/MAX_DEPTH=" + MAX_DEPTH + " — deeper leaves NOT redacted (values never logged)")
    }
    const redactNode = (node: unknown, session: string, where: string) => {
      let n = 0
      const cap = walk(node, (v) => { const r = redact(v, session); n += r.n; return r.out })
      warnCap(where, cap)
      return n
    }
    // Session-hook entry point: only the listed text roots are entered, and a bare
    // string root is handled explicitly (walk cannot visit a non-object) — the pre-fix
    // `event?.prompt ?? event` shape silently redacted nothing for a string prompt and
    // everything (options included) when the expected field was missing.
    const redactText = (event: any, session: string, roots: string[], where: string) => {
      let n = 0, hit = false
      const visit = (v: string) => { const r = redact(v, session); n += r.n; return r.out }
      for (const key of roots) {
        const node = event?.[key]
        if (typeof node === "string") { const r = redact(node, session); if (r.n) { event[key] = r.out; n += r.n } }
        else if (node && typeof node === "object") { const cap = walk(node, visit); if (cap.hit) hit = true }
      }
      if (hit) warnCap(where, { hit: true })
      return n
    }
    // open = never propagate a broken hook; strict = fail closed (the turn dies rather
    // than ship text this plugin could not redact).
    const bail = (where: string, e: unknown) => {
      log(where + " skipped: " + ((e as Error)?.name ?? "unknown"))
      if (mode === "strict") throw e
    }

    try {
      await ctx.session.hook("prompt", async (event: any) => {
        try {
          const n = redactText(event, String(event?.sessionID ?? ""), ["prompt", "parts", "text"], "prompt")
          if (n) log("prompt redacted n=" + n)
        } catch (e) { bail("prompt", e) }
      })

      await ctx.session.hook("context", async (event: any) => {
        try {
          const n = redactText(event, String(event?.sessionID ?? ""), TEXT_ROOTS.slice(0, 2), "context")
          if (n) log("context redacted n=" + n)
        } catch (e) { bail("context", e) }
      })

      await ctx.session.hook("title", async (event: any) => {
        try {
          const n = redactText(event, String(event?.sessionID ?? ""), TEXT_ROOTS.slice(0, 2), "title")
          if (n) log("title redacted n=" + n)
        } catch (e) { bail("title", e) }
      })

      await ctx.tool.hook("execute.before", async (event: any) => {
        const tool = String(event?.tool ?? "").toLowerCase()
        try {
          const input = event?.input
          const isWriter = DENY.has(tool)
          if (!input || typeof input !== "object") {
            if (isWriter) log("WARN writer tool=" + tool + " has no object `input` (keys=" + Object.keys(event ?? {}).join(",") + ") — gate could not inspect it")
            return
          }
          if (isWriter) { // INV-A: a writer never materializes a credential
            // Full-depth scan, same machinery as reveal: MAX_DEPTH/WALK_CAP and the
            // INV-HEADER TRANSPORT_KEYS skip. The pre-fix flat Object.values() scan
            // missed a placeholder inside a nested list (edit.edits[].newText) and let
            // the write through (QA C07).
            let hits = 0, leaves = 0
            const cap = walk(input, (v) => { leaves++; PH_RE.lastIndex = 0; hits += (v.match(PH_RE) ?? []).length; return v })
            if (hits) {
              log("deny tool=" + tool + " placeholders=" + hits + (cap.hit ? " WALK-CAP-hit(unseen-tail)" : ""))
              throw new Error("guard: blocked — this input contains " + hits + " redacted placeholder(s); " + tool + " must never write a credential to disk. Use bash/shell if the value is genuinely needed.")
            }
            if (!leaves) log("WARN writer tool=" + tool + " input had 0 reachable string leaves (depth/cap=" + cap.hit + ") — nothing inspected")
            return
          }
          if (mode === "strict" || !REVEAL_ALLOW.has(tool)) return
          const session = String(event?.sessionID ?? "")
          let n = 0
          walk(input, (v) => { const r = reveal(v, session); n += r.n; return r.out })
          if (n) log("reveal tool=" + tool + " placeholders=" + n)
        } catch (e) {
          if (e instanceof Error && e.message.startsWith("guard: blocked")) throw e
          bail("before (" + tool + ")", e)
        }
      })

      await ctx.tool.hook("execute.after", async (event: any) => {
        try {
          if (!event?.result) return
          const n = redactNode(event.result, String(event?.sessionID ?? ""), "after(" + event.tool + ")")
          if (n) log("after redacted tool=" + event.tool + " n=" + n)
        } catch (e) { bail("after", e) }
      })

      log("hooks registered mode=" + mode)
    } catch (e) { log("hooks not registered — guard off: " + (e as Error).name) }
  },
})
