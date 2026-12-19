# Working Tree

What stays out of history, and why each entry is there.

## Always Ignored

- **Generated binaries.** `hippo`-derived builds, `dist/`, anything a compiler produced. A binary in history is a binary
  nobody can verify against the source that made it.
- **Coverage output.** `coverage/`. It is a measurement of one run on one machine.
- **Machine-local configuration.** `hippo.local.json` and anything like it. It names a workstation; the tracked
  `hippo.local.json.example` is the shape without the machine.
- **Machine-local customization.** Every `*.local.yml`, such as `repo-config.local.yml` and `agent-context.local.yml`.
  Only their examples are tracked; see [value homes](structure/value-homes.md).
- **Generated agent adapters.** The agent folders under `.claude/`, `.codex/`, `.opencode/`, `.commandcode/`,
  `.agents/`, and `.pi/`, and the generator's transaction folders; see
  [machine-local adapters](coding-harness-contract/001-machine-local-adapters.md). Instruction and skill adapters stay
  tracked.
- **Protected paths.** Environment files and `secrets/` and `credentials/` folders, in any letter case, except
  `.env.example`.
- **Runtime evidence.** The guard's coordination ledger, leases, and bounded evidence records. They describe a host,
  which [data safety](public-repository-data-safety.md) prohibits publishing.
- **`local-tmp/`.** Scratch. Nothing here is authoritative and nothing here is a plan.
- **`generated-reports/`.** Requested audits and reports. Useful, dated, and not a specification — a report is never
  cited as the reason a rule exists.
- **`node_modules/`.** Locked by `pnpm-lock.yaml`, restored by `pnpm install --frozen-lockfile`.
- **`worktrees/`.** Every registered task checkout is contained here and remains outside the primary checkout's Git
  status and repository scans. See [worktree location](worktree-location.md).

## Verifying

`.gitignore` is checked by behaviour, not by inspection: scenarios assert that generated binaries, coverage,
machine-local configuration, and runtime evidence are all ignored, and that the example configuration is tracked. Adding
an ignored path means adding it to that inventory too, or the rule is only as strong as the next reader's memory.
`tests/artifacts/run.sh` holds the repository inventory, and the `staged-environment` gate refuses a forbidden path that
was force-added.
