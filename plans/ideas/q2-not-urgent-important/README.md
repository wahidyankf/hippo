# Q2 — Important, Not Urgent

Ideas worth real effort with no clock attached: evidence a guard could read and does not, a contract worth tightening at
the next major version, a simplification that would make the tool easier to trust. Most good ideas start here, and the
failure mode of this quadrant is that they stay.

One kebab-case Markdown file per idea, in the shape [the index](../README.md) describes.

## Directory Map

- [Complete fixture isolation and executable proofs](complete-fixture-isolation-and-executable-proofs.md) — preserved
  fixture-standard WIP and its remaining verification gaps, deferred separately from completed Command Code support.
- [Owner promotion evidence read race](owner-promotion-evidence-read-race.md) — a command can exit `125` before it
  starts when a run summary is removed while the promotion read is using it.
- [Reconcile a dead owner after a volume device change](reconcile-dead-owner-after-volume-device-change.md) — a dead
  owner whose device number changed wedges every command that reads the state root; the lock can decide it.
- [Warning deferral and cross-owner shed sightings](warning-deferral-and-cross-owner-shed-sightings.md) — transactional
  hooks blocked by a persistent macOS warning, and a shed that names a disk floor the shed run did not cross.
