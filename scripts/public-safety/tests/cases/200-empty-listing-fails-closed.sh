# shellcheck shell=bash
# A surface that must screen a tracked tree refuses one that lists no file, and a pre-commit with nothing
# tracked and nothing staged refuses too. An empty commit over a tracked tree and an empty declared range
# are legitimately empty, and still pass.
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
	local repo bare out rc head surface
	repo="${CASE_TMP}/repo"
	copy_gate "${repo}" "${PUBLIC_SAFETY_ROOT}" || return 1
	git init -q "${repo}" >/dev/null 2>&1 || return 1
	git -C "${repo}" -c user.name=fixture -c user.email=fixture@example.invalid commit -q --allow-empty -m "no files" >/dev/null 2>&1 || return 1

	for surface in pull-request main; do
		out=$(cd "${repo}" && RHINO_GATE_SURFACE="${surface}" bash scripts/public-safety/check.sh </dev/null 2>&1)
		rc=$?
		assert_exit 2 "${rc}" "exit code for ${surface} over an empty tracked tree" || return 1
		assert_contains "scan-error" "${out}" "diagnostic for ${surface}" || return 1
		assert_absent "${surface}: clean" "${out}" "summary for ${surface}" || return 1
	done

	bare="${CASE_TMP}/bare"
	copy_gate "${bare}" "${PUBLIC_SAFETY_ROOT}" || return 1
	git init -q "${bare}" >/dev/null 2>&1 || return 1
	out=$(cd "${bare}" && RHINO_GATE_SURFACE=pre-commit bash scripts/public-safety/check.sh </dev/null 2>&1)
	rc=$?
	assert_exit 2 "${rc}" "pre-commit exit code with nothing tracked or staged" || return 1
	assert_contains "scan-error" "${out}" "pre-commit diagnostic" || return 1

	# Legitimately empty: a commit with a tracked tree and nothing staged, and a declared range with no commits.
	printf 'ordinary text\n' >"${repo}/clean.md"
	git -C "${repo}" add -A >/dev/null 2>&1 &&
		git -C "${repo}" -c user.name=fixture -c user.email=fixture@example.invalid commit -q -m "add file" >/dev/null 2>&1 || return 1
	git -C "${repo}" -c user.name=fixture -c user.email=fixture@example.invalid commit -q --allow-empty -m empty >/dev/null 2>&1 || return 1
	out=$(cd "${repo}" && RHINO_GATE_SURFACE=pre-commit bash scripts/public-safety/check.sh </dev/null 2>&1)
	rc=$?
	assert_exit 0 "${rc}" "pre-commit exit code for an empty commit over a tracked tree" || return 1
	head=$(git -C "${repo}" rev-parse HEAD) || return 1
	out=$(cd "${repo}" && RHINO_GATE_SURFACE=pre-push PUBLIC_SAFETY_BASE="${head}" PUBLIC_SAFETY_HEAD="${head}" bash scripts/public-safety/check.sh </dev/null 2>&1)
	rc=$?
	assert_exit 0 "${rc}" "pre-push exit code for an empty declared range" || return 1
}
