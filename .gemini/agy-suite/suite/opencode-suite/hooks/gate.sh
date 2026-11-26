#!/bin/sh
# gate.sh — F4 PreToolUse safety gate (agy opencode-suite plugin).
# Change ID: agy-dot-20261126
#
# Live-confirmed schema (docs/evidence/agy-probes.md + ~/.agy-audit/agy-audit.jsonl):
#   * hookEventName="PreToolUse", toolCall={id, name, args}, cwd, ...
#   * File tools (read_file/write_file/edit_file/view_file): args.Path
#   * Shell tool (run_command): args.CommandLine
#
# Policy:
#   * FAIL-CLOSED everywhere: floors missing/empty, empty stdin, unparseable JSON,
#     python crash with no usable fallback -> {"decision":"deny"}.
#   * File tools inspect ONLY path arguments (never file Content/Target/Replacement).
#   * Shell tools inspect CommandLine against destructive command floors (full string)
#     and against sensitive path floors (per-token, basename-aware for hidden dot-files).
#   * Orchestration/UI tools (invoke_subagent, send_message, ask_question, etc.) pass
#     without scanning natural-language prompts.
#   * Protected-path literals live ONLY in floors.txt (never inline here).
set -u

# Precedence: env override (tests) > PLUGIN_ROOT > absolute path baked by build.sh > script dir.
FLOORS="${AGY_FLOORS_FILE:-}"
if [ -z "$FLOORS" ] && [ -n "${PLUGIN_ROOT:-}" ] && [ -f "$PLUGIN_ROOT/hooks/floors.txt" ]; then
  FLOORS="$PLUGIN_ROOT/hooks/floors.txt"
fi
if [ -z "$FLOORS" ]; then
  FLOORS="__AGY_FLOORS_ABS__"
fi
if [ ! -f "$FLOORS" ]; then
  d=$(CDPATH= cd -- "$(dirname -- "$0")" 2>/dev/null && pwd) || d=.
  FLOORS="$d/floors.txt"
fi

deny()  { printf '{"decision":"deny","reason":"%s"}\n' "$1"; exit 0; }
allow() { printf '{"decision":"allow"}\n'; exit 0; }

[ -f "$FLOORS" ] || deny "F4 safety gate: floors file not found - fail closed"
[ -s "$FLOORS" ] || deny "F4 safety gate: floors file empty - fail closed"

input=$(cat 2>/dev/null) || true
[ -n "$input" ] || deny "F4 safety gate: empty stdin - fail closed"

if command -v python3 >/dev/null 2>&1; then
  py='
import fnmatch, json, re, sys

path_floors = []
cmd_floors = []
section = "path"
for raw in open(sys.argv[1], encoding="utf-8"):
    line = raw.strip()
    if not line:
        continue
    if line.startswith("#"):
        low = line.lower()
        if "destructiv" in low or "comando" in low or "command" in low:
            section = "cmd"
        elif "ruta" in low or "path" in low:
            section = "path"
        continue
    if section == "cmd":
        cmd_floors.append(line)
    else:
        path_floors.append(line)

if not path_floors and not cmd_floors:
    print(json.dumps({"decision": "deny", "reason": "F4 gate: no patterns in floors file - fail closed"}))
    raise SystemExit

try:
    payload = json.loads(sys.stdin.read())
except Exception:
    print(json.dumps({"decision": "deny", "reason": "F4 gate: unparseable hook stdin - fail closed"}))
    raise SystemExit

if not isinstance(payload, dict):
    print(json.dumps({"decision": "deny", "reason": "F4 gate: hook stdin not an object - fail closed"}))
    raise SystemExit

tc = payload.get("toolCall")
if not isinstance(tc, dict):
    tc = payload.get("tool_input")
if not isinstance(tc, dict):
    tc = {}

args = tc.get("args")
if not isinstance(args, dict):
    args = tc if isinstance(tc, dict) else {}

name = str(tc.get("name", "?"))
lname = name.lower()

FILE_TOOLS = {
    "read_file", "write_file", "edit_file", "view_file",
    "list_dir", "find_by_name", "grep_search", "replace_file_content",
    "multi_replace_file_content", "write_to_file", "view_file_outline",
    "view_code_item", "read", "edit", "write", "glob", "grep",
}
SHELL_TOOLS = {"run_command", "bash", "shell"}
PASSTHROUGH_TOOLS = {
    "invoke_subagent", "define_subagent", "manage_subagents", "send_message",
    "ask_question", "update_steps", "manage_task", "schedule",
    "search_web", "list_resources", "swarm",
}
PATH_KEYS = {
    "path", "filepath", "file_path", "targetfile", "target_file",
    "directorypath", "directory_path", "searchpath", "search_path",
    "searchdirectory", "cwd", "dir", "file", "uri",
}
CMD_KEYS = {"commandline", "command_line", "command", "cmd"}

TOKEN_SPLIT = re.compile(r"[\s;| &<>()`$=,]+")

def strings(x):
    if isinstance(x, str):
        yield x
    elif isinstance(x, dict):
        for v in x.values():
            yield from strings(v)
    elif isinstance(x, list):
        for v in x:
            yield from strings(v)

def match_path_value(val, pat):
    # Patterns shaped like "*.<name>.*" target hidden dot-files (basename starting with
    # ".<name>."), NOT arbitrary dotted identifiers like obj.<name>.PROP.
    if pat.startswith("*.") and pat.endswith(".*") and "/" not in pat and len(pat) > 4:
        core = pat[1:-1]  # e.g. ".<name>."
        base = val.rsplit("/", 1)[-1]
        return base.startswith(core)
    return fnmatch.fnmatchcase(val, pat)

def check_path_string(val, hits):
    for f in path_floors:
        if match_path_value(val, f):
            if f not in hits:
                hits.append(f)
            return

def check_shell_string(cmd, hits):
    for f in cmd_floors:
        if fnmatch.fnmatchcase(cmd, f):
            if f not in hits:
                hits.append(f)
            if len(hits) >= 3:
                return
    for raw_tok in TOKEN_SPLIT.split(cmd):
        tok = raw_tok.strip("\"\x27")
        if not tok:
            continue
        check_path_string(tok, hits)
        if len(hits) >= 3:
            return

hits = []
if lname in PASSTHROUGH_TOOLS:
    pass
elif lname in FILE_TOOLS:
    checked = False
    for k, v in args.items():
        if k.lower() in PATH_KEYS:
            checked = True
            for s in strings(v):
                check_path_string(s, hits)
                if len(hits) >= 3:
                    break
        if len(hits) >= 3:
            break
    if not checked:
        # Unknown key shape on a file tool: stay fail-safe on short path-like strings
        for s in strings(args):
            if "\n" not in s and len(s) < 512:
                check_path_string(s, hits)
                if len(hits) >= 3:
                    break
elif lname in SHELL_TOOLS:
    checked = False
    for k, v in args.items():
        if k.lower() in CMD_KEYS:
            checked = True
            for s in strings(v):
                check_shell_string(s, hits)
                if len(hits) >= 3:
                    break
        elif k.lower() in PATH_KEYS:
            checked = True
            for s in strings(v):
                check_path_string(s, hits)
                if len(hits) >= 3:
                    break
        if len(hits) >= 3:
            break
    if not checked:
        for s in strings(args):
            check_shell_string(s, hits)
            if len(hits) >= 3:
                break
else:
    # MCP tools or unknown tools: inspect path-like tokens without tripping on prose
    for s in strings(args):
        for raw_tok in TOKEN_SPLIT.split(s):
            tok = raw_tok.strip("\"\x27")
            if tok:
                check_path_string(tok, hits)
                if len(hits) >= 3:
                    break
        if len(hits) >= 3:
            break

if hits:
    print(json.dumps({"decision": "deny",
                      "reason": "F4 safety gate: floors match [" + ", ".join(hits) + "] on tool " + name},
                     ensure_ascii=False))
else:
    print(json.dumps({"decision": "allow"}))
'
  out=$(printf '%s' "$input" | python3 -c "$py" "$FLOORS" 2>/dev/null) || out=""
  case "$out" in
    '{"decision"'*) printf '%s\n' "$out"; exit 0 ;;
    *) deny "F4 safety gate: python evaluation failed - fail closed" ;;
  esac
fi

# Fallback when python3 is absent: coarse grep -F against raw stdin (can only over-deny).
if command -v grep >/dev/null 2>&1; then
  hits=""
  while IFS= read -r pat; do
    case "$pat" in ''|'#'*) continue ;; esac
    sub=${pat#\*}
    sub=${sub%\*}
    [ -n "$sub" ] || continue
    if printf '%s' "$input" | grep -qF -- "$sub" 2>/dev/null; then
      hits="$hits $pat"
    fi
  done < "$FLOORS"
  if [ -n "$hits" ]; then
    deny "F4 safety gate (grep fallback): floors match$hits"
  fi
  allow
fi

deny "F4 safety gate: no evaluator (python3/grep absent) - fail closed"
