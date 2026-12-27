#!/bin/sh
# Source before the E2E gate acquires its temporary directory. The admitted
# gate caller supervises this preparation and all children with a finite bound.
set -eu

public_v0100_release_prepare() {
	if [ "$#" -ne 2 ]; then
		echo 'v0.10.0 release preparation requires checkout and owned E2E directory' >&2
		return 1
	fi
	public_v0100_release_root=$1
	public_v0100_release_directory=$2/v0100-release
	mkdir "${public_v0100_release_directory}"
	public_v0100_release_directory=$(CDPATH='' cd -- "${public_v0100_release_directory}" && pwd)
	host_os=$(uname -s)
	host_arch=$(uname -m)
	case "${host_os}:${host_arch}" in
	Darwin:arm64) public_v0100_release_platform=darwin-arm64 ;;
	Darwin:x86_64) public_v0100_release_platform=darwin-amd64 ;;
	Linux:aarch64 | Linux:arm64) public_v0100_release_platform=linux-arm64 ;;
	Linux:x86_64) public_v0100_release_platform=linux-amd64 ;;
	*)
		echo 'v0.10.0 release does not support this host' >&2
		return 1
		;;
	esac
	public_v0100_release_lock=${public_v0100_release_root}/tests/e2e/hippo-v0100.lock
	lock_version_line=$(sed -n '1p' "${public_v0100_release_lock}" || true)
	lock_commit_line=$(sed -n '2p' "${public_v0100_release_lock}" || true)
	if [ "${lock_version_line}" != version=v0.10.0 ] ||
		[ "${lock_commit_line}" != commit=bfa025459816c031fbc5d7708ec9da2290a12e1a ]; then
		echo 'v0.10.0 release lock identity is not immutable v0.10.0' >&2
		return 1
	fi
	public_v0100_release_archive=${public_v0100_release_directory}/release.tar.gz
	public_v0100_release_digest=$(sed -n "s/^${public_v0100_release_platform}=//p" "${public_v0100_release_lock}")
	if [ "${#public_v0100_release_digest}" -ne 64 ]; then
		echo 'v0.10.0 release lock lacks exactly one host digest' >&2
		return 1
	fi
	case "${public_v0100_release_digest}" in
	*[!0-9a-f]*)
		echo 'v0.10.0 release archive digest is malformed' >&2
		return 1
		;;
	*) ;;
	esac
	public_v0100_release_asset=hippo_v0.10.0_$(printf '%s' "${public_v0100_release_platform}" | tr '-' '_').tar.gz
	if [ "${HIPPO_E2E_V0100_ARCHIVE+set}" = set ]; then
		case "${HIPPO_E2E_V0100_ARCHIVE}" in
		/*) ;;
		*)
			echo 'v0.10.0 release archive requires an absolute path' >&2
			return 1
			;;
		esac
		if [ ! -f "${HIPPO_E2E_V0100_ARCHIVE}" ] || [ -L "${HIPPO_E2E_V0100_ARCHIVE}" ]; then
			echo 'v0.10.0 release archive must be a regular file, never a symlink' >&2
			return 1
		fi
		cp "${HIPPO_E2E_V0100_ARCHIVE}" "${public_v0100_release_archive}"
	else
		public_v0100_release_pinned=${public_v0100_release_root}/tests/e2e/archives/${public_v0100_release_asset}
		if [ ! -f "${public_v0100_release_pinned}" ] || [ -L "${public_v0100_release_pinned}" ]; then
			echo 'v0.10.0 release archive is missing or not a regular file in tests/e2e/archives' >&2
			return 1
		fi
		cp "${public_v0100_release_pinned}" "${public_v0100_release_archive}"
	fi
	public_v0100_release_actual=$(public_host_helper_hash "${public_v0100_release_archive}")
	if [ "${public_v0100_release_actual}" != "${public_v0100_release_digest}" ]; then
		echo 'v0.10.0 release archive does not match immutable lock' >&2
		return 1
	fi
	# Extract only the single checksum-authenticated release member. No cache or
	# inherited executable/receipt is accepted as provenance for the v0.10.0 owner.
	public_v0100_release_members=$(tar -tzf "${public_v0100_release_archive}")
	if [ "${public_v0100_release_members}" != hippo ]; then
		echo 'v0.10.0 release archive must contain only hippo' >&2
		return 1
	fi
	tar -xzf "${public_v0100_release_archive}" -C "${public_v0100_release_directory}" hippo
	HIPPO_PUBLIC_V0100_BIN=${public_v0100_release_directory}/hippo
	if [ ! -f "${HIPPO_PUBLIC_V0100_BIN}" ] || [ -L "${HIPPO_PUBLIC_V0100_BIN}" ]; then
		echo 'v0.10.0 release member must be a regular executable' >&2
		return 1
	fi
	chmod 500 "${HIPPO_PUBLIC_V0100_BIN}"
	HIPPO_PUBLIC_V0100_BIN_SHA256=$(public_host_helper_hash "${HIPPO_PUBLIC_V0100_BIN}")
	HIPPO_PUBLIC_V0100_VERSION_RECEIPT=${public_v0100_release_directory}/version.stdout
	"${HIPPO_PUBLIC_V0100_BIN}" version --json >"${HIPPO_PUBLIC_V0100_VERSION_RECEIPT}" \
		2>"${public_v0100_release_directory}/version.stderr"
	public_v0100_release_go=${HIPPO_GO_BINARY:-go}
	GOMAXPROCS=2 "${public_v0100_release_go}" run -p=1 ./tests/support/oldidentity --v0100 "${HIPPO_PUBLIC_V0100_VERSION_RECEIPT}"
	printf '%s\n' '{"schemaVersion":1,"version":"v0.10.0","commit":"bfa025459816c031fbc5d7708ec9da2290a12e1a"}' \
		>"${public_v0100_release_directory}/version.expected"
	if [ -s "${public_v0100_release_directory}/version.stderr" ] ||
		! cmp "${HIPPO_PUBLIC_V0100_VERSION_RECEIPT}" "${public_v0100_release_directory}/version.expected"; then
		echo 'v0.10.0 release executable identity does not match immutable version and commit' >&2
		return 1
	fi
	printf '%s %s\n' "${public_v0100_release_digest}" "${public_v0100_release_platform}" \
		>"${public_v0100_release_directory}/archive.sha256"
	printf '%s\n' "${HIPPO_PUBLIC_V0100_BIN_SHA256}" >"${public_v0100_release_directory}/binary.sha256"
	export HIPPO_PUBLIC_V0100_BIN HIPPO_PUBLIC_V0100_BIN_SHA256 HIPPO_PUBLIC_V0100_VERSION_RECEIPT
}
