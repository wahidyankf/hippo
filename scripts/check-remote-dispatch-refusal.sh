#!/usr/bin/env bash
# Verify the remote-dispatch placement and refusal contract (RD-A2).
set -euo pipefail

repo_root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)

entrypoint="$repo_root/repo-governance/development/resource-aware-development.md"
module="$repo_root/repo-governance/development/resource-aware-development/remote-dispatch.md"
map="$repo_root/repo-governance/development/README.md"
config="$repo_root/repo-config.yml"

[[ -r "$entrypoint" ]] || {
	printf 'FAIL: remote-dispatch entrypoint is missing or unreadable\n' >&2
	exit 1
}

[[ -r "$module" ]] || {
	printf 'FAIL: remote-dispatch module is missing or unreadable\n' >&2
	exit 1
}

# The entrypoint links to the module where the rule now lives.
grep -Fq '](resource-aware-development/remote-dispatch.md)' "$entrypoint"

# The module holds the rule, copied from the current adopted catalog head.
grep -Fxq '# Remote Dispatch' "$module"
grep -Fq '48f2085' "$module"
grep -Fq 'REMOTE_DISPATCH_HOME' "$module"
grep -Fq 'dispatch must not happen' "$module"
grep -Fq 'recorded' "$module"
grep -Fq 'refusal' "$module"
grep -Fq 'measured' "$module"
grep -Fq 'pressure' "$module"
grep -Fq 'HIPPO boundary' "$module"
grep -Fq 'placed on' "$module"
grep -Fq 'target host' "$module"
grep -Fq 'before remote work' "$module"
grep -Fq 'delete the dispatch record last' "$module"
grep -Fq 'public-repository-data-safety.md' "$module"
grep -Fq 'remote dispatch' "$map"
grep -Fq 'remote-dispatch-refusal' "$config"

printf '%s\n' 'Remote-dispatch refusal contract: PASS'
