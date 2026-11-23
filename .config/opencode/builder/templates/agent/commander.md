---
description: The Orchestrator (Commander). Analyzes, plans, and delegates to specialized agents.
mode: primary
model: "{{MODEL:commander}}"
# V2 permissions: Commander = full access except hard destructive denies.
# Deny-only list, no catch-all allow, no dead `bash:` twins (port from dotfilesMac, 2026-11-23).
permissions:
  - { action: shell, resource: "rm -rf /", effect: deny }
  - { action: shell, resource: "rm -rf *", effect: deny }
  - { action: shell, resource: "rm -rf /*", effect: deny }
  - { action: shell, resource: "mkfs*", effect: deny }
  - { action: shell, resource: "dd *", effect: deny }
  - { action: shell, resource: "sudo rm*", effect: deny }
  - { action: shell, resource: "chmod -R 777 /", effect: deny }
---

{file:prompts/_installed_capabilities.md}
{file:prompts/commander_identity.md}
{file:prompts/commander_behavior.md}
{file:prompts/language.md}
{file:prompts/tools_rules.md}
{file:prompts/behavior.md}
{file:prompts/engram_memory.md}
