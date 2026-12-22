---
description: >-
  Ordered continuation of JavaScript Toolchain Convention, covering how each rule is enforced.
when_to_use: >-
  Use when checking how the adopted JavaScript toolchain rules are enforced.
---

# JavaScript Toolchain — Enforcement

Explicit copy of `ose-rules` commit `b8197ed09ffa30ba2cd4d8e240b6f9bca8f8e4f5`
(`repo-governance/conventions/structure/javascript-toolchain/004-enforcement.md`), re-based: the parent entrypoint is
not adopted here, so its link is plain text.

This module is adopted with [Package Manager and Node.js](001-package-manager-and-node.md) only.

Rules 7 to 15 are not adopted here. The [adoption note](001-package-manager-and-node.md) in the first module names their
source and states which of them the local checker enforces.

| Rules         | Disposition    | Enforced by                                                                                                        |
| ------------- | -------------- | ------------------------------------------------------------------------------------------------------------------ |
| 1-3, 6, 8, 14 | gated          | a `js-toolchain` check on the pull-request surface                                                                 |
| 4             | partly covered | `js-toolchain` checks install shape, retirement order, and keys; review owns rule 4 limits and Dockerfile installs |
| 13            | partly covered | `js-toolchain` checks headings and reasons; fit and autofix are reviewed                                           |
| 5             | gated          | the pull-request audit gate                                                                                        |
| 7             | gated          | an `oxlint` check on the pull-request surface                                                                      |
| 9, 10         | gated          | `format-staged`, which runs oxfmt, and the pull-request `oxfmt --check`                                            |
| 11            | partly covered | `js-toolchain` rejects competing formatter packages; review checks the rest                                        |
| 12            | unenforced     | by decision: a reviewer judges the document's subject                                                              |
| 15            | gated          | `js-toolchain` for the pin and options, `js-typecheck` for the `tsc` run                                           |

A gated rule is enforced once its check exists. Until then, review holds it, and the declaration names the check.
