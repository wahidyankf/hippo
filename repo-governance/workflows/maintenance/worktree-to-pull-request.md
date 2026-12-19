# Worktree to Pull Request

The integration procedure, start to finish. The rules it enforces live in
[integration path](../../conventions/integration-path.md); this is the order to do them in.

## 1. Provision

```sh
git worktree add worktrees/<name> -b worktree/<name> origin/main
cd worktrees/<name> && pnpm install --frozen-lockfile
```

Below the repository location, never in a sibling `*-worktrees/` directory — see
[worktree location](../../conventions/worktree-location.md). `pnpm install --frozen-lockfile` activates the hooks; skip
it and the branch pushes unverified. It also generates this machine's
[agent adapters](../../conventions/coding-harness-contract/002-adapter-generation-hooks.md), and a linked worktree reads
the primary checkout's local override and agent context.

One worktree per plan or task, reused for every delivery unit that work produces.

## 2. Sync

`git fetch origin && git rebase origin/main`, before starting and before resuming. Never auto-stash, discard, or blindly
auto-resolve; an unclean tree, or a conflict outside the
[owned, settled sync contract](../../conventions/no-destructive-git-operations/001-authorized-task-branch-sync.md),
stops the work. Within an authorized task that contract also covers the lease push of a rewritten branch with no further
prompt, and the new head earns its checks again. When the rebase brings in commits the branch lacked, read the whole
incoming diff and reconcile the current task against it before continuing.

## 3. Work

[Thematic commits](../../conventions/thematic-commits.md), each verified locally. Inspect every diff against
[data safety](../../conventions/public-repository-data-safety.md) before committing.

## 4. Push and Open

Run the [push review](../quality/pr-leak-review/002-push-review.md) of every outgoing commit before each push, then push
and open the pull request **as a draft**, with a body that carries why, what was decided, and how it was proved — see
[pull request body](../../conventions/pull-request-body.md). Screen the title and body before opening it — see
[data safety](../../conventions/public-repository-data-safety.md). `--no-verify` on the task branch needs no
per-instance prompt under the [worktree-to-PR exception][hook-exception]: the safety screens and the push review must
still pass, and the gate must pass on the pushed head before merging.

[hook-exception]: ../../conventions/push-hook-verification.md#worktree-to-pr-exception

## 5. Ready, Then Wait

Mark it ready. That fires `ready_for_review` and re-triggers the whole gate, so the run that matters is the one that
starts now. Check no more often than [every three minutes](../../conventions/github-polling.md).

## 6. Merge

Run the [leak review](../quality/pr-leak-review.md) on the exact head being merged. When every
[merge precondition](../../conventions/pull-request-merge.md) holds, including that head's leak review verdict,
squash-merge that head with `gh pr merge <number> --squash --match-head-commit <head>`.

## 7. Land the Next Unit, or Clean Up

More units: sync from `origin/main` and branch the next in the same directory.

Finished: run [dev artifact clean-up](dev-artifact-clean-up.md), which removes the worktree, both copies of the branch,
and the build output this work produced, then reconciles the primary checkout.
