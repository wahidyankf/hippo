#!/bin/sh
# The shell-lint gate: the pinned ShellCheck with every optional check enabled
# and style severity, over the one shell file list. Every finding fails the
# gate, notes and style suggestions included, so nothing stays below a threshold.
set -eu

repo_root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "${repo_root}"

# Capture the list first, so a failure to produce it stops the gate instead of
# analysing an empty or partial list and passing.
list=$(./scripts/shell-files.sh)
set --
while IFS= read -r file; do
	set -- "$@" "${file}"
done <<EOF
${list}
EOF

exec ./scripts/shellcheck.sh --enable=all --severity=style --format=gcc -- "$@"
