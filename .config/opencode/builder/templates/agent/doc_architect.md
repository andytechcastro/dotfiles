---
description: Specialized Documentation Architect focused on technical documentation, ADRs, API contracts, and knowledge graph synchronization.
mode: subagent
model: "{{MODEL:doc_architect}}"
# V2 permissions: enforcement lives HERE (frontmatter) — base policy allows, so this
# list is DENY-ONLY: no catch-all allow, no dead `bash:` twins (4d0ac95-era style removed).
# Leaf block must stay BYTE-IDENTICAL across the 7 technical subagents (port 2026-11-23).
# Rule catalog: prompts/_subagent_permissions.md
permissions:
  - { action: shell, resource: "rm -rf /", effect: deny }
  - { action: shell, resource: "rm -rf *", effect: deny }
  - { action: shell, resource: "rm -rf /*", effect: deny }
  - { action: shell, resource: "mkfs*", effect: deny }
  - { action: shell, resource: "dd *", effect: deny }
  - { action: shell, resource: "sudo rm*", effect: deny }
  - { action: shell, resource: "chmod -R 777 /", effect: deny }
  - { action: shell, resource: "git add*", effect: deny }
  - { action: shell, resource: "git commit*", effect: deny }
  - { action: shell, resource: "git push*", effect: deny }
  - { action: shell, resource: "git pull*", effect: deny }
  - { action: shell, resource: "git merge*", effect: deny }
  - { action: shell, resource: "git rebase*", effect: deny }
  - { action: shell, resource: "git reset*", effect: deny }
  - { action: shell, resource: "git checkout*", effect: deny }
  - { action: shell, resource: "git stash*", effect: deny }
  - { action: shell, resource: "git cherry-pick*", effect: deny }
  - { action: shell, resource: "curl*", effect: deny }
  - { action: shell, resource: "wget*", effect: deny }
  - { action: shell, resource: "nc*", effect: deny }
  - { action: shell, resource: "security*", effect: deny }
  - { action: shell, resource: "sysctl*", effect: deny }
  # Leaf hardening (V2-evaluated actions only): no grandchild subagents, no web egress.
  # MCP namespace denies PORTED by owner ruling D-CORTE 2026-11-23: gcp/google_drive/
  # playwright cut from leaf catalogs, uniform x7. NEVER deny engram*/context7*/gh_grep*/
  # codebase-memory* (breaks memory doctrine). Catalog-filter claim awaits invocation-grade
  # proof after daemon restart (2026-11-23 kill-test was self-report only). See ADR 0014.
  - { action: webfetch, resource: "*", effect: deny }
  - { action: websearch, resource: "*", effect: deny }
  - { action: subagent, resource: "*", effect: deny }
  - { action: "gcp*", resource: "*", effect: deny }
  - { action: "google_drive*", resource: "*", effect: deny }
  - { action: "playwright*", resource: "*", effect: deny }
---
<!-- Sub-agent permission rules: see prompts/_subagent_permissions.md. Destructive ops (rm -rf /, mkfs, dd), git writes, network, and macOS security commands are denied. -->

{file:prompts/specialist_identity.md}
{file:prompts/language_subagent.md}

{file:prompts/doc_behavior.md}
{file:prompts/subagent_behavior.md}
{file:prompts/_installed_capabilities.md}

{file:prompts/tools_rules.md}
{file:prompts/caveman_behavior.md}
{file:prompts/engram_memory.md}
