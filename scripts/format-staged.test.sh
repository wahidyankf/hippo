#!/usr/bin/env bash
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd -P)
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
printf '{"ignorePatterns":["ignored.md"]}\n' >"${scratch}/.oxfmtrc.json"
printf '# ignored\n' >"${scratch}/ignored.md"
(cd "${scratch}" && PATH="${root}/node_modules/.bin:${PATH}" bash "${root}/scripts/format-staged.sh" ignored.md)
printf 'ok: ignored staged paths do not fail formatting\n'
printf 'const broken = ;\n' >"${scratch}/broken.js"
if (cd "${scratch}" && PATH="${root}/node_modules/.bin:${PATH}" bash "${root}/scripts/format-staged.sh" broken.js >/dev/null 2>&1); then
	printf 'FAIL: syntax errors must fail staged formatting\n' >&2
	exit 1
fi
printf 'ok: formatting errors still fail\n'
