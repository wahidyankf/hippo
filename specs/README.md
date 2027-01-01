# HIPPO Specifications

This tree contains the canonical, implementation-independent description of HIPPO's current architecture and executable
behavior.

## Directory Map

- [`architecture.md`](architecture.md) describes the current as-built system through C4 views and architectural
  constraints.
- [`behaviours/`](behaviours/) contains the recursively executed Gherkin corpus shared by every behavior adapter.
- [`e2e-exemption-reasons.tsv`](e2e-exemption-reasons.tsv) records the review verdict of each end-to-end exemption and
  platform reason.
- [`fixtures/`](fixtures/) holds the shared corpora this repository verifies against rather than authors.
