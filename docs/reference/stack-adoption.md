# Stack adoption

The stacks HIPPO uses, the exact pins, and each place where it departs from the shared `ose-projects` baseline.

## Pins

- Go (`go.mod`): Go 1.27.5, golangci-lint 2.16.0, `golang.org/x/tools` 0.54.0, govulncheck (`golang.org/x/vuln` 1.7.0),
  NilAway, gofumpt 0.12.0, and shfmt 3.14.0.
- JavaScript (`.mise.toml` and `package.json`): Node.js 24.24.0 and pnpm 12.29.0.
- JavaScript tools (`package.json`): TypeScript 7.0.2, which checks the JavaScript, oxlint 1.97.0, oxlint-tsgolint
  7.0.2009, oxfmt 0.82.0, markdownlint-cli2 0.23.3, commitlint 21.2.2, and husky 9.1.7.
- Shell (`shellcheck.lock`): ShellCheck 0.11.0.
- Python, for tools only (`.mise.toml`): Python 3.14.11 and uv 0.13.15.
- Python tools (`pyproject.toml` and `uv.lock`): Semgrep 1.189.0 and pip-audit 2.10.1.
- Shared tooling (`.mise.toml`): mise 2026.12.6 or later and jq 1.8.2.
- RHINO (`rhino.lock`): 0.20.0.

## Deviations

- uv 0.13.15 instead of 0.13.1. 0.13.1 has published advisories, so a newer pin is the exception.
- No Ruff, Pyright, or pytest. No Python source is tracked; Python only runs Semgrep and pip-audit.
- Six golangci-lint style linters stay off. They are listed below with their reasons.
- JavaScript lint and type checks are separate gates, `js-lint` and `js-typecheck`. `test:quick` covers Go.
- Semgrep rule test inputs are not linted or type-checked. Their lines must hold the bad patterns.
- The unused v0.8.5 preparation still downloads its archive. No end-to-end suite runs it.

The linters that stay off, with the reason that [`.golangci.yml`](../../.golangci.yml) records:

- `wsl_v5`: blank-line cuddling is style churn; gofumpt owns whitespace and statement layout.
- `funcorder`: methods are ordered by lifecycle flow, not by export visibility.
- `lll`: gofmt deliberately does not wrap long declarations or composite literals.
- `nlreturn`: a mandatory blank line before a return adds no signal.
- `noinlineerr`: an inline error check keeps the error in its smallest scope.
- `tagliatelle`: evidence and session formats are camelCase JSON wire contracts.

`exhaustruct`, `gomodguard`, and `wsl` are also off because they are deprecated and have replacements.
