package support

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	guard "github.com/wahidyankf/hippo/internal/adapters/runtime"
	evidencedomain "github.com/wahidyankf/hippo/internal/domain/evidence"
	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/tests/contract"
)

// Queue scenarios run several compiled guards against one shared root. Every owner and waiter is a real process.

// fixedVector are the run options that reserve exactly cpu CPUs and memoryMiB of memory.
func fixedVector(cpu, memoryMiB int, options ...string) []string {
	return append([]string{reserveCPUFlag, strconv.Itoa(cpu), reserveMemoryFlag, strconv.Itoa(memoryMiB)}, options...)
}

// compiledAllClasses holds one owner of every development class at once.
func (driver *Driver) compiledAllClasses(root string) error {
	pool := reservationPool(3, 1024)
	var owners []*heldRun
	for _, class := range []policy.TaskClass{policy.TaskService, policy.TaskEphemeral, policy.TaskTransactional} {
		owner, err := driver.holdCompiled(heldRequest{root: root, config: pool, options: fixedVector(1, 256, taskClassFlag, string(class))})
		if err != nil {
			return fmt.Errorf("admit %s: %w", class, err)
		}
		owners = append(owners, owner)
	}
	totals, err := driver.compiledTotals(root)
	if err != nil {
		return err
	}
	if totals.SchemaVersion != 5 || totals.ActiveOwners != 3 || totals.Service != 1 || totals.Ephemeral != 1 ||
		totals.Transactional != 1 || totals.Allocated.CPU != 3 {
		return fmt.Errorf("all-class schema 5 totals: %+v", totals)
	}

	return releaseAll(owners...)
}

func releaseAll(runs ...*heldRun) error {
	failures := make([]error, 0, len(runs))
	for _, run := range runs {
		failures = append(failures, run.release())
	}

	return errors.Join(failures...)
}

// compiledAtomicAdmission leaves room for the CPU of a request but not for its memory.
func (driver *Driver) compiledAtomicAdmission(root string) error {
	pool := reservationPool(2, 1024)
	owner, err := driver.holdCompiled(heldRequest{root: root, config: pool, options: fixedVector(1, 768)})
	if err != nil {
		return err
	}
	before, err := driver.compiledTotals(root)
	if err != nil {
		return err
	}
	if err = driver.requireDeferredCompiled(root, pool, fixedVector(1, 512)...); err != nil {
		return err
	}
	after, err := driver.compiledTotals(root)
	if err != nil || after.Allocated != before.Allocated {
		return fmt.Errorf("a refused vector changed the allocation: before=%+v after=%+v error=%w", before, after, err)
	}

	return owner.release()
}

// compiledTemporaryExhaustion keeps one owner of the whole pool until teardown and observes a waiter's deadline.
func (driver *Driver) compiledTemporaryExhaustion(root string) error {
	pool := reservationPool(1, 256)
	owner, err := driver.holdCompiled(heldRequest{root: root, config: pool, options: fixedVector(1, 256)})
	if err != nil {
		return err
	}
	driver.keepRun(fixtureOwner, owner)
	waiter, err := driver.queueCompiled(heldRequest{root: root, config: pool, options: fixedVector(1, 256, waitFlag, "3s")})
	if err != nil {
		return err
	}
	if err = driver.awaitTotals(root, "the waiter at the head", func(totals guard.ReservationTotals) bool { return totals.WaitingOwners == 1 }); err != nil {
		return err
	}
	code, err := waiter.wait()
	if err != nil {
		return err
	}
	if code != 124 || !strings.Contains(waiter.stderr.String(), "hippo.limit.capacity-deferred") {
		return fmt.Errorf("waiter exit=%d stderr=%q", code, waiter.stderr)
	}

	return requireAbsent(waiter.ready)
}

// requireCompiledReceiptOnSpentBudget waits one millisecond and requires the never-started receipt all the same.
func (driver *Driver) requireCompiledReceiptOnSpentBudget() error {
	if driver.v04Error != nil {
		return driver.v04Error
	}
	root := driver.evidenceRoot
	before, err := neverStartedReceipts(root)
	if err != nil {
		return err
	}
	if err = driver.requireDeferredCompiled(root, reservationPool(1, 256), fixedVector(1, 256, waitFlag, "1ms")...); err != nil {
		return err
	}
	after, err := neverStartedReceipts(root)
	if err != nil || after <= before {
		return fmt.Errorf("the deferral wrote no never-started receipt: before=%d after=%d error=%w", before, after, err)
	}

	return nil
}

func (driver *Driver) nearlySpentBudget() error {
	if driver.mode == contract.E2E {
		return driver.requireCompiledReceiptOnSpentBudget()
	}

	return requireNearlySpentBudgetDefersOnCapacity()
}

// compiledFIFO queues a request too large for the remaining capacity ahead of one that fits it.
func (driver *Driver) compiledFIFO(root string) error {
	pool := reservationPool(2, 1024)
	owner, err := driver.holdCompiled(heldRequest{root: root, config: pool, options: fixedVector(1, 256)})
	if err != nil {
		return err
	}
	head, err := driver.queueCompiled(heldRequest{root: root, config: pool, options: fixedVector(2, 512, waitFlag, "60s")})
	if err != nil {
		return err
	}
	waiting := func(totals guard.ReservationTotals) bool {
		return totals.WaitingOwners == 1 && totals.ActiveOwners == 1
	}
	if err = driver.awaitTotals(root, "the large head waiting", waiting); err != nil {
		return err
	}
	if err = driver.requireDeferredCompiled(root, pool, fixedVector(1, 256, waitFlag, "200ms")...); err != nil {
		return fmt.Errorf("the small request bypassed the head: %w", err)
	}
	if err = requireAbsent(head.ready); err != nil {
		return err
	}
	if err = owner.release(); err != nil {
		return err
	}
	if err = head.awaitChild(); err != nil {
		return err
	}

	return head.release()
}

// nestedAllocationScript starts a nested guard that asks for more than its parent holds, and records what the nested
// child was given and what the shared root then counted.
const nestedAllocationScript = `HIPPO_TEST_LINUX_EVIDENCE_ROOT="$NESTED_EVIDENCE" "$HIPPO_BIN" run --config "$NESTED_CONFIG" ` +
	`--disk-path . --reserve-cpu 2 --reserve-memory-mib 1024 -- /bin/sh -c 'printf "%s %s" "$HIPPO_CONCURRENCY" ` +
	`"$HIPPO_RESERVED_MEMORY_BYTES" > "$NESTED_SEEN"; "$HIPPO_BIN" status --json --disk-path . > "$NESTED_STATUS"'; `

// compiledInheritance runs a guarded command inside a guarded command.
func (driver *Driver) compiledInheritance(root string) error {
	directory, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	configPath := filepath.Join(directory, "nested.json")
	if err = os.WriteFile(configPath, []byte(reservationPool(2, 1024)), 0o600); err != nil {
		return err
	}
	// The nested guard samples a root of its own, so two readers never share one served file.
	quiet, err := driver.quietHostEnvironment(nil)
	if err != nil {
		return err
	}
	seen, statusPath := filepath.Join(directory, "seen"), filepath.Join(directory, "status")
	owner, err := driver.holdCompiled(heldRequest{
		root: root, config: reservationPool(2, 1024), options: fixedVector(1, 256), script: nestedAllocationScript,
		environment: []string{
			"NESTED_CONFIG=" + configPath, "NESTED_SEEN=" + seen, "NESTED_STATUS=" + statusPath,
			"NESTED_EVIDENCE=" + environmentEntry(quiet, linuxEvidenceRootEnvironment),
		},
	})
	if err != nil {
		return err
	}
	if err = requireFileBytes(seen, []byte("1 268435456")); err != nil {
		return fmt.Errorf("the nested allocation expanded: %w", err)
	}
	if err = requireNestedTotals(statusPath); err != nil {
		return err
	}

	return owner.release()
}

func requireNestedTotals(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var payload struct {
		Coordination guard.ReservationTotals `json:"coordination"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return err
	}
	if payload.Coordination.ActiveOwners != 1 || payload.Coordination.Allocated.CPU != 1 {
		return fmt.Errorf("the nested guard reserved again: %+v", payload.Coordination)
	}

	return nil
}

// environmentEntry returns the last value name has in environment.
func environmentEntry(environment []string, name string) string {
	value := ""
	for _, entry := range environment {
		if found, ok := strings.CutPrefix(entry, name+"="); ok {
			value = found
		}
	}

	return value
}

// requestCompiledLooserOwnerLimit queues a waiter whose configuration allows one owner, and asks with a looser one.
func (driver *Driver) requestCompiledLooserOwnerLimit() error {
	driver.v04Error = driver.compiledOwnerLimits(driver.evidenceRoot)

	return nil
}

func ownerLimitPool(owners int) string {
	return fmt.Sprintf(`{"schemaVersion":2,"coordination":{"maxCpu":2,"maxMemoryMiB":1024,"maxActiveOwners":%d}}`, owners)
}

func (driver *Driver) compiledOwnerLimits(root string) error {
	loose, strict := ownerLimitPool(20), ownerLimitPool(1)
	vector := fixedVector(1, 256)
	owner, err := driver.holdCompiled(heldRequest{root: root, config: loose, options: vector})
	if err != nil {
		return err
	}
	waiter, err := driver.queueCompiled(heldRequest{root: root, config: strict, options: fixedVector(1, 256, waitFlag, "60s")})
	if err != nil {
		return err
	}
	if err = driver.awaitTotals(root, "the strict waiter", func(totals guard.ReservationTotals) bool { return totals.WaitingOwners == 1 }); err != nil {
		return err
	}
	if err = driver.requireDeferredCompiled(root, loose, vector...); err != nil {
		return fmt.Errorf("the looser configuration bypassed the strict waiter: %w", err)
	}
	if err = errors.Join(owner.release(), waiter.awaitChild()); err != nil {
		return err
	}
	if err = driver.requireDeferredCompiled(root, loose, vector...); err != nil {
		return fmt.Errorf("the looser configuration bypassed the strict live owner: %w", err)
	}

	return waiter.release()
}

// compiledActiveEpoch asks with a lower CPU cap and then a lower memory cap while a larger epoch is live.
func (driver *Driver) compiledActiveEpoch(root string) error {
	for name, lower := range map[string]string{"cpu": reservationPool(1, 1024), "memory": reservationPool(2, 384)} {
		if err := driver.requireEpochKept(filepath.Join(root, name), lower); err != nil {
			return fmt.Errorf("%s cap: %w", name, err)
		}
	}

	return nil
}

func (driver *Driver) requireEpochKept(root, lower string) error {
	larger := reservationPool(2, 1024)
	owner, err := driver.holdCompiled(heldRequest{root: root, config: larger, options: fixedVector(1, 512)})
	if err != nil {
		return err
	}
	waiter, err := driver.queueCompiled(heldRequest{root: root, config: larger, options: fixedVector(2, 768, waitFlag, "60s")})
	if err != nil {
		return err
	}
	if err = driver.awaitTotals(root, "the waiter", func(totals guard.ReservationTotals) bool { return totals.WaitingOwners == 1 }); err != nil {
		return err
	}
	before, err := driver.compiledTotals(root)
	if err != nil {
		return err
	}
	if err = driver.requireDeferredCompiled(root, lower, fixedVector(1, 256, waitFlag, "100ms")...); err != nil {
		return err
	}
	after, err := driver.compiledTotals(root)
	if err != nil || after.Capacity != before.Capacity || after.WaitingOwners != 1 {
		return fmt.Errorf("the lower cap changed the live epoch: before=%+v after=%+v error=%w", before, after, err)
	}
	if err = errors.Join(owner.release(), waiter.awaitChild(), waiter.release()); err != nil {
		return err
	}

	return driver.requireAdmittedCompiled(root, lower, fixedVector(1, 256)...)
}

// runSummaries returns every lifetime summary in a shared root, keyed by its file name.
func runSummaries(root string) ([]evidencedomain.RunSummary, error) {
	paths, err := filepath.Glob(filepath.Join(root, "*.summary.json"))
	if err != nil {
		return nil, err
	}
	summaries := make([]evidencedomain.RunSummary, len(paths))
	for index, path := range paths {
		data, readError := os.ReadFile(path)
		if readError != nil {
			return nil, readError
		}
		if err = json.Unmarshal(data, &summaries[index]); err != nil {
			return nil, err
		}
	}

	return summaries, nil
}

// compiledOverlapPeak runs a second owner entirely inside the life of a first one, whose summary must count both.
func (driver *Driver) compiledOverlapPeak(root string) error {
	pool := reservationPool(2, 1024)
	first, err := driver.holdCompiled(heldRequest{root: root, config: pool, options: fixedVector(1, 256, "--source", fixtureOwner)})
	if err != nil {
		return err
	}
	ledger, err := readLedger(root)
	if err != nil || len(ledger.Owners) != 1 {
		return fmt.Errorf("first owner: owners=%d error=%w", len(ledger.Owners), err)
	}
	if err = driver.requireAdmittedCompiled(root, pool, fixedVector(1, 256)...); err != nil {
		return err
	}
	if err = first.release(); err != nil {
		return err
	}
	summaries, err := runSummaries(root)
	if err != nil {
		return err
	}
	for index := range summaries {
		if summaries[index].Source == fixtureOwner {
			if summaries[index].PeakOwnerCount != 2 {
				return fmt.Errorf("lifetime peak owners=%d, want 2", summaries[index].PeakOwnerCount)
			}

			return nil
		}
	}

	return fmt.Errorf("the first owner wrote no lifetime summary among %d", len(summaries))
}

// sampleCompiledOwnerPeak is the rising-count scenario, whose guard counts owners as they come and go.
func (driver *Driver) sampleCompiledOwnerPeak() error {
	driver.v04Error = driver.compiledOverlapPeak(driver.evidenceRoot)

	return nil
}

// acquireCompiledExclusive holds the exclusive lane with one compiled run.
func (driver *Driver) acquireCompiledExclusive() error {
	owner, err := driver.holdCompiled(heldRequest{root: driver.leaseRoot, config: boundarySchemaOne})
	if err != nil {
		return err
	}
	driver.keepRun(exclusiveMode, owner)

	return nil
}

func (driver *Driver) releaseCompiledExclusive() error {
	owner := driver.compiled.runs[exclusiveMode]
	if owner == nil {
		return errors.New("no compiled exclusive session is held")
	}
	if err := owner.release(); err != nil {
		return err
	}

	return requireAbsent(filepath.Join(driver.leaseRoot, coordinationModeMarker))
}

// holdCompiledLabeledOwner holds one labelled reservation owner in the shared queue.
func (driver *Driver) holdCompiledLabeledOwner() error {
	if err := driver.emptyCoordinationRoot(); err != nil {
		return err
	}
	owner, err := driver.holdCompiled(heldRequest{
		root: driver.leaseRoot, config: adaptivePool,
		options: []string{sourceFlagName, hippoFixtureName, tagFlagName, "checkout=" + worktreeTagValue, "--resource-tier", standardTierName},
	})
	if err != nil {
		return err
	}
	driver.keepRun(fixtureOwner, owner)

	return nil
}

func (driver *Driver) filteredCompiledLabeledStatus() error {
	result, err := driver.runCompiled(driver.leaseRoot, nil,
		statusCommandName, jsonFlag, diskPathFlag, ".", "--source", hippoFixtureName, tagFlagName, "checkout="+worktreeTagValue)
	driver.exitCode, driver.output, driver.errorOutput = result.exitCode, result.stdout, result.stderr

	return err
}

// holdCompiledSmallerPool holds an owner whose shared pool is narrower than a second client's.
func (driver *Driver) holdCompiledSmallerPool() error {
	if err := driver.emptyCoordinationRoot(); err != nil {
		return err
	}
	owner, err := driver.holdCompiled(heldRequest{root: driver.leaseRoot, config: reservationPool(2, 512), options: fixedVector(1, 256)})
	if err != nil {
		return err
	}
	driver.keepRun(fixtureOwner, owner)

	return nil
}

func (driver *Driver) requestCompiledLargerPool() error {
	outcome, err := driver.admitCompiled(driver.leaseRoot, reservationPool(2, 1024), fixedVector(1, 768, waitFlag, "200ms")...)
	driver.compiled.outcome = outcome

	return err
}

func (driver *Driver) requireCompiledLargerPoolDeferred() error {
	if driver.compiled.outcome.exitCode != 124 || driver.compiled.outcome.childStarted ||
		!strings.Contains(driver.compiled.outcome.stderr, "hippo.limit.capacity-deferred") {
		return fmt.Errorf("want a capacity deferral, got exit=%d stderr=%q", driver.compiled.outcome.exitCode, driver.compiled.outcome.stderr)
	}
	totals, err := driver.compiledTotals(driver.leaseRoot)
	if err != nil || totals.WaitingOwners != 0 {
		return fmt.Errorf("the deferred request stayed queued: totals=%+v error=%w", totals, err)
	}

	return nil
}

func (driver *Driver) requireCompiledSharedRootReadable() error {
	totals, err := driver.compiledTotals(driver.leaseRoot)
	if err != nil || totals.ActiveOwners != 1 || totals.WaitingOwners != 0 {
		return fmt.Errorf("want the live owner alone: totals=%+v error=%w", totals, err)
	}

	return nil
}

func (driver *Driver) releaseCompiledSmallerPool() error {
	owner := driver.compiled.runs[fixtureOwner]
	if owner == nil {
		return errors.New("no live owner holds the shared root")
	}

	return owner.release()
}

func (driver *Driver) requireCompiledLargerPoolAdmitted() error {
	if driver.compiled.outcome.exitCode != 0 || !driver.compiled.outcome.childStarted {
		return fmt.Errorf("the second client was not admitted: exit=%d stderr=%q",
			driver.compiled.outcome.exitCode, driver.compiled.outcome.stderr)
	}

	return nil
}
