# Conventions

Repository-wide choices that hold for every change, whatever it touches. They sit under the
[principles](../principles/README.md) and above the [development standards](../development/README.md).

A convention chooses a path. It does not authorize anyone to walk it; see
[commit authorization](commit-authorization.md).

## Directory Map

- [Bug reports](bug-reports.md) — the duplicate search and fields a report carries, and its route to a fix.
- [Coding harness contract](coding-harness-contract.md) — one canonical instruction body, expressed per harness.
- [Coding harness contract modules](coding-harness-contract/README.md) — machine-local adapters, generation hooks, and
  the Pi extension.
- [Command-line interface](command-line-interface.md) — the two-layer contract a command-line tool presents to its
  callers.
- [Command-line interface modules](command-line-interface/README.md) — the ordered modules of that contract.
- [Commit authorization](commit-authorization.md) — when committing and pushing are permitted, and what an ongoing task
  grant covers.
- [Delegated agent concurrency](delegated-agent-concurrency.md) — at most three delegated agents at once, at any depth.
- [Directory maps](directory-maps.md) — every mapped directory lists its siblings.
- [Documentation architecture](documentation-architecture.md) — Diátaxis, and what `docs/` may not contradict.
- [File naming](file-naming.md) — the ordered prefix an accompanying set carries.
- [GitHub polling](github-polling.md) — three minutes between checks, never a watch.
- [Integration path](integration-path.md) — trunk-based development through pull requests.
- [Language](language.md) — English, in every artifact.
- [Last-resort questions](last-resort-questions.md) — exhaust the repository before asking, and hand over only the steps
  the user must take.
- [Markdown links](markdown-links.md) — every internal link resolves.
- [Markdown line length](markdown-line-length.md) — 120 characters per line, tables and code included.
- [Markdown visualizations](markdown-visualizations.md) — Mermaid preferred over ASCII art, with the meaning also in
  prose.
- [No destructive Git operations](no-destructive-git-operations.md) — approval for any Git command that destroys work or
  history, outside bounded owned-task sync.
- [Authorized task sync modules](no-destructive-git-operations/README.md) — bounded owned-branch sync and its proofs.
- [Plan lifecycle](plan-lifecycle.md) — the local rules layered on the plans convention.
- [Plan validator contract](plan-validator-contract.md) — what the plan validator reads, reports and exits with.
- [Plan validator contract modules](plan-validator-contract/README.md) — the ordered modules of that contract.
- [Plans](plans.md) — the lifecycle, documents, workflows and validation a formal plan follows.
- [Plan specification changes](plan-specification-changes.md) — how a plan states its specification work in advance.
- [Plans modules](plans/README.md) — the ordered modules of the plans convention.
- [Production data access](production-data-access.md) — an agent never directly accesses a production data store; it
  hands a human the query to run.
- [Public repository data safety](public-repository-data-safety.md) — what may never be committed.
- [Pull request body](pull-request-body.md) — what a reviewer is owed.
- [Pull request boundaries](pull-request-boundaries.md) — one delivery boundary per pull request.
- [Pull request merge](pull-request-merge.md) — the preconditions for merging.
- [PR review agent procedures](pr-review-agent-procedures/README.md) — the procedure moved out of the
  `pr-review-checker` definition to fit its word budget.
- [Push hook verification](push-hook-verification.md) — fix the cause; bypass only through the worktree-to-PR exception.
- [Push hook verification modules](push-hook-verification/README.md) — the one-push capacity exception and its evidence.
- [Rules](rules.md) — how a rule is written and where it lives.
- [Structure](structure/README.md) — where each kind of adopted catalog artifact lives, and where each value lives.
- [SWE agent procedures](swe-agent-procedures/README.md) — the procedure sections moved out of three `swe-*` agent
  definitions to fit their word budget.
- [SWE delegation](swe-delegation.md) — every change to code or declarative configuration goes to the fitting `swe-*`
  agent, with two exceptions.
- [Task tracking](task-tracking.md) — task state lives in the repository.
- [Thematic commits](thematic-commits.md) — one theme per commit.
- [Working tree](working-tree.md) — what stays ignored.
- [Worktree location](worktree-location.md) — worktrees live at `{repository location}/worktrees/<task>`.
