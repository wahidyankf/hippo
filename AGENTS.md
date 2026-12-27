# HIPPO: agent instructions

HIPPO is a Go CLI that admits, supervises, and sheds local compute work, so that independent work on one machine shares
it instead of fighting for it. See [README.md](README.md). It is one of seven `ose-projects` repositories, a navigation
label only; see [related repositories](docs/README.md#project-context).

Write clear, simple, and natural English that non-native speakers can follow, including in replies.

## The Product

- HIPPO holds no defaults about the work it guards: no default command, directory, or framework special case. A caller
  supplies what is needed, and HIPPO refuses without it rather than estimating.
- The public contract is the exit statuses, the `hippo.area.reason` error codes, the evidence readers, configuration
  compatibility, and the command surface. None changes without the owner's authorization. A breaking change lands with
  its specification, documentation, and changelog in one pull request.
- Other repositories run pinned HIPPO releases through their `./hippo` bootstrap. A released tag is never rebuilt,
  replaced, or moved.

## Build and Test Commands

Source contributors need Go (`go.mod` names the release) and mise, which installs the Node.js, pnpm, Python, uv, and jq
versions that `.mise.toml` pins.

```text
pnpm install --frozen-lockfile     # locked tooling and Git hooks
uv sync --locked                   # scan tools
pnpm run test:quick                # vet, strict lint, NilAway, unit tests with -race, 99% coverage
pnpm run test:integration          # integration suites
pnpm run test:e2e                  # end-to-end suites
pnpm run test:behaviour:coverage   # behaviour coverage, static
pnpm run format:check              # formatters, check only
./rhino gate run --surface pull-request --base "$(git merge-base origin/main HEAD)" --head HEAD
```

**HIPPO cannot guard HIPPO.** The wrapper builds this tool from the working tree, so run hooks, tests, and gates
directly, never under `./hippo run`. In other repositories the guard is never bypassed.

`repo-config.yml` is the one gate registry. The husky hooks and CI dispatch it through `./rhino gate run`; when a gate
changes, keep the `--entry` selections in `.github/workflows/` aligned. `pre-commit` formats staged files and refuses
protected or machine-local paths, and `pre-push` runs only the leak scan. The pull-request surface runs the quick and
integration suites, formatting, shell and JavaScript checks, the repository checks, and the vulnerability, dependency,
and Semgrep scans. The `main` surface also runs the end-to-end suites.

## Specifications and Testing

- `specs/` is canonical. Before every change, assess `specs/behaviours/` and `specs/architecture.md`, record a verified
  no-op, and write behaviour there first.
- Work test-first: see the test fail, make it pass, then refactor. Keep the evidence for the pull-request body.
- One corpus runs at the unit, integration, and end-to-end boundaries. There is no unit exemption; an integration or
  end-to-end exemption names the concrete boundary and why the scenario cannot run there.
- Unit coverage stays at or above 99%. Never lower a floor, skip a check, or add a lint exclusion without its reason.
- A fixture that the code ages against a clock takes its dates from that clock, never from a fixed calendar date.

## Documents

`README.md`, `docs/` (Diátaxis), and `CHANGELOG.md` never contradict `specs/`; update them in the change that alters
what they describe. Project Plans live outside this repository. Keep Markdown within 120 columns, keep every internal
link resolving, draw diagrams as Mermaid that flows top to bottom with `accTitle` and `accDescr`, and keep this file
within 1000 words.

## Safety Rules

- This repository is public. Never commit or publish credentials, host names, IP addresses, device names, local paths,
  private infrastructure values, real host evidence, or private repository identifiers. The one exception is the name
  and URL of `ose-private`. Use obviously synthetic values in fixtures and documents.
- Screen pull-request and release text before posting it, with `scripts/public-safety/outbound-preflight.sh`. Only exit
  `0` publishes.
- Never open `.env*` files (except `.env.example`), files under `secrets/` or `credentials/`, private keys,
  `agent-context.local.yml`, or `repo-config.local.yml`.
- Never connect to a production data store.
- Never bypass a hook or a gate, and never use `--no-verify`.
- Never force push, reset, or delete an unlanded branch or a stash without the owner's approval for that one command.

## Delivery

- Commit or push only when the owner asked for it or an approved plan step says so.
- Every change starts in a task worktree at `worktrees/<task>`, never in a sibling directory, from a fetched
  `origin/main`. Run `pnpm install --frozen-lockfile` there first, so its hooks are active. Keep history linear.
- Commit thematically with Conventional Commits.
- Open one pull request per delivery boundary, as a draft, with a body stating what changed, why, and how it was proved.
- Before every push and merge, a leak review of the exact head runs from a command center, such as `ose-private`. A
  review of an older head does not count.

### Merge

Every merge needs all of these:

- The `quality-gate` check is green on the current head, after the pull request left draft.
- The branch is up to date with `main`, and every review conversation is resolved.
- The leak review of that head passed, and the merge is authorized.
- An agent merges only a pull request that has been ready for review for at least 30 minutes. Only the owner waives
  this, for one named pull request.

Squash, with `gh pr merge <number> --squash --match-head-commit <head>`.

**Pipeline outage:** a run that is missing, cancelled, or failing because the CI service itself is down is not a pass.
`quality-gate` is a required check, so check the service status, record what you saw, wait, and rerun; never bypass it.
A failure that persists across unrelated changes is a defect to fix, not an outage.

## Releases

A release needs the owner's authorization, except that a merged HIPPO defect fix may be released once its regression
test and the `main` run of that exact commit pass, when it does not move the public contract. Cut it from a clean
`main`, after the post-merge `Main Test` run of that commit passed on both operating systems. Screen the tag name and
release notes first. Build assets only with `scripts/build-release.sh`, and fix a bad release by publishing the next
version.
