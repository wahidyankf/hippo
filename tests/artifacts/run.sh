#!/bin/sh
set -eu

repo_root=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
cd "${repo_root}"

# Private configuration and generated state must be ignored at their exact
# repository-relative locations.
for ignored in hippo.local.json .env .env.local .cache/example dist/example coverage/example local-tmp/example generated-reports/example node_modules/example .venv/example .husky/_/example .commandcode/taste/example .commandcode/settings.local.json; do
	git check-ignore --quiet "${ignored}"
done

if git ls-files --error-unmatch hippo.local.json >/dev/null 2>&1; then
	echo "hippo.local.json must not be tracked" >&2
	exit 1
fi

# Machine-local customization stays on its machine: the override, the agent
# context, every generated agent adapter, the generator's transaction folders,
# and every path the agent policy protects.
for ignored in repo-config.local.yml agent-context.local.yml nested/agent-context.local.yml .claude/agents/example.md .codex/agents/example.toml .opencode/agents/example.md .commandcode/agents/example.md .agents/agents/example/AGENT.md .agents/agents/catalog.json .pi/agents/example.md .rhino-adapter-transaction-example/file .ENV secrets/token apps/web/Credentials/key; do
	git check-ignore --quiet "${ignored}" || {
		echo "${ignored} must be ignored" >&2
		exit 1
	}
done

# Their made-up examples must remain publishable.
tracked=agent-context.local.example.yml
git check-ignore --quiet "${tracked}" && {
	echo "${tracked} must remain committable" >&2
	exit 1
}
test -f "${tracked}" || {
	echo "${tracked} is missing" >&2
	exit 1
}

tracked_local=$(git ls-files '*.local.yml' '.claude/agents/**' '.codex/agents/**' '.opencode/agents/**' '.commandcode/agents/**' '.agents/agents/**' '.pi/agents/**')
if [ -n "${tracked_local}" ]; then
	echo "machine-local files are tracked:" >&2
	echo "${tracked_local}" >&2
	exit 1
fi

# Conversely, source, specs, examples, and enforcement must remain publishable.
for tracked in go.mod go.sum package.json pnpm-lock.yaml pnpm-workspace.yaml pyproject.toml uv.lock .semgrepignore hippo hippo.local.json.example .husky/commit-msg .husky/pre-commit .husky/pre-push specs/behaviours/README.md scripts/format-check.sh scripts/pip-audit.sh scripts/test-integration.sh scripts/test-quick.sh scripts/build-release.sh; do
	git check-ignore --quiet "${tracked}" && {
		echo "${tracked} must remain committable" >&2
		exit 1
	}
	test -f "${tracked}"
done

# The Python tools run on the interpreter that .mise.toml pins, so pyproject.toml must require that exact release.
python_pin=$(sed -n 's/^python = "\(.*\)"$/\1/p' .mise.toml)
grep -qxF "requires-python = \"==${python_pin}\"" pyproject.toml || {
	echo "pyproject.toml must require the Python release .mise.toml pins (${python_pin})" >&2
	exit 1
}

# Version-four coordination, terminal, conformance, and release-hardening
# surfaces are explicit repository artifacts rather than incidental files.
for tracked in conformance.manifest.json.example cmd/hippo-conformance/main.go internal/adapters/conformance/conformance.go internal/adapters/conformance/environment.go internal/application/conformance.go internal/adapters/cli/conformance.go internal/adapters/conformance/conformance_test.go internal/adapters/runtime/lifetime.go internal/adapters/runtime/reservation.go internal/domain/coordination/reservation.go internal/domain/coordination/transitions.go internal/application/admission.go internal/application/run.go internal/adapters/runtime/run_test.go internal/adapters/runtime/terminal.go internal/policy/units.go specs/behaviours/conformance.feature specs/behaviours/reservations.feature specs/behaviours/terminal.feature tests/integration/conformance_test.go tests/integration/pty_test.go tests/integration/reservation_test.go tests/support/blockers_v04.go tests/support/pending_v04.go tests/support/release_v04.go tests/support/review_v04.go tests/unit/config_schema2_errors_test.go tests/unit/conformance_test.go tests/unit/reservation_test.go; do
	git check-ignore --quiet "${tracked}" && {
		echo "${tracked} must remain committable" >&2
		exit 1
	}
	test -f "${tracked}"
done

# Portable corpus contracts and repository-root refusals are publishable source.
for tracked in tests/contract/corpus.go tests/contract/corpus_internal_test.go \
	tests/support/repository_paths.go tests/support/repository_paths_internal_test.go \
	tests/support/repository_paths_refusal_internal_test.go; do
	git check-ignore --quiet "${tracked}" && {
		echo "${tracked} must remain committable" >&2
		exit 1
	}
	test -f "${tracked}"
done

tracked_artifacts=$(git ls-files '.env' '.env.*' '.cache/**' 'dist/**' 'coverage/**' 'local-tmp/**' 'generated-reports/**' 'node_modules/**' '.husky/_/**' '*.test' '.commandcode/taste/**' '.commandcode/settings.local.json')
if [ -n "${tracked_artifacts}" ]; then
	echo "generated or private artifacts are tracked:" >&2
	echo "${tracked_artifacts}" >&2
	exit 1
fi

# These layout assertions prevent the standalone module from drifting back
# into a workspace-specific package or tool tree.
test "$(sed -n '1p' hippo || true)" = '#!/bin/sh'
test ! -e project.json
test ! -e nx.json
grep -q '"private": true' package.json
if grep -Eq '"(nx|workspaces)"[[:space:]]*:' package.json; then
	echo "package.json must remain private contributor tooling without Nx workspace metadata" >&2
	exit 1
fi
test "$(sed -n '1p' go.mod || true)" = 'module github.com/wahidyankf/hippo'

# The pinned ShellCheck wrapper refuses an archive or a platform it cannot
# verify before any analyser runs.
./tests/artifacts/shellcheck-pin.sh

# The worktree layout check refuses every wording that prescribes a sibling
# *-worktrees directory, and passes the convention that forbids one.
./tests/artifacts/worktree-layout.sh

# The layout fixtures ignore the host's global Git configuration: a global ignore rule that hides their instruction
# file must not change the answer.
poison=$(mktemp "${TMPDIR:-/tmp}/hippo-artifacts-gitconfig.XXXXXX")
ignore=$(mktemp "${TMPDIR:-/tmp}/hippo-artifacts-ignore.XXXXXX")
trap 'rm -f -- "$poison" "$ignore"' EXIT HUP INT TERM
printf 'instructions.md\n' >"${ignore}"
printf '[core]\n\texcludesFile = %s\n' "${ignore}" >"${poison}"
GIT_CONFIG_GLOBAL="${poison}" ./tests/artifacts/worktree-layout.sh
