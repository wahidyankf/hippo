#!/usr/bin/env bash
# Format exactly the staged or immutable-range paths Rhino selected. The runner
# supplies a disposable index snapshot for mutation and verifies cleanliness in
# pull-request replay, so this script never discovers a broader working tree.
set -euo pipefail

for file in "$@"; do
	[[ -e "$file" || -L "$file" ]] || continue
	case "$file" in
	*.go)
		go tool goimports -w "$file"
		go tool gofumpt -w "$file"
		;;
	pnpm-lock.yaml) ;;                                                                                     # pnpm writes this lockfile, and oxfmt ignores it by default.
	.cache/* | coverage/* | dist/* | generated-reports/* | local-tmp/* | node_modules/*) ;;                # oxfmt ignores these (.oxfmtrc.json).
	.claude/agents/* | .claude/skills/* | .codex/agents/* | .opencode/agents/* | .commandcode/agents/*) ;; # generated adapters: byte-exact output of ./rhino harness adapters generate.
	.pi/agents/* | .agents/agents/* | .rhino-adapter-transaction-* | specs/fixtures/*) ;;                  # generated adapters and fixtures that oxfmt ignores.
	*.md | *.json | *.jsonc | *.yaml | *.yml | *.js | *.mjs | *.cjs | *.ts | *.tsx | *.jsx)
		oxfmt --write --no-error-on-unmatched-pattern "$file"
		;;
	*.sh | hippo | .husky/commit-msg | .husky/post-checkout | .husky/post-merge | .husky/pre-commit | .husky/pre-push)
		go tool shfmt -w "$file"
		;;
	*) ;;
	esac
done
