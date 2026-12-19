#!/usr/bin/env bash
# Regression: the router reads the multi-file directory with ?? semantics, as origin/main does. A null or numeric
# targetDirectory is refused, and must not fall back to the session directory.
set -u

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export ROUTER="$root/scripts/agent-policy-router.mjs"
failures=0

# probe NAME PAYLOAD EXPECTED: EXPECTED is 'ok' when normalize accepts the call, or 'threw: <message>' when it refuses it.
probe() {
	local name="$1" payload="$2" expected="$3" actual
	actual="$(
		PAYLOAD="$payload" node --input-type=module - <<'JS' 2>&1
import { pathToFileURL } from "node:url";
const mod = await import(pathToFileURL(process.env.ROUTER).href);
try {
  mod.normalize(JSON.parse(process.env.PAYLOAD), process.cwd());
  console.log("ok");
} catch (error) {
  console.log("threw: " + error.message);
}
JS
	)"
	if [ "$actual" != "$expected" ]; then
		echo "FAIL: $name: expected '$expected', got '$actual'"
		failures=$((failures + 1))
	else
		echo "ok: $name"
	fi
}

bad='threw: Invalid multi-file directory'
probe 'null targetDirectory is refused' '{"tool_name":"read_multiple_files","tool_input":{"targetDirectory":null}}' "$bad"
probe 'numeric targetDirectory is refused' '{"tool_name":"read_multiple_files","tool_input":{"targetDirectory":5}}' "$bad"
probe 'string targetDirectory is accepted' '{"tool_name":"read_multiple_files","tool_input":{"targetDirectory":"."}}' 'ok'
probe 'null target_directory without targetDirectory is accepted' '{"tool_name":"read_multiple_files","tool_input":{"target_directory":null}}' 'ok'

# The cases below clear PATH, so they need Node's own executable rather than a shim that finds Node through PATH.
node_bin="$(node -p process.execPath)"
# Fixture checkouts take no global or system Git configuration.
fixture_git() {
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_CONFIG_NOSYSTEM=1 "$@"
}

# repositoryRoot must not throw when git cannot run, as with an empty PATH: it reports no root, and the router
# then refuses the call rather than crashing.
root_out="$(
	ROUTER_PATH="$ROUTER" PATH='' "$node_bin" --input-type=module - <<'JS' 2>&1
import { pathToFileURL } from "node:url";
const mod = await import(pathToFileURL(process.env.ROUTER_PATH).href);
try {
  console.log(String(mod.repositoryRoot(process.cwd())));
} catch (error) {
  console.log("threw: " + error.message);
}
JS
)"
if [ "$root_out" != "undefined" ]; then
	echo "FAIL: repositoryRoot with an empty PATH: expected 'undefined', got '$root_out'"
	failures=$((failures + 1))
else
	echo "ok: repositoryRoot with an empty PATH reports no root"
fi

# With no git on PATH, a call inside a checkout is refused rather than dropped; a call outside any checkout is still
# allowed, because there is no policy to enforce there.
cli_fixture="$(mktemp -d)"
mkdir -p "$cli_fixture/checkout/.git" "$cli_fixture/plain"
cli_payload='{"tool_name":"Bash","tool_input":{"command":"git status"}}'
cli_out="$(cd "$cli_fixture/checkout" && PATH='' "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
cli_code=$?
if [ "$cli_code" -ne 0 ] || ! printf '%s' "$cli_out" | grep -q '"permissionDecision":"deny"'; then
	echo "FAIL: router CLI in a checkout with an empty PATH: expected a deny with exit 0, got exit $cli_code: $cli_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI in a checkout with an empty PATH refuses the call"
fi
cli_plain="$(cd "$cli_fixture/plain" && PATH='' "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
cli_plain_code=$?
if [ "$cli_plain_code" -ne 0 ] || [ -n "$cli_plain" ]; then
	echo "FAIL: router CLI outside any checkout with an empty PATH: expected silence, got exit $cli_plain_code: $cli_plain"
	failures=$((failures + 1))
else
	echo "ok: router CLI outside a checkout with an empty PATH stays silent"
fi
rm -rf "$cli_fixture"

# A session inside the .git directory belongs to the checkout around it. git names no work tree there, so the root is
# taken from the directory that holds .git, and the call is routed to that checkout rather than refused.
git_fixture="$(mktemp -d)"
git_fixture="$(cd "$git_fixture" && pwd -P)"
fixture_git git init -q --template= "$git_fixture/checkout"
gitdir_root="$(
	ROUTER_PATH="$ROUTER" "$node_bin" --input-type=module - "$git_fixture/checkout/.git/objects" <<'JS' 2>&1
import { pathToFileURL } from "node:url";
const mod = await import(pathToFileURL(process.env.ROUTER_PATH).href);
console.log(String(mod.repositoryRoot(process.argv[2])));
JS
)"
if [ "$gitdir_root" != "$git_fixture/checkout" ]; then
	echo "FAIL: repositoryRoot inside .git: expected '$git_fixture/checkout', got '$gitdir_root'"
	failures=$((failures + 1))
else
	echo "ok: repositoryRoot inside .git names the checkout around it"
fi
gitdir_out="$(cd "$git_fixture/checkout/.git" && "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
gitdir_code=$?
if [ "$gitdir_code" -ne 0 ] || [ -n "$gitdir_out" ]; then
	echo "FAIL: router CLI with a session inside .git: expected silence, got exit $gitdir_code: $gitdir_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI with a session inside .git is not refused"
fi
# Routed means the checkout's own policy applies: a checkout that declares a policy but has no endpoint refuses.
mkdir -p "$git_fixture/checkout/.agents"
printf '{"protected_paths":[],"allowed_paths":[]}\n' >"$git_fixture/checkout/.agents/agent-policy.json"
routed_out="$(cd "$git_fixture/checkout/.git" && "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
if ! printf '%s' "$routed_out" | grep -q 'Destination policy endpoint is unavailable'; then
	echo "FAIL: router CLI with a session inside .git: expected the checkout's policy to apply, got: $routed_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI with a session inside .git applies the checkout's policy"
fi
rm -rf "$git_fixture"

# Only a git that could not run makes the router refuse. A git that runs and names no work tree leaves the call outside
# every checkout, as before: a stale .git file whose gitdir was pruned, or a bare repository named .git in an ancestor
# such as the home directory, must not lock every session below it.
odd_fixture="$(mktemp -d)"
odd_fixture="$(cd "$odd_fixture" && pwd -P)"
mkdir -p "$odd_fixture/stale"
printf 'gitdir: %s\n' "$odd_fixture/pruned/worktrees/gone" >"$odd_fixture/stale/.git"
stale_out="$(cd "$odd_fixture/stale" && "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
stale_code=$?
if [ "$stale_code" -ne 0 ] || [ -n "$stale_out" ]; then
	echo "FAIL: router CLI beside a stale .git file: expected silence, got exit $stale_code: $stale_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI beside a stale .git file stays silent"
fi
fixture_git git init -q --bare --template= "$odd_fixture/home/.git"
mkdir -p "$odd_fixture/home/work"
bare_out="$(cd "$odd_fixture/home/work" && "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
bare_code=$?
if [ "$bare_code" -ne 0 ] || [ -n "$bare_out" ]; then
	echo "FAIL: router CLI below a bare .git ancestor: expected silence, got exit $bare_code: $bare_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI below a bare .git ancestor stays silent"
fi
# A git that runs but refuses the repository has not shown the call to be outside a checkout, so it is refused: git
# distrusting the repository's owner, or a repository format it does not support.
fixture_git git init -q --template= "$odd_fixture/distrusted"
dubious_out="$(cd "$odd_fixture/distrusted" && GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
	GIT_TEST_ASSUME_DIFFERENT_OWNER=1 "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
if ! printf '%s' "$dubious_out" | grep -q 'could not identify the repository root'; then
	echo "FAIL: router CLI in a repository of dubious ownership: expected a refusal, got: $dubious_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI in a repository of dubious ownership refuses the call"
fi
fixture_git git init -q --template= "$odd_fixture/future"
fixture_git git -C "$odd_fixture/future" config core.repositoryformatversion 2
future_out="$(cd "$odd_fixture/future" && "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
if ! printf '%s' "$future_out" | grep -q 'could not identify the repository root'; then
	echo "FAIL: router CLI in a repository of an unsupported format: expected a refusal, got: $future_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI in a repository of an unsupported format refuses the call"
fi
# A linked worktree's .git is a file; git names the worktree, so the call is routed to that worktree's policy.
fixture_git git init -q --template= "$odd_fixture/main"
fixture_git git -C "$odd_fixture/main" -c user.name=fixture -c user.email=fixture@example.invalid \
	commit -q --allow-empty -m init
fixture_git git -C "$odd_fixture/main" worktree add -q --detach "$odd_fixture/linked" 2>/dev/null
mkdir -p "$odd_fixture/linked/.agents"
printf '{"protected_paths":[],"allowed_paths":[]}\n' >"$odd_fixture/linked/.agents/agent-policy.json"
linked_out="$(cd "$odd_fixture/linked" && "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
if [ ! -f "$odd_fixture/linked/.git" ] || ! printf '%s' "$linked_out" | grep -q 'Destination policy endpoint is unavailable'; then
	echo "FAIL: router CLI in a linked worktree: expected the worktree's policy to apply, got: $linked_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI in a linked worktree applies the worktree's policy"
fi
rm -rf "$odd_fixture"

# The router must run when Node is given a symlink to it, as an installed binding is. Otherwise it exits silently
# and allows every call.
link_fixture="$(mktemp -d)"
ln -s "$ROUTER" "$link_fixture/router-link.mjs"
link_out="$("$node_bin" "$link_fixture/router-link.mjs" --help 2>&1)"
link_code=$?
if [ "$link_code" -ne 0 ] || ! printf '%s' "$link_out" | grep -q '"permissionDecision":"deny"'; then
	echo "FAIL: router run through a symlink: expected a deny with exit 0, got exit $link_code: $link_out"
	failures=$((failures + 1))
else
	echo "ok: router run through a symlink refuses"
fi

# The secret guard, run through a symlink elsewhere, must still run and load the policy of the checkout it lives in,
# so its root comes from its resolved path, not from the directory of the symlink.
ln -s "$root/scripts/agent-secret-guard.mjs" "$link_fixture/secret-guard-link.mjs"
read_payload() { printf '{"tool_name":"Read","tool_input":{"file_path":"%s"},"requested_path":"%s"}' "$1" "$1"; }
guard_allowed="$(cd "$root" && "$node_bin" "$link_fixture/secret-guard-link.mjs" <<<"$(read_payload README.md)" 2>&1)"
guard_allowed_code=$?
if [ "$guard_allowed_code" -ne 0 ] || [ -n "$guard_allowed" ]; then
	echo "FAIL: secret guard through a symlink, unprotected path: expected silence, got exit $guard_allowed_code: $guard_allowed"
	failures=$((failures + 1))
else
	echo "ok: secret guard through a symlink allows an unprotected path"
fi
guard_denied="$(cd "$root" && "$node_bin" "$link_fixture/secret-guard-link.mjs" <<<"$(read_payload .env)" 2>&1)"
if ! printf '%s' "$guard_denied" | grep -q '"permissionDecision":"deny"' ||
	printf '%s' "$guard_denied" | grep -q 'could not be loaded'; then
	echo "FAIL: secret guard through a symlink, protected path: expected a policy deny, got: $guard_denied"
	failures=$((failures + 1))
else
	echo "ok: secret guard through a symlink refuses a protected path under the checkout's policy"
fi
rm -rf "$link_fixture"

if [ "$failures" -ne 0 ]; then
	echo "agent-policy-router regression: $failures failure(s)"
	exit 1
fi
echo "agent-policy-router regression: all cases pass"
