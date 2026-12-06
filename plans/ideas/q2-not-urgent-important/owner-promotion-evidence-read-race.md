# Owner Promotion Evidence Read Race

A command can exit `125` before it starts, because the owner-promotion read finds a run summary that another run removes
before the read is done with it.

Filed 2026-12-06 at the owner's request, under the upstream tool defects standard, from one consumer sighting. The same
`lstat` failure was then reproduced on `main` at `39e627d` on 2026-12-06 with synthetic state.

## Problem and Evidence

On macOS, on a pinned HIPPO release, while another repository ran a heavy job, an unrelated light command exited `125`
with this message, shown here as one line wrapped:

```text
hippo: [hippo.supervision.failed] evaluate owner promotion: lstat
  <state root>/development-transactional-<id>.summary.json: no such file or directory
```

A retry succeeded. It was seen once. The release number and the time of the sighting were not recorded.

**Reading of the source at `39e627d`.** With a schema 3 coordination configuration, `run` evaluates owner promotion
before admission, and `status` evaluates it too. The evaluation reads the retained history: it lists the state root,
then takes the file information of each `*.summary.json` and reads the file. A file that is gone at either step fails
the whole read. This read does not take the evidence writer lock. Cleanup, which a run performs under that lock before
admission and again when it finalizes, removes loose summaries: it moves those of earlier UTC days into daily archives,
and it drops expired or over-cap ones. `history` uses the same read, so the same reading applies to it. `internal/` does
not differ between `v0.14.0` and `39e627d`.

**Reproduction.** A throwaway in-process test, not committed, seeded a temporary state root with 50 synthetic summaries
dated the previous day. It then ran evidence cleanup while it evaluated promotion in a loop. In each of three runs on
macOS, the first round failed with `lstat <state root>/<run>.summary.json: no such file or directory`.

Not reproduced: the compiled binary and its exit `125`. Which removal path ran in the sighting is not known.

**Workaround in use.** Run the command again.

## Why Now

This is quadrant Q2, important but not urgent.

- **Important.** A command that has nothing to do with the other work fails with a status that is not marked retryable,
  so a caller that follows `error.retryable` does not run it again.
- **Not urgent.** A retry succeeded, one sighting is on record, and no date is attached to it. The read happens before
  admission, so the failed command had not started.

## Prior Art

Read 2026-12-06:

- [Exit codes](../../../docs/reference/exit-codes.md) describes `hippo.supervision.failed` and
  `hippo.evidence.unreadable`, and marks only two `124` reasons as retryable.
- [The reservations behaviour](../../../specs/behaviours/reservations.feature), scenario
  `Concurrent evidence disappearance does not abort guarded work`, already expects evidence that disappears during
  cleanup not to abort a command. Its wording covers cleanup snapshots, not the promotion read.
- Duplicate check, 2026-12-06, in `wahidyankf/hippo`:
  - Issues, all states: the one listed, [#247](https://github.com/wahidyankf/hippo/issues/247), concerns host memory
    pressure bands. Searches for `promotion` and `lstat summary` matched no issue.
  - Pull requests: none open. Searches of all states for `promot`, `lstat`, `summary compaction`, `readHistory`, and
    `no such file` showed no pull request whose title names this failure.
  - Plans: `backlog/` and `in-progress/` hold none. A text search of `plans/` found no record of this failure.
  - Idea briefs: none of the other briefs covers it.

## Proposed Direction

Let the history read treat a summary that disappears after the listing as expected rather than as a failure. The row
must not be lost: cleanup writes the daily archive before it removes the loose files, so a reader that skips a missing
file still needs to see the archived copy, and must not count one run twice. The alternative is to read under the
evidence writer lock, which makes every reader wait on cleanup.

## Scope and Non-Goals

In scope: the history read behind owner promotion, and with it `status` and `history`. Not in scope: the promotion
criteria, retention periods, size caps, exit statuses, reason codes, or evidence formats. A summary that exists and
cannot be read or decoded is a different case and is not covered here.

## Risks and Open Questions

- A removed summary that was expired or over the cap has no archived copy. Is skipping it acceptable for promotion?
- Skipping without reading the archive could change the promotion result for one evaluation.
- Should a real evidence read failure at this step name `hippo.evidence.unreadable` instead? That would move a published
  reason and needs its own authorization.

## Success and Promotion

Success: a command that starts while another run compacts or prunes summaries is admitted or deferred on its own merits,
and a regression test that removes a summary between the listing and the read passes.

The signal to promote: the owner schedules it, or a further consumer report. A formal plan in `plans/backlog/` then
replaces this brief, as the [ideas index](../README.md) describes.
