---
description: Indexes canonical agent and skill sources and repository tool policy
when_to_use: Use when locating canonical definitions or the repository-owned tool endpoint
---

# Canonical Agent Directory

- [`agents/`](../agents/README.md) contains canonical agent definitions, each declaring only a portable `tier`.
- [`skills/`](skills/README.md) contains canonical skill definitions, read directly by Muse, Codex, OpenCode, Command
  Code, and Pi. Claude Code reads only its committed `.claude/skills/` routes.
- The generated `agents/<id>/AGENT.md` adapters under this directory are machine-local and ignored by Git. They are read
  as project subagents only by Muse. Their `model:` and `effort:` pins come from the `muse` profile's tier mapping, or
  from this machine's local override, never from authored content.
- [`agent-policy.json`](agent-policy.json) declares protected and permitted paths for the repository-owned
  [`agent-policy-hook.sh`](../scripts/agent-policy-hook.sh), and OpenCode through
  [`.opencode/plugins/agent-policy.ts`](../.opencode/plugins/agent-policy.ts). Security and resource obligations remain
  in governance.
