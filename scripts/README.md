# Scripts

Shell and Node helpers for HIPPO's gates, workflows, and release build. The [gate registry](../repo-config.yml) and the
[workflows](../.github/workflows/) run these entries, and the [public-safety](public-safety/) tree holds the outbound
screen with its own test suite.

## Directory Map

- [build-release.sh](build-release.sh) — builds every supported release asset from a clean clone of one commit.
- [check-commit-message.sh](check-commit-message.sh) — validates the commit message that Rhino projects from a hook file
  or a pull-request range.
- [check-js-toolchain.mjs](check-js-toolchain.mjs) — checks the CI install commands, the Node.js and pnpm version
  sources, the type-check configuration, and the oxlint categories.
- [check-js-toolchain.test.mjs](check-js-toolchain.test.mjs) — regression tests for the JavaScript toolchain checker.
- [check-markdown-line-length.sh](check-markdown-line-length.sh) — enforces the 120-column Markdown line limit.
- [check-tool-versions.mjs](check-tool-versions.mjs) — checks that the python3, jq, and uv commands report the versions
  `.mise.toml` pins.
- [check-tool-versions.test.mjs](check-tool-versions.test.mjs) — regression tests for the tool-versions checker, with
  fake tools on PATH.
- [check-tracked-paths.sh](check-tracked-paths.sh) — refuses a forbidden path anywhere in the Git index.
- [check-tracked-paths.test.sh](check-tracked-paths.test.sh) — tests the tracked-path guard against the declared policy,
  one fixture repository per case.
- [check-worktree-layout.sh](check-worktree-layout.sh) — refuses tracked instructions that prescribe a sibling worktree
  directory.
- [format-check.sh](format-check.sh) — runs the Go formatter pair in check-only mode, without rewriting the worktree.
- [format-staged.sh](format-staged.sh) — formats exactly the paths that Rhino selects.
- [format-staged.test.sh](format-staged.test.sh) — regression tests for staged formatting.
- [pip-audit.sh](pip-audit.sh) — audits the hashes of the locked Python tools against the advisory database.
- [public-safety/](public-safety/) — the outbound screen for published text, names, and content.
- [release-archive/](release-archive/) — a Go program that writes one reproducible release archive.
- [security-scanners/](security-scanners/) — the local Semgrep rules and their rule tests.
- [retire-ci-node-npm.mjs](retire-ci-node-npm.mjs) — removes the bundled npm from the CI Node image before the frozen
  install.
- [shell-files.sh](shell-files.sh) — prints the one list of shell files that the formatter and the analyser share.
- [shell-lint.sh](shell-lint.sh) — runs the pinned ShellCheck with every optional check enabled.
- [shellcheck.sh](shellcheck.sh) — the pinned ShellCheck wrapper that every analysis dispatches through.
- [retire-ci-node-npm.test.mjs](retire-ci-node-npm.test.mjs) — regression tests for the npm retirement script, run with
  its coverage floor by the JavaScript toolchain tests.
- [test-integration.sh](test-integration.sh) — the integration gate: the integration package with the race detector, and
  the integration behaviour suite.
- [test-loaded.sh](test-loaded.sh) — the gate that runs HIPPO's own suite on a deliberately loaded host.
- [test-quick.sh](test-quick.sh) — the quick gate: lint, the unit suites, and the coverage floor.
