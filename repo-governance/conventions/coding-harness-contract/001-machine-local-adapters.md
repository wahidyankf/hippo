# Machine-Local Adapters

Adapted from the `ose-rules` standard Machine-Local Agent Adapters at `43d7a58`.

## What the Repository Declares

- `harness.machine-local` declares every agent-adapter family machine-local and names the
  [local override](../structure/local-configuration.md) and its example.
- Git ignores `.claude/agents/`, `.codex/agents/`, `.opencode/agents/`, `.commandcode/agents/`, `.agents/agents/`,
  `.pi/agents/`, the generator's transaction folders, and `*.local.yml`.
- The staged-path guard, [`scripts/check-tracked-paths.sh`](../../../scripts/check-tracked-paths.sh), refuses those
  paths, environment files, and secret folders anywhere in the Git index, before a commit and in the pull-request gate.
- At the root and nested, the guard also refuses `hippo.local.json`, `.claude/settings.local.json`,
  `.commandcode/settings.local.json`, `.commandcode/taste/**`, and `.serena/**`. The tracked `.serena/project.yml` and
  `.serena/README.md` are named in `allowed`. `environment.staged` in [`repo-config.yml`](../../../repo-config.yml)
  holds the full list.

## What Must Tolerate Absence

A fresh clone and a CI runner hold no agent adapter. No document links into a generated folder, formatters and linters
ignore those folders, and a test reads the canonical `agents/` sources or generates adapters in a disposable copy.

## On Your Machine

Run `./rhino harness adapters generate --local`, or let the [hooks](002-adapter-generation-hooks.md) do it.
`pnpm install --frozen-lockfile` generates them in a new clone or worktree. Generation overwrites only files its own
record lists.

**Warning:** the first pull that moves a clone past the change that made adapters machine-local deletes the formerly
tracked adapters. Run generation afterwards.

## Enforcement

The adapter validator refuses a tracked adapter, a tracked local file, and an invalid example. The guard refuses any
forbidden path the index holds. Tolerating absence is held by running the gates from a fresh clone, as CI does.
