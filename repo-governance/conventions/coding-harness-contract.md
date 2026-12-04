# Coding Harness Contract

One canonical instruction body, expressed in each harness's own surface. Harnesses do not get their own rules; they get
their own spelling of the same rules.

[`repo-config.yml`](../../repo-config.yml) declares six profiles: Claude Code, Codex, OpenCode, Command Code, Muse, and
Pi. `./rhino harness adapters validate` compares every committed adapter with the canonical sources.

## The Canon

- **Instructions**: root [`AGENTS.md`](../../AGENTS.md). It is the only instruction body. Every other harness-facing
  instruction file is an adapter that routes to it and adds nothing.
- **Skills**: `.agents/skills/<name>/SKILL.md`. Muse, Codex, OpenCode, Command Code, and Pi read that path natively;
  Claude Code does not read it and receives the generated native route instead.
- **Agents**: `agents/<name>.md`, carrying its own declaration — its tier, the capabilities it needs, the constraints it
  keeps, and any agents it dispatches.

## Adapters

An adapter exists only where a harness needs a native route or agent representation. It routes and declares; it never
restates the canonical body.

| Adapter family                                    | Where it lives                                           |
| ------------------------------------------------- | -------------------------------------------------------- |
| instruction adapter (`CLAUDE.md`)                 | committed                                                |
| skill adapters (`.claude/skills/`)                | committed                                                |
| agent adapters, with their catalog and provenance | machine-local: generated per machine and never committed |

Agent adapters are machine-local because each carries a model and effort that a person may choose; see
[Machine-Local Adapters](coding-harness-contract/001-machine-local-adapters.md).

Where a harness translates a capability into its own vocabulary — a tool list or permission map — the translation is
declared in configuration and checked. A denial weakened in an adapter is a finding, not a local preference. A profile
that cannot give a grant declares it unsupported: Pi has no web tool, so agents that need `network` are not rendered for
Pi, and each run names them. Serena and new destination routing are deferred for Codex 0.161. Its [release role
loader][role] omits MCP overrides, and native shell hooks omit the requested working directory. No role-local MCP
capability enforcement is claimed.

[role]: https://github.com/openai/codex/blob/979011409de0a60b52f179721948e65531d26144/codex-rs/core/src/agent/role.rs

Adapters are generated from the canon only by `./rhino harness adapters generate`, never by a repository-local generator
or hand edit. The writer and judge stay apart: generation writes the declared transaction, and
`./rhino harness adapters validate` judges it.

## Prohibited Instruction Sources

Files that would compete with the canon remain prohibited. A second instruction file does not add rules; it splits them,
and the reader has no way to know which half they got. The adapter validator proves generated-adapter ownership; it does
not claim to scan arbitrary nested instruction filenames, so that broader product check must not be claimed as
adapter-validation evidence.

Changing any of this follows [harness propagation](../workflows/quality/harness-propagation.md).

## Repository Policy

Native policy bindings invoke [`scripts/agent-policy-hook.sh`](../../scripts/agent-policy-hook.sh) for this physical
checkout. Claude Code, OpenCode, Command Code, and Muse cross-repository operations use neutral destination routing;
Muse converts decisions to exit statuses. Pi sends every tool call to the same endpoint through its
[extension](coding-harness-contract/003-pi-policy-extension.md). OpenCode Serena registration is deferred; Claude Code
and Command Code retain semantic integration. A document states that a harness binding invokes the policy only where a
hook, plugin, or extension tracked in this repository does so. Protected-path data lives in
[`.agents/agent-policy.json`](../../.agents/agent-policy.json); semantic indexing exclusions live in the tracked
[Serena project config](../../.serena/project.yml). Shared MCP and capture integrations remain user-global.

## Modules

1. [Machine-Local Adapters](coding-harness-contract/001-machine-local-adapters.md)
2. [Adapter Generation Hooks](coding-harness-contract/002-adapter-generation-hooks.md)
3. [Pi Policy Extension](coding-harness-contract/003-pi-policy-extension.md)
