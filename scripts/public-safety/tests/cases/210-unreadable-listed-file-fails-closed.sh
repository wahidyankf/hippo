# shellcheck shell=bash
# A tracked file that exists and cannot be read is a scan error on every surface that screens the tree.
# It is never skipped, and the gate never reports clean over it.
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
	local repo out rc surface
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
	chmod 000 "${repo}/clean.md"
	if [[ -r "${repo}/clean.md" ]]; then
		echo "    cannot make a fixture file unreadable on this host" >&2
		return 1
	fi

	for surface in pre-commit pull-request main; do
		out=$(cd "${repo}" && RHINO_GATE_SURFACE="${surface}" bash scripts/public-safety/check.sh </dev/null 2>&1)
		rc=$?
		assert_exit 2 "${rc}" "exit code for ${surface} with an unreadable tracked file" || return 1
		assert_contains "scan-error" "${out}" "diagnostic for ${surface}" || return 1
		assert_absent "${surface}: clean" "${out}" "summary for ${surface}" || return 1
	done
}
