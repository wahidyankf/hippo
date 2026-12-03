# Command Code Bindings

The Command Code profile in [`repo-config.yml`](../repo-config.yml) selects native leaf agents. Their adapters import
the authoritative definitions in [`agents/`](../agents/README.md).

The adapters under `agents/` here are machine-local and ignored by Git. Generate them with
`./rhino harness adapters generate --local`; the session-start hook also does. The committed profile pins no model; a
[local override](../repo-governance/conventions/structure/local-configuration.md) may. Change the canonical definitions
or profile instead of editing generated routes.

## Repository Policy

- [Settings](settings.json) — One native repository policy endpoint and the session-start adapter generation.
- [Hooks](hooks/README.md) — Its transport and selector regression.

Personal approval defaults and FERRET capture belong to global configuration.

## Local Personal State

`taste/` and `settings.local.json` are ignored local state. Keep personal taste data and local settings untracked.
Shared repository policy stays in [`settings.json`](settings.json).
