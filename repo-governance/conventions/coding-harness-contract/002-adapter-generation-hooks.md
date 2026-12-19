# Adapter Generation Hooks

Adapted from the `ose-rules` standard Adapter Generation Hooks at `43d7a58`.

## The Script's Contract

Every hook calls [`scripts/generate-local-adapters.sh`](../../../scripts/generate-local-adapters.sh), which runs
`./rhino harness adapters generate --local`.

- It exits `0` always. A failed or slow run prints one warning to stderr with the command to run by hand.
- It does nothing when `CI` is set, because no harness runs there.
- It runs no HIPPO boundary, because
  [HIPPO cannot guard HIPPO](../../development/resource-aware-development.md#why-not-here).
- It waits at most 60 seconds, then sends `TERM` and waits at most 15 more. It kills nothing outright.

## Where It Runs

| Moment                | Binding                                                                          |
| --------------------- | -------------------------------------------------------------------------------- |
| after a merge         | `.husky/post-merge`                                                              |
| after a branch change | `.husky/post-checkout`, when Git passes `1` as its third argument                |
| dependency install    | pnpm's `prepare`, so `pnpm install --frozen-lockfile` in a new clone or worktree |
| session start         | Claude Code, Codex, Command Code, and Muse settings; Pi and OpenCode plugins     |

A harness may require trust before it runs a project hook, and may read its agent list before the hook ends, so a new
adapter can first appear in the next session. No gate runs a live harness.

## Revisions Without the Script

A Git hook can run on a revision made before the script existed, as when a worktree is added for an older revision, by a
person or by a release script. Each Git hook runs the script only when the file exists, and otherwise succeeds with no
output.

## Rebasing Pulls

A `git pull --rebase` with no local commit fast-forwards and runs `post-merge`. With diverged commits it skips
`post-merge`: it checks out the upstream commit, which runs `post-checkout`, before it replays the local ones. Run the
script afterwards when a replayed commit changes an agent or its profile.

## Enforcement

[`scripts/generate-local-adapters.test.sh`](../../../scripts/generate-local-adapters.test.sh) drives the script with
stub programs through each refusal and declared binding, and adds a real worktree of a revision without the script, in
the `hook-transport-tests` gate. Whether an installed harness runs its hook is unenforced by decision: only a live
session shows it.
