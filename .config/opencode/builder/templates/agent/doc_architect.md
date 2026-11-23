---
description: Specialized Documentation Architect focused on technical documentation, ADRs, API contracts, and knowledge graph synchronization.
mode: subagent
model: {{MODEL:doc_architect}}
{file:templates/permissions/technical.yaml}
---
{file:prompts/specialist_identity.md}

{file:prompts/doc_behavior.md}
{file:prompts/subagent_behavior.md}

{file:prompts/engram_memory.md}
{file:prompts/tools_rules.md}
{file:prompts/language_subagent.md}
{file:prompts/_installed_capabilities.md}
{file:prompts/caveman_behavior.md}
