#!/bin/sh
# The pip-audit gate: exports the locked Python tools with their hashes, then audits that export against the advisory
# database. Auditing the export, not a re-resolved list, means the audit sees exactly what uv installs from uv.lock.
set -eu

repo_root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "${repo_root}"

audit=$(mktemp)
trap 'rm -f "${audit}"' EXIT
uv export --locked --no-emit-project --format requirements-txt --output-file "${audit}" >/dev/null
uv run --locked pip-audit --requirement "${audit}" --require-hashes --disable-pip --strict
