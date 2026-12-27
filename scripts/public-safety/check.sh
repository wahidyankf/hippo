#!/usr/bin/env bash
# ==============================================================================
# check.sh — this repository's public-safety gate
# ==============================================================================
# Usage: RHINO_GATE_SURFACE=<surface> scripts/public-safety/check.sh
#
#   commit-msg   PUBLIC_SAFETY_MESSAGE holds the declared message text
#   pre-commit   no arguments; the staged tree is the subject
#   pre-push     PUBLIC_SAFETY_BASE and PUBLIC_SAFETY_HEAD hold one declared range,
#                screened commit by commit
#   pull-request the declared tree, message, and range gates run separately
#   main         no arguments; the checked-out tree is the subject
#
# The surface arrives in the environment and nowhere else. It is never inferred
# from an argument's filename, from which hook happens to be running, or from
# whether a remote is reachable — a gate that guesses its own surface will
# eventually guess a weaker one, and that is precisely the case where guessing
# is expensive.
#
# This file decides *what is outbound* at each surface. `outbound-preflight.sh`
# decides whether any of it is prohibited. Keeping those apart is what lets the
# leaf be tested against synthetic inputs with no repository at all.
#
# Exit codes pass through from the leaf: 0 clean, 1 blocked, 2 scan error.
# ==============================================================================

set -uo pipefail

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
root=$(git -C "${here}" rev-parse --show-toplevel 2>/dev/null) || {
	printf '[public-safety] blocked scan-error not inside a Git repository\n' >&2
	exit 2
}
leaf="${here}/outbound-preflight.sh"
[[ -x "${leaf}" ]] || {
	printf '[public-safety] blocked scan-error the leaf wrapper is missing or not executable\n' >&2
	exit 2
}

surface="${RHINO_GATE_SURFACE:-}"
case "${surface}" in
commit-msg | pre-commit | pre-push | pull-request | main) ;;
"")
	printf '[public-safety] blocked scan-error RHINO_GATE_SURFACE is unset\n' >&2
	exit 2
	;;
*)
	printf '[public-safety] blocked scan-error RHINO_GATE_SURFACE is not a known surface\n' >&2
	exit 2
	;;
esac

cd "${root}" || exit 2

# ------------------------------------------------------------------------------
# Input collection. Every helper appends to `args`, an argument vector — never a
# string. A path containing a space or a shell metacharacter is data here, and
# building a command line out of it would make it an instruction.
# ------------------------------------------------------------------------------

declare -a args=()
# Inputs staged by add_range_history, screened from inside `$history`.
declare -a history_args=()
history=""

# Paths reach the leaf as NUL-delimited list files, never as one argument per
# path: a large tracked tree overflows the host's argument limit, and a gate
# that cannot start screens nothing.
lists=$(mktemp -d "${TMPDIR:-/tmp}/public-safety-lists.XXXXXX") || {
	printf '[public-safety] blocked scan-error cannot create a working directory\n' >&2
	exit 2
}
trap 'rm -rf "$lists"' EXIT INT TERM
list_count=0

# Entries that the most recent add_paths call listed, whether or not each is a file.
tracked_listed=0
staged_listed=0
last_listed=0

scan_error() {
	# scan_error <reason>: a scan that cannot run or cannot be trusted stops here, blocked.
	printf '[public-safety] blocked scan-error %s\n' "$1" >&2
	exit 2
}

add_paths() {
	# add_paths <command...>: the command prints NUL-delimited paths. Every
	# existing file is content, and every path is a name: a name is outbound
	# material too, and a directory named after something private leaks whether
	# or not any file inside it does. A listing that cannot run is a scan error,
	# never an empty list: an empty list from a command that could not run would
	# screen nothing and report clean. A listed file that cannot be read is a
	# scan error too, never a file that goes unscreened.
	local files names listing f
	list_count=$((list_count + 1))
	files="${lists}/files-${list_count}"
	names="${lists}/names-${list_count}"
	listing="${lists}/listing-${list_count}"
	"$@" >"${listing}" || scan_error "cannot list paths with $1"
	last_listed=0
	while IFS= read -r -d '' f; do
		last_listed=$((last_listed + 1))
		if [[ -f "${f}" ]]; then
			[[ -r "${f}" ]] || scan_error "cannot read a listed file"
			printf '%s\0' "${f}" >&3
		fi
		printf '%s\0' "${f}" >&4
	done <"${listing}" 3>"${files}" 4>"${names}"
	[[ -s "${files}" ]] && args+=(--file-list "${files}")
	[[ -s "${names}" ]] && args+=(--names-list "${names}")
}

add_tracked_tree() {
	add_paths git ls-files -z
	tracked_listed=${last_listed}
}

add_staged() {
	add_paths git diff --cached --name-only -z --diff-filter=ACMR
	staged_listed=${last_listed}
}

added_lines() {
	# added_lines: reads one file's zero-context diff on standard input and
	# prints the lines it adds, each at the line number it occupies after the
	# change with blank lines between, so a finding names a real location in
	# that commit's file. Exits 3 for a binary change, whose added content a
	# text diff cannot show.
	awk '
		/^Binary files / { binary = 1; exit }
		/^@@ / {
			header = $0
			sub(/^@@ -[0-9,]+ \+/, "", header)
			split(header, at, /[, ]/)
			line = at[1] + 0
			in_hunk = 1
			next
		}
		in_hunk && /^\+/ {
			added[line] = substr($0, 2)
			if (line > last) last = line
			line++
		}
		END {
			if (binary) exit 3
			for (i = 1; i <= last; i++) print ((i in added) ? added[i] : "")
		}
	'
}

add_range_history() {
	# add_range_history <base> <head>: every commit in the range is outbound on
	# its own. History keeps what a later commit deletes, so screening only the
	# range's final files would pass a value that the next commit removed while
	# every clone still carries it. Each commit contributes only the lines it
	# added, staged as `<commit>/<path>` under `$history`; content the range did
	# not touch is never rescreened, so the rule binds from its adoption onward.
	# A merge contributes only what it resolved beyond the automatic merge.
	local base=$1 head=$2 commits commit parent empty_tree status old new out
	local -a diff_cmd statuses
	[[ "${base}" =~ ^[0-9a-fA-F]{7,64}$ && "${head}" =~ ^[0-9a-fA-F]{7,64}$ ]] ||
		scan_error "range input is not a commit ID"
	commits=$(git rev-list --reverse "${base}..${head}") || scan_error "cannot list the range's commits"
	empty_tree=$(git hash-object -t tree /dev/null) || scan_error "cannot resolve the empty tree"

	history="${lists}/history"
	list_count=$((list_count + 1))
	local files="${lists}/files-${list_count}" names="${lists}/names-${list_count}"
	: >"${files}"
	: >"${names}"

	for commit in ${commits}; do
		if git rev-parse --quiet --verify "${commit}^2" >/dev/null; then
			diff_cmd=(show --format= --remerge-diff "${commit}")
		else
			parent=$(git rev-parse --quiet --verify "${commit}^1") || parent=${empty_tree}
			diff_cmd=(diff "${parent}" "${commit}")
		fi
		git "${diff_cmd[@]}" -M --name-status -z --diff-filter=ACMR >"${lists}/changed" ||
			scan_error "cannot list a commit's changes"
		while IFS= read -r -d '' status; do
			IFS= read -r -d '' old || scan_error "a commit's change list is truncated"
			new=${old}
			if [[ "${status}" == R* ]]; then
				IFS= read -r -d '' new || scan_error "a commit's change list is truncated"
			fi
			printf '%s\0%s\0' "${old}" "${new}" >>"${names}"
			out="${history}/${commit:0:12}/${new}"
			mkdir -p "$(dirname -- "${out}")" || scan_error "cannot stage a commit's additions"
			git "${diff_cmd[@]}" -M -U0 --no-color --no-ext-diff --no-textconv \
				-- ":(literal)${old}" ":(literal)${new}" | added_lines >"${out}"
			statuses=("${PIPESTATUS[@]}")
			[[ ${statuses[0]} -eq 0 ]] || scan_error "cannot read a commit's additions"
			if [[ ${statuses[1]} -eq 3 ]]; then
				git cat-file blob "${commit}:${new}" >"${out}" || scan_error "cannot read a binary addition"
			elif [[ ${statuses[1]} -ne 0 ]]; then
				scan_error "cannot stage a commit's additions"
			fi
			if [[ -s "${out}" ]]; then
				printf '%s\0' "${commit:0:12}/${new}" >>"${files}"
			else
				rm -f -- "${out}"
			fi
		done <"${lists}/changed"
	done

	[[ -s "${files}" ]] && history_args+=(--file-list "${files}")
	[[ -s "${names}" ]] && args+=(--names-list "${names}")
	return 0
}

run_leaf() {
	# run_leaf <leaf-surface>; consumes and clears `args`.
	local leaf_surface=$1 rc
	if [[ ${#args[@]} -eq 0 ]]; then
		args=()
		return 0
	fi
	"${leaf}" --surface "${leaf_surface}" "${args[@]}"
	rc=$?
	args=()
	return "${rc}"
}

run_history_leaf() {
	# run_history_leaf <leaf-surface>: screens what add_range_history staged.
	# The leaf runs inside the staging directory so every finding is labelled
	# `<commit>/<path>:<line>` rather than with a temporary absolute path.
	local leaf_surface=$1
	[[ ${#history_args[@]} -eq 0 ]] && return 0
	(cd "${history}" && "${leaf}" --surface "${leaf_surface}" "${history_args[@]}")
}

current_ref() {
	git symbolic-ref --quiet --short HEAD 2>/dev/null || git rev-parse --short HEAD
}

range_messages() {
	local base=$1 head=$2 range
	[[ "${base}" =~ ^[0-9a-fA-F]{7,64}$ && "${head}" =~ ^[0-9a-fA-F]{7,64}$ ]] || {
		printf '[public-safety] blocked scan-error range input is not a commit ID\n' >&2
		exit 2
	}
	range="${base}..${head}"
	git log --format=%B "${range}" || scan_error "cannot read the range's messages"
}

# ------------------------------------------------------------------------------
# Surfaces
# ------------------------------------------------------------------------------

case "${surface}" in
commit-msg)
	[[ -n ${PUBLIC_SAFETY_MESSAGE+x} ]] || {
		printf '[public-safety] blocked scan-error commit-msg received no declared message\n' >&2
		exit 2
	}
	ref_text=$(current_ref)
	args+=(--text "${PUBLIC_SAFETY_MESSAGE}" --text "${ref_text}")
	run_leaf commit || exit $?
	;;

pre-commit)
	# The tracked tree first: a leak that is already committed does not become
	# safe because this particular change did not introduce it.
	add_tracked_tree
	run_leaf baseline || exit $?
	add_staged
	run_leaf diff || exit $?
	# An empty tracked tree is legitimate only when something is staged. A commit with neither screens
	# nothing, so it is a scan error. A commit with a tree and no staged change (an empty commit) passes,
	# because the tree was screened above.
	[[ $((tracked_listed + staged_listed)) -gt 0 ]] || scan_error "pre-commit lists no tracked or staged path to screen"
	;;

pre-push)
	[[ -n "${PUBLIC_SAFETY_BASE:-}" && -n "${PUBLIC_SAFETY_HEAD:-}" ]] || {
		printf '[public-safety] blocked scan-error pre-push received no declared range\n' >&2
		exit 2
	}
	args+=(--text "${PUBLIC_SAFETY_BASE}" --text "${PUBLIC_SAFETY_HEAD}")
	run_leaf ref || exit $?
	messages=$(range_messages "${PUBLIC_SAFETY_BASE}" "${PUBLIC_SAFETY_HEAD}") || exit $?
	args+=(--text "${messages}")
	run_leaf commit || exit $?
	add_range_history "${PUBLIC_SAFETY_BASE}" "${PUBLIC_SAFETY_HEAD}"
	run_leaf diff || exit $?
	run_history_leaf diff || exit $?
	;;

pull-request)
	if [[ -n ${PUBLIC_SAFETY_MESSAGE+x} ]]; then
		args+=(--text "${PUBLIC_SAFETY_MESSAGE}")
		run_leaf commit || exit $?
	elif [[ -n "${PUBLIC_SAFETY_BASE:-}" || -n "${PUBLIC_SAFETY_HEAD:-}" ]]; then
		[[ -n "${PUBLIC_SAFETY_BASE:-}" && -n "${PUBLIC_SAFETY_HEAD:-}" ]] || {
			printf '[public-safety] blocked scan-error pull-request range is incomplete\n' >&2
			exit 2
		}
		args+=(--text "${PUBLIC_SAFETY_BASE}" --text "${PUBLIC_SAFETY_HEAD}")
		run_leaf ref || exit $?
		messages=$(range_messages "${PUBLIC_SAFETY_BASE}" "${PUBLIC_SAFETY_HEAD}") || exit $?
		args+=(--text "${messages}")
		run_leaf commit || exit $?
		add_range_history "${PUBLIC_SAFETY_BASE}" "${PUBLIC_SAFETY_HEAD}"
		run_leaf diff || exit $?
		run_history_leaf diff || exit $?
	else
		ref_text=$(current_ref)
		head_message=$(git log -1 --format=%B HEAD) || scan_error "cannot read the checked-out commit's message"
		args+=(--text "${ref_text}" --text "${head_message}")
		run_leaf ref || exit $?
		add_tracked_tree
		[[ ${tracked_listed} -gt 0 ]] || scan_error "the tracked tree lists no file to screen"
		run_leaf baseline || exit $?
	fi
	;;

main)
	ref_text=$(current_ref)
	head_message=$(git log -1 --format=%B HEAD) || scan_error "cannot read the checked-out commit's message"
	args+=(--text "${ref_text}" --text "${head_message}")
	run_leaf ref || exit $?
	add_tracked_tree
	[[ ${tracked_listed} -gt 0 ]] || scan_error "the tracked tree lists no file to screen"
	run_leaf baseline || exit $?
	;;
*)
	printf '[public-safety] blocked scan-error surface is outside the closed set\n' >&2
	exit 2
	;;
esac

printf '[public-safety] %s: clean\n' "${surface}"
exit 0
