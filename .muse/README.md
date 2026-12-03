# Native Repository Binding

Muse reads project instructions (`AGENTS.md`) and project skills (`.agents/skills/`) natively. Its agent adapters are
generated into `.agents/agents/` on each machine and ignored by Git. This directory registers one repository policy
endpoint for `PreToolUse`, adapts the endpoint's decision to the exit-status contract Muse honors, and generates the
adapters at session start.

## Contents

- [Hooks](hooks.json) — One repository policy endpoint with a 30-second timeout, and adapter generation at session
  start.
- [Hooks](hooks/) — Exit-status policy adapter and its behavior regression.

Repository policy remains local; model choice and approval defaults belong to the operator's own configuration. Source
settings alone do not prove installed CLI discovery or live execution.
