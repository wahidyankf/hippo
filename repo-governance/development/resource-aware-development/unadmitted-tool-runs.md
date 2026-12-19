# Unadmitted Tool Runs

Explicit copy of `ose-rules` commit `eda8925` (`002-unadmitted-tool-runs.md`), re-based: HIPPO's guard and repository
use the same spellings. The rules below describe this repository's guard.

Runs of `oxfmt` and `markdownlint-cli2`, in any mode over any files, need no admission. Each pass is bounded and
restartable, so queueing it behind heavy runs wastes time and saves no capacity. All other compute stays guarded.

## Allowed Spellings

A boundary hook or guard allows exactly these four launcher spellings, where `<tool>` is one of the two tools:

- `npx --no-install <tool>`
- `npm exec --no -- <tool>`, with the `--` optional
- `pnpm exec <tool>`, which runs only a binary the lock file installed and never fetches one
- `pnpm <tool>`, the shorthand for an admitted tool, judged the same way as `pnpm exec <tool>`

A direct call to the installed tool, or a package script that runs only these tools, needs no wrapper either. A package
script that runs its own `./hippo run`, such as `lint`, is started as `pnpm run <script>` with no second boundary.

## Denied Spellings

- `npx --no <tool>`: when the tool is missing it exits 0 without running, so a `--check` gate passes falsely.
- `npm exec --no-install <tool>`: npm only warns and still installs the missing tool.
- `pnpm` verbs that add, fetch, install, or run package code or arbitrary commands: `install`, `i`, `install-test`,
  `it`, `add`, `dlx`, `x`, `create`, `update`, `up`, `upgrade`, `fetch`, `rebuild`, `rb`, `remove`, `rm`, `uninstall`,
  `un`, `uni` (an alias of uninstall), `ci`, `clean-install`, `ic`, `install-clean`, `pipeline`, `recursive`, `multi`,
  `m`, and `deploy`. The guard judges the verb after pnpm's global flags, including the value-taking ones such as `-C`,
  `--filter`, `--store-dir`, and `--lockfile-dir`.
- `pnpm` verbs that grant build scripts, change dependencies or their patches, pack or publish a package, or fetch a
  runtime or launcher: `approve-builds` and `approve`, and `permissions`, which grants the same; `link` and `ln` (an
  alias of link), `unlink`, `dislink`, `dedupe`; `patch`, `patch-commit`, `patch-remove`, and `edit`, whose help text is
  empty; `pack`, `pack-app`, `publish`, `stage`, `version`, and `prune`; `doctor`, whose `--benchmark` times installs;
  `init`, whose `--init-package-manager` fetches pnpm; `shim`, `setup`, `env`, `runtime`, `rt`, and `self-update`.
- `pnpm with`, which runs another pnpm version, and `pnpm store`, whose `add` fetches packages. The guard denies the
  whole `store` verb.
- `pnpm pm <verb>`, which reaches pnpm's own verbs by another name. The guard judges it as an exec and denies it.
- Any other word that is not a pnpm command, such as `pnpm fakebin` or the script shorthand `pnpm lint`. pnpm runs the
  package script of that name if one exists, and otherwise a binary from `node_modules/.bin`. The guard cannot read
  package scripts, so it denies such a word. Run a script with `pnpm run <script>` and a tool with `pnpm exec <tool>`.
- `pnpx` and `pnx`, the dlx spellings under other bin names, and `yarn`, except its `run` and `test` runners. `pn` is
  pnpm's short bin name, so every pnpm rule above applies to `pn` too.
- A version suffix such as `oxfmt@0.82.0`, a path, any other tool, any other flag before the tool, and a quoted tool
  name, which fails closed.
- A compound line in which any other segment is guarded compute.

## Enforcement

**Unenforced by decision** for ad hoc runs, because a pass that skips admission harms no shared capacity. The guard and
any native hook allow the four launcher spellings for those two tools and deny the rest. The guard checks the first word
of each segment, and it also judges the program that `xargs` or `find -exec` launches. It does not judge a command
string handed to `bash -c` or `sh -c`, so a guarded verb inside one runs unjudged; that gap predates this rule and stays
open here.

The guard allows the pnpm read and registry verbs, and the script runners `run`, `run-script`, `test`, `t`, `tst`,
`start`, `stop`, `restart`, `tasks`, and `clean`. A script runner runs a package.json entry that carries its own
boundary, as `pnpm run lint` does, so the guard does not judge what that entry runs. The read verbs checked against
their help text are `outdated`, `audit`, `ignored-builds`, `view` (`v`), `search`, `import`, `catalog`, `lane`,
`change`, `sbom`, and `fund`; none names an install, fetch, or script step. The registry-write verbs (`unpublish`,
`deprecate`, `dist-tag`) change the registry, not this machine, and stay allowed.

npm's branch allows `npm dedupe` and `npm link`. The guard denies `pnpm dedupe` and `pnpm link`, because pnpm's versions
install packages and run lifecycle scripts, so pnpm is stricter here than npm. Any pnpm verb whose behaviour the guard
has not traced is denied under `pnpm` and under its short name `pn`, which fails closed.

`corepack` is judged by the program it launches. `corepack pnpm`, `corepack pn`, `corepack pnpx`, `corepack pnx`,
`corepack yarn`, and `corepack npm` take the arm for that program, and `corepack enable` and `corepack disable` pass.
Every other corepack subcommand, such as `prepare` or `use`, fetches a package manager, so it is denied.
