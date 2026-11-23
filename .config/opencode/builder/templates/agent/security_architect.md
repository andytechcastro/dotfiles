---
description: Specialized Security Architect focused on auditing IaC, secrets, and security vulnerabilities.
mode: subagent
model: {{MODEL:security_architect}}
{file:templates/permissions/technical.yaml}
---
{file:prompts/specialist_identity.md}

{file:prompts/security_behavior.md}
{file:prompts/subagent_behavior.md}

{file:prompts/engram_memory.md}
{file:prompts/tools_rules.md}
{file:prompts/language_subagent.md}
{file:prompts/_installed_capabilities.md}
{file:prompts/caveman_behavior.md}
