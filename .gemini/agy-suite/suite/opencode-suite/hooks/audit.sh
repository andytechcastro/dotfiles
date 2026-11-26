#!/bin/sh
# audit.sh — F4 PostToolUse audit trail (append-only JSONL, metadata-only). NEVER blocks.
# Change ID: agy-opt-20261126
#
# Privacy & durability:
#   * umask 077 + chmod 700 dir / 600 file (never world-readable).
#   * Metadata ONLY: never persists file Content, Target/Replacement, Prompt, Message,
#     or lastUserInput (avoids leaking personal notes or code secrets into the log).
#   * Size rotation at 5 MiB (keeps 1 rotated backup: agy-audit.jsonl.1).
#   * Fail-OPEN on purpose: observability must never brick the agent loop.
set -u
umask 077

AUDIT_DIR="${AGY_AUDIT_DIR:-$HOME/.agy-audit}"
AUDIT_FILE="$AUDIT_DIR/agy-audit.jsonl"
MAX_BYTES=5242880

mkdir -p "$AUDIT_DIR" 2>/dev/null || true
chmod 700 "$AUDIT_DIR" 2>/dev/null || true

# Simple single-backup rotation when log exceeds MAX_BYTES
if [ -f "$AUDIT_FILE" ]; then
  sz=$(wc -c < "$AUDIT_FILE" 2>/dev/null || echo 0)
  if [ "$sz" -ge "$MAX_BYTES" ] 2>/dev/null; then
    mv -f "$AUDIT_FILE" "$AUDIT_FILE.1" 2>/dev/null || true
    chmod 600 "$AUDIT_FILE.1" 2>/dev/null || true
  fi
fi

input=$(cat 2>/dev/null) || true
ts=$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || echo unknown)

line=""
if command -v python3 >/dev/null 2>&1 && [ -n "$input" ]; then
  line=$(printf '%s' "$input" | python3 -c '
import json, sys

raw = sys.stdin.read()
ts = sys.argv[1]
try:
    d = json.loads(raw)
    if not isinstance(d, dict):
        raise ValueError("not dict")
    tc = d.get("toolCall") if isinstance(d.get("toolCall"), dict) else {}
    name = tc.get("name")
    args = tc.get("args") if isinstance(tc.get("args"), dict) else {}
    target = None
    lname = str(name or "").lower()
    if lname in ("read_file", "write_file", "edit_file", "view_file"):
        target = args.get("Path") or args.get("path") or args.get("FilePath")
    elif lname in ("run_command", "bash", "shell"):
        cmd = args.get("CommandLine") or args.get("command") or ""
        target = str(cmd)[:200]
    elif lname == "invoke_subagent":
        target = str(args.get("TypeName", "?")) + ":" + str(args.get("Role", "?"))
    elif lname == "call_mcp_tool":
        target = str(args.get("ServerName", "?")) + "/" + str(args.get("ToolName", "?"))
    elif args:
        target = sorted(args.keys())
    err = d.get("error") or ""
    rec = {
        "audit_ts": ts,
        "event": d.get("hookEventName"),
        "conv": d.get("conversationId"),
        "cwd": d.get("cwd"),
        "model": d.get("modelName"),
        "step": d.get("stepIdx"),
        "tool": name,
        "target": target,
    }
    if err:
        rec["error"] = str(err)[:300]
except Exception:
    rec = {"audit_ts": ts, "parse_error": True}
print(json.dumps(rec, ensure_ascii=False, separators=(",", ":")))
' "$ts" 2>/dev/null) || line=""
fi

if [ -z "$line" ]; then
  line="{\"audit_ts\":\"$ts\",\"parse_error\":true,\"note\":\"audit degraded\"}"
fi

printf '%s\n' "$line" >> "$AUDIT_FILE" 2>/dev/null || true
chmod 600 "$AUDIT_FILE" 2>/dev/null || true
printf '{}\n'
exit 0
