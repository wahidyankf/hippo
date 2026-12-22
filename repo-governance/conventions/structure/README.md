# Structure Conventions

Conventions adopted from the shared catalog that fix where a kind of artifact or value lives. They keep the catalog's
path, so the adopted agents and standards that link them resolve unchanged.

## Directory Map

- [Local agent context](local-agent-context.md) — one machine's places and dispatch targets, ignored and read through a
  listing.
- [Local configuration](local-configuration.md) — what an ignored per-person override may change.
- [JavaScript toolchain modules](javascript-toolchain/README.md) — the package manager, Node.js, and enforcement rules
  this repository adopts.
- [Stack packs](stack-packs.md) — where each stack's standard and skill live, and how an agent finds a project's packs.
- [Stack packs modules](stack-packs/README.md) — the ordered modules of that convention: the repository adapter and the
  inventory extension.
- [Value homes](value-homes.md) — whether a value is committed, machine-local, or from the environment.
