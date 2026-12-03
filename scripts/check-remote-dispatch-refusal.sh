#!/usr/bin/env bash
# Verify the remote-dispatch target, refusal, and placement contract (RD-A2).
set -euo pipefail

repo_root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)

entrypoint="$repo_root/repo-governance/development/resource-aware-development.md"
module="$repo_root/repo-governance/development/resource-aware-development/remote-dispatch.md"
map="$repo_root/repo-governance/development/README.md"
config="$repo_root/repo-config.yml"

failed() {
	printf 'FAIL: %s\n' "$1" >&2
	exit 1
}
# Assertions use short phrases: proseWrap reflows long lines, so a long phrase can split. Keep each under ~30 characters.
# A line break inside a phrase counts as a space.
requires() {
	local text
	text=$(tr -s '[:space:]' ' ' <"$1")
	[[ $text == *"$2"* ]] || failed "${1#"$repo_root/"} does not state \`$2\`"
}

for document in "$entrypoint" "$module" "$map" "$config"; do
	[[ -r "$document" ]] || failed "${document#"$repo_root/"} is missing or unreadable"
done

# The environment binding is retired: targets come from the agent context listing.
! grep -Fq 'REMOTE_DISPATCH_HOME' "$module" "$entrypoint" || failed 'the retired REMOTE_DISPATCH_HOME binding is named'

# The entrypoint links to the module where the rule lives.
requires "$entrypoint" '](resource-aware-development/remote-dispatch.md)'
grep -Fxq '# Remote Dispatch' "$module" || failed 'the module has no Remote Dispatch heading'

# The backticks are literal Markdown.
# shellcheck disable=SC2016
for phrase in '43d7a58' 'context list' '`machines`' 'context: none' 'machines: none' 'invalid' 'command is unavailable' \
	'must not happen' 'recorded' 'refusal' 'Never dispatch to' 'measured' 'pressure' 'read normal' 'HIPPO boundary' \
	'placed on the target host' 'before remote work' 'delete the dispatch record last' 'public-repository-data-safety.md'; do
	requires "$module" "$phrase"
done
requires "$map" 'remote dispatch'
requires "$config" 'remote-dispatch-refusal'

printf '%s\n' 'Remote-dispatch refusal contract: PASS'
