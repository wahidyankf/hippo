# HIPPO behaviours

These scenarios are shared by unit, local integration, and safe compiled-binary E2E adapters. The unit adapter executes
every scenario and does not support an exemption tag or inventory. Integration and E2E exemptions are available only for
a concrete boundary that cannot execute the scenario safely or faithfully. Every exemption must match the contract's
exact approved inventory and name both its boundary and reason, so a new, removed, renamed, incomplete, or unknown
exemption fails behavior compliance.

Each exemption also names an alternative proof, a `test:unit` or `test:integration` reference to a Go test or to a
scenario that a test file of that level binds. `tests/exemptionproof` checks every reference, and the pull-request gate
runs it.

A scenario that only one system can present is bound to it with `@e2e-on-linux` or `@e2e-on-darwin`. That is not an
exemption. The two legs of the `main` workflow are the end-to-end level together, and each runs the scenarios bound to
its system and every unbound one. The tag stands under a comment that names the system, the reason the other system
cannot present the scenario's host, and an alternative proof:

```gherkin
# Platform(e2e): linux; <reason>; alternative-proof: test:unit / <name>
@e2e-on-linux
```

Tag, comment, and the contract's exact inventory must agree on every host. A scenario takes at most one platform tag,
never beside `@e2e-exempt`, and no `Feature`, `Rule`, or `Examples` block takes one. `tests/exemptionproof` resolves the
proof and requires a verdict for the reason, and a run fails on a system that has no leg, or when the scenarios it
executed differ from its selection.

## Directory Map

- [`admission.feature`](admission.feature) specifies admission and resource classification.
- [`artifacts.feature`](artifacts.feature) specifies generated artifact and report privacy and retention.
- [`evidence.feature`](evidence.feature) specifies bounded runtime evidence and lifetime summaries.
- [`execution.feature`](execution.feature) specifies coordination modes, leases, generic concurrency mapping, and
  child-process stream behavior.
- [`resource-tiers.feature`](resource-tiers.feature) specifies the optional `very-heavy` tier and its refusals.
- [`public-cli.feature`](public-cli.feature) specifies the safe executable and Unix stream boundary.
- [`portability.feature`](portability.feature) specifies normalized macOS, Linux, cgroup, swap, and PSI evidence.
- [`release.feature`](release.feature) specifies release-specific capacity evidence.
- [`reservations.feature`](reservations.feature) specifies overflow-safe vector allocation, FIFO admission, strict
  ownership, owner-side shedding, and schema evolution.
- [`terminal.feature`](terminal.feature) specifies safe interactive controlling-terminal ownership.
- [`conformance.feature`](conformance.feature) specifies generic manifest-driven multi-consumer verification.
