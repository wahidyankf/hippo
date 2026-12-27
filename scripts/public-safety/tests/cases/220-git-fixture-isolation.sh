# shellcheck shell=bash
# Git fixtures stay inside the case's temporary directory. A fixture reads no repository that the host
# exports, no global configuration, and nothing above its temporary directory; a write outside that
# directory is refused.
run() {
	: "${CASE_TMP:?set by run.sh before it sources this case}"
	local poison fixture outer leaked

	# The guard admits paths inside the temporary directory and refuses the rest.
	fixture_guard "${CASE_TMP}/inside/repo" || {
		echo "    refused a path inside the temporary directory" >&2
		return 1
	}
	if fixture_guard "${CASE_TMP}/../outside" 2>/dev/null; then
		echo "    admitted a parent-segment path" >&2
		return 1
	fi
	if fixture_guard "${CASE_TMP}-sibling/repo" 2>/dev/null; then
		echo "    admitted a sibling of the temporary directory" >&2
		return 1
	fi
	if fixture_guard "/etc/public-safety-outside" 2>/dev/null; then
		echo "    admitted an absolute path outside the temporary directory" >&2
		return 1
	fi
	if fixture_guard "relative/repo" 2>/dev/null; then
		echo "    admitted a relative path" >&2
		return 1
	fi

	# A host configuration that refuses every commit. The probe proves the configuration reaches a fixture
	# before the isolation is measured against it.
	poison="${CASE_TMP}/poison.gitconfig"
	printf '[commit]\n\tgpgsign = true\n[gpg]\n\tprogram = %s\n' "${CASE_TMP}/no-such-gpg" >"${poison}"
	fixture="${CASE_TMP}/fixture"
	mkdir -p "${fixture}" && git init -q "${fixture}" || return 1
	if (GIT_CONFIG_GLOBAL="${poison}" git -C "${fixture}" -c user.name=f -c user.email=f@example.invalid commit -q --allow-empty -m probe) >/dev/null 2>&1; then
		echo "    the host configuration did not reach a fixture commit, so the proof is void" >&2
		return 1
	fi
	if ! (
		export GIT_CONFIG_GLOBAL="${poison}"
		isolate_fixture_git
		git -C "${fixture}" -c user.name=f -c user.email=f@example.invalid commit -q --allow-empty -m probe
	) >/dev/null 2>&1; then
		echo "    the host configuration still reaches a fixture commit" >&2
		return 1
	fi

	# A repository that contains the temporary directory is not found from inside it.
	outer="${CASE_TMP}/outer"
	mkdir -p "${outer}/case/fixture" && git init -q "${outer}" || return 1
	if (
		export CASE_TMP="${outer}/case"
		isolate_fixture_git
		git -C "${CASE_TMP}/fixture" rev-parse --git-dir
	) >/dev/null 2>&1; then
		echo "    a fixture found the repository that contains its temporary directory" >&2
		return 1
	fi

	# Repository variables the host exports do not survive the isolation.
	leaked=$(
		export GIT_DIR="${outer}/.git" GIT_WORK_TREE="${outer}" GIT_INDEX_FILE="${outer}/.git/index"
		isolate_fixture_git
		env | grep -E '^(GIT_DIR|GIT_WORK_TREE|GIT_INDEX_FILE)=' || true
	)
	if [[ -n "${leaked}" ]]; then
		echo "    an inherited repository variable survived the isolation" >&2
		return 1
	fi
}
