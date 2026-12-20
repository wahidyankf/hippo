#!/usr/bin/env bash
# Regression: the router reads the multi-file directory with ?? semantics, as origin/main does. A null or numeric
# targetDirectory is refused, and must not fall back to the session directory.
set -u

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export ROUTER="$root/scripts/agent-policy-router.mjs"
failures=0

# Every fixture belongs to this fresh root, including when required setup aborts the suite.
cleanup_fixture_root() {
	local status="$1" physical marker
	if [ ! -d "$run_fixture" ] || [ -L "$run_fixture" ] || [ ! -O "$run_fixture" ] ||
		! physical="$(cd -- "$run_fixture" && pwd -P)" || [ "$physical" != "$run_fixture" ]; then
		echo "FAIL: router fixture root identity changed before teardown" >&2
		exit 1
	fi
	if [ "$marker_ready" = true ] && {
		[ ! -f "$run_fixture/.router-test-owned" ] || [ -L "$run_fixture/.router-test-owned" ] ||
			! marker="$(cat -- "$run_fixture/.router-test-owned")" || [ "$marker" != "${run_fixture##*/}" ]
	}; then
		echo "FAIL: router fixture ownership marker changed before teardown" >&2
		exit 1
	fi
	if ! rm -rf -- "$run_fixture" || [ -e "$run_fixture" ] || [ -L "$run_fixture" ]; then
		echo "FAIL: router fixture teardown failed" >&2
		exit 1
	fi
	exit "$status"
}
temporary_parent="$(cd -- "${TMPDIR:-/tmp}" && pwd -P)" || exit 1
# Ask only for a name. Exclusive mkdir, not mktemp's output, establishes ownership.
run_fixture="$(mktemp -u "${temporary_parent%/}/router-test.XXXXXX")" || exit 1
case "$run_fixture" in
"${temporary_parent%/}"/router-test.??????) ;;
*)
	echo "FAIL: router fixture candidate escaped the temporary parent" >&2
	exit 1
	;;
esac
if [ "$(dirname -- "$run_fixture")" != "$temporary_parent" ]; then
	echo "FAIL: router fixture candidate escaped the temporary parent" >&2
	exit 1
fi
if ! mkdir -m 700 -- "$run_fixture"; then
	echo "FAIL: router fixture root could not be claimed" >&2
	exit 1
fi
marker_ready=false
trap 'cleanup_fixture_root "$?"' EXIT
[ -d "$run_fixture" ] && [ ! -L "$run_fixture" ] && [ -O "$run_fixture" ] || exit 1
physical_fixture="$(cd -- "$run_fixture" && pwd -P)" || exit 1
[ "$physical_fixture" = "$run_fixture" ] || {
	echo "FAIL: router fixture root identity changed after creation" >&2
	exit 1
}
printf '%s\n' "${run_fixture##*/}" >"$run_fixture/.router-test-owned" || exit 1
marker_ready=true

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
fixture_git() (
	set -e
	local name target fixture_root git_dir top last
	# A temporary function assignment can reveal an outer value after the first unset.
	for name in ${!GIT_@}; do
		unset "$name"
		unset "$name"
	done
	export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_CONFIG_NOSYSTEM=1
	for last in "$@"; do :; done
	if [ "$2" = init ]; then
		target="$last"
	else
		[ "$2" = -C ] || exit 1
		target="$3"
	fi
	fixture_root="${odd_fixture:-${git_fixture:-}}"
	[ -n "$fixture_root" ] || exit 1
	# Resolve existing ancestors before any write, including a worktree destination.
	"$node_bin" --input-type=module - "$fixture_root" "$target" "$last" <<'JS' || exit 1
import fs from "node:fs";
import path from "node:path";
const root = fs.realpathSync(process.argv[2]);
for (const candidate of process.argv.slice(3)) {
  if (!path.isAbsolute(candidate)) continue;
  let target = path.resolve(candidate);
  while (!fs.existsSync(target)) target = path.dirname(target);
  const relative = path.relative(root, fs.realpathSync(target));
  if (relative === ".." || relative.startsWith(`..${path.sep}`) || path.isAbsolute(relative)) process.exit(1);
}
JS
	if [ "$2" != init ]; then
		top="$(git -C "$target" rev-parse --show-toplevel)" || exit 1
		git_dir="$(git -C "$target" rev-parse --absolute-git-dir)" || exit 1
		[ "$(cd "$top" && pwd -P)" = "$(cd "$target" && pwd -P)" ] || exit 1
		[ "$(cd "$git_dir" && pwd -P)" = "$(cd "$target/.git" && pwd -P)" ] || exit 1
		if [ "$4" = worktree ]; then
			case "$last" in "$fixture_root"/*) ;; *) exit 1 ;; esac
		fi
	fi
	"$@"
)

# Fixture verification reads ignore the caller's Git selectors, just like fixture writes.
fixture_git_read() (
	local name
	for name in ${!GIT_@}; do
		unset "$name"
		unset "$name"
	done
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_CONFIG_NOSYSTEM=1 git "$@"
)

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
cli_fixture="$run_fixture/cli"
mkdir -p "$cli_fixture/checkout/.git" "$cli_fixture/plain" || exit 1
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

# A session inside the .git directory belongs to the checkout around it. git names no work tree there, so the root is
# taken from the directory that holds .git, and the call is routed to that checkout rather than refused.
git_fixture="$run_fixture/git"
mkdir "$git_fixture" || exit 1
fixture_git git init -q --template= "$git_fixture/checkout" || exit 1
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

# Only a git that could not run makes the router refuse. A git that runs and names no work tree leaves the call outside
# every checkout, as before: a stale .git file whose gitdir was pruned, or a bare repository named .git in an ancestor
# such as the home directory, must not lock every session below it.
odd_fixture="$run_fixture/odd"
mkdir "$odd_fixture" || exit 1
# An inherited Git directory must never redirect a fixture mutation to another repository.
fixture_git git init -q --template= "$odd_fixture/guard-target" || exit 1
fixture_git git init -q --template= "$odd_fixture/guard-other" || exit 1
cp "$odd_fixture/guard-other/.git/config" "$odd_fixture/guard-other-config"
outside_fixture="$run_fixture/outside"
mkdir "$outside_fixture" || exit 1
if (fixture_git git init -q --template= "$outside_fixture/escape"); then
	echo "FAIL: fixture mutation outside its root was accepted"
	failures=$((failures + 1))
elif [ -e "$outside_fixture/escape/.git" ]; then
	echo "FAIL: refused fixture mutation wrote outside its root"
	failures=$((failures + 1))
fi
GIT_DIR="$odd_fixture/guard-other/.git" fixture_git git init -q --template= "$odd_fixture/guard-new" || exit 1
GIT_DIR="$odd_fixture/guard-other/.git" GIT_WORK_TREE="$odd_fixture/guard-other" \
	GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=fixture.injected GIT_CONFIG_VALUE_0=unexpected \
	fixture_git git -C "$odd_fixture/guard-target" config fixture.guard expected || exit 1
GIT_DIR="$odd_fixture/guard-other/.git" fixture_git git -C "$odd_fixture/guard-target" \
	-c user.name=fixture -c user.email=fixture@example.invalid commit -q --allow-empty -m init || exit 1
GIT_DIR="$odd_fixture/guard-other/.git" fixture_git git -C "$odd_fixture/guard-target" \
	worktree add -q --detach "$odd_fixture/guard-linked" 2>/dev/null || exit 1
if [ ! -d "$odd_fixture/guard-new/.git" ] || [ ! -f "$odd_fixture/guard-linked/.git" ] ||
	! observed="$(GIT_DIR="$odd_fixture/guard-other/.git" fixture_git_read -C "$odd_fixture/guard-target" config fixture.guard)" ||
	[ "$observed" != expected ] ||
	! cmp -s "$odd_fixture/guard-other/.git/config" "$odd_fixture/guard-other-config" ||
	[ -e "$odd_fixture/guard-other/.git/worktrees" ] ||
	GIT_DIR="$odd_fixture/guard-target/.git" fixture_git_read -C "$odd_fixture/guard-other" config fixture.guard >/dev/null ||
	GIT_DIR="$odd_fixture/guard-target/.git" fixture_git_read -C "$odd_fixture/guard-other" rev-parse --verify HEAD >/dev/null 2>&1; then
	echo "FAIL: inherited GIT_DIR redirected fixture mutation"
	failures=$((failures + 1))
else
	echo "ok: inherited GIT_DIR cannot redirect fixture mutation"
fi
# Both an exported selector and a temporary function assignment must be cleared independently.
if fixture_git git init -q --template= "$odd_fixture/guard-outer" &&
	cp "$odd_fixture/guard-outer/.git/config" "$odd_fixture/guard-outer-config" && (
	export "GIT_DIR=$odd_fixture/guard-outer/.git" || exit 1
	GIT_DIR="$odd_fixture/guard-other/.git" fixture_git git -C "$odd_fixture/guard-target" config fixture.layered expected || exit 1
	observed="$(GIT_DIR="$odd_fixture/guard-other/.git" fixture_git_read -C "$odd_fixture/guard-target" config fixture.layered)" || exit 1
	[ "$observed" = expected ]
) && cmp -s "$odd_fixture/guard-outer/.git/config" "$odd_fixture/guard-outer-config" &&
	cmp -s "$odd_fixture/guard-other/.git/config" "$odd_fixture/guard-other-config" &&
	[ ! -e "$odd_fixture/guard-outer/.git/refs/heads/main" ]; then
	echo "ok: nested Git selectors cannot redirect fixture reads or writes"
else
	echo "FAIL: nested Git selectors redirected fixture reads or writes"
	failures=$((failures + 1))
fi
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
fixture_git git init -q --bare --template= "$odd_fixture/home/.git" || exit 1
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
fixture_git git init -q --template= "$odd_fixture/distrusted" || exit 1
dubious_out="$(cd "$odd_fixture/distrusted" && GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
	GIT_TEST_ASSUME_DIFFERENT_OWNER=1 "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
if ! printf '%s' "$dubious_out" | grep -q 'could not identify the repository root'; then
	echo "FAIL: router CLI in a repository of dubious ownership: expected a refusal, got: $dubious_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI in a repository of dubious ownership refuses the call"
fi
fixture_git git init -q --template= "$odd_fixture/future" || exit 1
fixture_git git -C "$odd_fixture/future" config core.repositoryformatversion 2 || exit 1
future_out="$(cd "$odd_fixture/future" && "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
if ! printf '%s' "$future_out" | grep -q 'could not identify the repository root'; then
	echo "FAIL: router CLI in a repository of an unsupported format: expected a refusal, got: $future_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI in a repository of an unsupported format refuses the call"
fi
# A linked worktree's .git is a file; git names the worktree, so the call is routed to that worktree's policy.
fixture_git git init -q --template= "$odd_fixture/main" || exit 1
fixture_git git -C "$odd_fixture/main" -c user.name=fixture -c user.email=fixture@example.invalid \
	commit -q --allow-empty -m init || exit 1
fixture_git git -C "$odd_fixture/main" worktree add -q --detach "$odd_fixture/linked" 2>/dev/null || exit 1
mkdir -p "$odd_fixture/linked/.agents"
printf '{"protected_paths":[],"allowed_paths":[]}\n' >"$odd_fixture/linked/.agents/agent-policy.json"
linked_out="$(cd "$odd_fixture/linked" && "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
if [ ! -f "$odd_fixture/linked/.git" ] || ! printf '%s' "$linked_out" | grep -q 'Destination policy endpoint is unavailable'; then
	echo "FAIL: router CLI in a linked worktree: expected the worktree's policy to apply, got: $linked_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI in a linked worktree applies the worktree's policy"
fi
# git stops looking upward at an invalid .git file, so a directory holding one, such as a pruned worktree directory
# under a checkout, names no work tree even though a real checkout encloses it. The enclosing checkout's policy still
# applies to a call that targets only the working directory; an ancestor git refuses, or one that cannot be asked,
# refuses the call; with no enclosing checkout the call stays outside every checkout.
expect_routed() {
	local name="$1" directory="$2" out
	out="$(cd "$directory" && "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
	if ! printf '%s' "$out" | grep -q 'Destination policy endpoint is unavailable'; then
		echo "FAIL: $name: expected the enclosing checkout's policy to apply, got: $out"
		failures=$((failures + 1))
	else
		echo "ok: $name"
	fi
}
expect_silent() {
	local name="$1" directory="$2" out code
	out="$(cd "$directory" && "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
	code=$?
	if [ "$code" -ne 0 ] || [ -n "$out" ]; then
		echo "FAIL: $name: expected silence, got exit $code: $out"
		failures=$((failures + 1))
	else
		echo "ok: $name"
	fi
}
fixture_git git init -q --template= "$odd_fixture/enclosing" || exit 1
mkdir -p "$odd_fixture/enclosing/.agents" "$odd_fixture/enclosing/worktrees/pruned/src"
printf '{"protected_paths":[],"allowed_paths":[]}\n' >"$odd_fixture/enclosing/.agents/agent-policy.json"
printf 'gitdir: %s\n' "$odd_fixture/enclosing/.git/worktrees/pruned" >"$odd_fixture/enclosing/worktrees/pruned/.git"
expect_routed 'router CLI in a pruned worktree directory applies the enclosing checkout policy' \
	"$odd_fixture/enclosing/worktrees/pruned"
expect_routed 'router CLI below a pruned worktree directory applies the enclosing checkout policy' \
	"$odd_fixture/enclosing/worktrees/pruned/src"
printf 'not a gitfile\n' >"$odd_fixture/enclosing/worktrees/pruned/.git"
expect_routed 'router CLI beside an invalid gitfile in a checkout applies the enclosing checkout policy' \
	"$odd_fixture/enclosing/worktrees/pruned"
mkdir -p "$odd_fixture/enclosing/vendor"
fixture_git git init -q --bare --template= "$odd_fixture/enclosing/vendor/.git" || exit 1
mkdir -p "$odd_fixture/enclosing/vendor/work"
expect_routed 'router CLI below a bare .git ancestor in a checkout applies the enclosing checkout policy' \
	"$odd_fixture/enclosing/vendor/work"
mkdir -p "$odd_fixture/plain/deep/stale"
printf 'gitdir: %s\n' "$odd_fixture/plain/gone" >"$odd_fixture/plain/deep/stale/.git"
expect_silent 'router CLI in a stale .git directory outside every checkout stays silent' "$odd_fixture/plain/deep/stale"
mkdir -p "$odd_fixture/plain/deep/stale/inner"
expect_silent 'router CLI below a stale .git file outside every checkout stays silent' \
	"$odd_fixture/plain/deep/stale/inner"
# An enclosing checkout git refuses has not shown the call to be outside a checkout, so the call is refused.
printf 'gitdir: %s\n' "$odd_fixture/enclosing/.git/worktrees/pruned" >"$odd_fixture/enclosing/worktrees/pruned/.git"
refused_out="$(cd "$odd_fixture/enclosing/worktrees/pruned" && GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
	GIT_TEST_ASSUME_DIFFERENT_OWNER=1 "$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
if ! printf '%s' "$refused_out" | grep -q 'could not identify the repository root'; then
	echo "FAIL: router CLI in a pruned worktree directory of a distrusted checkout: expected a refusal, got: $refused_out"
	failures=$((failures + 1))
else
	echo "ok: router CLI in a pruned worktree directory of a distrusted checkout refuses the call"
fi
# A bare repository not named .git, below a checkout, is not a work tree either, and the checkout around it holds the
# call. The directory holding the nearest .git entry is asked too, because that entry may belong to this checkout.
mkdir -p "$odd_fixture/enclosing/libs"
fixture_git git init -q --bare --template= "$odd_fixture/enclosing/libs/lib.git" || exit 1
expect_routed 'router CLI inside a bare repository named otherwise in a checkout applies the checkout policy' \
	"$odd_fixture/enclosing/libs/lib.git"
# git prints the repository path in some refusals, so a path that spells another message must not pass for that message.
# One naming the stale-repository message, and one whose name breaks a line before it, must still be refused.
expect_refused() {
	local name="$1" directory="$2" out
	out="$(cd "$directory" && GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_TEST_ASSUME_DIFFERENT_OWNER=1 \
		"$node_bin" "$ROUTER" --scope external --harness claude <<<"$cli_payload" 2>&1)"
	if ! printf '%s' "$out" | grep -q 'could not identify the repository root'; then
		echo "FAIL: $name: expected a refusal, got: $out"
		failures=$((failures + 1))
	else
		echo "ok: $name"
	fi
}
for injected in 'fatal: not a git repository' $'inject\nfatal: not a git repository' \
	'fatal: this operation must be run in a work tree'; do
	fixture_git git init -q --template= "$odd_fixture/injected/$injected" || exit 1
	expect_refused 'router CLI in a distrusted checkout whose path spells a no-work-tree message refuses the call' \
		"$odd_fixture/injected/$injected"
done

# The router must run when Node is given a symlink to it, as an installed binding is. Otherwise it exits silently
# and allows every call.
link_fixture="$run_fixture/link"
mkdir "$link_fixture" || exit 1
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

# A failed required bare-repository setup must not pass the expected-silent case vacuously.
if [ "${ROUTER_SETUP_FAILURE_PROBE:-}" != 1 ]; then
	setup_probe="$run_fixture/setup-probe"
	mkdir -p "$setup_probe/child" || exit 1
	real_fixture_git="$(command -v git)" || exit 1
	if ! cat >"$setup_probe/git" <<'SH'
#!/usr/bin/env bash
init_seen=false
bare_seen=false
for argument in "$@"; do
  case "$argument" in
    init) init_seen=true ;;
    --bare) bare_seen=true ;;
    */home/.git)
      if [ "$init_seen" = true ] && [ "$bare_seen" = true ]; then
        case "$argument" in
          "$TMPDIR"/*) ;;
          *) echo 'router-test: bare-init fixture escaped the child temporary parent' >&2; exit 1 ;;
        esac
        echo 'router-test: injected bare-init failure' >&2
        exit 1
      fi
      ;;
  esac
done
exec "$REAL_FIXTURE_GIT" "$@"
SH
	then
		exit 1
	fi
	chmod +x "$setup_probe/git" || exit 1
	if TMPDIR="$setup_probe/child" PATH="$setup_probe:$PATH" REAL_FIXTURE_GIT="$real_fixture_git" ROUTER_SETUP_FAILURE_PROBE=1 \
		"$BASH" "$0" >"$setup_probe/output" 2>&1; then
		echo "FAIL: required bare Git setup failure was accepted"
		failures=$((failures + 1))
	elif ! grep -qx 'router-test: injected bare-init failure' "$setup_probe/output"; then
		echo "FAIL: required bare Git setup failure was not reached"
		failures=$((failures + 1))
	elif grep -q 'router CLI below a bare .git ancestor stays silent' "$setup_probe/output"; then
		echo "FAIL: expected-silent case ran after required Git setup failed"
		failures=$((failures + 1))
	elif ! leftovers="$(ls -A "$setup_probe/child")" || [ -n "$leftovers" ]; then
		echo "FAIL: required Git setup failure left fixtures in the child temporary parent"
		failures=$((failures + 1))
	else
		echo "ok: required bare Git setup failure stops the fixture"
	fi

	# A misleading temporary-name result must not let teardown remove a resource the child never created.
	mkdir "$setup_probe/foreign" "$setup_probe/ownership" "$setup_probe/ownership/router-test.EXIST1" || exit 1
	printf 'synthetic sentinel\n' >"$setup_probe/foreign/sentinel" || exit 1
	printf 'synthetic sentinel\n' >"$setup_probe/ownership/router-test.EXIST1/sentinel" || exit 1
	ln -s "$setup_probe/foreign" "$setup_probe/ownership/router-test.LINK01" || exit 1
	cat >"$setup_probe/mktemp" <<'SH' || exit 1
#!/usr/bin/env bash
printf '%s\n' "$ROUTER_MKTEMP_RETURN"
SH
	chmod +x "$setup_probe/mktemp" || exit 1
	expect_unowned_root_refused() {
		local name="$1" returned="$2" expected="$3" sentinel="$4" observed
		if TMPDIR="$setup_probe/ownership" PATH="$setup_probe:$PATH" ROUTER_MKTEMP_RETURN="$returned" \
			ROUTER_SETUP_FAILURE_PROBE=1 "$BASH" "$0" >"$setup_probe/ownership-output" 2>&1; then
			echo "FAIL: $name: child accepted an unowned fixture root"
			failures=$((failures + 1))
		elif ! grep -Fxq "$expected" "$setup_probe/ownership-output" ||
			grep -q '^ok:' "$setup_probe/ownership-output" ||
			{ [ ! -e "$returned" ] && [ ! -L "$returned" ]; } ||
			! observed="$(cat -- "$sentinel")" || [ "$observed" != 'synthetic sentinel' ]; then
			echo "FAIL: $name: unowned fixture was not refused and retained"
			failures=$((failures + 1))
		else
			echo "ok: $name"
		fi
	}
	expect_unowned_root_refused 'temporary name outside the requested parent is refused' "$setup_probe/foreign" \
		'FAIL: router fixture candidate escaped the temporary parent' "$setup_probe/foreign/sentinel"
	expect_unowned_root_refused 'temporary name colliding with a symlink is refused' "$setup_probe/ownership/router-test.LINK01" \
		'FAIL: router fixture root could not be claimed' "$setup_probe/foreign/sentinel"
	expect_unowned_root_refused 'temporary name colliding with an existing directory is refused' "$setup_probe/ownership/router-test.EXIST1" \
		'FAIL: router fixture root could not be claimed' "$setup_probe/ownership/router-test.EXIST1/sentinel"
fi

if [ "$failures" -ne 0 ]; then
	echo "agent-policy-router regression: $failures failure(s)"
	exit 1
fi
echo "agent-policy-router regression: all cases pass"
