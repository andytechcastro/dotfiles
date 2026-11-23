
import { tool } from "@opencode-ai/plugin"
import os from "node:os"
import path from "node:path"

// Absolute path to the checker. ~/.config/opencode is a symlink to the
// dotfiles repo, so this resolves from ANY project cwd (OpenCode runs
// tools with cwd = user's project root; a relative path would break).
const HEX_CHECK = path.join(os.homedir(), ".config", "opencode", "tool", "hex_check.go")

const SKILL = `
---
name: hexagonal-validator
description: Validates Go projects for Hexagonal Architecture (Clean Architecture) violations. It checks that dependencies flow inwards (Domain -> Usecase -> Infrastructure).
license: Apache 2.0
---

## When to use this tool

Use this tool when working on Go projects that follow Hexagonal or Clean Architecture. Run it during code reviews or after refactoring to ensure architectural integrity.

Forbidden same-module edges: domain ✗→ application|infrastructure|api, application ✗→ infrastructure|api, infrastructure ✗→ api. Both vocabularies are recognized: domain/entity, application/usecase, infrastructure/adapter, api/handler.

## How to use this tool

Just call the tool in a Go project root. It will analyze all subpackages of that module.

Exit codes of the underlying checker: 0 = clean (warnings allowed), 1 = violations, 2 = cannot analyze. A 2 is NEVER reported as clean.

### Examples

\`\`\`bash
hexagonal-validator
\`\`\`
`;

// Bun hands shell output back as Uint8Array on the rejected error (and as a
// string in other paths). Uint8Array.prototype.toString() is inherited from
// Array and returns comma-joined BYTES, never text — decode explicitly.
function decode(chunk: unknown): string {
  if (typeof chunk === "string") return chunk
  if (ArrayBuffer.isView(chunk)) return new TextDecoder().decode(chunk as ArrayBufferView)
  if (chunk && typeof (chunk as any).text === "function") return String((chunk as any).text())
  return ""
}

// exitCode is surfaced as `exitCode` by newer Bun and as `status` by older.
function exitCodeOf(error: any): number | undefined {
  const c = error?.exitCode ?? error?.status
  return typeof c === "number" ? c : undefined
}

export default tool({
  description: SKILL,
  args: {},
  async execute(args) {
    try {
      // Exit 0: stdout holds either the clean line or the warnings-only report.
      const result = await Bun.$`go run ${HEX_CHECK}`.text()
      return result.trim()
    } catch (error: any) {
      const code = exitCodeOf(error)
      const stdout = decode(error?.stdout).trim()
      const stderr = decode(error?.stderr).trim()
      const reason = stderr || error?.message || "unknown error"

      // MEASURED: `go run` collapses any non-zero child status into its own
      // exit 1 and only prints `exit status N` on stderr, so `code === 2` is
      // unreachable through this vehicle. Recover the checker's real status
      // from stderr; a `hex_check:`-prefixed stderr with empty stdout is
      // "cannot analyze", never clean and never a violation report.
      const real = /exit status (\d+)\s*$/.exec(stderr)
      const status = real ? Number(real[1]) : code

      if (status === 2 || (!stdout && /^hex_check:/m.test(stderr))) {
        return `❌ hexagonal-validator could not analyze this project (hex_check: ${reason})`
      }
      // Exit 1 = real violations: the report lives on stdout.
      if (status === 1) {
        return stdout || `❌ hexagonal-validator: exit 1 without a report on stdout (hex_check: ${reason})`
      }
      // Unknown status: decide on stream content, and empty stdout is still a
      // failure, never "clean".
      if (stdout) return stdout
      return `❌ hexagonal-validator could not run (hex_check: ${reason})`
    }
  },
})
