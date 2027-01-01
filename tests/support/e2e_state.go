package support

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	guard "github.com/wahidyankf/hippo/internal/adapters/runtime"
	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
)

// adaptivePool is a schema 3 configuration with resource tiers.
const adaptivePool = `{"schemaVersion":3,"coordination":{"mode":"reservation","maxCpu":8,"maxMemoryMiB":16384,` +
	`"baseActiveOwners":2,"maxActiveOwners":3,"promotion":{"completedRuns":25,"minimumSources":3,` +
	`"minimumAvailableMemoryMiB":10240,"maximumCpuP95Percent":75},"emergencyAvailableMemoryMiB":6144,"tiers":{` +
	`"light":{"minimumCpu":1,"maximumCpu":2,"minimumMemoryMiB":1024,"maximumMemoryMiB":2048,"queueDeadline":"30m"},` +
	`"standard":{"minimumCpu":2,"maximumCpu":4,"minimumMemoryMiB":3072,"maximumMemoryMiB":6144,"queueDeadline":"90m"},` +
	`"heavy":{"minimumCpu":4,"maximumCpu":8,"minimumMemoryMiB":8192,"maximumMemoryMiB":16384,"queueDeadline":"4h"}}}}`

// ledgerView is the part of the reservation ledger a scenario observes.
type ledgerView struct {
	Owners  []ledgerViewEntry `json:"owners"`
	Waiters []ledgerViewEntry `json:"waiters"`
}

type ledgerViewEntry struct {
	Token    string `json:"token"`
	Sequence uint64 `json:"sequence"`
}

func readLedger(root string) (ledgerView, error) {
	var ledger ledgerView
	data, err := os.ReadFile(ledgerPath(root))
	if err != nil {
		return ledger, err
	}

	return ledger, json.Unmarshal(data, &ledger)
}

// compiledState is what the end-to-end adapter keeps between the steps of one scenario.
type compiledState struct {
	outcome boundaryOutcome
	runs    map[string]*heldRun
}

func (driver *Driver) keepRun(name string, run *heldRun) {
	if driver.compiled.runs == nil {
		driver.compiled.runs = map[string]*heldRun{}
	}
	driver.compiled.runs[name] = run
}

// releaseRun releases the run kept under name, and fails if a scenario never held one.
func (driver *Driver) releaseRun(name string) error {
	run, kept := driver.compiled.runs[name]
	if !kept || run == nil {
		return fmt.Errorf("release the run kept as %q: no such run is held", name)
	}

	return run.release()
}

// compatibilityState is the bytes of every compatibility record in a shared root, keyed by its path inside the root.
func compatibilityState(root string) (map[string]string, error) {
	state := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkError error) error {
		name := strings.TrimPrefix(path, root+string(os.PathSeparator))
		record := strings.HasPrefix(name, "sessions") || strings.HasPrefix(name, "heavy.lock") ||
			name == coordinationModeMarker
		if walkError != nil || entry.IsDir() || !record {
			return walkError
		}
		data, err := os.ReadFile(path)
		state[name] = string(data)

		return err
	})

	return state, err
}

// requireStateUnchanged requires the compatibility records to be byte for byte as they were.
func requireStateUnchanged(root string, before map[string]string) error {
	after, err := compatibilityState(root)
	if err != nil {
		return err
	}
	if len(before) == 0 || fmt.Sprint(before) != fmt.Sprint(after) {
		return fmt.Errorf("compatibility state changed: before=%v after=%v", before, after)
	}

	return nil
}

// compiledBridge holds a live exclusive owner with the binary and asks the binary for a reservation.
func (driver *Driver) compiledBridge(root string) error {
	owner, err := driver.holdCompiled(heldRequest{root: root, config: boundarySchemaOne, options: []string{taskClassFlag, string(policy.TaskService)}})
	if err != nil {
		return err
	}
	before, err := compatibilityState(root)
	if err != nil {
		return err
	}
	if _, err = driver.requireRefusedCompiled(root, boundarySchemaTwo, status.GuardFailed, status.CodeCoordinationProtocolMismatch, reservationArguments()...); err != nil {
		return err
	}
	if err = requireStateUnchanged(root, before); err != nil {
		return err
	}

	return owner.release()
}

// requestCompiledCompatibility asks the binary for admission against planted compatibility state.
func (driver *Driver) requestCompiledCompatibility(config string, options ...string) error {
	outcome, err := driver.admitCompiled(driver.evidenceRoot, config, options...)
	driver.compiled.outcome = outcome

	return err
}

// requireCompiledRefusalKeeps requires the refusal the caller saw, and the planted record byte for byte.
func (driver *Driver) requireCompiledRefusalKeeps(reason status.Code, path string) error {
	if err := driver.compiled.outcome.requireReason(status.GuardFailed, reason); err != nil {
		return err
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, driver.v04State) {
		return fmt.Errorf("the refused run changed the state it could not verify: %q: %w", after, err)
	}

	return requireNoPrivateText(driver.compiled.outcome.stderr, driver.evidenceRoot)
}

func (driver *Driver) plantedHeavyOwnerPath() string {
	return filepath.Join(driver.evidenceRoot, "heavy.lock", "owner.json")
}

// requireActionableDiagnostic requires the recovery guidance a caller acts on, without the root path.
func requireActionableDiagnostic(diagnostic, root string) error {
	if !strings.Contains(diagnostic, "inspect") {
		return fmt.Errorf("the diagnostic gives no recovery guidance: %q", diagnostic)
	}

	return requireNoPrivateText(diagnostic, root)
}

// compiledUnreadableInventory plants a session inventory that cannot be listed because it is not a directory.
func (driver *Driver) compiledUnreadableInventory(root string) error {
	inventory := filepath.Join(root, "sessions")
	before := []byte("private legacy inventory\n")
	if err := os.WriteFile(inventory, before, 0o600); err != nil {
		return err
	}
	outcome, err := driver.requireRefusedCompiled(root, boundarySchemaTwo, status.GuardFailed, status.CodeSupervisionFailed, reservationArguments()...)
	if err != nil {
		return err
	}
	after, err := os.ReadFile(inventory)
	if err != nil || !bytes.Equal(before, after) {
		return fmt.Errorf("the session inventory changed: %q: %w", after, err)
	}
	if err = requireAbsent(filepath.Join(root, coordinationModeMarker)); err != nil {
		return err
	}

	return requireActionableDiagnostic(outcome.stderr, root)
}

// requireAbsent requires that nothing exists at path.
func requireAbsent(path string) error {
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s was written: %w", filepath.Base(path), err)
	}

	return nil
}

// compiledFailedStaleCleanup plants a stale heavy owner in a directory that refuses removal.
func (driver *Driver) compiledFailedStaleCleanup(root string) error {
	heavy := filepath.Join(root, "heavy.lock")
	if err := os.MkdirAll(heavy, 0o700); err != nil {
		return err
	}
	owner := filepath.Join(heavy, "owner.json")
	before := []byte(`{"schemaVersion":1,"pid":2147483647,"token":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","class":"ephemeral"}` + "\n")
	if err := os.WriteFile(owner, before, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(heavy, 0o500); err != nil {
		return err
	}
	// The temporary root is removed at teardown, which needs the directory writable again.
	defer func() { _ = os.Chmod(heavy, 0o700) }() //nolint:errcheck // Teardown restores the owner's own permission.
	outcome, err := driver.requireRefusedCompiled(root, boundarySchemaTwo, status.GuardFailed, status.CodeSupervisionFailed, reservationArguments()...)
	if err != nil {
		return err
	}
	after, err := os.ReadFile(owner)
	if err != nil || !bytes.Equal(before, after) {
		return fmt.Errorf("the stale heavy owner changed: %q: %w", after, err)
	}
	if err = requireAbsent(filepath.Join(root, coordinationModeMarker)); err != nil {
		return err
	}

	return requireNoPrivateText(outcome.stderr, root)
}

// compiledFutureMarker plants a marker of a later schema and asks both kinds of client.
func (driver *Driver) compiledFutureMarker(root string) error {
	marker := filepath.Join(root, coordinationModeMarker)
	before := []byte(`{"schemaVersion":2,"mode":"exclusive"}`)
	if err := os.WriteFile(marker, before, 0o600); err != nil {
		return err
	}
	for _, client := range []struct {
		config  string
		options []string
	}{{config: boundarySchemaOne}, {config: boundarySchemaTwo, options: reservationArguments()}} {
		if _, err := driver.requireRefusedCompiled(root, client.config, status.GuardFailed, status.CodeCoordinationProtocolMismatch, client.options...); err != nil {
			return err
		}
	}

	return requireFileBytes(marker, before)
}

// requireFileBytes requires the file at path to hold exactly want.
func requireFileBytes(path string, want []byte) error {
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, want) {
		return fmt.Errorf("%s changed: %q: %w", filepath.Base(path), data, err)
	}

	return nil
}

// requireStatusRefused requires `status --json` to exit 125 naming reason, without private values.
func (driver *Driver) requireStatusRefused(root string, reason status.Code, private ...string) error {
	result, err := driver.runCompiled(root, nil, statusCommandName, jsonFlag, diskPathFlag, ".")
	if err != nil {
		return err
	}
	if result.exitCode != status.GuardFailed || !strings.Contains(result.stderr, string(reason)) {
		return fmt.Errorf("status exit=%d stderr=%q, want %d naming %s", result.exitCode, result.stderr, status.GuardFailed, reason)
	}

	return requireNoPrivateText(result.stdout+result.stderr, append(private, root)...)
}

// requireBothRefused requires status and admission to fail closed with the same reason.
func (driver *Driver) requireBothRefused(root string, reason status.Code, private ...string) error {
	if err := driver.requireStatusRefused(root, reason, private...); err != nil {
		return err
	}
	outcome, err := driver.requireRefusedCompiled(root, boundarySchemaTwo, status.GuardFailed, reason, reservationArguments()...)
	if err != nil {
		return err
	}

	return requireNoPrivateText(outcome.stderr, append(private, root)...)
}

// plantReservationRoot writes the reservation marker and one ledger into root.
func plantReservationRoot(root string, ledger []byte) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, coordinationModeMarker), []byte(reviewReservationMarker+"\n"), 0o600); err != nil {
		return err
	}

	return os.WriteFile(ledgerPath(root), ledger, 0o600)
}

func (driver *Driver) compiledFutureLedger(root string) error {
	ledger := []byte(`{"schemaVersion":99,"capacity":{"cpu":4,"memoryBytes":1073741824},"nextSequence":1,"owners":[],"waiters":[]}` + "\n")
	if err := plantReservationRoot(root, ledger); err != nil {
		return err
	}
	if err := driver.requireBothRefused(root, status.CodeCoordinationProtocolMismatch); err != nil {
		return err
	}

	return requireFileBytes(ledgerPath(root), ledger)
}

// compiledSchemaThreeLegacy holds a schema 2 owner, removes the metadata record an older client never wrote, and
// asks for a tier.
func (driver *Driver) compiledSchemaThreeLegacy(root string) error {
	owner, ownerToken, err := driver.heldLedgerOwner(root)
	if err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(root, "owner-metadata", ownerToken+".json")); err != nil {
		return err
	}
	outcome, err := driver.requireRefusedCompiled(
		root, adaptivePool, status.GuardFailed, status.CodeCoordinationProtocolMismatch,
		"--resource-tier", "light", "--source", fixtureOwner,
	)
	if err != nil {
		return err
	}
	if !strings.Contains(outcome.stderr, "legacy") {
		return fmt.Errorf("the refusal does not name the legacy entry: %q", outcome.stderr)
	}
	totals, err := driver.compiledTotals(root)
	if err != nil || totals.ActiveOwners != 1 || totals.WaitingOwners != 0 {
		return fmt.Errorf("the refused request reached the queue: totals=%+v error=%w", totals, err)
	}

	return owner.release()
}

func (driver *Driver) compiledTierWithAdmissionWait(root string) error {
	outcome, err := driver.admitCompiled(root, adaptivePool, "--resource-tier", "light", waitFlag, "1s")
	if err != nil {
		return err
	}
	if err = outcome.requireReason(status.CallerError, status.CodeArgsInvalid); err != nil {
		return err
	}

	return requireAbsent(ledgerPath(root))
}

// requireCompiledCorruptLedger reads a planted ledger with the binary, by status and by admission.
func (driver *Driver) requireCompiledCorruptLedger(kind string) error {
	if driver.corruptionKind != kind {
		return fmt.Errorf("prepared corruption %q, want %q", driver.corruptionKind, kind)
	}
	if err := driver.requireBothRefused(driver.evidenceRoot, status.CodeSupervisionFailed, strings.Repeat("a", 32)); err != nil {
		return fmt.Errorf("%s-corrupt reservation ledger: %w", kind, err)
	}

	return requireFileBytes(driver.configPath, driver.v04State)
}

// heldLedgerOwner starts one owner and returns it with its token.
func (driver *Driver) heldLedgerOwner(root string) (*heldRun, string, error) {
	owner, err := driver.holdCompiled(heldRequest{root: root, config: boundarySchemaTwo, options: reservationArguments()})
	if err != nil {
		return nil, "", err
	}
	ledger, err := readLedger(root)
	if err != nil || len(ledger.Owners) != 1 {
		return nil, "", fmt.Errorf("held owner is not in the ledger: owners=%d error=%w", len(ledger.Owners), err)
	}

	return owner, ledger.Owners[0].Token, nil
}

// compiledUnknownIdentity replaces a live owner's identity path with a link to itself, which no probe can resolve.
func (driver *Driver) compiledUnknownIdentity(root string) error {
	owner, ownerToken, err := driver.heldLedgerOwner(root)
	if err != nil {
		return err
	}
	before, err := os.ReadFile(ledgerPath(root))
	if err != nil {
		return err
	}
	identity := filepath.Join(root, "reservation-identities", ownerToken+".lock")
	if err = os.Rename(identity, identity+".aside"); err != nil {
		return err
	}
	// The owner is stopped so that only the caller under test reads the broken identity.
	thaw, err := rewriteLedger(root, nil, owner)
	if err != nil {
		return err
	}
	if err = os.Symlink(filepath.Base(identity), identity); err != nil {
		return err
	}
	checked := driver.requireBothRefused(root, status.CodeSupervisionFailed, ownerToken, identity)
	unchanged := requireFileBytes(ledgerPath(root), before)
	restored := os.Rename(identity+".aside", identity)

	return errors.Join(checked, unchanged, restored, thaw(), owner.release())
}

// compiledMissingLiveLedger removes the ledger while an owner's identity lock is still held.
func (driver *Driver) compiledMissingLiveLedger(root string) error {
	owner, ownerToken, err := driver.heldLedgerOwner(root)
	if err != nil {
		return err
	}
	// The owner is stopped so that only the caller under test reads the root without its ledger.
	thaw, err := rewriteLedger(root, nil, owner)
	if err != nil {
		return err
	}
	aside := ledgerPath(root) + ".aside"
	if err = os.Rename(ledgerPath(root), aside); err != nil {
		return err
	}
	checked := driver.requireBothRefused(root, status.CodeSupervisionFailed, ownerToken)
	absent := requireAbsent(ledgerPath(root))
	restored := os.Rename(aside, ledgerPath(root))

	return errors.Join(checked, absent, restored, thaw(), owner.release())
}

// largestVector is the widest CPU and memory reservation the ledger format can hold.
func largestVector() guard.ReservationVector {
	return guard.ReservationVector{CPU: math.MaxInt, MemoryBytes: math.MaxInt64}
}

// ledgerRows returns the entries of one ledger list so a test can edit them.
func ledgerRows(ledger map[string]any, field string) []map[string]any {
	list, ok := ledger[field].([]any)
	if !ok {
		return nil
	}
	rows := make([]map[string]any, 0, len(list))
	for _, entry := range list {
		if row, ok := entry.(map[string]any); ok {
			rows = append(rows, row)
		}
	}

	return rows
}

// compiledWaiterOverflow queues two waiters behind a live owner, widens their demand in the ledger until the sum
// overflows, and reads status while all three guards are stopped.
func (driver *Driver) compiledWaiterOverflow(root string) error {
	pool := reservationPool(1, 1024)
	options := []string{reserveCPUFlag, "1", reserveMemoryFlag, "256"}
	owner, ownerToken, err := driver.heldLedgerOwner(root)
	if err != nil {
		return err
	}
	runs := []*heldRun{owner}
	for range 2 {
		waiter, queueError := driver.queueCompiled(heldRequest{root: root, config: pool, options: append(options, waitFlag, "60s")})
		if queueError != nil {
			return queueError
		}
		runs = append(runs, waiter)
	}
	if err = driver.awaitTotals(root, "two waiters", func(totals guard.ReservationTotals) bool { return totals.WaitingOwners == 2 }); err != nil {
		return err
	}
	thaw, err := rewriteLedger(root, func(ledger map[string]any) {
		ledger[capacityField] = largestVector()
		for _, waiter := range ledgerRows(ledger, waitersField) {
			waiter[requestedField] = largestVector()
		}
	}, runs...)
	if err != nil {
		return err
	}
	checked := driver.requireStatusRefused(root, status.CodeSupervisionFailed, ownerToken)
	for _, run := range runs[1:] {
		checked = errors.Join(checked, run.signal(syscall.SIGINT))
	}

	return errors.Join(checked, thaw())
}

// compiledMaximumWidth widens a live owner's allocation to the limit of the format and asks for one more minimum.
func (driver *Driver) compiledMaximumWidth(root string) error {
	owner, _, err := driver.heldLedgerOwner(root)
	if err != nil {
		return err
	}
	thaw, err := rewriteLedger(root, func(ledger map[string]any) {
		ledger[capacityField] = largestVector()
		for _, row := range ledgerRows(ledger, ownersField) {
			row[requestedField], row[allocatedField] = largestVector(), largestVector()
		}
	}, owner)
	if err != nil {
		return err
	}
	deferred := driver.requireDeferredCompiled(root, boundarySchemaTwo, reservationArguments()...)
	totals, statusError := driver.compiledTotals(root)
	if statusError == nil && totals.Allocated != largestVector() {
		statusError = fmt.Errorf("maximum-width totals changed: %+v", totals)
	}
	if err = errors.Join(deferred, statusError, thaw()); err != nil {
		return err
	}

	return owner.release()
}

// compiledStaleIdentity plants a record that holds the whole pool under a reused PID and no identity lock, and asks
// to inherit its token.
func (driver *Driver) compiledStaleIdentity(root string) error {
	stale := strings.Repeat("a", 32)
	whole := guard.ReservationVector{CPU: 1, MemoryBytes: 1024 * policy.MiB}
	ledger := fmt.Sprintf(
		`{"schemaVersion":2,"capacity":{"cpu":1,"memoryBytes":%[1]d},"nextSequence":1,"owners":[{"token":%[2]q,"pid":%[3]d,`+
			`"class":"ephemeral","profile":"balanced","requested":{"cpu":1,"memoryBytes":%[1]d},`+
			`"allocated":{"cpu":1,"memoryBytes":%[1]d},"sequence":1,"maxActiveOwners":20}],"waiters":[]}`+"\n",
		whole.MemoryBytes, stale, os.Getpid(),
	)
	if err := plantReservationRoot(root, []byte(ledger)); err != nil {
		return err
	}
	fresh, err := driver.holdCompiled(heldRequest{
		root: root, config: reservationPool(1, 1024), environment: []string{sessionVariable + "=" + stale},
		options: reservationArguments(),
	})
	if err != nil {
		return err
	}
	current, err := readLedger(root)
	if err != nil || len(current.Owners) != 1 || current.Owners[0].Token == stale {
		return fmt.Errorf("the stale record kept capacity or was inherited: owners=%d error=%w", len(current.Owners), err)
	}

	return fresh.release()
}

// compiledSequenceExhaustion asks for admission against a ledger at the highest queue position, once with a live
// owner and once with a stale one.
func (driver *Driver) compiledSequenceExhaustion(root string) error {
	liveRoot := filepath.Join(root, "live")
	owner, _, err := driver.heldLedgerOwner(liveRoot)
	if err != nil {
		return err
	}
	thaw, err := rewriteLedger(liveRoot, func(ledger map[string]any) {
		ledger[nextSequenceField] = uint64(math.MaxUint64)
	}, owner)
	if err != nil {
		return err
	}
	before, err := os.ReadFile(ledgerPath(liveRoot))
	if err != nil {
		return err
	}
	refused := driver.requireDeferredCompiled(liveRoot, boundarySchemaTwo, reservationArguments()...)
	if err = errors.Join(refused, requireFileBytes(ledgerPath(liveRoot), before), thaw(), owner.release()); err != nil {
		return err
	}

	return driver.requireStaleEpochRestarts(filepath.Join(root, "stale"))
}

func (driver *Driver) requireStaleEpochRestarts(root string) error {
	last := strconv.FormatUint(math.MaxUint64, 10)
	ledger := `{"schemaVersion":2,"capacity":{"cpu":4,"memoryBytes":1073741824},"nextSequence":` + last +
		`,"owners":[{"token":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","pid":2147483647,"class":"service","profile":"balanced",` +
		`"requested":{"cpu":1,"memoryBytes":268435456},"allocated":{"cpu":1,"memoryBytes":268435456},"sequence":` + last +
		`,"maxActiveOwners":20}],"waiters":[]}` + "\n"
	if err := plantReservationRoot(root, []byte(ledger)); err != nil {
		return err
	}
	if err := driver.requireAdmittedCompiled(root, boundarySchemaTwo, reservationArguments()...); err != nil {
		return err
	}
	_, err := driver.compiledTotals(root)

	return err
}
