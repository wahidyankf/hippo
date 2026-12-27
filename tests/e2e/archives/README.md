# Pinned release archives

This directory holds the official `hippo` release archives that the end-to-end preparations read at run time:
`old-release.sh` (v0.8.4) and `v0100-release.sh` (v0.10.0). Each file is the archive GitHub serves unchanged for its
tag, one per version and platform: darwin and linux, on amd64 and arm64. The eight archives total 16198505 bytes.

The lock files in `tests/e2e/` hold the SHA-256 digest of each archive. A preparation copies its archive here, checks
the copy against that digest, and only then extracts it. A mismatch fails the run. To repair one, restore the archive
from its official release; never change a lock digest to match a download. A new version is a reviewed change to its
lock file and this directory together.

The v0.8.5 release is not archived here. `v085-release.sh` is not run by any end-to-end suite, so it keeps its official
HTTPS download. It is the one end-to-end script exempt from the no-fetch test in `tests/support`, which requires the
others to read only these files.
