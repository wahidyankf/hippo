# Gate inventory

Every check that guards a change to HIPPO, one row each. [`repo-config.yml`](../../repo-config.yml) declares the gates,
and `./rhino gate list` prints them by surface. The workflows are in [`.github/workflows/`](../../.github/workflows/).

An earlier contributor inventory was removed when this repository became a satellite repository. This page replaces it.

## Declared gates

Surfaces: `pc` is pre-commit, `cm` is commit-msg, `pp` is pre-push, `pr` is pull-request, and `main` runs after a merge.
A script named without a directory is in `scripts/`. Arguments that are left out are in `repo-config.yml`. "In RHINO"
means that the check and its tests belong to the pinned RHINO release. "Its `.test.sh` file" is the file of the same
name with that suffix.

| Gate                  | Surface  | Scope              | Command                          | Tests                  |
| --------------------- | -------- | ------------------ | -------------------------------- | ---------------------- |
| public-safety-tree    | pr       | tracked tree       | `public-safety/check.sh`         | `public-safety/tests/` |
| public-safety-message | pr       | range messages     | `public-safety/check.sh`         | `public-safety/tests/` |
| public-safety-range   | pp, pr   | push or PR range   | `public-safety/check.sh`         | `public-safety/tests/` |
| public-safety-tests   | pr       | the leak scanner   | `public-safety/tests/run.sh`     | is the test suite      |
| format-staged         | pc, pr   | staged, PR files   | `format-staged.sh`               | its `.test.sh` file    |
| staged-environment    | pc, pr   | Git index          | `check-tracked-paths.sh`         | its `.test.sh` file    |
| commit-message        | cm, pr   | commit messages    | `check-commit-message.sh`        | none                   |
| shell-lint            | pr       | shell files        | `shell-lint.sh`                  | `tests/support/`       |
| quick                 | pr, main | Go, behaviours     | `test-quick.sh`                  | `tests/support/`       |
| markdown-line-length  | pr       | tracked Markdown   | `check-markdown-line-length.sh`  | none                   |
| repo-config           | pr       | repo-config.yml    | `rhino repo-config validate`     | in RHINO               |
| word-budget           | pr       | entry documents    | `rhino governance word-budget`   | in RHINO               |
| directory-map         | pr       | behaviour specs    | `rhino governance directory-map` | in RHINO               |
| frontmatter           | pr       | all Markdown       | `rhino md frontmatter`           | in RHINO               |
| heading-hierarchy     | pr       | all Markdown       | `rhino md heading-hierarchy`     | in RHINO               |
| naming                | pr       | all Markdown       | `rhino md naming`                | in RHINO               |
| readme-index          | pr       | six source trees   | `rhino md readme-index`          | in RHINO               |
| internal-links        | pr       | Markdown links     | `rhino md internal-link`         | in RHINO               |
| mermaid               | pr       | Mermaid diagrams   | `rhino md mermaid`               | in RHINO               |
| worktree-layout       | pr       | instructions       | `check-worktree-layout.sh`       | `tests/artifacts/`     |
| format-check          | pr       | all sources        | `pnpm run format:check`          | none                   |
| js-lint               | pr       | JavaScript         | `pnpm exec oxlint`               | js-toolchain tests     |
| js-typecheck          | pr       | script JavaScript  | `pnpm exec tsc -p tsconfig.json` | none                   |
| js-audit              | pr       | Node lockfile      | `pnpm audit --audit-level=low`   | none                   |
| js-toolchain          | pr       | toolchain, CI      | `check-js-toolchain.mjs`         | its `.test.mjs` file   |
| js-toolchain-tests    | pr       | npm, toolchain     | `node --test`                    | is the test suite      |
| tool-versions         | pr       | python3, uv, jq    | `check-tool-versions.mjs`        | its `.test.mjs` file   |
| tool-versions-tests   | pr       | version check      | `node --test, 99% floor`         | is the test suite      |
| format-staged-tests   | pr       | staged formatting  | `format-staged.test.sh`          | is the test suite      |
| hook-transport-tests  | pr       | tracked-path guard | `check-tracked-paths.test.sh`    | is the test suite      |
| architecture-tests    | pr       | Go import layers   | `go test ./tests/architecture`   | is the test suite      |
| contract-tests        | pr       | behaviour adapters | `go test -race ./tests/contract` | is the test suite      |
| exemption-proof       | pr       | behaviour specs    | `go run ./tests/exemptionproof`  | is the test suite      |
| artifact-tests        | pr       | ignores, assets    | `tests/artifacts/run.sh`         | is the test suite      |
| gate-wiring           | pr       | hooks, workflows   | `rhino gate wiring validate`     | in RHINO               |
| test-integration      | pr, main | integration tests  | `pnpm run test:integration`      | is the test suite      |
| test-e2e              | main     | end-to-end tests   | `pnpm run test:e2e`              | is the test suite      |
| vuln-scan             | pr, main | called Go code     | `go tool govulncheck ./...`      | none                   |
| pip-audit             | pr       | Python lock        | `pip-audit.sh`                   | none                   |
| semgrep               | pr       | JavaScript         | `uv run semgrep scan`            | semgrep-rule-tests     |
| semgrep-rule-tests    | pr       | Semgrep rules      | `uv run semgrep --test`          | is the test suite      |

## Workflow-only checks

These run in a workflow and are not entries of the gate registry.

| Check                   | When        | Scope                  | Command            | Tests              |
| ----------------------- | ----------- | ---------------------- | ------------------ | ------------------ |
| Pinned RHINO bootstrap  | pr          | pin or workflow change | `./rhino version`  | none               |
| Release build           | pr, main    | four release archives  | `build-release.sh` | `tests/artifacts/` |
| Test on macOS 15        | main        | the main gates         | `rhino gate run`   | as per gate        |
| Release reproducibility | main        | archives across hosts  | `build-release.sh` | `tests/support/`   |
| Loaded host             | nightly     | suite under load       | `test-loaded.sh`   | `tests/support/`   |
| Release                 | version tag | published assets       | `release.yml`      | `tests/support/`   |
| quality-gate            | pr          | all pull-request jobs  | aggregate job      | none               |

`quality-gate` is the one check that protected `main` requires. It fails unless every other pull-request job succeeded.

## Dependency scans

The repository owner owns every scan. A finding blocks the merge. Fix it by upgrading the dependency or by pinning a
patched release with an override. A waiver is allowed only when it records the finding, the reason, and a revisit date
in [security-waivers.md](./security-waivers.md).

| Gate      | Owner            | Failure handling                                                       |
| --------- | ---------------- | ---------------------------------------------------------------------- |
| js-audit  | repository owner | Blocks merge. Upgrade, override, or record a dated waiver.             |
| vuln-scan | repository owner | Blocks merge. A failure on `main` needs a fix before the next release. |
| pip-audit | repository owner | Blocks merge. Upgrade, override, or record a dated waiver.             |

## Security rules

| Rule or check                            | Mark           | How or why                                |
| ---------------------------------------- | -------------- | ----------------------------------------- |
| Exact dependency pins and lockfiles      | adopted        | Go, pnpm, and uv are exact and locked.    |
| Seven-day release age                    | adopted        | pnpm refuses newer ones; uv has a cutoff. |
| Go vulnerability scan                    | adopted        | `vuln-scan` runs `govulncheck`.           |
| Node advisory audit, all severities      | adopted        | `js-audit`.                               |
| Python advisory audit                    | adopted        | `pip-audit` over the locked tools.        |
| Go static security scan                  | adopted        | `gosec`, in `quick` via golangci-lint.    |
| JavaScript static security scan          | adapted        | Local Semgrep rules; no registry.         |
| Shell static analysis                    | adopted        | `shell-lint` runs every ShellCheck check. |
| Secret and leak scan at push and PR      | adopted        | The public-safety gates.                  |
| Protected `main` with one required check | adopted        | `quality-gate`.                           |
| Access-control code scan                 | not applicable | A local CLI with no accounts or server.   |

The Semgrep rules cover injection through `eval`, `Function`, `vm`, and child processes, unsafe deserialisation,
hard-coded secrets, and world-writable file modes. They do not cover access control.

Load testing: not applicable yet, planned with k6.
