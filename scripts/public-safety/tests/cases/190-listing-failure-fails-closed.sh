# shellcheck shell=bash
# A listing that cannot run is a scan error. A corrupted index, or a commit whose message git cannot
# print, used to leave an empty list behind, and the gate then reported clean over input it never read.
copy_gate() {
	local dir=$1 root=$2
	mkdir -p "${dir}/scripts/public-safety" || return 1
	cp "${root}/scripts/public-safety/check.sh" \
		"${root}/scripts/public-safety/outbound-preflight.sh" \
		"${root}/scripts/public-safety/shape-terms.txt" \
		"${dir}/scripts/public-safety/" || return 1
	chmod +x "${dir}/scripts/public-safety/check.sh" "${dir}/scripts/public-safety/outbound-preflight.sh"
}

run() {
	: "${CASE_TMP:?set by run.sh before it sources this case}"
	: "${PUBLIC_SAFETY_ROOT:?set by run.sh before it sources this case}"
	local repo out rc surface head object
	repo="${CASE_TMP}/repo"
	copy_gate "${repo}" "${PUBLIC_SAFETY_ROOT}" || return 1
	{
		git init -q "${repo}" &&
			printf 'ordinary text\n' >"${repo}/clean.md" &&
			git -C "${repo}" add -A &&
			git -C "${repo}" -c user.name=fixture -c user.email=fixture@example.invalid commit -q -m base
	} >/dev/null 2>&1 || {
		echo "    cannot build the fixture repository" >&2
		return 1
	}

	# An index that git cannot read: every tracked listing fails.
	printf 'not an index\n' >"${repo}/.git/index"
	for surface in pre-commit pull-request main; do
		out=$(cd "${repo}" && RHINO_GATE_SURFACE="${surface}" bash scripts/public-safety/check.sh </dev/null 2>&1)
		rc=$?
		assert_exit 2 "${rc}" "exit code for ${surface} over an unreadable index" || return 1
		assert_contains "scan-error" "${out}" "diagnostic for ${surface}" || return 1
		assert_absent "${surface}: clean" "${out}" "summary for ${surface}" || return 1
	done

	# A commit whose object git cannot read: its message cannot be listed, while the tree still can.
	repo="${CASE_TMP}/messages"
	copy_gate "${repo}" "${PUBLIC_SAFETY_ROOT}" || return 1
	{
		git init -q "${repo}" &&
			printf 'ordinary text\n' >"${repo}/clean.md" &&
			git -C "${repo}" add -A &&
			git -C "${repo}" -c user.name=fixture -c user.email=fixture@example.invalid commit -q -m base
	} >/dev/null 2>&1 || {
		echo "    cannot build the message fixture repository" >&2
		return 1
	}
	head=$(git -C "${repo}" rev-parse HEAD) || return 1
	object="${repo}/.git/objects/${head:0:2}/${head:2}"
	[[ -f "${object}" ]] || {
		echo "    the fixture commit is not a loose object" >&2
		return 1
	}
	rm -f -- "${object}"
	if git -C "${repo}" log -1 --format=%B >/dev/null 2>&1; then
		echo "    the fixture commit message is still readable" >&2
		return 1
	fi
	for surface in pull-request main; do
		out=$(cd "${repo}" && RHINO_GATE_SURFACE="${surface}" bash scripts/public-safety/check.sh </dev/null 2>&1)
		rc=$?
		assert_exit 2 "${rc}" "exit code for ${surface} over an unreadable commit message" || return 1
		assert_contains "scan-error" "${out}" "diagnostic for ${surface}" || return 1
		assert_absent "${surface}: clean" "${out}" "summary for ${surface}" || return 1
	done
}
