package bdd_test

import (
	"testing"

	"github.com/wahidyankf/hippo/tests/contract"
)

// The end-to-end adapter skips every @e2e-exempt scenario, so a feature that holds one is
// referenced scenario by scenario: a whole-file `*` would mark each exempt scenario stale (B06).
// Each exempt scenario is covered by its exemption comment in the feature file instead.
// A scenario bound to one system is referenced like any other: the leg of that system runs it.
// @scenario specs/behaviours/admission.feature: Unreadable host evidence names its own reason
// @scenario specs/behaviours/admission.feature: Healthy consecutive samples admit work
// @scenario specs/behaviours/admission.feature: Stable macOS warning admits degraded work
// @scenario specs/behaviours/admission.feature: Growing pressure defers degraded work
// @scenario specs/behaviours/admission.feature: Strict work never uses degraded admission
// @scenario specs/behaviours/admission.feature: A configured profile derived from balanced admits degraded work
// @scenario specs/behaviours/admission.feature: A configured profile outside balanced's lineage never uses degraded admission
// @scenario specs/behaviours/admission.feature: Balanced work falls back on a small runner
// @scenario specs/behaviours/admission.feature: The last-resort floor follows the minimal lineage
// @scenario specs/behaviours/admission.feature: Exhausted storage requires cleanup
// @scenario specs/behaviours/admission.feature: Swap-out growth is normalized to the policy window
// @scenario specs/behaviours/admission.feature: Swap headroom counts as memory while the host is within its allowance
// @scenario specs/behaviours/admission.feature: Without swap counting the same host is critical on memory
// @scenario specs/behaviours/admission.feature: Swap use beyond the allowance is reported without changing the state
// @scenario specs/behaviours/admission.feature: Critical memory pressure stays critical within the allowance
// @scenario specs/behaviours/admission.feature: Swap-out growth is left to memory PSI while counting is on
// @scenario specs/behaviours/admission.feature: A RAM-proportional warning fires below the percent threshold
// @scenario specs/behaviours/admission.feature: A RAM-proportional warning honors its floor
// @scenario specs/behaviours/admission.feature: A RAM-proportional critical fires above the fixed critical floor
// @scenario specs/behaviours/admission.feature: Swap-out pressure within the swap multiple is waived
// @scenario specs/behaviours/admission.feature: The swap multiple never waives critical memory pressure
// @scenario specs/behaviours/admission.feature: The swap multiple keeps the over-allowance advisory
// @scenario specs/behaviours/admission.feature: Compressor growth requires both payload and growth
// @scenario specs/behaviours/admission.feature: A strict transaction does not silently downgrade
// @scenario specs/behaviours/admission.feature: Swap in use above the declared value is a warning
// @scenario specs/behaviours/admission.feature: Swap in use exactly at the declared value is normal
// @scenario specs/behaviours/admission.feature: Without the key, deep swap is not a state
// @scenario specs/behaviours/admission.feature: A schema-2 file that names countSwap is refused at load
// @scenario specs/behaviours/admission.feature: A memoryPolicy percent outside 0 to 100 or a negative floor is refused at load
// @scenario specs/behaviours/admission.feature: A swapUsedMaxMultiple that is not positive is refused at load
// @scenario specs/behaviours/admission.feature: A profile that weakens an immutable safety floor is refused at load
// @scenario specs/behaviours/conformance.feature: A signal ends a conformance run with the signal status
// @scenario specs/behaviours/portability.feature: *
// @scenario specs/behaviours/evidence.feature: A refused evidence root stops a run before launch
// @scenario specs/behaviours/evidence.feature: A refused coordination write stops a run before launch
// @scenario specs/behaviours/evidence.feature: Status reports a coordination lock it cannot open as a refused write
// @scenario specs/behaviours/evidence.feature: A refused never-started receipt is reported rather than hidden by the signal
// @scenario specs/behaviours/evidence.feature: A passed run records the CPU and wall time its child used
// @scenario specs/behaviours/evidence.feature: A history row carries no command, argument, working directory, or path after a passed run
// @scenario specs/behaviours/evidence.feature: A waited grandchild counts toward the run's child CPU
// @scenario specs/behaviours/evidence.feature: A failed run still records the CPU its child used
// @scenario specs/behaviours/evidence.feature: Compacting a summary keeps its child usage
// @scenario specs/behaviours/evidence.feature: A summary written before child usage was recorded still reads
// @scenario specs/behaviours/execution.feature: Reservation coordination rejects every compatibility class as a protocol mismatch
// @scenario specs/behaviours/execution.feature: A port-lease root that refuses writes stops a run before launch
// @scenario specs/behaviours/execution.feature: A child-owned reserved exit stays a child failure
// @scenario specs/behaviours/execution.feature: Exclusive coordination refuses an admission wait it cannot apply
// @scenario specs/behaviours/execution.feature: Explicit display labels are visible before reservation ownership is published
// @scenario specs/behaviours/execution.feature: Queued work publishes its display label before admission
// @scenario specs/behaviours/execution.feature: A labeled waiter keeps its original resource demand and FIFO position
// @scenario specs/behaviours/execution.feature: A default display label uses only the executable basename
// @scenario specs/behaviours/execution.feature: Invalid explicit display labels fail before registration
// @scenario specs/behaviours/execution.feature: An exclusive run publishes its display label
// @scenario specs/behaviours/execution.feature: Publishing a label leaves exclusive coordination and the session schema unchanged
// @scenario specs/behaviours/execution.feature: Inherited runs preserve the original owner's display label
// @scenario specs/behaviours/execution.feature: A display annotation is removed when its run ends
// @scenario specs/behaviours/execution.feature: A failed annotation write or removal leaves the run outcome unchanged
// @scenario specs/behaviours/execution.feature: A failed annotation write or removal is reported without private paths
// @scenario specs/behaviours/execution.feature: Display annotation cleanup removes only the annotation of a proven stale owner
// @scenario specs/behaviours/execution.feature: Owners without display annotations stay visible with unavailable labels
// @scenario specs/behaviours/execution.feature: Owners of mixed versions keep their admission accounting and FIFO order
// @scenario specs/behaviours/execution.feature: A healthy guarded run writes nothing of its own to stderr
// @scenario specs/behaviours/execution.feature: A command that exists but cannot be executed exits 126 naming hippo.child.not-executable
// @scenario specs/behaviours/execution.feature: A missing command exits 127 naming hippo.child.not-found
// @scenario specs/behaviours/execution.feature: A child ended by a signal makes the guard exit with 128 plus the signal number
// @scenario specs/behaviours/execution.feature: A leased service port is released when its child exits
// @scenario specs/behaviours/execution.feature: TMPDIR names the base of the hippo-port-leases root
// @scenario specs/behaviours/execution.feature: A reserved run exports its allocated memory in HIPPO_RESERVED_MEMORY_BYTES
// @scenario specs/behaviours/execution.feature: A guarded child receives HIPPO_BIN naming the absolute path of the running executable
// @scenario specs/behaviours/execution.feature: A run under schema three without a resource tier is refused before any work
// @scenario specs/behaviours/public-cli.feature: Version identifies the exact build
// @scenario specs/behaviours/public-cli.feature: JSON status reports the SHA-256 of the configuration file it loaded
// @scenario specs/behaviours/public-cli.feature: A run takes its identity from HIPPO_IDENTITY ahead of HIPPO_DEFAULT_IDENTITY
// @scenario specs/behaviours/public-cli.feature: JSON status exposes the stable evidence schema
// @scenario specs/behaviours/public-cli.feature: Status exposes live exclusive compatibility owners
// @scenario specs/behaviours/public-cli.feature: Status classifies invalid exclusive compatibility state
// @scenario specs/behaviours/public-cli.feature: History lists a value this version does not know as recorded
// @scenario specs/behaviours/public-cli.feature: A signal ends watch with the signal status
// @scenario specs/behaviours/public-cli.feature: JSON status fails closed on corrupt coordination state
// @scenario specs/behaviours/public-cli.feature: JSON status gives active coordination markers precedence
// @scenario specs/behaviours/public-cli.feature: JSON status rejects overflowing queued demand
// @scenario specs/behaviours/public-cli.feature: Command discovery lists the public commands in help
// @scenario specs/behaviours/public-cli.feature: Help identifies the HIPPO acronym
// @scenario specs/behaviours/public-cli.feature: Help states the exit-code contract
// @scenario specs/behaviours/public-cli.feature: Release discovery uses grouped help
// @scenario specs/behaviours/public-cli.feature: Requested help wins over every other flag
// @scenario specs/behaviours/public-cli.feature: A flag mistake without help remains a usage mistake
// @scenario specs/behaviours/public-cli.feature: Shell completion is generated on demand
// @scenario specs/behaviours/public-cli.feature: An unknown command names itself and exits as a usage mistake
// @scenario specs/behaviours/public-cli.feature: A command group refuses an unknown or missing subcommand
// @scenario specs/behaviours/public-cli.feature: A flag value a command cannot accept is a usage mistake
// @scenario specs/behaviours/public-cli.feature: Arguments after the separator belong to the guarded command
// @scenario specs/behaviours/public-cli.feature: The release monitor output flag is not the global output format
// @scenario specs/behaviours/public-cli.feature: A failure body names the command wherever the global flags are placed
// @scenario specs/behaviours/public-cli.feature: An identity file that is present and invalid is named as invalid
// @scenario specs/behaviours/public-cli.feature: A run label without any source is a usage mistake
// @scenario specs/behaviours/public-cli.feature: Only usage errors print the command usage block
// @scenario specs/behaviours/public-cli.feature: Invalid explicit configuration is actionable
// @scenario specs/behaviours/public-cli.feature: JSON status says whether the resolved profile may use degraded admission
// @scenario specs/behaviours/public-cli.feature: Run validates its command boundary
// @scenario specs/behaviours/public-cli.feature: Commands without operands reject positional arguments
// @scenario specs/behaviours/public-cli.feature: Release summary assessment accepts healthy evidence
// @scenario specs/behaviours/public-cli.feature: Release summary assessment names rejected evidence as its own limit
// @scenario specs/behaviours/public-cli.feature: Release summary assessment reports an unusable summary as unreadable evidence
// @scenario specs/behaviours/public-cli.feature: Release summary assessment accepts standard input
// @scenario specs/behaviours/public-cli.feature: Release monitoring requires generic health inputs
// @scenario specs/behaviours/public-cli.feature: Release monitoring refuses a usage mistake before collecting evidence
// @scenario specs/behaviours/public-cli.feature: Release output formats cannot share standard output
// @scenario specs/behaviours/public-cli.feature: The removed TUI command is an unknown command
// @scenario specs/behaviours/public-cli.feature: A source build reports the dev version with an unknown commit
// @scenario specs/behaviours/public-cli.feature: The root version flag prints what the version command prints
// @scenario specs/behaviours/public-cli.feature: Shell completion is generated for bash, fish, and powershell
// @scenario specs/behaviours/public-cli.feature: A history window longer than thirty days is refused with exit 2
// @scenario specs/behaviours/public-cli.feature: History refuses --json together with --jsonl as a usage mistake
// @scenario specs/behaviours/public-cli.feature: A valid history filter that matches no run exits 1
// @scenario specs/behaviours/public-cli.feature: History JSON Lines output carries one summary object per line
// @scenario specs/behaviours/public-cli.feature: The failure body names the one flag that caused the failure in error.field
// @scenario specs/behaviours/public-cli.feature: Colour auto colours a diagnostic only with HIPPO_COLOR=1, TERM set, and NO_COLOR absent
// @scenario specs/behaviours/public-cli.feature: The JSON failure body is never coloured whatever --color says
// @scenario specs/behaviours/public-cli.feature: A missing config named by --config or HIPPO_CONFIG exits 125; a missing default falls back
// @scenario specs/behaviours/public-cli.feature: An unknown --profile exits 125 naming replan-required; an unknown profile in the file names config.unreadable
// @scenario specs/behaviours/public-cli.feature: hippo-conformance refuses no argument or several arguments with exit 2
// @scenario specs/behaviours/public-cli.feature: Configuration comes from --config, then HIPPO_CONFIG, then HIPPO_DEFAULT_CONFIG
// @scenario specs/behaviours/public-cli.feature: Run starts its child in the directory named by --cwd
// @scenario specs/behaviours/public-cli.feature: Run measures the disk path it is given and stops when that path cannot be measured
// @scenario specs/behaviours/public-cli.feature: Release monitoring counts a listed service port in its memory samples
// @scenario specs/behaviours/release.feature: Release overlap rejects failed health evidence
// @scenario specs/behaviours/release.feature: Release overlap rejects an unresponsive routed journey
// @scenario specs/behaviours/release.feature: Release overlap accepts a two-CPU host with busy CPU and healthy routed journeys
// @scenario specs/behaviours/release.feature: Release overlap rejects a two-CPU host whose routed journey is outside the budget
// @scenario specs/behaviours/release.feature: Release overlap keeps the CPU ceiling for a two-CPU host without routed evidence
// @scenario specs/behaviours/release.feature: Release overlap keeps the CPU ceiling for a four-CPU host
// @scenario specs/behaviours/release.feature: Release overlap accepts swap-ins with low available memory
// @scenario specs/behaviours/release.feature: Release overlap judges swap-outs against the memory-scaled threshold
// @scenario specs/behaviours/reservations.feature: A coordination lock held through the whole wait still leaves a never-started receipt
// @scenario specs/behaviours/reservations.feature: A signal while a run waits for the coordination lock leaves a never-started receipt
// @scenario specs/behaviours/reservations.feature: A signal to a queued run ends it with the signal status and keeps its receipt
// @scenario specs/behaviours/reservations.feature: A queued run stopped by a signal writes no lifetime summary
// @scenario specs/behaviours/reservations.feature: Schema two configuration preserves schema one compatibility
// @scenario specs/behaviours/reservations.feature: A memory request too large to represent requires replanning
// @scenario specs/behaviours/reservations.feature: Status and development summaries expose schema five reservation totals
// @scenario specs/behaviours/reservations.feature: A coordination mode other than reservation is refused, and a schema-1 file with coordination too
// @scenario specs/behaviours/reservations.feature: A maximum memory below 256 MiB or more than 20 active owners is refused at load
// @scenario specs/behaviours/reservations.feature: The third owner opens only when overlapping completed runs meet the promotion evidence
// @scenario specs/behaviours/reservations.feature: Active exclusive compatibility blocks reservation takeover
// @scenario specs/behaviours/reservations.feature: Malformed compatibility state remains fail closed during takeover
// @scenario specs/behaviours/reservations.feature: Unsupported compatibility heavy-owner schema remains actionable
// @scenario specs/behaviours/reservations.feature: Malformed compatibility service session remains fail closed during takeover
// @scenario specs/behaviours/reservations.feature: Unreadable compatibility session inventory blocks reservation takeover
// @scenario specs/behaviours/reservations.feature: Failed stale heavy cleanup blocks reservation takeover
// @scenario specs/behaviours/reservations.feature: Unsupported coordination marker schema is a protocol mismatch
// @scenario specs/behaviours/reservations.feature: Unsupported reservation ledger schema is a protocol mismatch
// @scenario specs/behaviours/reservations.feature: Schema three refuses live legacy entries as a protocol mismatch
// @scenario specs/behaviours/reservations.feature: A resource tier refuses an admission wait it would ignore
// @scenario specs/behaviours/reservations.feature: A ledger with an invalid or duplicate owner token fails admission closed and keeps its bytes
// @scenario specs/behaviours/reservations.feature: A ledger with an unknown workload class fails admission closed and keeps its bytes
// @scenario specs/behaviours/reservations.feature: A ledger with duplicate or out-of-order sequences fails admission closed and keeps its bytes
// @scenario specs/behaviours/reservations.feature: A ledger with negative or inconsistent vectors fails admission closed and keeps its bytes
// @scenario specs/behaviours/reservations.feature: A ledger with vectors that overflow when added fails admission closed and keeps its bytes
// @scenario specs/behaviours/reservations.feature: A ledger with allocated totals above capacity fails admission closed and keeps its bytes
// @scenario specs/behaviours/reservations.feature: A ledger with an impossible owner and waiter structure fails admission closed and keeps its bytes
// @scenario specs/behaviours/reservations.feature: Unknown identity errors never prune reservation accounting
// @scenario specs/behaviours/reservations.feature: Missing live reservation accounting cannot initialize empty
// @scenario specs/behaviours/reservations.feature: Status rejects overflowing aggregate waiter demand
// @scenario specs/behaviours/reservations.feature: Maximum-width admission cannot wrap vector capacity
// @scenario specs/behaviours/reservations.feature: Stale identity cannot retain or inherit capacity
// @scenario specs/behaviours/reservations.feature: A reservation queue at its highest position restarts only after its stale epoch empties
// @scenario specs/behaviours/execution.feature: An exclusive session advertises exclusive coordination
// @scenario specs/behaviours/execution.feature: Releasing the final exclusive session removes the coordination marker
// @scenario specs/behaviours/public-cli.feature: Status exposes privacy-safe labeled owner rows
// @scenario specs/behaviours/public-cli.feature: Text status prints a summary line and one privacy-safe row per owner and waiter
// @scenario specs/behaviours/reservations.feature: Every development class consumes reservation capacity
// @scenario specs/behaviours/reservations.feature: Vector admission is atomic
// @scenario specs/behaviours/reservations.feature: Temporary exhaustion defers the waiter through its deadline with exit 124
// @scenario specs/behaviours/reservations.feature: A capacity deferral writes a never-started receipt even when the wait budget is nearly spent
// @scenario specs/behaviours/reservations.feature: A request larger than a shrunk shared pool is deferred without poisoning the root
// @scenario specs/behaviours/reservations.feature: FIFO head cannot be bypassed by a smaller request
// @scenario specs/behaviours/reservations.feature: Inherited sessions reuse their fixed allocation
// @scenario specs/behaviours/reservations.feature: Shared owner limits remain conservative across configurations
// @scenario specs/behaviours/reservations.feature: Active reservation capacity cannot shrink below live commitments
// @scenario specs/behaviours/reservations.feature: Development summaries retain the lifetime peak owner count
// @scenario specs/behaviours/reservations.feature: Development summaries retain owners between host samples
// @scenario specs/behaviours/execution.feature: A failed child keeps its own exit code
// @scenario specs/behaviours/execution.feature: Canonical concurrency remains ecosystem neutral
// @scenario specs/behaviours/execution.feature: Consumers select their concurrency environment mappings
// @scenario specs/behaviours/execution.feature: Invalid concurrency mappings fail before child execution
// @scenario specs/behaviours/execution.feature: Guarded child streams remain composable
// @scenario specs/behaviours/execution.feature: An interrupted guard signals once and then force-stops the child
// @scenario specs/behaviours/execution.feature: A supervision failure reaps the guarded child before releasing ownership
// @scenario specs/behaviours/reservations.feature: Fixed allocations clamp concurrency mappings
// @scenario specs/behaviours/reservations.feature: Hidden lifetime launch mode requires a parent capability
// @scenario specs/behaviours/reservations.feature: Supervisor death cannot release a live child reservation
// @scenario specs/behaviours/reservations.feature: Port ownership survives supervisor-only death
// @scenario specs/behaviours/reservations.feature: Schema-one ownership survives supervisor-only death
// @scenario specs/behaviours/reservations.feature: A cancelled queued run leaves the queue although the coordination lock is briefly held
// @scenario specs/behaviours/reservations.feature: A cancelled queued run keeps its queue place when cleanup cannot take the lock
// @scenario specs/behaviours/reservations.feature: A forced stop retires a detached descendant before the guard returns
// @scenario specs/behaviours/reservations.feature: A failed run retires a detached descendant
// @scenario specs/behaviours/reservations.feature: A clean exit leaves a detached descendant running with one warning
// @scenario specs/behaviours/admission.feature: A host lost after launch stays a supervision failure
// @scenario specs/behaviours/execution.feature: A long-lived service never holds the heavy-work lease
// @scenario specs/behaviours/execution.feature: Concurrent services keep their own inheritable sessions
// @scenario specs/behaviours/execution.feature: An inherited session runs without reacquiring the lease
// @scenario specs/behaviours/execution.feature: A service port held by a live owner defers the contender
// @scenario specs/behaviours/public-cli.feature: JSON status waits out a busy coordination root
// @scenario specs/behaviours/public-cli.feature: The default state root is under XDG_STATE_HOME or HOME, or the Library directory on macOS
// @scenario specs/behaviours/resource-tiers.feature: *
// @scenario specs/behaviours/terminal.feature: *

func TestE2EBehaviours(t *testing.T) {
	t.Parallel()
	runBehaviours(t, contract.E2E)
}
