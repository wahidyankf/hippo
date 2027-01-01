# Compiled end-to-end tests

`./tests/e2e/run.sh` builds one stamped current candidate, prepares the host helper and both immutable release binaries,
then runs direct and composed public tests serially. `pnpm run test:e2e` invokes this same entrypoint, and the `main`
surface runs it after each merge; it never runs per pull request. Preparation needs no caller-supplied binary, digest,
or receipt.

After the mixed-version leaf, the suite runs the compiled tests in this directory against the candidate, then the
end-to-end behaviour corpus through `TestE2EBehaviours` in `tests/bdd`, which skips every `@e2e-exempt` scenario and
leaves the scenarios tagged for the other system, `@e2e-on-linux` or `@e2e-on-darwin`, to that system's leg. It names
each one it leaves.

A host scenario describes its host once, and the suite renders that description as the built binary's own inputs. On
Linux the test build reads kernel evidence files from `HIPPO_TEST_LINUX_EVIDENCE_ROOT`. On macOS the collector finds
`ps`, `memory_pressure`, `vm_stat`, and `sysctl` through `PATH`. Neither can state what the other reads, and macOS
cannot set physical memory or the CPU count; the renderer refuses such a description and never approximates it.

`hippo-old.lock` pins v0.8.4 and `hippo-v0100.lock` pins v0.10.0, each with a full commit and four host archive
checksums. The official archives those two locks name are committed in `tests/e2e/archives/`, so neither preparation
fetches at run time. Each preparation selects the current host, copies its pinned archive, checks the copy's checksum
before extraction, and executes that extracted binary's `version --json`. The selected Go tool strictly parses the
actual receipt; its schema, version, and full commit must match the selected immutable release. Both preparations reject
unexpected stderr or altered raw version output. The gate's shape check requires exactly one owned v0.8.4 preparation
before any test command. `hippo-v085.lock` and `v085-release.sh` remain under their own preparation test in
`tests/support`; `run.sh` does not run them.

`TestEndToEndPathNeverFetchesAtRunTime` in `tests/support` scans every script in this directory and in
`tests/support/hostprobe/` for `curl`, `wget`, `http://`, and `https://`. It fails if `run.sh`, `mixed-version.sh`,
`old-release.sh`, `v0100-release.sh`, or `hostprobe/prepare.sh` is missing from the scan, because the suite runs or
sources each of them. `v085-release.sh` is the one deliberate exception. No end-to-end suite runs it, and only its own
preparation test exercises it, so it keeps its official HTTPS download. The test also fails if that script stops
fetching, so the exception cannot go stale.

The mixed-version leaf is an end-to-end layer, not a pull-request job. `tests/e2e/run.sh` runs it as part of the suite,
with the same candidate and preparation, after each merge on `main`. Release artifact inputs never become product
environment. A preparation or compatibility failure stops the gate; no missing-input skip exists.

`hippo-v0100.lock` names commit `bfa025459816c031fbc5d7708ec9da2290a12e1a`. `tests/e2e/v0100-release.sh` prepares that
archive for `tests/e2e/mixed-version.sh` and `run.sh`, exporting `HIPPO_PUBLIC_V0100_BIN`,
`HIPPO_PUBLIC_V0100_BIN_SHA256`, and `HIPPO_PUBLIC_V0100_VERSION_RECEIPT`. The
`TestMixedVersionV0100VeryHeavyCompatibility` leaf runs once with `-tags=mixedversion -count=1` and a 120-second
timeout. It checks that the released v0.10.0 binary refuses a declared very-heavy tier with exit `125`, and that it
lists a live very-heavy owner from the current build. It also checks that the released binary refuses a schema-3 file
that declares `coordination.countSwap` with exit `125`, and that the current build accepts that same file. It checks the
admission threshold keys the same way: the released binary refuses a file that declares `memoryPolicy` or
`swapUsedMaxMultiple`, and the current build accepts it. The v0.14.0 key gets the same pair of cases: the released
binary refuses a schema-3 file that declares `coordination.swapUsedWarningMiB` with exit `125` and `unknown field`, and
the current build accepts it.

For offline acquisition, set `HIPPO_E2E_OLD_ARCHIVE` and `HIPPO_E2E_V0100_ARCHIVE` to absolute regular archive paths for
the matching host and release. Each goes through the same checksum, member, and executable identity checks:

```sh
HIPPO_E2E_OLD_ARCHIVE=/absolute/hippo_v0.8.4_darwin_arm64.tar.gz \
HIPPO_E2E_V0100_ARCHIVE=/absolute/hippo_v0.10.0_darwin_arm64.tar.gz \
./tests/e2e/run.sh
```

Omitting either archive variable copies that release from `tests/e2e/archives/`. A missing, symlinked, or
digest-mismatched pinned archive fails its preparation, and nothing is fetched in its place. An empty, relative,
missing, or symlink archive path fails. Inherited binary, digest, receipt, current candidate, or alternate pin cannot
replace either release archive. Supplied archives remain untouched. Every outcome removes owned current and release
artifacts through the E2E gate trap. The gate caller admits and finitely supervises preparation and test processes.
