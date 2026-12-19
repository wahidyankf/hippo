#!/usr/bin/env bash
# PreToolUse guard: refuses compute verbs run outside one HIPPO boundary, in a repository that ships a pinned ./hippo.
set -euo pipefail

input="$(cat)"
tool_name="$(printf '%s' "$input" | jq -r '.tool_name // empty')"
[ "$tool_name" != "Bash" ] && exit 0

cmd="$(printf '%s' "$input" | jq -r '.tool_input.command // empty')"
[ -z "$cmd" ] && exit 0
workdir="$(printf '%s' "$input" | jq -r '.tool_input.workdir // empty')"

# Some hosts omit workdir from the hook payload. A leading literal cd then sets the shell's directory.
leading_cd='^[[:space:]]*cd[[:space:]]+(/[-/._[:alnum:]]+)[[:space:]]*&&'
another_cd='(^|[[:space:];|&()])cd[[:space:]]+'
if [[ "$cmd" =~ $leading_cd ]]; then
	selected_workdir="${BASH_REMATCH[1]}"
	remainder="${cmd#"${BASH_REMATCH[0]}"}"
	if ! [[ "$remainder" =~ $another_cd ]]; then
		workdir="$selected_workdir"
	fi
fi

# --- Consumer check ---------------------------------------------------------------------------
# Only a repository shipping the pinned `./hippo` consumer can satisfy this guard. Anywhere else the
# correction would name a tool that is not present, and a rule nobody can comply with is a rule that
# gets switched off — after which it protects nothing anywhere. So coverage deliberately follows the
# consumer rather than the filesystem.
#
# This check is what lets the same file serve both layers. Inside a consuming repository it passes
# trivially, so the repository copies need no variant of their own; in the machine-wide copy it is
# the whole reason a scratch directory or a non-consuming repository is left alone.
#
# A consumer's `./hippo` is checksum-pinned by a tracked `hippo.lock`. The tool's own source checkout may also
# ship an executable `./hippo`, but it is a bootstrap that builds the tool under test and has no lock. A tool
# cannot guard itself, so that checkout runs its gates directly; requiring the lock is what leaves it alone
# instead of denying its documented setup.
# The hook can run outside the Bash tool's requested working directory.
repo_root="$(git -C "${workdir:-.}" rev-parse --show-toplevel 2>/dev/null || true)"
[ -n "$repo_root" ] && [ -x "$repo_root/hippo" ] && [ -f "$repo_root/hippo.lock" ] || exit 0

deny() {
	# `permissionDecisionReason` is the only text the model reliably sees, so it carries the
	# correction inline rather than pointing at a document the model then has to go read.
	local what="$1" hint="${2:-}"
	cat <<JSON
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"Repo policy (resource-aware-development): $what must run inside one outer HIPPO boundary. Re-run it as: rtk ./hippo run --class <ephemeral|service|transactional> --resource-tier <light|standard|heavy> --disk-path . -- <command>. Pick ephemeral for restartable work, service for attached long-running work, and transactional only for authorized mutations that must not be interrupted. Use light for narrow checks, standard for ordinary work, and heavy only for full builds or suites. $hint Do NOT wrap 'npm run <script>' in a second boundary when the script already runs ./hippo run itself: double-guarding stalls the run at near-zero CPU while hippo status still reports normal. Prefer sequential per-project runs over a run-many fan-out: each target is itself a nested chain, so one fan-out expands into dozens of concurrent processes."}}
JSON
	exit 0
}

launcher_hint="Run the program itself inside the boundary, not behind xargs or find -exec, which this guard cannot classify. Only echo, or oxfmt or markdownlint-cli2 named directly or in an allowed no-install or pnpm exec spelling, may run behind them."
wrapper_hint="Run the program itself inside the boundary, without the wrapper or its options, because they hide the program from this guard."

# Only these two tools run without HIPPO admission, and only through a no-install spelling that fails closed when the
# tool is missing: `npx --no-install <tool>`, or `npm exec --no -- <tool>` where the `--` is optional. Verified with
# npm 11: `npx --no` exits 0 without running a missing tool, and `npm exec --no-install` only warns and still
# installs, so neither spelling is accepted. `pnpm exec <tool>` is admitted too: it runs only a binary that the lock
# file installed and never fetches one. A version suffix, a path, any other flag, or any other tool stays guarded.
# File arguments are never inspected.
unadmitted_tool() {
	# $1 is the no-install flag, $2 is `yes` when `--` may follow it, and the rest are the words after the launcher.
	local flag="$1" separator="$2" seen=0
	shift 2
	while [ "${1:-}" = "$flag" ]; do
		shift
		seen=1
	done
	[ "$seen" -eq 1 ] || return 1
	if [ "$separator" = yes ] && [ "${1:-}" = "--" ]; then shift; fi
	case "${1:-}" in
	oxfmt | markdownlint-cli2) return 0 ;;
	esac
	return 1
}

# pnpm takes global flags before its verb. A flag that takes a value consumes the next word, so that
# `pnpm -C apps install` and `pnpm --filter ./apps add x` are judged by the verb they really run.
pnpm_verb_index() {
	local index=1 word
	local -a all=("$@")
	while [ "$index" -lt "${#all[@]}" ]; do
		word="${all[$index]}"
		case "$word" in
		-C | --dir | -F | --filter | --filter-prod | --reporter | --loglevel | --workspace-concurrency | --store-dir | \
			--state-dir | --cache-dir | --lockfile-dir | --modules-dir | --virtual-store-dir | --registry | --env-file | \
			--npmrc-auth-file | --userconfig | --workspace-packages | --test-pattern | --changed-files-ignore-pattern | \
			--https-proxy | --http-proxy | --no-proxy)
			index=$((index + 2))
			;;
		-*) index=$((index + 1)) ;;
		*)
			printf '%s\n' "$index"
			return 0
			;;
		esac
	done
	return 1
}
# `pnpm exec` takes the same two admitted tools, by name, with no other program before them.
pnpm_exec_admitted() {
	case "${1:-}" in
	oxfmt | markdownlint-cli2) return 0 ;;
	esac
	return 1
}

# npm resolves a verb as its own deref does: camelCase becomes kebab-case, an exact command or alias wins, and
# otherwise a prefix that only one command or alias name starts with stands for that name, as `npm install-cl` stands
# for install-clean and so for ci. These are npm 11.13.0's commands and aliases (lib/utils/cmd-list.js), each as
# name=command.
npm_names="
access=access adduser=adduser audit=audit bugs=bugs cache=cache ci=ci completion=completion config=config
dedupe=dedupe deprecate=deprecate diff=diff dist-tag=dist-tag docs=docs doctor=doctor edit=edit exec=exec
explain=explain explore=explore find-dupes=find-dupes fund=fund get=get help=help help-search=help-search
init=init install=install install-ci-test=install-ci-test install-test=install-test link=link ll=ll
login=login logout=logout ls=ls org=org outdated=outdated owner=owner pack=pack ping=ping pkg=pkg
prefix=prefix profile=profile prune=prune publish=publish query=query rebuild=rebuild repo=repo
restart=restart root=root run=run sbom=sbom search=search set=set shrinkwrap=shrinkwrap star=star
stars=stars start=start stop=stop team=team test=test token=token trust=trust undeprecate=undeprecate
uninstall=uninstall unpublish=unpublish unstar=unstar update=update version=version view=view whoami=whoami
author=owner home=docs issues=bugs info=view show=view find=search add=install unlink=uninstall
remove=uninstall rm=uninstall r=uninstall un=uninstall rb=rebuild list=ls ln=link create=init i=install
it=install-test cit=install-ci-test u=update up=update c=config s=search se=search tst=test t=test
ddp=dedupe v=view run-script=run clean-install=ci clean-install-test=install-ci-test x=exec why=explain
la=ll verison=version ic=ci innit=init in=install ins=install inst=install insta=install instal=install
isnt=install isnta=install isntal=install isntall=install install-clean=ci isntall-clean=ci hlep=help
dist-tags=dist-tag upgrade=update udpate=update rum=run sit=install-ci-test urn=run ogr=org add-user=adduser
"

# Prints the command npm runs for a verb, or nothing when npm knows none. A character class, not a range, finds the
# capitals: an older bash, such as the system one hooks may run under, matches a range by locale collation.
npm_command() {
	local verb="$1" kebab="" letter entry found="" count=0 position
	for ((position = 0; position < ${#verb}; position++)); do
		letter="${verb:position:1}"
		case "$letter" in
		[[:upper:]]) kebab+="-$(printf '%s' "$letter" | tr '[:upper:]' '[:lower:]')" ;;
		*) kebab+="$letter" ;;
		esac
	done
	[ -n "$kebab" ] || return 0
	for entry in $npm_names; do
		if [ "${entry%%=*}" = "$kebab" ]; then
			printf '%s\n' "${entry#*=}"
			return 0
		fi
	done
	for entry in $npm_names; do
		case "${entry%%=*}" in
		"$kebab"*)
			found="${entry#*=}"
			count=$((count + 1))
			;;
		esac
	done
	if [ "$count" -eq 1 ]; then printf '%s\n' "$found"; fi
}

# An intermediary that runs a program of its own is judged by that program. The words it appends come from stdin
# or from find, so only the fixed words before them may decide. Harmless: `echo`, or one of the two tools in an
# allowed spelling. Anything else, including no program at all, is refused.
launched_safe() {
	case "${1:-}" in
	echo | oxfmt | markdownlint-cli2) return 0 ;;
	npx) unadmitted_tool --no-install no "${@:2}" ;;
	npm) [ "$(npm_command "${2:-}")" = exec ] && unadmitted_tool --no yes "${@:3}" ;;
	pnpm) [ "${2:-}" = exec ] && pnpm_exec_admitted "${@:3}" ;;
	*) return 1 ;;
	esac
}

# xargs runs the words after its options, and appends the words it reads from stdin. `-I` and `-i` can take the
# program itself from stdin, and an option this list does not know may hide it, so both are refused.
xargs_safe() {
	local -a argv=("$@")
	local i=0 word letters extra letter position
	while [ "$i" -lt "${#argv[@]}" ]; do
		word="${argv[$i]}"
		case "$word" in
		--)
			i=$((i + 1))
			break
			;;
		--replace*) return 1 ;;
		--null | --no-run-if-empty | --verbose | --interactive | --exit | --show-limits | --help | --version | --open-tty)
			i=$((i + 1))
			;;
		--eof | --eof=* | --max-lines | --max-lines=*) i=$((i + 1)) ;;
		--arg-file | --delimiter | --max-args | --max-procs | --max-chars | --process-slot-var) i=$((i + 2)) ;;
		--arg-file=* | --delimiter=* | --max-args=* | --max-procs=* | --max-chars=* | --process-slot-var=*) i=$((i + 1)) ;;
		--*) return 1 ;;
		-?*)
			letters="${word#-}"
			extra=0
			for ((position = 0; position < ${#letters}; position++)); do
				letter="${letters:position:1}"
				case "$letter" in
				0 | p | r | t | x) ;;
				e | l) break ;;
				a | d | E | L | n | P | s)
					if [ "$position" -eq $((${#letters} - 1)) ]; then extra=1; fi
					break
					;;
				*) return 1 ;;
				esac
			done
			i=$((i + 1 + extra))
			;;
		*) break ;;
		esac
	done
	# No program at all means xargs runs echo.
	if [ "$i" -ge "${#argv[@]}" ]; then return 0; fi
	launched_safe "${argv[@]:$i}"
}

# find runs one command for each -exec, -execdir, -ok or -okdir, up to a `;` or a `+`. Quotes and backslashes are
# removed before the comparison, so a quoted "-exec" is still seen as -exec.
find_exec_safe() {
	local -a exec_words=()
	local word bare collecting=0
	for word in "$@"; do
		bare="${word//[\"\'\\]/}"
		if [ "$collecting" -eq 1 ] && { [ "$bare" = ";" ] || [ "$bare" = "+" ]; }; then
			launched_safe "${exec_words[@]}" || return 1
			collecting=0
		elif [ "$collecting" -eq 1 ]; then
			exec_words+=("$word")
		else
			case "$bare" in
			-exec | -execdir | -ok | -okdir)
				collecting=1
				exec_words=()
				;;
			esac
		fi
	done
	if [ "$collecting" -eq 1 ]; then launched_safe "${exec_words[@]}" || return 1; fi
	return 0
}

# The launchers below run another program, named after their own options. Each sets launcher_at to the index of that
# program in its words, or launcher_refusal to what the guard refuses; neither means nothing is launched. An option a
# launcher's list does not know may take a value that hides the program, so it is refused rather than guessed at.

# mise takes global options before its subcommand. `mise exec`, also spelled `mise x`, runs the command after its
# options and `--`. A word before `--` that is no option names a tool that mise installs first when it is missing, so
# it is refused, as is a `-c` command string, which the guard cannot read. The subcommands that run tasks, a shell, a
# tool stub, an image, project dependencies, or daemons are refused, and so is any word that is no mise command,
# because mise runs the task of that name.
mise_launch() {
	local -a argv=("$@")
	local i=1 word subcommand=""
	while [ "$i" -lt "${#argv[@]}" ]; do
		word="${argv[$i]//[\"\'\\]/}"
		case "$word" in
		-C | --cd | -E | --env | -j | --jobs | --log-level) i=$((i + 2)) ;;
		-C?* | -E?* | -j?* | --cd=* | --env=* | --jobs=* | --log-level=* | -q | --quiet | -v | -vv | -vvv | --verbose | \
			-y | --yes | --locked | --silent | --no-config | --no-env | --no-hooks | --raw)
			i=$((i + 1))
			;;
		-V | --version) i=$((i + 1)) ;;
		-h | --help) return 0 ;;
		-*)
			launcher_refusal="'mise $word'"
			return 0
			;;
		*)
			subcommand="$word"
			i=$((i + 1))
			break
			;;
		esac
	done
	case "$subcommand" in
	"") return 0 ;;
	exec | x) ;;
	run | r | watch | w | en | tool-stub | test-tool | oci | deps | dep | prepare | bootstrap | bs | daemons | daemon)
		launcher_refusal="'mise $subcommand' (it runs a program this guard cannot classify)"
		return 0
		;;
	activate | alias | aliases | b | backend | backend-list | backends | bin-paths | cache | cfg | \
		complete | completion | completions | config | deactivate | doctor | dot | dotfiles | dr | e | \
		edit | env | env-vars | ev | fmt | g | gen | generate | help | i | implode | install | \
		install-into | installs | latest | link | list | list-all | list-remote | ln | lock | ls | \
		ls-remote | lsp | mcp | outdated | p | packslip | patrons | plugin | plugin-list | plugins | \
		prune | registry | remove | reshim | rm | search | secrets | self-update | set | settings | sh | \
		shell | shell-alias | skill | skills | sponsors | ssh | sync | t | task | tasks | token | tool | \
		tool-alias | toml | trust | u | uninstall | unset | untrust | unuse | up | upgrade | use | v | \
		vars | version | where | which)
		return 0
		;;
	*)
		launcher_refusal="'mise $subcommand' (a task name, which mise runs)"
		return 0
		;;
	esac
	while [ "$i" -lt "${#argv[@]}" ]; do
		word="${argv[$i]//[\"\'\\]/}"
		case "$word" in
		--)
			if [ $((i + 1)) -lt "${#argv[@]}" ]; then launcher_at=$((i + 1)); fi
			return 0
			;;
		-h | --help) return 0 ;;
		-c | -c?* | --command | --command=*)
			launcher_refusal="'mise $subcommand -c' (a command string it cannot classify)"
			return 0
			;;
		-C | --cd | -E | --env | -j | --jobs | --log-level | --allow-env | --allow-net | --allow-read | --allow-write | \
			--secrets)
			i=$((i + 2))
			;;
		-C?* | -E?* | -j?* | --cd=* | --env=* | --jobs=* | --log-level=* | --allow-env=* | --allow-net=* | --allow-read=* | \
			--allow-write=* | --secrets=* | -q | --quiet | -v | -vv | -vvv | --verbose | -y | --yes | --locked | \
			--silent | --deny-all | --deny-env | --deny-net | --deny-read | --deny-write | --fresh-env | --no-deps | \
			--raw | --secrets-all)
			i=$((i + 1))
			;;
		-*)
			launcher_refusal="'mise $subcommand $word'"
			return 0
			;;
		*)
			launcher_refusal="'mise $subcommand $word' (a tool mise may install first)"
			return 0
			;;
		esac
	done
	return 0
}

# nohup runs the command after it, with an optional `--`.
nohup_launch() {
	local next="${2:-}"
	next="${next//[\"\'\\]/}"
	case "$next" in
	"" | --help | --version) ;;
	--) if [ "$#" -gt 2 ]; then launcher_at=2; fi ;;
	-*) launcher_refusal="'nohup $next'" ;;
	*) launcher_at=1 ;;
	esac
}

# timeout runs the command after its options and a duration.
timeout_launch() {
	local -a argv=("$@")
	local i=1 word
	while [ "$i" -lt "${#argv[@]}" ]; do
		word="${argv[$i]//[\"\'\\]/}"
		case "$word" in
		--help | --version) return 0 ;;
		--)
			i=$((i + 1))
			break
			;;
		-s | --signal | -k | --kill-after) i=$((i + 2)) ;;
		-s?* | -k?* | --signal=* | --kill-after=* | -f | --foreground | -p | --preserve-status | -v | --verbose)
			i=$((i + 1))
			;;
		-*)
			launcher_refusal="'${argv[0]##*/} $word'"
			return 0
			;;
		*) break ;;
		esac
	done
	if [ $((i + 1)) -lt "${#argv[@]}" ]; then launcher_at=$((i + 1)); fi
}

# stdbuf runs the command after its buffering options.
stdbuf_launch() {
	local -a argv=("$@")
	local i=1 word
	while [ "$i" -lt "${#argv[@]}" ]; do
		word="${argv[$i]//[\"\'\\]/}"
		case "$word" in
		--help | --version) return 0 ;;
		--)
			i=$((i + 1))
			break
			;;
		-i | -o | -e | --input | --output | --error) i=$((i + 2)) ;;
		-i?* | -o?* | -e?* | --input=* | --output=* | --error=*) i=$((i + 1)) ;;
		-*)
			launcher_refusal="'${argv[0]##*/} $word'"
			return 0
			;;
		*) break ;;
		esac
	done
	if [ "$i" -lt "${#argv[@]}" ]; then launcher_at="$i"; fi
}

# Strip prefixes that wrap a command without being one: environment assignments, the shell keywords that introduce a
# command, and the pass-through launchers. `rtk` matters most here — every command in these repositories is typed
# through it, so without this the first word is always `rtk` and nothing ever matches. A launcher followed by an
# option hides the program behind that option (`env -i`, `nice -n 5`), so it is named in `wrapper` and refused
# rather than guessed at. Reads and sets `seg`.
strip_prefixes() {
	local prefix
	wrapper=""
	while [[ "$seg" =~ ^([A-Za-z_][A-Za-z0-9_]*=[^[:space:]]*|([^[:space:]]*/)?(rtk|sudo|time|env|nice|command|exec|builtin)|if|then|else|elif|do|while|until|!|\{)[[:space:]]+ ]]; do
		prefix="${BASH_REMATCH[1]}"
		seg="${seg#"${BASH_REMATCH[0]}"}"
		seg="${seg#"${seg%%[![:space:]]*}"}"
		case "${prefix##*/}" in
		rtk | sudo | time | env | nice | command | exec | builtin)
			if [[ "$seg" == -* ]]; then wrapper="${prefix##*/}"; fi
			;;
		esac
	done
}

# Split `seg` into the program and the words after it. Quotes and backslashes do not change the program the shell
# runs, so they are removed before the match, and a PATH-qualified call is the same program.
split_segment() {
	first_raw="${seg%%[[:space:]]*}"
	first_bare="${first_raw//[\"\'\\]/}"
	first="${first_bare##*/}"
	rest="${seg#"$first_raw"}"
	rest="${rest#"${rest%%[![:space:]]*}"}"
	second_raw="${rest%%[[:space:]]*}"
	second="${second_raw//[\"\'\\]/}"
	# The words of this command, for the exemptions that read their arguments and for the launchers.
	read -ra words <<<"$seg"
}

# The boundary may legitimately appear anywhere in the line, including behind `rtk` and after a
# `cd ... &&`. Its presence anywhere is treated as covering the line: the realistic failure this
# guard exists to stop is a line with NO boundary at all, and a stricter per-segment parse would
# reject ordinary composed commands that are already admitted.
if printf '%s' "$cmd" | grep -qE '(^|[^[:alnum:]_-])\.?/?hippo[[:space:]]+run([^[:alnum:]_.-]|$)'; then
	exit 0
fi

# --- Command-position matching ------------------------------------------------------------------
# A verb counts only when it is what the shell will actually execute, never when it is an argument
# or a quoted string. Matching a verb anywhere in the line looks stricter but is strictly worse: it
# refuses `grep -rn "npm install" docs/`, `rg "dotnet build"`, and every command whose text merely
# discusses a build. A guard that blocks ordinary searching is a guard that gets switched off, and a
# switched-off guard protects nothing anywhere — the same reasoning as the consumer check above.
#
# So the line is split at the points where a shell starts a new command — `|`, `&&`, `||`, `;`,
# newline, and subshell or substitution boundaries — and only the first word of each resulting
# segment is considered.
#
# Residual, stated rather than hidden: a verb handed to an interpreter as data (`sh -c "npm ci"`,
# `bash -lc ...`, a Makefile target, an alias) is not in command position here and passes. That is
# the same intermediary gap the enforcement disposition already records; text matching cannot close
# it in principle, and closing it by matching argument text would reintroduce the false positives
# above. The launchers xargs, find -exec, corepack, mise, nohup, timeout, and stdbuf (gtimeout and gstdbuf too) are
# the exception: they are judged by the program they run.
segments="$(printf '%s' "$cmd" | sed -E 's/\$\(/\n/g; s/[|;&()`]/\n/g')"

while IFS= read -r seg; do
	# Strip leading whitespace.
	seg="${seg#"${seg%%[![:space:]]*}"}"
	[ -z "$seg" ] && continue

	strip_prefixes
	if [ -n "$wrapper" ]; then deny "'$wrapper' with an option" "$wrapper_hint"; fi
	[ -z "$seg" ] && continue
	split_segment

	# corepack, mise, nohup, timeout, and stdbuf launch another program, which takes the judgement it takes when run
	# directly, so the segment is judged again from that program, as many times as launchers are nested. corepack's
	# enable and disable write shims and run nothing else; every other corepack subcommand, such as prepare or use,
	# fetches a package manager, so it is denied.
	while :; do
		launcher_at=""
		launcher_refusal=""
		case "$first" in
		corepack)
			case "$second" in
			pnpm | pn | pnpx | pnx | yarn | yarnpkg | npm | npx) launcher_at=1 ;;
			enable | disable | --version | --help | -h | -V) ;;
			*) deny "'corepack $second'" ;;
			esac
			;;
		mise) mise_launch "${words[@]}" ;;
		nohup) nohup_launch "${words[@]}" ;;
		timeout | gtimeout) timeout_launch "${words[@]}" ;;
		stdbuf | gstdbuf) stdbuf_launch "${words[@]}" ;;
		esac
		if [ -n "$launcher_refusal" ]; then deny "$launcher_refusal" "$wrapper_hint"; fi
		[ -n "$launcher_at" ] || break
		seg="${words[*]:$launcher_at}"
		strip_prefixes
		if [ -n "$wrapper" ]; then deny "'$wrapper' with an option" "$wrapper_hint"; fi
		split_segment
	done
	[ -z "$first" ] && continue

	# Launchers are judged before the trivial-invocation carve-out below. A metadata-looking tail can still be the
	# argument list that a launcher hands to a program it runs.
	if [ "$first" = xargs ]; then
		xargs_safe "${words[@]:1}" || deny "'xargs' (its program cannot be classified)" "$launcher_hint"
	fi
	find_exec_safe "${words[@]}" || deny "'find -exec' (its program cannot be classified)" "$launcher_hint"

	# Trivial-invocation carve-out, per segment. A metadata query spawns no build graph, no
	# server and no test host. `-v` is excluded deliberately: it means verbosity, not version,
	# in most of these tools.
	case "$second" in
	--version | --help | -h | -V) continue ;;
	esac
	# ...and the same for `<tool> <subcommand> --help`, but only when the flag is the last word,
	# so `nx run app:build --help-ish-arg extra` is still a real invocation.
	third="${rest#"$second_raw"}"
	third="${third#"${third%%[![:space:]]*}"}"
	case "$third" in
	--version | --help | -h | -V) continue ;;
	esac

	case "$first" in
	npm)
		# Named explicitly by the rule: "npm install and npm exec are not scripts and do
		# take the outer boundary".
		#
		# `npm run <script>` is deliberately absent: every compute-bearing package.json
		# script in these repositories already invokes ./hippo run itself or delegates to
		# one that does, so an outer boundary makes the inner call wait on its own
		# ancestor's lease. The run then stalls at near-zero CPU while `hippo status` still
		# reports `normal` — a failure that reads as a hang, not as a policy error, which is
		# why this carve-out is load-bearing rather than a convenience.
		#
		# The verb is judged by the command npm resolves it to, so every alias and abbreviation of install,
		# install-test, ci, install-ci-test, and exec is that verb.
		case "$(npm_command "$second")" in
		exec)
			# `npm exec --no -- <tool>` is the admitted spelling; every other exec takes the boundary.
			unadmitted_tool --no yes "${words[@]:2}" || deny "'npm $second'"
			;;
		install | install-test | ci | install-ci-test) deny "'npm $second'" ;;
		esac
		;;
	pnpx | pnx)
		# pnpm's dlx spellings fetch and run a package, so they are denied whatever the package is.
		deny "'$first'"
		;;
	yarn | yarnpkg)
		# yarn, under either of its bin names, runs package code as npm and pnpm do. `yarn test` runs the test script.
		# `yarn run <name>` runs the package.json entry of that name, which carries its own boundary, but when no script
		# has that name yarn runs the binary of that name instead, and the guard cannot read package scripts. So
		# `yarn run` is allowed only for the four standard test targets of rule C14 of the test and gate contract, the
		# `lint` script this repository's package.json defines, and `test`, which `yarn test` runs. Every other verb,
		# bare `yarn` (an install), and every other name takes the boundary.
		case "$second" in
		test) ;;
		run)
			yarn_script="${words[2]:-}"
			yarn_script="${yarn_script//[\"\'\\]/}"
			case "$yarn_script" in
			test | test:quick | test:behaviour:coverage | test:integration | test:e2e | lint) ;;
			*) deny "'$first run $yarn_script'" "Run a package script with 'pnpm run <script>'." ;;
			esac
			;;
		*) deny "'$first${second:+ $second}'" ;;
		esac
		;;
	npx)
		# npm exec under another name; takes the boundary identically, except the no-install spelling above.
		unadmitted_tool --no-install no "${words[@]:1}" || deny "'npx'"
		;;
	pn | pnpm)
		# pn is pnpm's short bin name and takes the same judgement, and each refusal names the spelling that was typed.
		# The verb is the first word after pnpm's global flags. `pnpm exec <tool>` takes the boundary unless it names an
		# admitted tool. Verbs that add, fetch, install, change dependencies, or run package code or lifecycle scripts take
		# it too, as `npm install` does. A word that is no pnpm command runs the package script of that name if one exists,
		# else a binary from node_modules/.bin, so it is judged as an exec and denied unless it names an admitted tool.
		# The built-in script runners, such as `run` and `test`, run package.json entries that carry their own boundary.
		verb_index="$(pnpm_verb_index "${words[@]}")" || verb_index=""
		verb=""
		if [ -n "$verb_index" ]; then verb="${words[$verb_index]}"; fi
		case "$verb" in
		"") ;;
		exec) pnpm_exec_admitted "${words[@]:$((verb_index + 1))}" || deny "'$first exec'" ;;
		install | i | install-test | it | add | dlx | x | create | update | up | upgrade | fetch | rebuild | rb | remove | rm | uninstall | un | uni | ci | clean-install | ic | install-clean | pipeline | recursive | multi | m | deploy | with | store | approve-builds | approve | permissions | dedupe | link | ln | unlink | dislink | patch | patch-commit | patch-remove | edit | pack | pack-app | publish | stage | version | prune | doctor | init | shim | setup | env | runtime | rt | self-update)
			deny "'$first $verb'"
			;;
		access | adduser | audit | bin | bugs | c | cache | cat-file | cat-index | catalog | change | clean | completion | config | deprecate | dist-tag | dist-tags | docs | find | find-hash | fund | get | help | home | ignored-builds | import | info | issues | la | lane | licences | licenses | list | ll | login | logout | ls | outdated | owner | owners | peers | ping | pkg | prefix | profile | purge | repo | restart | root | run | run-script | s | sbom | se | search | set | set-script | show | ss | star | stars | start | stop | t | tasks | team | test | token | tst | undeprecate | unpublish | unstar | v | view | whoami | why) ;;
		*)
			pnpm_exec_admitted "${words[@]:$verb_index}" || deny "'$first $verb', a binary rather than a pnpm command" \
				"Use '$first run $verb' for a package script, or '$first exec $verb' for an admitted tool."
			;;
		esac
		;;
	nx)
		# A bare `nx` through a PATH shim expands into the same task graph as `npm exec nx`,
		# so it takes the boundary on its own name.
		case "$second" in
		run | run-many | affected | build | test | lint | watch | release | e2e) deny "'nx $second'" ;;
		esac
		;;
	dotnet)
		# Only verbs that spawn a build graph, a test host, or a long-lived process. Metadata
		# verbs (--list-sdks, --info, nuget locals --list) spawn none. This arm also covers
		# the residue case: build/test/publish leave MSBuild node-reuse workers and Roslyn
		# VBCSCompiler servers resident after the command returns, so an unadmitted run
		# dirties the host for every admission that follows it.
		case "$second" in
		build | publish | test | run | restore | format | watch | msbuild | pack) deny "'dotnet $second'" ;;
		esac
		;;
	cargo)
		# `xtask` is included because it is the entry point rhino actually uses; it delegates
		# to a full workspace build. `metadata` and `tree` spawn nothing and are absent.
		case "$second" in
		build | test | run | check | clippy | bench | doc | install | xtask | fmt | nextest) deny "'cargo $second'" ;;
		esac
		;;
	mix)
		# `phx.server` and `run --no-halt` leave a server resident, which is why the service
		# class exists; the rest spawn a compile graph or a test host.
		case "$second" in
		deps.get | deps.compile | compile | test | run | release | phx.server | dialyzer | credo | format) deny "'mix $second'" ;;
		ecto.*) deny "'mix $second'" ;;
		esac
		;;
	go)
		# Subcommands that spawn a compile graph, run code, or reach the network take the boundary. Metadata,
		# help, environment, and formatter subcommands stay unguarded: `list`, `doc`, `env`, `version`, `help`,
		# `fmt`, `clean`, `mod graph`, `mod edit`, `mod init`, and `work init|use|edit` read or rewrite sources
		# without a build graph, as `cargo metadata` and `gofmt` do. `mod verify` is guarded because it hashes
		# every module tree in the cache. A leading `-C <dir>` changes only the directory, so the subcommand is
		# the word after it.
		go_index=1
		while [ "$go_index" -lt "${#words[@]}" ]; do
			go_word="${words[$go_index]//[\"\'\\]/}"
			case "$go_word" in
			-C) go_index=$((go_index + 2)) ;;
			-C*) go_index=$((go_index + 1)) ;;
			*) break ;;
			esac
		done
		go_verb="${words[$go_index]:-}"
		go_verb="${go_verb//[\"\'\\]/}"
		go_arg="${words[$((go_index + 1))]:-}"
		go_arg="${go_arg//[\"\'\\]/}"
		case "$go_verb" in
		build | test | vet | run | install | generate | get | fix) deny "'go $go_verb'" ;;
		tool)
			# Bare `go tool` lists the tools; naming one runs it.
			if [ -n "$go_arg" ]; then deny "'go tool'"; fi
			;;
		mod)
			case "$go_arg" in
			download | tidy | vendor | verify) deny "'go mod $go_arg'" ;;
			esac
			;;
		work)
			case "$go_arg" in
			sync | vendor) deny "'go work $go_arg'" ;;
			esac
			;;
		esac
		;;
	esac
done <<<"$segments"

exit 0
