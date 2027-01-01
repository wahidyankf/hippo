# Tests

The suites beyond the package tests in [internal/](../internal/README.md). Each directory is one suite or one support
package, and the [gate registry](../repo-config.yml) names the commands that run them.

## Directory Map

- [architecture/](architecture/) — import and layering rules, checked from Go syntax.
- [artifacts/](artifacts/) — shell proofs for the release assets, the pinned ShellCheck, the worktree layout, and the
  ignored paths.
- [bdd/](bdd/) — runs the Gherkin corpus in [specs/behaviours/](../specs/behaviours/README.md) at the unit, integration,
  and end-to-end levels.
- [contract/](contract/) — the behaviour adapters and compliance gates that the corpus runs against.
- [coverage/](coverage/) — the coverage threshold helper that the quick gate runs.
- [e2e/](e2e/) — end-to-end suites that build the candidate binary and run it against released versions.
- [exemptionproof/](exemptionproof/) — checks that every behaviour exemption and platform binding names a test that
  proves its rule at another level.
- [integration/](integration/) — integration suites that run the real binary on the host.
- [support/](support/) — shared helpers for the suites, including isolated runs and the scenario drivers.
- [unit/](unit/) — unit suites for the behaviour that the unit level covers.
