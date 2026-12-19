#!/usr/bin/env bash
# Tests for agent-hippo-guard.sh. The guard always exits 0; what varies is whether a `deny`
# payload is emitted. Both directions are asserted — a guard verified only on its denying cases
# would pass while denying everything, which in a PreToolUse hook means the session cannot run any
# command at all.
#
# The firing assertion checks the payload SHAPE, not merely that output exists. PreToolUse discards
# plain-text stdout to the debug log, so a guard printing prose is silently inert while still
# looking "non-empty" to a length check — the exact way a hook can pass its own suite and still let
# the host run out of memory.
set -uo pipefail
git_local_env_vars=$(git rev-parse --local-env-vars) || exit 1
while IFS= read -r git_local_env_var; do
	unset "$git_local_env_var"
done <<<"$git_local_env_vars"

# Absolute, because the consumer cases below run from another directory: a relative path would
# miss the hook there, and the resulting silence would pass as a correct allow.
HOOK="$(cd "$(dirname "$0")" && pwd)/agent-hippo-guard.sh"
pass=0
fail=0

# The guard acts only inside a consuming repository, so every case below runs from one: a git checkout holding a
# ./hippo and a hippo.lock. Run from a checkout without them, each deny case would fail for the wrong reason.
scratch="$(mktemp -d)"
scratch=$(cd "$scratch" && pwd -P) || exit 1
trap 'rm -rf "$scratch"' EXIT
mkdir "$scratch/git-template" || exit 1
# Fixture repositories take no global or system Git configuration and no template hooks.
init_repo() {
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_CONFIG_NOSYSTEM=1 \
		GIT_CEILING_DIRECTORIES="$scratch" GIT_TEMPLATE_DIR="$scratch/git-template" \
		git init -q "$1" 2>/dev/null || exit 1
}
consumer="$scratch/consumer"
init_repo "$consumer"
printf '#!/bin/sh\n' >"$consumer/hippo"
chmod +x "$consumer/hippo"
: >"$consumer/hippo.lock"
cd "$consumer" || exit 1

bash_payload() { jq -nc --arg c "$1" '{tool_name:"Bash",tool_input:{command:$c}}'; }

expect() {
	local label="$1" payload="$2" want="$3" out code
	out="$(printf '%s' "$payload" | "$HOOK" 2>/dev/null)"
	code=$?
	if [ "$code" -ne 0 ]; then
		echo "FAIL: $label — exited $code, guard must always exit 0"
		fail=$((fail + 1))
		return
	fi
	if [ "$want" = "denies" ]; then
		if ! printf '%s' "$out" | jq -e '
			.hookSpecificOutput.hookEventName == "PreToolUse"
			and .hookSpecificOutput.permissionDecision == "deny"
			and (.hookSpecificOutput.permissionDecisionReason | type == "string" and length > 80)
		' >/dev/null 2>&1; then
			echo "FAIL: $label — expected a deny payload, got: ${out:-<empty>}"
			fail=$((fail + 1))
			return
		fi
	fi
	if [ "$want" = "allows" ] && [ -n "$out" ]; then
		echo "FAIL: $label — expected silence, got: $out"
		fail=$((fail + 1))
		return
	fi
	pass=$((pass + 1))
}

cmd_denies() { expect "$1" "$(bash_payload "$2")" denies; }
cmd_allows() { expect "$1" "$(bash_payload "$2")" allows; }

# --- Non-Bash and malformed input: never decide -----------------------------------------------
expect "Edit tool is not matched" '{"tool_name":"Edit","tool_input":{"file_path":"AGENTS.md"}}' allows
expect "Read tool is not matched" '{"tool_name":"Read","tool_input":{"file_path":"package.json"}}' allows
expect "missing command" '{"tool_name":"Bash","tool_input":{}}' allows
expect "empty payload" '{}' allows
cmd_allows "empty command string" ""

# --- The boundary itself, in each form it legitimately appears in ------------------------------
cmd_allows "canonical guarded form" "rtk ./hippo run --class transactional --resource-tier standard --disk-path . -- npm install"
cmd_allows "guarded without rtk" "./hippo run --class ephemeral --resource-tier heavy --disk-path . -- npm exec nx -- run app:build"
cmd_allows "guarded after a cd" "cd apps/ose-id-be && ../../hippo run --class ephemeral --resource-tier heavy --disk-path . -- dotnet build"
cmd_allows "guarded fan-out" "rtk ./hippo run --class ephemeral --resource-tier heavy --disk-path . -- npm exec nx -- affected -t build"
cmd_allows "hippo on PATH" "hippo run --class ephemeral --resource-tier standard --disk-path . -- cargo test"
cmd_allows "hippo status is not compute" "rtk ./hippo status"

# --- The carve-out that must NOT be wrapped ----------------------------------------------------
# Every compute-bearing package.json script already carries its own boundary. Denying these would
# push the model into double-guarding, where the inner call waits on its own ancestor's lease.
cmd_allows "npm run script" "rtk npm run build"
cmd_allows "npm run with args" "rtk npm run test -- --watch=false"
cmd_allows "npm test alias" "rtk npm test"

# --- Ordinary non-compute commands -------------------------------------------------------------
cmd_allows "git status" "rtk git status"
cmd_allows "reading a file" "rtk cat package.json"
cmd_allows "listing" "rtk ls apps/"

# --- Trivial metadata invocations ---------------------------------------------------------------
cmd_allows "tool version" "rtk dotnet --version"
cmd_allows "npx tool version" "rtk npx playwright --version"
cmd_allows "cargo version" "cargo --version"
cmd_allows "npm help" "npm --help"
cmd_allows "tool subcommand help" "rtk nx run --help"
cmd_allows "dotnet metadata verb" "rtk dotnet --list-sdks"
cmd_allows "cargo metadata is not compute" "rtk cargo metadata --format-version 1"
cmd_allows "mix help is not compute" "rtk mix --help"

# --- npm exec / install / ci ---------------------------------------------------------------------
cmd_denies "unguarded npm install" "rtk npm install"
cmd_denies "unguarded npm ci" "npm ci"
cmd_denies "unguarded npm exec" "rtk npm exec nx -- run ose-id-be:test:quick"
cmd_denies "the exact fan-out that exhausted the host" "rtk npm exec nx -- run-many -t typecheck,lint,test:quick -p ose-id-be,ose-id-web"

# --- npx -------------------------------------------------------------------------------------------
cmd_denies "unguarded npx" "rtk npx nx run ose-id-web:build"
cmd_denies "unguarded npx playwright" "npx playwright test"

# --- oxfmt and markdownlint-cli2 without HIPPO admission ------------------------------------------
# Only these two tools, and only through a spelling that refuses to install a missing tool. Verified
# with npm 11: `npx --no-install` and `npm exec --no` cancel the fetch, but `npm exec --no-install` only
# warns and still installs, so it does not qualify. File arguments are never inspected.
cmd_allows "npx no-install oxfmt check" "npx --no-install oxfmt --check x.md"
cmd_allows "rtk npx no-install markdownlint-cli2" "rtk npx --no-install markdownlint-cli2 '**/*.md'"
cmd_allows "npm exec no separator markdownlint-cli2" 'npm exec --no -- markdownlint-cli2 "**/*.md"'
cmd_allows "npm exec no-flag oxfmt without separator" "npm exec --no oxfmt -- --help"
cmd_allows "rtk npm exec no-flag oxfmt with separator" "rtk npm exec --no -- oxfmt --check ."
cmd_allows "env assignment before an admitted tool" "CI=1 npx --no-install oxfmt --check ."
cmd_allows "path-qualified npx before an admitted tool" "/usr/bin/npx --no-install oxfmt --check ."
cmd_allows "admitted oxfmt with an output redirect" "npx --no-install oxfmt --check . >/tmp/oxfmt.log"
# `npx --no` exits 0 without running the tool when the tool is missing, so it is not an accepted spelling.
cmd_denies "npx --no oxfmt write" "npx --no oxfmt --write ."
cmd_denies "rtk npx --no markdownlint-cli2" "rtk npx --no markdownlint-cli2 '**/*.md'"
cmd_denies "npx oxfmt without a no-install flag" "npx oxfmt --check x.md"
cmd_denies "npm exec oxfmt without a no-install flag" "npm exec -- oxfmt --check ."
cmd_denies "npm exec no-install spelling still installs" "npm exec --no-install -- oxfmt --check ."
cmd_denies "npx no-install other tool" "npx --no-install eslint ."
cmd_allows "pnpm exec admitted oxfmt check" "pnpm exec oxfmt --check ."
cmd_allows "rtk pnpm exec admitted markdownlint-cli2" "rtk pnpm exec markdownlint-cli2 '**/*.md'"
cmd_denies "pnpm exec other tool" "pnpm exec eslint ."
cmd_denies "pnpm exec oxfmt with a version suffix" "pnpm exec oxfmt@0.82.0 --check ."
cmd_denies "pnpm install" "pnpm install"
cmd_denies "pnpm i" "pnpm i"
cmd_denies "pnpm add" "pnpm add left-pad"
cmd_denies "pnpm dlx" "pnpm dlx create-foo"
cmd_denies "rtk pnpm install frozen lockfile" "rtk pnpm install --frozen-lockfile"
cmd_denies "pnpm -C flag before install" "pnpm -C apps install"
cmd_denies "pnpm dir flag before add" "pnpm --dir apps add left-pad"
cmd_denies "pnpm filter flag before dlx" "pnpm --filter ./apps dlx create-foo"
cmd_denies "pnpm recursive flag before install" "pnpm -r install"
cmd_denies "pnpm reporter value before i" "pnpm --reporter append-only i"
cmd_denies "pnpm update" "pnpm update"
cmd_denies "pnpm up" "pnpm up left-pad"
cmd_denies "pnpm upgrade" "pnpm upgrade"
cmd_denies "pnpm fetch" "pnpm fetch"
cmd_denies "pnpm rebuild" "pnpm rebuild"
cmd_denies "pnpm rb" "pnpm rb"
cmd_denies "pnpm create" "pnpm create vite app"
cmd_denies "pnpm x" "pnpm x create-foo"
cmd_denies "pnpm install-test" "pnpm install-test"
cmd_denies "pnpm it" "pnpm it"
cmd_denies "pnpm remove" "pnpm remove left-pad"
cmd_denies "pnpm rm" "pnpm rm left-pad"
cmd_denies "pnpm uninstall" "pnpm uninstall left-pad"
cmd_denies "pnpm un" "pnpm un left-pad"
cmd_denies "pnpm -C apps exec eslint" "pnpm -C apps exec eslint ."
cmd_denies "pnpm recursive exec other tool" "pnpm -r exec eslint ."
cmd_allows "pnpm -C apps exec admitted oxfmt" "pnpm -C apps exec oxfmt --check ."
cmd_allows "pnpm -r exec admitted markdownlint-cli2" "pnpm -r exec markdownlint-cli2 '**/*.md'"
cmd_allows "pnpm -C apps run script" "pnpm -C apps run build"
cmd_allows "pnpm recursive test script" "pnpm -r test"
cmd_allows "rtk pnpm -C apps run script" "rtk pnpm -C apps run build"
cmd_denies "pnpm with runs another pnpm version" "pnpm with 11 install"
cmd_denies "pnpm store add fetches packages" "pnpm store add left-pad"
cmd_denies "pnpm store status is denied with the whole store verb" "pnpm store status"
cmd_denies "pnpm approve-builds grants build scripts" "pnpm approve-builds"
cmd_denies "pnpm approve grants build scripts" "pnpm approve left-pad"
cmd_denies "pnpm permissions approve grants build scripts" "pnpm permissions approve left-pad"
cmd_denies "pnpm pm namespace reaches approve-builds" "pnpm pm approve-builds"
cmd_denies "pnpm uni is an alias of uninstall" "pnpm uni left-pad"
cmd_denies "pnpm ln is an alias of link" "pnpm ln ../dep"
cmd_denies "pnpm link installs" "pnpm link ../dep"
cmd_denies "pnpm unlink reinstalls" "pnpm unlink left-pad"
cmd_denies "pnpm dedupe installs" "pnpm dedupe"
cmd_denies "pnpm patch prepares a dependency change" "pnpm patch left-pad"
cmd_denies "pnpm patch-commit writes a dependency change" "pnpm patch-commit ./patch"
cmd_denies "pnpm patch-remove" "pnpm patch-remove left-pad"
cmd_denies "pnpm pack runs lifecycle scripts" "pnpm pack"
cmd_denies "pnpm pack-app compiles an executable" "pnpm pack-app ./main.cjs"
cmd_denies "pnpm publish runs lifecycle scripts" "pnpm publish"
cmd_denies "pnpm stage publishes" "pnpm stage"
cmd_denies "pnpm version runs version scripts" "pnpm version patch"
cmd_denies "pnpm prune runs scripts" "pnpm prune"
cmd_denies "pnpm doctor may benchmark installs" "pnpm doctor --benchmark"
cmd_denies "pnpm init may fetch pnpm" "pnpm init --init-package-manager"
cmd_denies "pnpm shim writes launchers" "pnpm shim"
cmd_denies "pnpm setup fetches pnpm" "pnpm setup"
cmd_denies "pnpm env fetches node" "pnpm env use --global 24"
cmd_denies "pnpm runtime fetches a runtime" "pnpm runtime set node 22 -g"
cmd_denies "pnpm rt alias of runtime" "pnpm rt set node 22 -g"
cmd_denies "pnpm self-update replaces pnpm" "pnpm self-update 9"
cmd_denies "pnpm edit changes a dependency" "pnpm edit left-pad"
cmd_allows "pnpm ignored-builds only lists" "pnpm ignored-builds"
cmd_allows "pnpm outdated reads the registry" "pnpm outdated"
cmd_allows "pnpm v is view, a registry read" "pnpm v left-pad"
cmd_denies "pnpm unknown verb runs a bin" "pnpm fakebin hello"
cmd_denies "pnpm script shorthand is not a pnpm command" "pnpm lint"
cmd_allows "pnpm admitted tool by shorthand" "pnpm oxfmt --check ."
cmd_allows "pnpm admitted markdown tool by shorthand" "pnpm markdownlint-cli2 '**/*.md'"
cmd_allows "pnpm run script" "pnpm run lint"
cmd_allows "pnpm test verb" "pnpm test"
cmd_allows "pnpm version flag" "pnpm --version"
cmd_allows "pnpm help verb" "pnpm help"
cmd_denies "pnpm ci" "pnpm ci"
cmd_denies "pnpm clean-install" "pnpm clean-install"
cmd_denies "pnpm ic" "pnpm ic"
cmd_denies "pnpm pipeline" "pnpm pipeline"
cmd_denies "pnpm multi exec" "pnpm multi exec eslint ."
cmd_denies "pnpm m exec" "pnpm m exec eslint ."
cmd_denies "pnpm deploy" "pnpm deploy out"
cmd_denies "pnpm store-dir value before install" "pnpm --store-dir /x install"
cmd_denies "pnpm lockfile-dir value before add" "pnpm --lockfile-dir /x add left-pad"
cmd_denies "pnpm modules-dir value before dlx" "pnpm --modules-dir /x dlx create-foo"
cmd_denies "pnpm virtual-store-dir value before install" "pnpm --virtual-store-dir /x install"
cmd_denies "pnpm cache-dir value before install" "pnpm --cache-dir /x install"
cmd_denies "pnpm registry value before install" "pnpm --registry https://registry.example.test install"
cmd_denies "pnpm userconfig value before install" "pnpm --userconfig /x install"
cmd_allows "pnpm store-dir value before run" "pnpm --store-dir /x run lint"
# --- pnpm's other bin names, yarn, and corepack judge the program they launch ---------------------------
cmd_denies "pnpx launches a package" "pnpx create-thing"
cmd_denies "pnx launches a package" "pnx create-thing"
cmd_denies "pn install" "pn install"
cmd_denies "pn add" "pn add left-pad"
cmd_denies "pn runs a binary" "pn go test ./..."
cmd_denies "pn exec other tool" "pn exec eslint ."
cmd_denies "pn dir value before install" "pn -C apps install"
cmd_denies "corepack pnpm install" "corepack pnpm install"
cmd_denies "corepack pnpx launches a package" "corepack pnpx create-thing"
cmd_denies "corepack pn add" "corepack pn add left-pad"
cmd_denies "corepack yarn install" "corepack yarn install"
cmd_denies "corepack yarnpkg install" "corepack yarnpkg install"
cmd_denies "corepack yarn runs a binary" "corepack yarn run eslint ."
cmd_denies "corepack prepare fetches a manager" "corepack prepare pnpm@12.29.0 --activate"
cmd_denies "corepack use fetches a manager" "corepack use pnpm@12"
cmd_denies "bare yarn installs" "yarn"
cmd_denies "yarn install" "yarn install"
cmd_denies "yarn add" "yarn add left-pad"
cmd_denies "yarn exec other tool" "yarn exec eslint ."
cmd_denies "yarn run falls back to a binary" "yarn run eslint ."
cmd_denies "yarn run with no name" "yarn run"
cmd_denies "yarn run flag before the name" "yarn run --silent lint"
cmd_denies "bare yarnpkg installs" "yarnpkg"
cmd_denies "yarnpkg install" "yarnpkg install"
cmd_denies "yarnpkg add" "yarnpkg add left-pad"
cmd_denies "yarnpkg run falls back to a binary" "yarnpkg run eslint ."
cmd_allows "pn run a script" "pn run test:quick"
cmd_allows "pnpm run a script" "pnpm run test:quick"
cmd_allows "pn exec admitted oxfmt" "pn exec oxfmt --check ."
cmd_allows "corepack pnpm exec admitted oxfmt" "corepack pnpm exec oxfmt --check ."
cmd_allows "corepack pnpm run a script" "corepack pnpm run test:quick"
cmd_allows "corepack pnpm version flag" "corepack pnpm --version"
cmd_allows "corepack enable" "corepack enable"
cmd_allows "corepack disable" "corepack disable"
cmd_allows "yarn run an allowed test script" "yarn run test:quick"
cmd_allows "yarn run an allowed lint script" "yarn run lint"
cmd_allows "yarn test" "yarn test"
cmd_allows "yarn version flag" "yarn --version"
cmd_allows "yarnpkg run an allowed script" "yarnpkg run test:integration"
cmd_allows "corepack yarn run an allowed script" "corepack yarn run test:e2e"
# --- mise exec launches the program after its options and --, which is judged as if run directly ----------
cmd_denies "mise exec pnpm install" "mise exec -- pnpm install"
cmd_denies "mise x pnpm install" "mise x -- pnpm install"
cmd_denies "mise x pnpm install without the separator" "mise x pnpm install"
cmd_denies "mise x pn add" "mise x -- pn add left-pad"
cmd_denies "mise x yarn install" "mise x -- yarn install"
cmd_denies "mise x corepack pnpm install" "mise x -- corepack pnpm install"
cmd_denies "corepack inside mise x inside mise exec" "mise exec -- mise x -- corepack pnpm install"
cmd_denies "mise x launches xargs" "mise x -- xargs pnpm install"
cmd_denies "mise x cd value before pnpm install" "mise x -C apps -- pnpm install"
cmd_denies "mise x jobs value before pnpm install" "mise x --jobs 2 -- pnpm install"
cmd_denies "mise x global cd before exec" "mise -C apps exec -- pnpm install"
cmd_denies "mise x command string" "mise x -c 'pnpm install'"
cmd_denies "mise x long command string" "mise exec --command='pnpm install'"
cmd_denies "mise x tool argument may install it" "mise x node@24 -- node app.js"
cmd_denies "mise x unknown option" "mise x --frobnicate -- echo ok"
cmd_denies "mise x cargo build" "mise x -- cargo build"
cmd_allows "mise exec pnpm run a script" "mise exec -- pnpm run test:quick"
cmd_allows "mise x pnpm exec admitted oxfmt" "mise x -- pnpm exec oxfmt --check ."
cmd_allows "mise x deny-net before a script" "mise x --deny-net -- pnpm run lint"
cmd_allows "mise x harmless program" "mise x -- echo ok"
cmd_allows "mise x pnpm version flag" "mise x -- pnpm --version"
cmd_allows "mise exec help" "mise exec --help"
cmd_allows "mise version flag" "mise --version"
cmd_allows "mise other subcommand is not judged here" "mise ls"
# --- mise's global options before the subcommand: only known ones, with their values, are skipped ---------
cmd_denies "mise short jobs value before exec" "mise -j 2 exec -- pnpm install"
cmd_denies "mise long jobs value before x" "mise --jobs 2 x -- pnpm install"
cmd_denies "mise log-level value before x" "mise --log-level debug x -- pnpm install"
cmd_denies "mise unknown global option" "mise --frobnicate x -- echo ok"
cmd_allows "mise env value before x" "mise -E ci x -- pnpm run lint"
cmd_allows "mise cd value before x" "mise -C apps x -- pnpm test"
cmd_allows "mise attached jobs before x" "mise --jobs=2 x -- echo ok"
# --- mise subcommands that run tasks, shells, stubs, or images; a bare task name runs that task ----------
cmd_denies "mise run a task" "mise run lint"
cmd_denies "mise r alias of run" "mise r build"
cmd_denies "mise run after a global option" "mise -C apps run build"
cmd_denies "mise watch a task" "mise watch build"
cmd_denies "mise en starts a shell" "mise en"
cmd_denies "mise tool-stub runs a stub" "mise tool-stub ./bin/tool"
cmd_denies "mise test-tool runs a tool" "mise test-tool node"
cmd_denies "mise oci run" "mise oci run"
cmd_denies "mise prepare installs dependencies" "mise prepare"
cmd_denies "mise task shorthand" "mise lint"
cmd_allows "mise tasks lists tasks" "mise tasks ls"
cmd_allows "mise install is not judged here" "mise install"
# --- nohup, timeout, and stdbuf launch the program after their options -----------------------------------
cmd_denies "nohup npm ci" "nohup npm ci"
cmd_denies "nohup separator pnpm install" "nohup -- pnpm install"
cmd_denies "timeout npm ci" "timeout 60 npm ci"
cmd_denies "timeout signal value before pnpm install" "timeout -s KILL 60 pnpm install"
cmd_denies "timeout attached kill-after before pnpm install" "timeout --kill-after=5 60 pnpm install"
cmd_denies "timeout unknown option" "timeout -x 60 echo ok"
cmd_denies "timeout then nohup then npm ci" "timeout 5 nohup npm ci"
cmd_denies "stdbuf attached mode before pnpm install" "stdbuf -oL pnpm install"
cmd_denies "stdbuf separate mode before npm ci" "stdbuf -o L npm ci"
cmd_denies "stdbuf long mode before cargo build" "stdbuf --output=L cargo build"
cmd_denies "stdbuf unknown option" "stdbuf -z npm ci"
cmd_denies "mise x timeout pnpm install" "mise x -- timeout 60 pnpm install"
cmd_allows "nohup harmless program" "nohup echo ok"
cmd_allows "nohup version flag" "nohup --version"
cmd_allows "timeout a script" "timeout 60 pnpm run test:quick"
cmd_allows "timeout kill-after value before admitted oxfmt" "timeout -k 5 60 oxfmt --check ."
cmd_allows "stdbuf a script" "stdbuf -oL pnpm run lint"
# --- every npm alias of install, install-test, ci, install-ci-test, and exec ------------------------------
cmd_denies "npm i" "npm i"
cmd_denies "npm add" "npm add left-pad"
cmd_denies "npm in" "npm in"
cmd_denies "npm ins" "npm ins"
cmd_denies "npm inst" "npm inst"
cmd_denies "npm insta" "npm insta"
cmd_denies "npm instal" "npm instal"
cmd_denies "npm isnt" "npm isnt"
cmd_denies "npm isnta" "npm isnta"
cmd_denies "npm isntal" "npm isntal"
cmd_denies "npm isntall" "npm isntall"
cmd_denies "npm install-test" "npm install-test"
cmd_denies "npm it" "npm it"
cmd_denies "npm clean-install" "npm clean-install"
cmd_denies "npm ic" "npm ic"
cmd_denies "npm install-clean" "npm install-clean"
cmd_denies "npm isntall-clean" "npm isntall-clean"
cmd_denies "npm install-ci-test" "npm install-ci-test"
cmd_denies "npm cit" "npm cit"
cmd_denies "npm clean-install-test" "npm clean-install-test"
cmd_denies "npm sit" "npm sit"
cmd_denies "npm x other tool" "npm x eslint ."
cmd_denies "corepack npm i" "corepack npm i"
cmd_denies "mise x npm i" "mise x -- npm i"
cmd_allows "npm x admitted no-install oxfmt" "npm x --no -- oxfmt --check ."
cmd_allows "npm run a script" "npm run lint"
# --- npm resolves an abbreviated or camelCase verb to its command, as its own deref does ----------------
cmd_denies "npm install-ci abbreviates install-ci-test" "npm install-ci"
cmd_denies "npm clean-install-t abbreviates clean-install-test" "npm clean-install-t"
cmd_denies "npm install-cl abbreviates install-clean" "npm install-cl"
cmd_denies "npm isntall-c abbreviates isntall-clean" "npm isntall-c"
cmd_denies "npm install-clea abbreviates install-clean" "npm install-clea"
cmd_denies "npm install-te abbreviates install-test" "npm install-te"
cmd_denies "npm camelCase installTest" "npm installTest"
cmd_denies "npm exe abbreviates exec" "npm exe eslint ."
cmd_denies "xargs npm exe other tool" "git ls-files | xargs npm exe eslint"
cmd_allows "npm exe admitted no-install oxfmt" "npm exe --no -- oxfmt --check ."
cmd_allows "npm ambiguous prefix names no command" "npm e"
cmd_allows "npm c is config" "npm c get registry"
cmd_allows "npm ls" "npm ls"
# --- mise's version flag is an option, not the end of the line -------------------------------------------
cmd_denies "mise version flag before x" "mise --version x -- pnpm install"
cmd_denies "mise short version flag before x" "mise -V x -- pnpm install"
cmd_denies "mise quiet and version flags before exec" "mise -q --version exec -- pnpm install"
cmd_denies "mise short version flag before run" "mise -V run install"
cmd_denies "mise version flag before a task name" "mise --version lint"
cmd_allows "mise short version flag alone" "mise -V"
# --- gtimeout and gstdbuf are the same launchers under their Homebrew names -----------------------------
cmd_denies "gtimeout npm ci" "gtimeout 60 npm ci"
cmd_denies "gstdbuf pnpm install" "gstdbuf -oL pnpm install"
cmd_denies "gtimeout unknown option" "gtimeout -x 60 echo ok"
cmd_allows "gtimeout a script" "gtimeout 60 pnpm run test:quick"
cmd_allows "gstdbuf a script" "gstdbuf -oL pnpm run lint"
# --- yarn run allows only the C14 targets, lint, and test ---------------------------------------------
cmd_denies "yarn run a script outside the list" "yarn run test:validators"
cmd_denies "yarn run typecheck is outside the list" "yarn run typecheck"
cmd_allows "yarn run behaviour coverage" "yarn run test:behaviour:coverage"
cmd_denies "npx no-install markdownlint without cli2" "npx --no-install markdownlint --check ."
cmd_denies "npx no-install versioned oxfmt" "npx --no-install oxfmt@3 --check ."
cmd_denies "npx no-install tool by path" "npx --no-install ./node_modules/.bin/oxfmt --check ."
cmd_denies "npx no-install separator is not accepted" "npx --no-install -- oxfmt --check ."
cmd_denies "npx no-install with no tool" "npx --no-install"
cmd_denies "bare npx" "npx"
cmd_denies "npm exec no-flag other tool" "npm exec --no -- some-other-tool"
cmd_denies "npx no-install extra flag before the tool" "npx --no-install --package=evil oxfmt --check ."
cmd_denies "npm exec no-flag extra flag before the tool" 'npm exec --no --call="npm ci" -- oxfmt'
cmd_denies "allowed oxfmt chained with unguarded npx" "npx --no-install oxfmt --check . && npx eslint ."
cmd_denies "allowed oxfmt chained with unguarded npm exec" "npm exec --no -- oxfmt --check . ; npm exec nx -- run app:build"
cmd_denies "allowed oxfmt then unguarded npm ci by or" "npx --no-install oxfmt --check . || npm ci"
cmd_denies "allowed oxfmt piped to unguarded exec" "npx --no-install oxfmt --check . | npm exec nx -- run app:build"
cmd_denies "allowed oxfmt with an unguarded substitution" "npx --no-install oxfmt --check . \$(npm ci)"
cmd_denies "allowed oxfmt with an unguarded backtick" "npx --no-install oxfmt --check . \`npm ci\`"
cmd_denies "allowed oxfmt then unguarded command on a new line" "npx --no-install oxfmt --check .
npm ci"
# Direct calls were never guarded, and stay unaffected by the no-install exemption.
cmd_allows "direct oxfmt is not guarded" "oxfmt --check ."
cmd_allows "direct markdownlint-cli2 is not guarded" 'markdownlint-cli2 "**/*.md"'
cmd_allows "node_modules oxfmt is not guarded" "./node_modules/.bin/oxfmt --check ."

# --- bare nx through a PATH shim -------------------------------------------------------------------
cmd_denies "bare nx run" "rtk nx run ose-id-web:build"
cmd_denies "bare nx affected" "nx affected -t test:quick"
cmd_allows "nx substring is not nx" "rtk ls linux-nxdomain"

# --- dotnet ----------------------------------------------------------------------------------------
cmd_denies "unguarded dotnet build" "rtk dotnet build apps/ose-id-be/src/OseId.Host/OseId.Host.csproj"
cmd_denies "unguarded dotnet test" "dotnet test"
cmd_denies "unguarded dotnet publish" "rtk dotnet publish -c Release"
cmd_denies "unguarded dotnet format" "rtk dotnet format --verify-no-changes"

# --- cargo -----------------------------------------------------------------------------------------
cmd_denies "unguarded cargo test" "rtk cargo test --workspace"
cmd_denies "unguarded cargo xtask" "cargo xtask ci"
cmd_denies "unguarded cargo clippy" "rtk cargo clippy --all-targets"

# --- mix -------------------------------------------------------------------------------------------
cmd_denies "unguarded mix deps.get" "rtk mix deps.get"
cmd_denies "unguarded mix test" "mix test"
cmd_denies "unguarded mix phx.server" "rtk mix phx.server"

# --- go ------------------------------------------------------------------------------------------------
# Compile, run, network, or code-generating subcommands take the boundary. Metadata, help, environment,
# and formatter subcommands stay unguarded, because they read or rewrite sources without a build graph.
cmd_denies "unguarded go test" "go test ./..."
cmd_denies "go test behind rtk" "rtk go test ./..."
cmd_denies "go build after a cd" "cd x && go build"
cmd_denies "go vet" "go vet ./..."
cmd_denies "go run" "go run ./cmd/tool"
cmd_denies "go install" "go install ./..."
cmd_denies "go generate" "go generate ./..."
cmd_denies "go get" "go get example.com/mod@latest"
cmd_denies "go fix compiles packages" "go fix ./..."
cmd_denies "go mod download" "go mod download"
cmd_denies "go mod tidy behind rtk" "rtk go mod tidy"
cmd_denies "go mod vendor" "go mod vendor"
cmd_denies "go mod verify hashes the module cache" "go mod verify"
cmd_denies "go work sync" "go work sync"
cmd_denies "go work vendor" "go work vendor"
cmd_denies "go tool runs a named tool" "go tool golangci-lint run"
cmd_denies "go -C before the subcommand" "go -C tools test ./..."
cmd_denies "repeated go -C" "go -C a -C b build ./..."
cmd_denies "go -C then a guarded mod verb" "rtk go -C tools mod tidy"
cmd_denies "go behind an environment assignment" "GOFLAGS=-mod=mod go test ./..."
cmd_denies "path-qualified go" "/usr/local/go/bin/go test ./..."
cmd_denies "quoted go program" '"go" test ./...'
cmd_denies "go test in a then branch" "if true; then go test ./...; fi"
cmd_denies "go vet inside a command substitution" "echo \$(go vet ./...)"
cmd_denies "go test chained after a read" "rtk git status && go test ./..."
cmd_denies "find -exec go vet" "find . -name '*.go' -exec go vet {} +"
cmd_denies "go mod download with quoted words" 'go "mod" "download"'
cmd_denies "go with an attached -C directory" "go -Cdir test ./..."
cmd_denies "go test as the second stage of a pipe" "cat x | go test ./..."
cmd_denies "go -C behind an environment assignment" "GOFLAGS=x go -C d vet"
cmd_allows "bare go mod prints help" "go mod"
cmd_allows "go test inside its boundary" "./hippo run --class ephemeral --resource-tier standard --disk-path . -- go test ./..."
cmd_allows "rtk go vet inside its boundary" "rtk ./hippo run --class ephemeral --resource-tier standard --disk-path . -- go vet ./..."
cmd_allows "go version" "go version"
cmd_allows "rtk go version" "rtk go version"
cmd_allows "go env" "go env GOPATH"
cmd_allows "go help" "go help test"
cmd_allows "go list reads package metadata" "go list ./..."
cmd_allows "go doc reads sources" "go doc fmt"
cmd_allows "go fmt is a formatter, like gofmt" "go fmt ./..."
cmd_allows "gofmt is not the go command" "gofmt -l ."
cmd_allows "go mod graph reads the graph" "go mod graph"
cmd_allows "go mod edit rewrites go.mod without compute" "go mod edit -require=example.com/x@v1.0.0"
cmd_allows "go clean spawns nothing" "go clean -cache"
cmd_allows "go work init" "go work init ./a"
cmd_allows "bare go tool lists the tools" "go tool"
cmd_allows "go test help" "go test -h"
cmd_allows "go test long help" "rtk go test --help"
cmd_allows "go -C with a metadata verb" "go -C tools list ./..."
cmd_allows "grep for a go verb" "grep -rn 'go test' docs/"
cmd_allows "echo of a go verb" "echo go build"
cmd_allows "search pattern naming a go verb" "rg 'go vet' --glob '*.md'"
cmd_allows "commit message naming a go verb" "rtk git commit -m 'go test passes'"

# --- Command position: a verb is only a verb when the shell would execute it ------------------------
# REGRESSION, observed live during authoring: the guard once matched these verbs anywhere in the
# line, so an ordinary search for the string was refused — including the command that was running
# this very suite. A guard that blocks everyday searching is one that gets switched off, and a
# switched-off guard protects nothing at all.
cmd_allows "grep for a guarded verb" "rtk grep -rn 'npm install' docs/"
cmd_allows "ripgrep for a guarded verb" "rg 'dotnet build' --glob '*.md'"
cmd_allows "grep piped to head" "rtk grep -rn 'npm exec' . | head -30"
cmd_allows "prose in an echo" "echo 'run npm install first'"
cmd_allows "prose in an echo with a pipe" "echo 'run npm install first' | tee /tmp/note"
cmd_allows "a filename containing a verb" "rtk cat docs/npm-install-notes.md"
cmd_allows "a flag value containing a verb" "rtk git log --grep 'cargo build' --oneline"

# The flip side: command position still catches every real invocation, including composed ones.
cmd_denies "verb after cd and &&" "cd apps/ose-id-web && npm install"
cmd_denies "verb after a semicolon" "rtk git status; npm ci"
cmd_denies "verb as the second stage of a pipe" "rtk echo hi | npm exec nx -- run app:build"
cmd_denies "verb behind an env assignment" "CI=1 npm install"
cmd_denies "verb behind rtk and an env assignment" "rtk NODE_ENV=test npm exec nx -- run app:test"
cmd_denies "PATH-qualified invocation" "/usr/local/bin/npm install"
cmd_denies "verb inside a subshell" "(cd apps/x && dotnet build)"
cmd_denies "verb inside a command substitution" "echo \$(npm exec nx -- show projects)"

# --- REGRESSION: the trailing-flag hole --------------------------------------------------------------
# An earlier draft allowed any command ending in a help-shaped token, so a real build ending in one
# was waved through. The carve-out is now positional: only the token right after the tool, or right
# after its subcommand, qualifies.
cmd_denies "build with a trailing help-shaped arg" "rtk npm exec nx -- run app:build --help"
cmd_denies "dotnet test with trailing -v" "rtk dotnet test -v"
cmd_denies "subcommand help flag that is not last" "rtk nx run app:build --help extra"
cmd_allows "verb plus a bare help flag prints help only" "cargo test -h"
cmd_denies "verb plus an argument and a help flag" "cargo test --workspace -h"

# --- REGRESSION: the verb's trailing boundary ---------------------------------------------------------
# Once `([[:space:]]|$)`, so any non-space character immediately after the verb — a semicolon, a
# redirect, an ampersand — ended the match and let the command through.
cmd_denies "trailing semicolon" "rtk npm install; echo done"
cmd_denies "trailing redirect" "rtk dotnet build >/tmp/out.log"
cmd_denies "trailing ampersand backgrounding" "npx playwright test &"

# --- REGRESSION: composition must not launder an unguarded node ----------------------------------------
# A guarded segment covers the line by design, but a line with NO boundary anywhere must be denied
# however it is composed.
cmd_denies "unguarded command chained after a read" "rtk git status && npm exec nx -- run app:build"
cmd_denies "unguarded command in a semicolon chain" "cd apps/ose-id-web; npx next build"

# --- Consumer check: coverage follows the ./hippo consumer, not the filesystem --------------------------
# These run the guard from a directory that is not a HIPPO-consuming repository. The command is one
# the guard denies everywhere else, so a silent result here proves the check fired rather than that
# the pattern simply missed.
consumer_case() {
	local label="$1" dir="$2" out
	out="$(cd "$dir" && printf '%s' "$(bash_payload "rtk npm install")" | "$HOOK" 2>/dev/null)"
	if [ -n "$out" ]; then
		echo "FAIL: $label — expected silence outside a consuming repo, got a deny"
		fail=$((fail + 1))
		return
	fi
	pass=$((pass + 1))
}

consumer_case "outside any git repository" "$scratch"

[[ -d $scratch && ! -e $scratch/.git ]] || exit 1
init_repo "$scratch/plain"
fixture_root=$(GIT_CEILING_DIRECTORIES="$scratch" git -C "$scratch/plain" rev-parse --show-toplevel) || exit 1
[[ $fixture_root == "$scratch/plain" ]] || exit 1
consumer_case "git repository with no ./hippo consumer" "$scratch/plain"

# HIPPO's own source checkout: an executable `./hippo` bootstrap with no `hippo.lock`. HIPPO cannot
# guard HIPPO, so its documented direct setup must pass.
init_repo "$scratch/source"
printf '#!/bin/sh\n' >"$scratch/source/hippo"
chmod +x "$scratch/source/hippo"
consumer_case "HIPPO source checkout with no hippo.lock" "$scratch/source"

# The same tree with the lock is a consumer again, which proves the lock is the deciding difference.
: >"$scratch/source/hippo.lock"
out="$(cd "$scratch/source" && printf '%s' "$(bash_payload "rtk npm install")" | "$HOOK" 2>/dev/null)"
if printf '%s' "$out" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null 2>&1; then
	pass=$((pass + 1))
else
	echo "FAIL: locked ./hippo consumer — expected a deny, got: ${out:-<empty>}"
	fail=$((fail + 1))
fi

# Positive control: the same command inside a repository that DOES ship ./hippo must still be
# denied. Without this, the consumer cases above would pass against a guard that never fires at all.
cmd_denies "consuming repository still denies" "rtk npm install"

# --- Launchers judged by the program they run: xargs and find -exec ----------------------------------
# REGRESSION (known gap A): an exempt tool piped into xargs made the guarded program invisible to the
# first-word check. A launcher is now judged by the program it runs, and any other program is refused.
cmd_denies "xargs npm ci after a no-install oxfmt pipe (gap A)" "npx --no-install oxfmt --check . | xargs npm ci"
cmd_denies "xargs npm ci" "xargs npm ci"
cmd_denies "xargs npm exec nx" "git ls-files | xargs npm exec nx -- run app:build"
cmd_denies "xargs npm with the verb supplied by stdin" "echo ci | xargs npm"
cmd_denies "xargs replace-string program" "echo ci | xargs -I{} npm {} ci"
cmd_denies "xargs -i replace option" "echo ci | xargs -i npm ci"
cmd_denies "xargs long replace option" "echo ci | xargs --replace=X npm ci"
cmd_denies "xargs unknown option may hide the program" "xargs --bogus npm ci"
cmd_denies "xargs with a numeric value before the program" "xargs -n 1 npm ci"
cmd_denies "xargs runs sh" "xargs sh -c 'npm ci'"
cmd_denies "xargs runs a non-exempt tool by decision" "git status | xargs rm"
cmd_denies "xargs runs grep, refused by decision" "git ls-files | xargs grep -l foo"
cmd_denies "xargs quoted program name" 'xargs "npm" ci'
cmd_denies "xargs exempt tool by path" "xargs /usr/bin/oxfmt --check"
cmd_denies "xargs npx without a no-install flag" "xargs npx oxfmt --check"
cmd_denies "xargs npx with the no-install flag refused" "xargs npx --no oxfmt --check"
cmd_denies "xargs npx tool supplied only by stdin" "echo oxfmt | xargs npx --no-install"
cmd_denies "xargs npm exec tool supplied only by stdin" "echo oxfmt | xargs npm exec --no --"
cmd_denies "xargs npm exec with a non-exempt tool" "git ls-files | xargs npm exec --no -- eslint"
cmd_denies "xargs running find with an exec" "xargs find . -exec npm ci {} ;"
cmd_denies "xargs behind rtk" "rtk xargs npm ci"
cmd_denies "xargs by path" "/usr/bin/xargs npm ci"
cmd_denies "xargs after a conjunction" "true && xargs npm ci"
cmd_denies "xargs inside a command substitution" "echo \$(xargs npm ci)"
cmd_denies "xargs running env" "git ls-files -z | xargs -0 -n1 env npm ci"
cmd_denies "find -exec a guarded tool" "find . -name x -exec npm ci \\;"
cmd_denies "find -exec with a plus terminator" "find . -name '*.md' -exec npm ci {} +"
cmd_denies "find -execdir a guarded tool" "find . -execdir npm ci {} \\;"
cmd_denies "find -ok a guarded tool" "find . -ok npm ci \\;"
cmd_denies "find -okdir a guarded tool" "find . -okdir npm ci {} \\;"
cmd_denies "find -exec a shell" "find . -exec sh -c 'npm ci' \\;"
cmd_denies "find -exec with a placeholder program" "find . -exec {} \\;"
cmd_denies "find -exec with no command" "find . -exec \\;"
cmd_denies "find -exec inside an escaped group" "find . \\( -name x -exec npm ci \\; \\)"
cmd_denies "find -exec with a quoted keyword" 'find . "-exec" npm ci \;'
cmd_denies "find -exec npx without a no-install flag" "find . -exec npx oxfmt {} +"
cmd_denies "find -exec npx whose tool is a placeholder" "find . -exec npx --no-install {} \\;"
cmd_denies "find -exec npm exec with a non-exempt tool" "find . -exec npm exec --no -- eslint {} +"
cmd_denies "find -exec after an exempt one" "find . -exec oxfmt --check {} \\; -exec npm ci \\;"
cmd_denies "find running find with an exec" "xargs find . -exec npm ci \\;"
cmd_allows "xargs with no program runs echo" "git ls-files | xargs"
cmd_allows "xargs echo" "echo npm ci | xargs echo"
cmd_allows "xargs echo with harmless options" "git ls-files | xargs -r -0 echo"
cmd_allows "xargs --version" "xargs --version"
cmd_allows "xargs exempt oxfmt" "git ls-files '*.md' | xargs oxfmt --check"
cmd_allows "xargs exempt oxfmt with separate and attached values" "git ls-files -z | xargs -0 -n 1 -P 4 oxfmt --check"
cmd_allows "xargs exempt oxfmt with a separate delimiter value" "git ls-files | xargs -d , oxfmt --check"
cmd_allows "xargs no-install oxfmt" "xargs npx --no-install oxfmt --check"
cmd_allows "xargs npm exec no-install markdownlint-cli2" "git ls-files '*.md' | xargs npm exec --no -- markdownlint-cli2"
cmd_allows "find -exec exempt oxfmt" "find . -name '*.md' -exec oxfmt --check {} +"
cmd_allows "find -exec no-install markdownlint-cli2" "find . -name '*.md' -exec npx --no-install markdownlint-cli2 {} +"
cmd_allows "find -exec echo" "find . -exec echo {} \\;"
cmd_allows "find without an exec action is not a launcher" "find . -name '*.md' -print"
cmd_allows "grep text naming a launcher is prose" "grep -rn 'xargs npm ci' docs/"

# --- Shell keywords and PATH-qualified prefixes do not hide a command --------------------------------
cmd_denies "guarded command in a then branch" "if true; then npm ci; fi"
cmd_denies "guarded command in a while body" "while false; do npm ci; done"
cmd_denies "guarded command after a negation" "! npm ci"
cmd_denies "guarded command in a brace group" "{ npm ci; }"
cmd_denies "path-qualified env hides nothing" "/usr/bin/env npm ci"
cmd_denies "path-qualified nice hides nothing" "/usr/bin/nice npm ci"
cmd_allows "exempt tool in a then branch" "if true; then oxfmt --check .; fi"
cmd_allows "harmless command in a then branch" "if true; then echo ok; fi"

# --- A launcher with an option hides its program; the guard refuses rather than guesses ------------
cmd_denies "nice with an option" "nice -n 5 npm ci"
cmd_denies "env with an option" "env -i npm ci"
cmd_denies "sudo with an option" "sudo -u root npm ci"
cmd_denies "time with an option" "time -p npm ci"

# --- Quoting and escaping do not change the program the shell runs -------------------------------------
cmd_denies "quoted guarded program" '"npm" ci'
cmd_denies "quoted guarded verb" 'npm "ci"'
cmd_denies "quoted program behind rtk" 'rtk "npm" ci'
cmd_denies "backslash-escaped program" '\npm ci'
cmd_denies "quoted cargo program" '"cargo" test'

# --- The deny text tells the agent what to do, and no longer repeats the retired claim -----------------
stale_out="$(printf '%s' "$(bash_payload "npm ci")" | "$HOOK" 2>/dev/null)"
if printf '%s' "$stale_out" | jq -e '.hookSpecificOutput.permissionDecisionReason | (contains("already carry their own guard") | not) and contains("in a second boundary")' >/dev/null 2>&1; then
	pass=$((pass + 1))
else
	echo "FAIL: deny text still carries the retired claim or lacks the second-boundary correction: ${stale_out:-<empty>}"
	fail=$((fail + 1))
fi
launcher_out="$(printf '%s' "$(bash_payload "git ls-files | xargs npm ci")" | "$HOOK" 2>/dev/null)"
if printf '%s' "$launcher_out" | jq -e '.hookSpecificOutput.permissionDecisionReason | contains("xargs") and contains("Run the program itself inside the boundary")' >/dev/null 2>&1; then
	pass=$((pass + 1))
else
	echo "FAIL: launcher deny text does not tell the agent to run the program itself: ${launcher_out:-<empty>}"
	fail=$((fail + 1))
fi

pn_out="$(printf '%s' "$(bash_payload "pn install")" | "$HOOK" 2>/dev/null)"
if printf '%s' "$pn_out" | jq -e '.hookSpecificOutput.permissionDecisionReason | startswith("Repo policy (resource-aware-development): '"'"'pn install'"'"' must run")' >/dev/null 2>&1; then
	pass=$((pass + 1))
else
	echo "FAIL: a pn refusal does not name the typed spelling 'pn install': ${pn_out:-<empty>}"
	fail=$((fail + 1))
fi

# Hooks may run the guard under the system bash, which can be an older release with other range semantics, so a few
# verdicts are repeated under /bin/bash where it exists.
if [ -x /bin/bash ]; then
	for system_case in "npm ci" "npm installTest" "mise -V x -- pnpm install" "corepack pnpm install"; do
		system_out="$(printf '%s' "$(bash_payload "$system_case")" | /bin/bash "$HOOK" 2>/dev/null)"
		if printf '%s' "$system_out" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null 2>&1; then
			pass=$((pass + 1))
		else
			echo "FAIL: /bin/bash $system_case — expected a deny payload, got: ${system_out:-<empty>}"
			fail=$((fail + 1))
		fi
	done
	system_out="$(printf '%s' "$(bash_payload "npm run lint")" | /bin/bash "$HOOK" 2>/dev/null)"
	if [ -z "$system_out" ]; then
		pass=$((pass + 1))
	else
		echo "FAIL: /bin/bash npm run lint — expected silence, got: $system_out"
		fail=$((fail + 1))
	fi
fi

echo "passed=$pass failed=$fail"
[ "$fail" -eq 0 ]
