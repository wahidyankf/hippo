# Commands

Each directory here builds one executable. The packages those commands call live in [internal/](../internal/README.md),
and the [as-built architecture](../specs/architecture.md) shows how the binaries fit together.

## Directory Map

- [hippo/](hippo/) — the entry point of the `hippo` executable.
- [hippo-conformance/](hippo-conformance/) — the `hippo-conformance` executable, which runs a strict consumer manifest
  supplied at run time.
