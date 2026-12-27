# shellcheck shell=bash
# ==============================================================================
# lib.sh — assertions and fixtures shared by the public-safety test cases
# ==============================================================================
# run.sh sources this file before it sources a case, so every case calls these
# helpers the same way. The file only defines functions, and each case gets its
# own temporary directory and synthetic term from run.sh.
# ==============================================================================

# Assertions. Each prints the claim, never the data, so a failing suite cannot
# become the disclosure the suite exists to prevent.
assert_exit() {
	local want=$1 got=$2 what=${3:-exit code}
	if [[ "${want}" != "${got}" ]]; then
		echo "    expected ${what} ${want}, got ${got}" >&2
		return 1
	fi
}

assert_contains() {
	local needle=$1 hay=$2 what=${3:-output}
	if [[ "${hay}" != *"${needle}"* ]]; then
		echo "    expected ${what} to contain: ${needle}" >&2
		return 1
	fi
}

assert_absent() {
	# Deliberately does not print the needle: this is the non-disclosure
	# assertion, and naming the value on failure would disclose it.
	local needle=$1 hay=$2 what=${3:-output}
	if [[ "${hay}" == *"${needle}"* ]]; then
		echo "    ${what} disclosed a value it must never contain (${#needle} chars, not shown)" >&2
		return 1
	fi
}

# A synthetic term set, so no real private identifier is written into a test
# file or into this repository's test output.
write_synthetic_terms() {
	: "${SYNTHETIC_TERM:?set by run.sh before it sources this library}"
	local path=$1
	# printf rather than a tab-aligned heredoc: a formatter re-indenting heredoc
	# bodies would turn the tab separators into spaces and break the term set.
	{
		printf '%s\n' '# synthetic term set, generated per test run'
		printf '%s\t%s\t%s\n' maintainer-path literal "${SYNTHETIC_TERM}"
		printf '%s\t%s\t%s\n' internal-hostname regex '\bsynthetic-host-[0-9]{4}\.invalid\b'
	} >"${path}"
}

# Fabricated locally, never issued by a service. Assemble the detector shape
# only at runtime; neither a private key nor a complete token is stored here.
write_inert_credential() {
	printf '%s%s%s%s%s%s\n' 'ghp' '_' '8nW3cP6aB' '4yL9dU2xD' '7eS0qJ5rG' '1tM8vK3fZ' >"$1"
}

# Git fixtures. A fixture reads no repository the host exports, no global or system configuration, and
# nothing above the case's temporary directory, and it writes only inside that directory. A case calls
# isolate_fixture_git before its first fixture command, and fixture_guard before each write to a fixture.
isolate_fixture_git() {
	: "${CASE_TMP:?set by run.sh before it sources this library}"
	local variable
	while IFS= read -r variable; do
		unset "${variable}"
	done < <(git rev-parse --local-env-vars 2>/dev/null || true)
	unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
	GIT_CEILING_DIRECTORIES="${CASE_TMP}"
	GIT_CONFIG_GLOBAL=/dev/null
	GIT_CONFIG_NOSYSTEM=1
	export GIT_CEILING_DIRECTORIES GIT_CONFIG_GLOBAL GIT_CONFIG_NOSYSTEM
}

fixture_guard() {
	# fixture_guard <path>: succeeds only for an absolute path inside the case's temporary directory, with no
	# relative segment. The nearest existing ancestor is resolved, so a link cannot lead a write outside it.
	local target=$1 base dir
	: "${CASE_TMP:?set by run.sh before it sources this library}"
	case "${target}" in
	/*) ;;
	*)
		echo "    refusing a relative fixture path" >&2
		return 1
		;;
	esac
	case "${target}/" in
	*/../* | */./*)
		echo "    refusing a fixture path with a relative segment" >&2
		return 1
		;;
	*) ;;
	esac
	base=$(CDPATH='' cd -- "${CASE_TMP}" && pwd -P) || return 1
	dir=${target}
	while [[ ! -d "${dir}" ]]; do
		dir=$(dirname -- "${dir}")
	done
	dir=$(CDPATH='' cd -- "${dir}" && pwd -P) || return 1
	case "${dir}/" in
	"${base}/"*) return 0 ;;
	*) ;;
	esac
	echo "    refusing to write a fixture outside the test's temporary directory" >&2
	return 1
}
