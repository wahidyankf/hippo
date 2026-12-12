---
description: >-
  Records nilness, exhaustive maps, scoped exhaustruct_v5, pinned NilAway/exclusions, no-finding domain literal
  analysis, and gochecksumtype targets beyond golangci-lint defaults.
when_to_use: >-
  Use when changing `.golangci.yml`, the NilAway line in `scripts/test-quick.sh`, a `//nolint:nilaway` or `#nosec G702`
  directive, or the domain literal analysis.
---

# Go Analysis Gates

Go choices/reasons under [repository adapter](../repository-adapter.md). Commands:
[`.golangci.yml`](../../../../../.golangci.yml), [`scripts/test-quick.sh`](../../../../../scripts/test-quick.sh);
versions: [`go.mod`](../../../../../go.mod).

## golangci-lint Settings

- linters: all enabled after `gofumpt`/`goimports`, stronger than the standard; disabled linters state reasons in
  `.golangci.yml`. golangci-lint is pinned in `go.mod`'s `tool` block and runs as `go tool golangci-lint`.
- exclusions: each rule in `.golangci.yml` states its reason and stays narrow: tests skip `err113`, `mnd`, and
  `wrapcheck`; the core-clock `forbidigo` rule judges only the domain and application; only `main` may call `os.Exit`,
  and tests may read the clock and exit; tests skip the named `gosec` rules G101, G122, G204, G302, G304, G306, and
  G703; the `internal/adapters/system` host seam returns the standard library's errors unwrapped; `mnd` skips a number
  set on a keyed composite-literal field, which the key already names.
- `errcheck`: blank assignments and unchecked type assertions count. A deliberate discard carries
  `//nolint:errcheck // <reason>`; tests check setup and teardown errors with the test handle instead.
- `noctx`: tests start commands under the test context. The production starts in `internal/adapters/conformance` and
  `internal/adapters/runtime` keep `exec.Command`, because their owners signal and reap the whole process group. Two
  test fakes in `internal/adapters/runtime/run_test.go` mirror that start and keep it too. Each keeps a reasoned
  `//nolint:noctx`.
- `govet`: nondefault `nilness` detects dereferences of known-nil pointers.
- `exhaustive`: `switch`, map literals (`mapliteral`), and type switches (`typeswitch`) require every member, forcing
  decisions on additions; see `retryable` in `internal/status/status.go`. An empty map is made with `make`.
- `exhaustruct_v5`: `explicit-mode: true`; one `enforce-patterns` regex per closed domain struct matches full
  `import/path.TypeName`. Missing fields forge values; checking every literal would restore the fixture brittleness
  behind disabled `exhaustruct`.
- `gochecksumtype`: enabled without `//sumtype:decl` targets: domain concepts are scalar enums covered by `exhaustive`.
  The first sealed interface needs no configuration change.
- `depguard`: production stays within the standard library, Cobra, the HIPPO module, and `golang.org/x/sys`; test
  support additionally admits the Godog harness. No Charm, Bubbles, or terminal framework remains after the TUI removal.
  The `unit-scope` rule denies `os/exec`, `net`, `database/sql`, `math/rand`, `math/rand/v2`, and `crypto/rand` in every
  test file outside `*_integration_test.go`, `tests/integration`, and `tests/e2e`: a unit test starts no process, opens
  no socket or database, and stays deterministic.
- `ireturn`: no exclusions; helpers, constructors, and all other files return concrete types:
  [Lint Strictness](../../checks/lint-strictness.md).
- `G702`: no inline `#nosec G702` waivers remain after the TUI removal; every `exec.Command` call stays checked under
  [Lint Strictness](../../checks/lint-strictness.md).

## NilAway

- runner: `go.uber.org/nilaway/cmd/nilaway` in `go.mod`'s `tool` block; no tags, so pseudo-versioned. Run directly after
  golangci-lint. This separate tool tracks cross-function/package nil flow beyond per-function `nilness`.
- pins: review `go.mod` diffs: minimal version selection can raise shared modules. The first pin raised production
  `golang.org/x/sys`: [Dependency Selection](../../../dependency-selection.md).
- output: plain; diagnostic `3`/loading failure `1` stop the gate. Never `-json`: findings exit `0`.
- scope: `-include-pkgs` selects this module, excluding dependency repairs.
- exclusions: colocated `//nolint:nilaway // <reason>`, never `-exclude-errors-in-files`, per
  [Lint Strictness](../../checks/lint-strictness.md). `nolintlint` accepts them; golangci-lint's
  `Found unknown linters in //nolint directives: nilaway` warning does not fail.

[NilAway Exclusion Review](002-nilaway-exclusion-review.md) owns the full review limitations and known cases.

## Domain Literal Analysis

- form: standard-library repository Go test [`domain_literals.go`](../../../../../tests/support/domain_literals.go),
  covered by `TestProductionCodeComparesNoDomainValueWithLiteral` in
  [`domain_literals_internal_test.go`](../../../../../tests/support/domain_literals_internal_test.go). No private
  golangci-lint build or new test-support dependency.
- reach: running-platform non-test `cmd/`/`internal/` files. Its header records both rules/name list. Platform-specific
  collection in `internal/adapters/host` contains no domain name.
- findings: zero required; fix violations in place. No allowlist, waiver or exemption.
