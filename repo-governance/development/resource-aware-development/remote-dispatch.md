# Remote Dispatch

Explicit copy of `ose-rules` commit `43d7a58` (`004-remote-dispatch.md`), re-based: HIPPO cannot guard HIPPO; the
precondition is recorded pressure, never HIPPO state. RD-B2..B3 and RD-B6..B7 unchanged; RD-B4 and RD-B5 adopted
verbatim from `48f2085`.

## Targets

- Targets come only from the `machines` that `./rhino context list` prints on this machine, per
  [agent context](../../conventions/structure/local-agent-context.md). Never guess a host or an alias, and never read
  the local file directly. Choose by `when_to_use`, connect with the entry's `ssh` alias, and work under its `path`.
  (RD-A1, unenforced by decision: which listing governed a past dispatch is judged from evidence kept on the machine.)
- Dispatch must not happen when the listing prints `context: none` or `machines: none`, or when `context list` exits
  non-zero because the file is invalid or the command is unavailable. Record a refusal and start no session, worktree,
  artifact, or compute on any target. (RD-A2, gated by `remote-dispatch-refusal`: this rule must keep each case.)
- Never dispatch to this machine, which the listing reports as `self`. Where it reports no `self`, confirm the target's
  hostname differs before the first remote step. (RD-A3, unenforced by decision: only a live listing and target say
  which entry is this machine.)

## Lifecycle

- Dispatch only under recorded measured local pressure: the operator records load average relative to CPU count and/or
  free disk below the pressure mark, values recorded not guessed, placeholder thresholds. (RD-B1, re-based K2=A.)
- A fresh target query must read normal before remote work. One HIPPO boundary, placed on the target host, never local.
  (RD-B2..B3 and RD-B6..B7, unenforced: review compares transcripts.)
- Remove each artifact a dispatched task creates on the target once the step that needed it ends. At a handoff, the
  target holds only the task worktree and its installed dependencies. After the work ends, remove the worktree and its
  branch, then delete the dispatch record last. The dispatch note lists the target's `/var/tmp` entries,
  `git worktree list`, containers, and disk use before the first remote step and after teardown. Never remove what
  existed before the task or what another session made. (RD-B4, unenforced by decision: the state exists only on the
  target; review compares the listings with what the task created.)
- Each dispatch has one dispatch record identifying the dispatch semantically and listing what it created and what
  teardown left. Write the record before remote work and delete it last, as RD-B4 orders, so a dropped session leaves
  evidence rather than silence; delete a record only once nothing it lists remains. (RD-B5, unenforced by decision: a
  record's agreement with the target needs the target's own listing, which no shape check proves.)
- Confidentiality adds nothing: [data safety](../../conventions/public-repository-data-safety.md) binds every committed
  artifact, and no listed name, path, host, or note enters one. (RD-C, covered.)

## Enforcement

RD-A2 is gated; RD-B1 is re-based (K2=A); RD-C is covered; every other statement above is unenforced by decision, with
its reason beside it.

Adapted from the catalog Enforcement sentence, which names only RD-A2. RD-B1 and RD-C are named here because this copy
re-bases RD-B1 and covers RD-C, so "unenforced by decision" does not describe them.
