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

# repositoryRoot must not throw when git cannot run, as with an empty PATH: it reports no root, and the router
# then refuses the call rather than crashing.
node_bin="$(command -v node)"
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

# The router must run when Node is given a symlink to it, as an installed binding is. Otherwise it exits silently
# and allows every call.
link_fixture="$(mktemp -d)"
ln -s "$ROUTER" "$link_fixture/router-link.mjs"
link_out="$("$node_bin" "$link_fixture/router-link.mjs" --help 2>&1)"
link_code=$?
rm -rf "$link_fixture"
if [ "$link_code" -ne 0 ] || ! printf '%s' "$link_out" | grep -q '"permissionDecision":"deny"'; then
	echo "FAIL: router run through a symlink: expected a deny with exit 0, got exit $link_code: $link_out"
	failures=$((failures + 1))
else
	echo "ok: router run through a symlink refuses"
fi

if [ "$failures" -ne 0 ]; then
	echo "agent-policy-router regression: $failures failure(s)"
	exit 1
fi
echo "agent-policy-router regression: all cases pass"
