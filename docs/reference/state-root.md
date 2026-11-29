# Shared state root

Every repository on a host that uses the same state root coordinates through the same ledger and shares one evidence
budget. This is what makes cross-repository coordination work at all.

## Location

| Platform | Default                                       |
| -------- | --------------------------------------------- |
| macOS    | `~/Library/Application Support/hippo`         |
| Linux    | `${XDG_STATE_HOME:-$HOME/.local/state}/hippo` |

`HIPPO_ROOT` overrides both.

## Files

Everything below is private implementation data. **None of it is a supported API.** Consumers should read the documented
raw samples and summaries instead — see [JSON schemas](./json-schemas.md).

### Coordination

| File                                    | Purpose                                                              |
| --------------------------------------- | -------------------------------------------------------------------- |
| `coordination.lock`                     | Short advisory lock protecting coordination and session mutations    |
| `coordination-mode.json`                | Schema-1 active mode marker: `exclusive` or `reservation`            |
| `reservations.json`                     | Schema-2 vectors, FIFO waiters, owners, and numeric shedding cause   |
| `owner-metadata/<token>.json`           | Strict schema-1 source/tags, tier bounds, registration, and deadline |
| `run-display/<token>.json`              | Separate private schema-1 display label for a live run               |
| `reservation-identities/<token>.lock`   | Advisory liveness proof resistant to stale or reused PIDs            |
| `reservation-identities/<token>.anchor` | Same-inode recovery anchor for a live reservation identity           |
| `heavy.lock/owner.json`                 | Exclusive heavy-work owner retained for the guarded child lifecycle  |
| `sessions/<token>.json`                 | Private inheritable live-session record                              |
| `.coordination-mode-*.tmp`              | Protected atomic-write staging for the active mode marker            |
| `.reservations-*.tmp`                   | Protected atomic-write staging for the reservation ledger            |

`reservations.json` and `coordination-mode.json` exist only while an epoch is live. An idle root legitimately has
neither.

### Placement

The state root must sit on a local filesystem whose advisory locks every process sharing the root observes. A remount, a
FUSE view, or a virtualized share can report a new device number or isolate lock state from a live holder. When both
identity links still name the recorded inode on one device, the lock still decides a dead owner; only a shared lock view
keeps that decision sound. Point `HIPPO_ROOT` at local storage, never at a network or virtualized mount.

`hippo.evidence.unwritable` covers the whole state root, these coordination files included, not only the evidence files
below. A `run` that cannot write any of them before its child starts, for lack of permission, a read-only file system,
or no space or quota, exits `125` naming it, and so does `status` when it cannot open `coordination.lock` to read
coordination. See [Exit codes](./exit-codes.md#error-codes).

Port leases taken with `run --lease-port` are not kept in the state root. They live in `hippo-port-leases` under the
temporary directory (`TMPDIR`, else `/tmp`), and a write refused there before launch names `hippo.lease.unwritable`
instead.

### Display annotations

Observation reads optional display context from `run-display/<token>.json`. Each schema-1 record contains exactly
`schemaVersion`, `runId`, and `label`, with a complete run ID matching its filename. Reads are bounded at 512 bytes.
Publication is atomic through a private `0700` directory and `0600` file. Labels follow the
[`run --label` validation and basename fallback](./cli.md#hippo-run); they never include captured arguments or paths.

This advisory record is separate from strict `owner-metadata`, the reservation ledger, and public status JSON. Older
binaries ignore its directory; no new field is added to their existing records. Missing, invalid, unsupported-version,
or unreadable annotations make display context unavailable without replacing known accounting with zeroes. Annotation
publication or removal failure produces an advisory and does not change admission, child lifecycle, or the established
status exit result.

Only a newly owned run publishes its annotation. An inherited session keeps the enclosing owner's label and cannot
overwrite or retire it. Removal follows confirmed owned-token retirement. Under the coordination lock, housekeeping
prunes supported, validated annotations only after a complete liveness census proves their tokens nonlive, plus
recognized expired regular annotation temporaries. It does not follow symlinks. Unsupported, invalid, unreadable, or
unverifiably live annotations remain; retained unknown state has no unconditional storage bound.

### Evidence

Development streams are named `development-<class>-<epochMillis>-<pid>`.

| File                                    | Purpose                                                    |
| --------------------------------------- | ---------------------------------------------------------- |
| `<stream>.jsonl`                        | Newest raw samples for an active or completed stream       |
| `<stream>.1.jsonl` … `<stream>.4.jsonl` | Four progressively older raw chunks                        |
| `<stream>.summary.json`                 | Complete lifetime aggregate for the stream                 |
| `<stream>.active.json`                  | Schema-1 live-owner marker containing only the writer PID  |
| `.writers.lock`                         | Cross-process lock protecting writer admission and cleanup |
| `raw/*.jsonl.gz`                        | Daily-compacted completed raw streams                      |
| `history/YYYY-MM-DD.jsonl.gz`           | Daily-compacted queryable summary rows                     |
| `receipts/*.json`                       | Never-started and started safety/failure receipts          |

An idle root after three same-day guarded runs in exclusive mode, one per class, looks like this:

```console
$ ls -1A "$HIPPO_ROOT"
.writers.lock
coordination.lock
development-ephemeral-1790407212123-33551.jsonl
development-ephemeral-1790407212123-33551.summary.json
development-service-1790407214289-34312.jsonl
development-service-1790407214289-34312.summary.json
development-transactional-1790407216441-34983.jsonl
development-transactional-1790407216441-34983.summary.json
reservation-identities
run-display
sessions
```

The other directories appear only once something writes them: `owner-metadata/` when reservation mode admits an owner,
`run-display/` when a display annotation is published, `receipts/` when a receipt is written, and `raw/` and `history/`
when a previous day's completed streams are compacted.

## Evidence budget

One shared root, across every repository using it:

| Bound                        | Value                             |
| ---------------------------- | --------------------------------- |
| Live evidence streams        | 20 maximum                        |
| Raw chunks per live stream   | 5 rotating chunks of 400 KiB each |
| Per live session             | about 2 MiB                       |
| All live sessions at maximum | about 40 MiB                      |
| Legacy inactive root cap     | 50 MiB                            |
| Compacted raw window         | 7 days and 512 MiB                |
| Summary/history window       | 30 days and 128 MiB               |
| Safety receipt window        | 30 days and 128 MiB               |

A lifetime summary stays complete even after its older raw chunks rotate away, because the aggregate is maintained in
fixed memory rather than recomputed from retained samples.

Active streams are protected from cleanup by process-owned markers. Recognized coordination and reservation atomic-write
temporary files are retention-exempt while their writers finalize them. Completed prior-day raw streams move atomically
into gzip files under `raw/`. Prior-day summaries are deduplicated by run ID and compacted into daily gzip JSONL under
`history/`. If the history cap is reached before 30 days, the oldest day is aggregated by source, exact tags, class,
tier, and outcome before any already-aggregated oldest day is removed. Temporary files older than one hour are pruned.

## Privacy

Evidence never records command arguments, repository origins, filesystem paths, credentials, or user payload data.
`reservations.json` records only capacity, vectors, classes, profiles, a monotonic sequence, diagnostic PIDs, process
groups, configuration hashes, and the numeric 73/75 shedding cause. Metadata, summaries, and receipts use validated
source/tag labels instead of paths.

## Related

- [JSON schemas](./json-schemas.md)
- [How to inspect evidence and abandoned groups](../how-to/inspect-evidence-and-abandoned-groups.md)
- [Why HIPPO fails closed](../explanation/failing-closed.md)
