package support

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/wahidyankf/hippo/internal/bootstrap"
	"github.com/wahidyankf/hippo/tests/support/runtimewiring"

	"github.com/wahidyankf/hippo/internal/adapters/cli"
	"github.com/wahidyankf/hippo/internal/adapters/conformance"
	guard "github.com/wahidyankf/hippo/internal/adapters/runtime"
	"github.com/wahidyankf/hippo/internal/adapters/system"
	evidencedomain "github.com/wahidyankf/hippo/internal/domain/evidence"
	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
	"github.com/wahidyankf/hippo/tests/contract"
)

const reviewReservationMarker = `{"schemaVersion":1,"mode":"reservation"}`

func (driver *Driver) malformedServiceCompatibilityV04() error {
	if err := driver.preparePendingV04(); err != nil {
		return err
	}
	sessions := filepath.Join(driver.evidenceRoot, "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		return err
	}
	driver.configPath = filepath.Join(sessions, strings.Repeat("a", 32)+".json")
	driver.v04State = []byte("{\"schemaVersion\":1,\"pid\":")

	return os.WriteFile(driver.configPath, driver.v04State, 0o600)
}

func (driver *Driver) inspectMalformedServiceCompatibilityV04() error {
	if driver.mode == contract.E2E {
		return driver.requestCompiledCompatibility(boundarySchemaTwo, reservationArguments()...)
	}
	driver.v04Session, driver.v04Error = runtimewiring.AcquireReservation(
		context.Background(), driver.evidenceRoot, "", policy.TaskEphemeral, profileBalanced, "",
		v04Plan(1, 256*policy.MiB), 20, 0,
	)

	return nil
}

func (driver *Driver) requireMalformedServiceCompatibilityV04() error {
	if driver.mode == contract.E2E {
		return driver.requireCompiledRefusalKeeps(status.CodeSupervisionFailed, driver.configPath)
	}
	if driver.v04Session != nil || driver.v04Error == nil ||
		guard.IsCoordinationDeferred(driver.v04Error) || guard.IsCoordinationProtocolMismatch(driver.v04Error) {
		return fmt.Errorf("malformed service compatibility state did not fail closed: session=%+v error=%w", driver.v04Session, driver.v04Error)
	}
	data, err := os.ReadFile(driver.configPath)
	if err != nil || !bytes.Equal(data, driver.v04State) {
		return fmt.Errorf("malformed service compatibility state changed: %q: %w", data, err)
	}

	return requireSupervisionFailedAtBoundary(driver.evidenceRoot, driver.configPath, driver.v04State)
}

func validReviewOwner(tokenValue, class string, sequence uint64, requested, allocated guard.ReservationVector) map[string]any {
	return map[string]any{
		tokenField: tokenValue, pidField: os.Getpid(), classField: class, profileField: profileBalanced,
		requestedField: requested, allocatedField: allocated, sequenceField: sequence, maxActiveOwnersFld: 20,
	}
}

func validReviewWaiter(tokenValue string, sequence uint64, requested guard.ReservationVector) map[string]any {
	return map[string]any{
		tokenField: tokenValue, pidField: os.Getpid(), classField: string(policy.TaskEphemeral), profileField: profileBalanced,
		requestedField: requested, sequenceField: sequence, maxActiveOwnersFld: 20,
	}
}

func corruptReviewLedger(kind string) map[string]any {
	floor := guard.ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB}
	ledger := map[string]any{
		schemaVersionField: 2,
		capacityField:      guard.ReservationVector{CPU: 4, MemoryBytes: policy.GiB},
		nextSequenceField:  uint64(2),
		ownersField:        []any{},
		waitersField:       []any{},
	}
	switch kind {
	case tokenField:
		ledger[ownersField] = []any{validReviewOwner("invalid", string(policy.TaskEphemeral), 1, floor, floor)}
	case classField:
		ledger[ownersField] = []any{validReviewOwner(strings.Repeat("a", 32), "unknown", 1, floor, floor)}
	case sequenceField:
		ledger[waitersField] = []any{
			validReviewWaiter(strings.Repeat("a", 32), 2, floor),
			validReviewWaiter(strings.Repeat("b", 32), 1, floor),
		}
	case "vector":
		negative := guard.ReservationVector{CPU: -1, MemoryBytes: 256 * policy.MiB}
		ledger[ownersField] = []any{validReviewOwner(strings.Repeat("a", 32), string(policy.TaskEphemeral), 1, negative, floor)}
	case "overflow":
		maximum := guard.ReservationVector{CPU: math.MaxInt, MemoryBytes: math.MaxInt64}
		ledger[capacityField] = maximum
		ledger[ownersField] = []any{
			validReviewOwner(strings.Repeat("a", 32), string(policy.TaskEphemeral), 1, maximum, maximum),
			validReviewOwner(strings.Repeat("b", 32), string(policy.TaskService), 2, floor, floor),
		}
	case "total":
		large := guard.ReservationVector{CPU: 3, MemoryBytes: 768 * policy.MiB}
		ledger[ownersField] = []any{
			validReviewOwner(strings.Repeat("a", 32), string(policy.TaskEphemeral), 1, large, large),
			validReviewOwner(strings.Repeat("b", 32), string(policy.TaskService), 2, large, large),
		}
	case "structure":
		expanded := guard.ReservationVector{CPU: 2, MemoryBytes: 512 * policy.MiB}
		owner := validReviewOwner(strings.Repeat("a", 32), string(policy.TaskEphemeral), 1, floor, expanded)
		owner["shedding"] = true
		ledger[ownersField] = []any{owner}
	}

	return ledger
}

func (driver *Driver) prepareCorruptReservationLedgerV04(kind string) error {
	if err := driver.preparePendingV04(); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(driver.evidenceRoot, coordinationModeMarker), []byte(reviewReservationMarker+"\n"), 0o600); err != nil {
		return err
	}
	data, err := json.Marshal(corruptReviewLedger(kind))
	if err != nil {
		return err
	}
	driver.configPath = filepath.Join(driver.evidenceRoot, "reservations.json")
	driver.v04State = append(driver.v04State[:0], data...)
	driver.v04State = append(driver.v04State, '\n')
	driver.corruptionKind = kind

	return os.WriteFile(driver.configPath, driver.v04State, 0o600)
}

func (driver *Driver) inspectCorruptReservationLedgerV04() error {
	// The end-to-end outcome step runs status and admission itself.
	if driver.mode == contract.E2E {
		return nil
	}
	_, driver.v04Error = guard.ReservationStatus(context.Background(), driver.evidenceRoot)

	return nil
}

func (driver *Driver) requireCorruptReservationLedgerV04(kind string) error {
	if driver.mode == contract.E2E {
		return driver.requireCompiledCorruptLedger(kind)
	}
	if driver.corruptionKind != kind {
		return fmt.Errorf("prepared corruption %q, want %q", driver.corruptionKind, kind)
	}
	if driver.v04Error == nil {
		return fmt.Errorf("%s-corrupt reservation ledger was accepted", kind)
	}
	data, err := os.ReadFile(driver.configPath)
	if err != nil || !bytes.Equal(data, driver.v04State) {
		return fmt.Errorf("%s-corrupt reservation ledger changed: %q: %w", kind, data, err)
	}

	return nil
}

func requireV04MaximumWidthAdmission(root string) error {
	maximum := guard.ReservationVector{CPU: math.MaxInt, MemoryBytes: math.MaxInt64}
	ownerPlan := guard.ReservationPlan{Capacity: maximum, Requested: maximum, Allocated: maximum}
	owner, err := runtimewiring.AcquireReservation(
		context.Background(), root, "", policy.TaskService, profileBalanced, "", ownerPlan, 20, 0,
	)
	if err != nil || owner == nil {
		return fmt.Errorf("maximum-width owner: session=%+v error=%w", owner, err)
	}
	defer func() { _ = guard.ReleaseReservation(root, owner) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	minimum := guard.ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB}
	candidate, acquireError := runtimewiring.AcquireReservation(
		context.Background(), root, "", policy.TaskEphemeral, profileBalanced, "",
		guard.ReservationPlan{Capacity: maximum, Requested: minimum, Allocated: minimum}, 20, 0,
	)
	if candidate != nil {
		_ = guard.ReleaseReservation(root, candidate) //nolint:errcheck // Teardown in this step: its result is already decided, and the code under test may have released it.
	}
	if candidate != nil || !errors.Is(acquireError, guard.ErrReservationDeferred) {
		return fmt.Errorf("maximum-width allocation wrapped: session=%+v error=%w", candidate, acquireError)
	}
	totals, statusError := guard.ReservationStatus(context.Background(), root)
	if statusError != nil || totals.Allocated != maximum {
		return fmt.Errorf("maximum-width totals changed: totals=%+v error=%w", totals, statusError)
	}

	return nil
}

func (driver *Driver) mixedOwnerLimitsV04() error { return driver.preparePendingV04() }

func (driver *Driver) requestLooserOwnerLimitV04() error {
	if driver.mode == contract.E2E {
		return driver.requestCompiledLooserOwnerLimit()
	}

	return driver.requestLooserOwnerLimitInProcessV04()
}

func (driver *Driver) requestLooserOwnerLimitInProcessV04() error {
	root := driver.evidenceRoot
	plan := v04Plan(1, 256*policy.MiB)
	owner, err := runtimewiring.AcquireReservation(context.Background(), root, "", policy.TaskService, profileBalanced, "", plan, 20, 0)
	if err != nil || owner == nil {
		driver.v04Error = fmt.Errorf("initial owner admission: %w", err)

		return nil
	}
	strictResult, strictErrors := make(chan *guard.Session, 1), make(chan error, 1)
	go func() {
		strict, strictError := runtimewiring.AcquireReservation(
			context.Background(), root, "", policy.TaskEphemeral, profileBalanced, "", plan, 1, time.Second,
		)
		strictResult <- strict
		strictErrors <- strictError
	}()
	deadline := time.Now().Add(fixtureLivenessWait)
	for {
		totals, statusError := guard.ReservationStatus(context.Background(), root)
		if statusError == nil && totals.WaitingOwners == 1 {
			break
		}
		if time.Now().After(deadline) {
			driver.v04Error = errors.New("strict owner-limit waiter did not enqueue")
			_ = guard.ReleaseReservation(root, owner) //nolint:errcheck // Cleanup on a failure path: the error returned below already decides the result.

			return nil
		}
		time.Sleep(time.Millisecond)
	}
	loose, acquireError := runtimewiring.AcquireReservation(context.Background(), root, "", policy.TaskTransactional, profileBalanced, "", plan, 20, 0)
	if loose != nil {
		_ = guard.ReleaseReservation(root, loose) //nolint:errcheck // Teardown in this step: its result is already decided, and the code under test may have released it.
	}
	if loose != nil || !errors.Is(acquireError, guard.ErrReservationDeferred) {
		driver.v04Error = fmt.Errorf("looser configuration bypassed strict waiter: session=%+v error=%w", loose, acquireError)
	}
	return requestLooserOwnerLimitV04Step1(root, owner, driver, strictResult, strictErrors, plan)
}

// requestLooserOwnerLimitV04Step1 is one step of requestLooserOwnerLimitV04.
func requestLooserOwnerLimitV04Step1(root string, owner *guard.Session, driver *Driver, strictResult chan *guard.Session, strictErrors chan error, plan guard.ReservationPlan) error {
	var loose *guard.Session
	var acquireError error
	if releaseError := releaseContendedReservation(root, owner); releaseError != nil && driver.v04Error == nil {
		driver.v04Error = releaseError
	}
	strict, strictError := <-strictResult, <-strictErrors
	if strictError != nil || strict == nil {
		if driver.v04Error == nil {
			driver.v04Error = fmt.Errorf("strict owner-limit waiter was not admitted: session=%+v error=%w", strict, strictError)
		}

		return nil
	}
	defer func() { _ = guard.ReleaseReservation(root, strict) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	loose, acquireError = runtimewiring.AcquireReservation(context.Background(), root, "", policy.TaskTransactional, profileBalanced, "", plan, 20, 0)
	if loose != nil {
		_ = guard.ReleaseReservation(root, loose) //nolint:errcheck // Teardown in this step: its result is already decided, and the code under test may have released it.
	}
	if loose != nil || !errors.Is(acquireError, guard.ErrReservationDeferred) {
		driver.v04Error = fmt.Errorf("looser configuration bypassed strict live owner: session=%+v error=%w", loose, acquireError)
	}

	return nil
}

func (driver *Driver) requireConservativeOwnerLimitV04() error { return driver.v04Error }

func requireV04ActiveEpochCapacity(root string) error { //nolint:cyclop // The matrix keeps CPU and memory lower-cap owner/waiter epochs symmetrical.
	for _, testCase := range []struct {
		name     string
		capacity guard.ReservationVector
	}{
		{name: "cpu", capacity: guard.ReservationVector{CPU: 2, MemoryBytes: policy.GiB}},
		{name: "memory", capacity: guard.ReservationVector{CPU: 4, MemoryBytes: 384 * policy.MiB}},
	} {
		caseRoot := filepath.Join(root, testCase.name)
		originalCapacity := guard.ReservationVector{CPU: 4, MemoryBytes: policy.GiB}
		ownerVector := guard.ReservationVector{CPU: 3, MemoryBytes: 512 * policy.MiB}
		owner, err := runtimewiring.AcquireReservation(
			context.Background(), caseRoot, "", policy.TaskService, profileBalanced, "",
			guard.ReservationPlan{Capacity: originalCapacity, Requested: ownerVector, Allocated: ownerVector}, 20, 0,
		)
		if err != nil || owner == nil {
			return fmt.Errorf("%s active-epoch owner: session=%+v error=%w", testCase.name, owner, err)
		}
		waiterResult, waiterErrors := make(chan *guard.Session, 1), make(chan error, 1)
		if stepError := requireV04ActiveEpochCapacityStep3(caseRoot, originalCapacity, waiterResult, waiterErrors, owner, testCase); stepError != nil {
			return stepError
		}
		ledgerPath := filepath.Join(caseRoot, "reservations.json")
		before, err := os.ReadFile(ledgerPath)
		if err != nil {
			_ = guard.ReleaseReservation(caseRoot, owner) //nolint:errcheck // Cleanup on a failure path: the error returned below already decides the result.

			return err
		}
		minimum := guard.ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB}
		lower, lowerError := runtimewiring.AcquireReservation(
			context.Background(), caseRoot, "", policy.TaskTransactional, profileBalanced, "",
			guard.ReservationPlan{Capacity: testCase.capacity, Requested: minimum, Allocated: minimum}, 20, 100*time.Millisecond,
		)
		if lower != nil || !errors.Is(lowerError, guard.ErrReservationDeferred) {
			if lower != nil {
				_ = guard.ReleaseReservation(caseRoot, lower) //nolint:errcheck // Teardown in this step: its result is already decided, and the code under test may have released it.
			}
			_ = guard.ReleaseReservation(caseRoot, owner) //nolint:errcheck // Cleanup on a failure path: the error returned below already decides the result.

			return fmt.Errorf("%s lower cap was not deferred: session=%+v error=%w", testCase.name, lower, lowerError)
		}
		after, readError := os.ReadFile(ledgerPath)
		totals, statusError := guard.ReservationStatus(context.Background(), caseRoot)
		if readError != nil || statusError != nil || !bytes.Equal(before, after) || totals.Capacity != originalCapacity || totals.WaitingOwners != 1 {
			//nolint:errorlint // The diagnostic intentionally reports both persisted and decoded active-epoch outcomes.
			return fmt.Errorf("%s lower cap changed active epoch: before=%q after=%q totals=%+v read=%v status=%w", testCase.name, before, after, totals, readError, statusError)
		}
		if err := requireV04ActiveEpochCapacityStep2(caseRoot, owner, waiterResult, waiterErrors, testCase, minimum); err != nil {
			return err
		}
	}

	return nil
}

// requireV04ActiveEpochCapacityStep2 is one step of requireV04ActiveEpochCapacity.
func requireV04ActiveEpochCapacityStep2(caseRoot string, owner *guard.Session, waiterResult chan *guard.Session, waiterErrors chan error, testCase struct {
	name     string
	capacity guard.ReservationVector
}, minimum guard.ReservationVector,
) error {
	var err error
	var lower *guard.Session
	var lowerError error
	var totals guard.ReservationTotals
	var statusError error
	if err = releaseContendedReservation(caseRoot, owner); err != nil {
		return err
	}
	waiter, waiterError := <-waiterResult, <-waiterErrors
	if waiterError != nil || waiter == nil {
		return fmt.Errorf("%s preserved FIFO waiter was not admitted: session=%+v error=%w", testCase.name, waiter, waiterError)
	}
	if err = guard.ReleaseReservation(caseRoot, waiter); err != nil {
		return err
	}
	lower, lowerError = runtimewiring.AcquireReservation(
		context.Background(), caseRoot, "", policy.TaskTransactional, profileBalanced, "",
		guard.ReservationPlan{Capacity: testCase.capacity, Requested: minimum, Allocated: minimum}, 20, 0,
	)
	if lowerError != nil || lower == nil {
		return fmt.Errorf("%s lower cap did not start after idle: session=%+v error=%w", testCase.name, lower, lowerError)
	}
	totals, statusError = guard.ReservationStatus(context.Background(), caseRoot)
	if statusError != nil || totals.Capacity != testCase.capacity {
		_ = guard.ReleaseReservation(caseRoot, lower) //nolint:errcheck // Cleanup on a failure path: the error returned below already decides the result.

		return fmt.Errorf("%s idle epoch capacity=%+v want=%+v error=%w", testCase.name, totals.Capacity, testCase.capacity, statusError)
	}
	if err = guard.ReleaseReservation(caseRoot, lower); err != nil {
		return err
	}

	return nil
}

// requireV04ActiveEpochCapacityStep3 is one step of requireV04ActiveEpochCapacity.
func requireV04ActiveEpochCapacityStep3(caseRoot string, originalCapacity guard.ReservationVector, waiterResult chan *guard.Session, waiterErrors chan error, owner *guard.Session, testCase struct {
	name     string
	capacity guard.ReservationVector
},
) error {
	requireV04ActiveEpochCapacityStep1(caseRoot, originalCapacity, waiterResult, waiterErrors)
	deadline := time.Now().Add(fixtureLivenessWait)
	for {
		totals, statusError := guard.ReservationStatus(context.Background(), caseRoot)
		if statusError == nil && totals.WaitingOwners == 1 {
			break
		}
		if time.Now().After(deadline) {
			_ = guard.ReleaseReservation(caseRoot, owner) //nolint:errcheck // Cleanup on a failure path: the error returned below already decides the result.

			return fmt.Errorf("%s active-epoch waiter did not enqueue", testCase.name)
		}
		time.Sleep(time.Millisecond)
	}

	return nil
}

// requireV04ActiveEpochCapacityStep1 is one step of requireV04ActiveEpochCapacity.
func requireV04ActiveEpochCapacityStep1(caseRoot string, originalCapacity guard.ReservationVector, waiterResult chan *guard.Session, waiterErrors chan error) {
	go func() {
		request := guard.ReservationVector{CPU: 2, MemoryBytes: 512 * policy.MiB}
		waiter, waiterError := runtimewiring.AcquireReservation(
			context.Background(), caseRoot, "", policy.TaskEphemeral, profileBalanced, "",
			guard.ReservationPlan{Capacity: originalCapacity, Requested: request, Allocated: request}, 20, 2*time.Second,
		)
		waiterResult <- waiter
		waiterErrors <- waiterError
	}()
}

func (driver *Driver) remoteSheddingOwnerV04() error { return driver.preparePendingV04() }

func (driver *Driver) exerciseRemoteSheddingV04() error {
	return driver.exerciseOwnerSideSheddingV04(guard.ShedCausePressure)
}

// awaitMarkerFile waits for a child-published mark within a bounded window.
func awaitMarkerFile(path string, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		if _, statError := os.Stat(path); statError == nil {
			return true
		}

		if time.Now().After(deadline) {
			return false
		}

		time.Sleep(time.Millisecond)
	}
}

// awaitMarkerFileContext waits for a child-published mark until the caller's
// deadline, so a fixture feeding a run never outlives it.
func awaitMarkerFileContext(ctx context.Context, path string) bool {
	for {
		if _, statError := os.Stat(path); statError == nil {
			return true
		}

		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Millisecond):
		}
	}
}

// awaitPressureVictim keeps asking until the root gives a definite answer. Selection
// competes with the owning guard's own bounded coordination transactions on that same
// root, so an error here is contention rather than a verdict about the candidate.
func awaitPressureVictim(root string, cause guard.ShedCause, wait time.Duration) (guard.ReservationOwner, error) {
	deadline := time.Now().Add(wait)

	var lastError error

	for {
		candidate, selected, selectError := guard.SelectPressureVictim(root, cause)
		if selectError == nil && selected {
			return candidate, nil
		}

		lastError = selectError

		if time.Now().After(deadline) {
			if lastError != nil {
				return guard.ReservationOwner{}, fmt.Errorf("owner-side shedding candidate was never selectable: %w", lastError)
			}

			return guard.ReservationOwner{}, errors.New("owner-side shedding candidate was not activated")
		}

		time.Sleep(time.Millisecond)
	}
}

// awaitNoCascade needs a definite answer too: a contended read cannot prove that
// nothing cascaded while the first victim remained owned.
func awaitNoCascade(root string, cause guard.ShedCause, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		next, selected, selectError := guard.SelectPressureVictim(root, cause)
		if selectError == nil {
			if selected {
				return fmt.Errorf("additional victim cascaded while first remained owned: %+v", next)
			}

			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("cascade check never reached a definite answer: %w", selectError)
		}

		time.Sleep(time.Millisecond)
	}
}

// awaitVictimRelease observes the release through the same contended root, where a
// deferral is contention rather than proof that the victim stayed owned.
func awaitVictimRelease(root string, victim guard.ReservationOwner, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		observeError := runtimewiring.WaitPressureVictimRelease(root, victim, 10*time.Second)
		if observeError == nil {
			return nil
		}

		if time.Now().After(deadline) {
			return observeError
		}

		time.Sleep(time.Millisecond)
	}
}

func (driver *Driver) exerciseOwnerSideSheddingV04(cause guard.ShedCause) error {
	root := driver.evidenceRoot
	marker := filepath.Join(root, "owner-term")
	ready := filepath.Join(root, "owner-ready")
	settings := v04FastPolicy()
	settings.SampleInterval = 2 * time.Millisecond
	// The grace below is a liveness maximum, not the property under test. This
	// scenario asserts that the owning guard delivers TERM before its bounded KILL,
	// returns the selected exit, and releases the owner. The child proves TERM by
	// running a shell trap, so a grace shorter than the host's scheduling jitter
	// force-stops a correct child before its handler runs and reports a correct
	// guard as broken. A healthy run never spends this maximum.
	settings.TerminationGrace = 5 * time.Second
	type runResult struct {
		code int
		err  error
	}
	result := make(chan runResult, 1)
	base := time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	finished := false
	defer func() {
		cancel()
		if !finished {
			select {
			case <-result:
			case <-time.After(30 * time.Second):
			}
		}
	}()
	go func() {
		code, runError := RunGuard(ctx, guard.RunConfig{
			Command: shellPath, Arguments: []string{"-c", `trap 'printf x > "$OWNER_TERM_MARKER"' TERM; printf ready > "$OWNER_READY_MARKER"; while :; do sleep 0.01; done`},
			TaskClass: policy.TaskEphemeral, Environment: append(os.Environ(), "OWNER_TERM_MARKER="+marker, "OWNER_READY_MARKER="+ready),
			EvidenceRoot: root, DiskPath: ".", Collector: &sequenceCollector{samples: []policy.Sample{
				healthySample(base), healthySample(base.Add(time.Millisecond)), healthySample(base.Add(2 * time.Millisecond)),
			}}, Policy: settings, Resolution: policy.Resolution{
				RequestedProfile: profileBalanced, ResolvedProfile: profileBalanced, Concurrency: 1,
			}, ReservationPolicy: v04ReservationPolicy(), ReservationPlan: v04Plan(1, 256*policy.MiB),
			ChildStdin: bytes.NewBuffer(nil), ChildStdout: &bytes.Buffer{}, ChildStderr: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
		})
		result <- runResult{code: code, err: runError}
	}()
	if !awaitMarkerFile(ready, 10*time.Second) {
		driver.v04Error = errors.New("owner-side shedding child did not install its TERM trap")

		return nil
	}
	victim, selectError := awaitPressureVictim(root, cause, 10*time.Second)
	if selectError != nil {
		driver.v04Error = selectError

		return nil
	}
	exerciseOwnerSideSheddingV04Step2(root, cause, driver, victim)
	run := <-result
	finished = true
	// The ledger records the cause; the caller is told the reason it implies.
	want := cause.Reason()
	if stop, bare := policy.BareStop(run.err); (!bare || run.code != 0 || stop.Reason != want) && driver.v04Error == nil {
		driver.v04Error = fmt.Errorf("owner-side shedding exit=%d want a stop for reason %d error=%w", run.code, want, run.err)
	}
	return exerciseOwnerSideSheddingV04Step1(marker, driver, root)
}

// exerciseOwnerSideSheddingV04Step1 is one step of exerciseOwnerSideSheddingV04.
func exerciseOwnerSideSheddingV04Step1(marker string, driver *Driver, root string) error {
	if _, statError := os.Stat(marker); statError != nil && driver.v04Error == nil {
		driver.v04Error = fmt.Errorf("owning guard did not deliver TERM before bounded KILL: %w", statError)
	}
	totals, statusError := guard.ReservationStatus(context.Background(), root)
	if (statusError != nil || totals.ActiveOwners != 0) && driver.v04Error == nil {
		driver.v04Error = fmt.Errorf("owner was not reaped and released: totals=%+v error=%w", totals, statusError)
	}

	return nil
}

// exerciseOwnerSideSheddingV04Step2 is one step of exerciseOwnerSideSheddingV04.
func exerciseOwnerSideSheddingV04Step2(root string, cause guard.ShedCause, driver *Driver, victim guard.ReservationOwner) {
	if cascadeError := awaitNoCascade(root, cause, 10*time.Second); cascadeError != nil && driver.v04Error == nil {
		driver.v04Error = cascadeError
	}
	if releaseError := awaitVictimRelease(root, victim, 30*time.Second); releaseError != nil && driver.v04Error == nil {
		driver.v04Error = releaseError
	}
}

func (driver *Driver) requireRemoteSheddingV04() error { return driver.v04Error }

func (driver *Driver) storageSheddingOwnerV04() error { return driver.preparePendingV04() }

func (driver *Driver) exerciseStorageOwnerSheddingV04() error {
	return driver.exerciseOwnerSideSheddingV04(guard.ShedCauseStorage)
}

func (driver *Driver) requireStorageOwnerSheddingV04() error { return driver.v04Error }

func (driver *Driver) replacedRemoteOwnerV04() error { return driver.preparePendingV04() }

func (driver *Driver) exerciseReplacedRemoteOwnerV04() error {
	root := driver.evidenceRoot
	session, err := runtimewiring.AcquireReservation(
		context.Background(), root, "", policy.TaskEphemeral, profileBalanced, "",
		v04Plan(1, 256*policy.MiB), 20, 0,
	)
	if err != nil {
		driver.v04Error = err

		return nil
	}
	command := exec.CommandContext(context.Background(), shellPath, "-c", `while :; do sleep 1; done`)
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err = command.Start(); err != nil {
		_ = guard.ReleaseReservation(root, session) //nolint:errcheck // Cleanup on a failure path: the error returned below already decides the result.
		driver.v04Error = err

		return nil
	}
	cleanup := func() { _ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL) } //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
	defer cleanup()
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	if err = guard.ActivateReservation(root, session, command.Process.Pid); err != nil {
		_ = guard.ReleaseReservation(root, session) //nolint:errcheck // Cleanup on a failure path: the error returned below already decides the result.
		driver.v04Error = err

		return nil
	}
	victim, selected, selectError := guard.SelectPressureVictim(root, guard.ShedCausePressure)
	if selectError != nil || !selected {
		_ = guard.ReleaseReservation(root, session) //nolint:errcheck // Cleanup on a failure path: the error returned below already decides the result.
		driver.v04Error = fmt.Errorf("select replaceable victim: selected=%v error=%w", selected, selectError)

		return nil
	}
	if err = guard.ReleaseReservation(root, session); err != nil {
		driver.v04Error = err

		return nil
	}
	completeError := runtimewiring.WaitPressureVictimRelease(root, victim, 20*time.Millisecond)
	select {
	case waitError := <-exited:
		driver.v04Error = fmt.Errorf("unowned process group was signaled after identity replacement: %w", waitError)
	case <-time.After(40 * time.Millisecond):
		if completeError != nil {
			driver.v04Error = fmt.Errorf("identity disappearance did not end observation: %w", completeError)
		}
		cleanup()
		<-exited //nolint:errcheck // This waits for the goroutine to finish; the value it reports is not what this test asserts.
	}

	return nil
}

func (driver *Driver) requireReplacedRemoteOwnerV04() error { return driver.v04Error }

func (driver *Driver) unresponsiveRemoteOwnerV04() error { return driver.preparePendingV04() }

func (driver *Driver) exerciseUnresponsiveRemoteOwnerV04() error {
	root := driver.evidenceRoot
	session, err := runtimewiring.AcquireReservation(
		context.Background(), root, "", policy.TaskEphemeral, profileBalanced, "",
		v04Plan(1, 256*policy.MiB), 20, 0,
	)
	if err != nil {
		driver.v04Error = err

		return nil
	}
	defer func() { _ = guard.ReleaseReservation(root, session) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	command := exec.CommandContext(context.Background(), shellPath, "-c", `while :; do sleep 1; done`)
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err = command.Start(); err != nil {
		driver.v04Error = err

		return nil
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	defer func() {
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL) //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
		select {
		case <-exited: //nolint:errcheck // This waits for the goroutine to finish; the value it reports is not what this test asserts.
		case <-time.After(fixtureLivenessWait):
		}
	}()
	return exerciseUnresponsiveRemoteOwnerV04Step1(root, session, command, driver, exited)
}

// exerciseUnresponsiveRemoteOwnerV04Step1 is one step of exerciseUnresponsiveRemoteOwnerV04.
func exerciseUnresponsiveRemoteOwnerV04Step1(root string, session *guard.Session, command *exec.Cmd, driver *Driver, exited chan error) error {
	var err error
	if err = guard.ActivateReservation(root, session, command.Process.Pid); err != nil {
		driver.v04Error = err

		return nil //nolint:nilerr // Step drivers record the production error for the subsequent Then assertion.
	}
	victim, selected, selectionError := guard.SelectPressureVictim(root, guard.ShedCausePressure)
	if selectionError != nil || !selected {
		driver.v04Error = fmt.Errorf("select unresponsive remote owner: selected=%v error=%w", selected, selectionError)

		return nil
	}
	waitError := runtimewiring.WaitPressureVictimRelease(root, victim, 20*time.Millisecond)
	select {
	case childError := <-exited:
		driver.v04Error = fmt.Errorf("remote selector signaled another owner's child: %w", childError)
	case <-time.After(40 * time.Millisecond):
		if waitError == nil {
			driver.v04Error = errors.New("unresponsive owner did not produce a bounded observation error")
		}
		if next, nextSelected, nextError := guard.SelectPressureVictim(root, guard.ShedCausePressure); nextError != nil || nextSelected {
			driver.v04Error = fmt.Errorf("unresponsive shedding owner did not remain global barrier: victim=%+v selected=%v error=%w", next, nextSelected, nextError)
		}
	}

	return nil
}

func (driver *Driver) requireUnresponsiveRemoteOwnerV04() error { return driver.v04Error }

func reviewManifestBinary() (string, string, error) {
	binary, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		return "", "", err
	}
	digest := sha256.Sum256(data)

	return binary, hex.EncodeToString(digest[:]), nil
}

func (driver *Driver) aliasedConsumerManifestV04() error {
	if err := driver.preparePendingV04(); err != nil {
		return err
	}
	target := filepath.Join(driver.evidenceRoot, "target")
	alias := filepath.Join(driver.evidenceRoot, "alias")
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	if err := os.Symlink(target, alias); err != nil {
		return err
	}
	binary, checksum, err := reviewManifestBinary()
	if err != nil {
		return err
	}
	manifest := conformance.Manifest{
		SchemaVersion: 1, HIPPOBinary: binary, HIPPOSHA256: checksum,
		SharedRoot: filepath.Join(driver.evidenceRoot, "shared"),
	}
	for index, path := range []string{target, alias, filepath.Join(driver.evidenceRoot, "third"), filepath.Join(driver.evidenceRoot, "fourth")} {
		if err = os.MkdirAll(path, 0o700); err != nil {
			return err
		}
		manifest.Consumers = append(manifest.Consumers, conformance.Consumer{
			Name: fmt.Sprintf("consumer-%d", index+1), Path: path,
			Gates: []conformance.Command{{Arguments: []string{trueCommandName}}},
		})
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	driver.configPath = filepath.Join(driver.evidenceRoot, "alias-manifest.json")
	driver.v04State = []byte(target)

	return os.WriteFile(driver.configPath, data, 0o600)
}

func (driver *Driver) validateAliasedConsumerManifestV04() error {
	driver.v04Error = RunConformance(context.Background(), driver.configPath, &bytes.Buffer{})

	return nil
}

func (driver *Driver) requireAliasedConsumerRejectedV04() error {
	if driver.v04Error == nil || !strings.Contains(driver.v04Error.Error(), "unique") {
		return fmt.Errorf("canonical checkout alias was not rejected as a duplicate: %w", driver.v04Error)
	}
	if strings.Contains(driver.v04Error.Error(), string(driver.v04State)) {
		return fmt.Errorf("canonical checkout alias error exposed a path: %w", driver.v04Error)
	}

	return nil
}

func initializeReviewCheckout(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	if err := initializeFixtureCheckout(path); err != nil {
		return fmt.Errorf("create review checkout: %w", err)
	}

	return nil
}

func (driver *Driver) failingConformancePhasesV04() error { return driver.preparePendingV04() }

func reviewFailureManifest(caseRoot, binary, checksum, phase string) (conformance.Manifest, error) {
	manifest := conformance.Manifest{
		SchemaVersion: 1, HIPPOBinary: binary, HIPPOSHA256: checksum, SharedRoot: filepath.Join(caseRoot, "shared"),
	}
	for index := range 4 {
		path := filepath.Join(caseRoot, fmt.Sprintf("consumer-%d", index+1))
		if err := initializeReviewCheckout(path); err != nil {
			return conformance.Manifest{}, err
		}
		manifest.Consumers = append(manifest.Consumers, conformance.Consumer{
			Name: fmt.Sprintf("consumer-%d", index+1), Path: path,
			Gates: []conformance.Command{{Arguments: []string{trueCommandName}}},
		})
	}
	mutation := filepath.Join(manifest.Consumers[3].Path, "mutation")
	failure := conformance.Command{
		Arguments: []string{shellPath, "-c", `printf changed > "$1"; exit 1`, conformanceLabel, mutation},
	}
	switch phase {
	case "bootstrap":
		manifest.Consumers[0].Bootstrap = []conformance.Command{failure}
	case "coordination":
		manifest.CoordinationChecks = []conformance.Check{{Consumer: manifest.Consumers[0].Name, Command: failure}}
	case "gate":
		manifest.Consumers[0].Gates = []conformance.Command{failure}
	}

	return manifest, nil
}

func (driver *Driver) exerciseFailingConformancePhasesV04() error {
	binary, checksum, err := reviewManifestBinary()
	if err != nil {
		driver.v04Error = err

		return nil //nolint:nilerr // Step drivers record the production error for the subsequent Then assertion.
	}
	for _, phase := range []string{"bootstrap", "coordination", "gate"} {
		caseRoot := filepath.Join(driver.evidenceRoot, phase+"-case")
		manifest, manifestError := reviewFailureManifest(caseRoot, binary, checksum, phase)
		if manifestError != nil {
			driver.v04Error = manifestError

			return nil //nolint:nilerr // Step drivers record the production error for the subsequent Then assertion.
		}
		data, marshalError := json.Marshal(manifest)
		if marshalError != nil {
			driver.v04Error = marshalError

			return nil //nolint:nilerr // Step drivers record the production error for the subsequent Then assertion.
		}
		path := filepath.Join(caseRoot, "manifest.json")
		if writeError := os.WriteFile(path, data, 0o600); writeError != nil {
			driver.v04Error = writeError

			return nil //nolint:nilerr // Step drivers record the production error for the subsequent Then assertion.
		}
		runError := RunConformance(context.Background(), path, &bytes.Buffer{})
		if runError == nil || !strings.Contains(runError.Error(), phase) || !strings.Contains(runError.Error(), "checkout changed") {
			driver.v04Error = fmt.Errorf("%s failure did not reconcile every pre-snapshotted checkout: %w", phase, runError)

			return nil
		}
	}

	return nil
}

func (driver *Driver) requireFailingConformanceReconciledV04() error { return driver.v04Error }

func (driver *Driver) corruptStatusCoordinationV04() error {
	if err := driver.preparePendingV04(); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(driver.evidenceRoot, coordinationModeMarker), []byte(reviewReservationMarker+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(driver.evidenceRoot, "reservations.json"), []byte("corrupt-ledger\n"), 0o600); err != nil {
		return err
	}
	driver.configPath = filepath.Join(driver.evidenceRoot, "hippo.json")

	return os.WriteFile(driver.configPath, []byte(`{"schemaVersion":2}`), 0o600)
}

func (driver *Driver) requestCorruptCoordinationStatusV04() error {
	if driver.mode == e2eMode {
		command := exec.CommandContext(context.Background(), driver.binary, statusCommandName, jsonFlag, configFlag, driver.configPath, diskPathFlag, ".")
		command.Env = append(os.Environ(), "HIPPO_ROOT="+driver.evidenceRoot)
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		command.Stdout, command.Stderr = stdout, stderr
		err := command.Run()
		driver.output, driver.errorOutput = stdout.String(), stderr.String()
		if err != nil {
			driver.exitCode = 1
			if exitError, ok := errors.AsType[*exec.ExitError](err); ok {
				driver.exitCode = exitError.ExitCode()
			}
		}

		return nil
	}
	base := time.Unix(0, 0)
	collector := &sequenceCollector{samples: []policy.Sample{healthySample(base), healthySample(base.Add(time.Second))}}
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	code, err := bootstrap.WithDefaults(system.Production, cli.Application{
		Stdout: stdout, Stderr: stderr, Collector: collector, Sleep: func(time.Duration) {},
		Environment: []string{"HIPPO_ROOT=" + driver.evidenceRoot},
	}).Run(context.Background(), []string{statusCommandName, jsonFlag, configFlag, driver.configPath, diskPathFlag, "."})
	driver.exitCode, driver.output, driver.errorOutput = code, stdout.String(), stderr.String()
	driver.v04Error = err

	return nil
}

func (driver *Driver) requireCorruptCoordinationStatusV04() error {
	if driver.exitCode == 0 || driver.v04Error == nil && driver.mode != e2eMode ||
		strings.Contains(driver.output, `"coordination"`) || !strings.Contains(driver.errorOutput, "coordination status") {
		return fmt.Errorf("corrupt coordination became status success/zero totals: exit=%d stdout=%q stderr=%q error=%w", driver.exitCode, driver.output, driver.errorOutput, driver.v04Error)
	}

	return nil
}

// peakReviewCollector admits the second owner on the first host sample taken
// after the child has launched, and only then lets the child finish. The child
// outlives the admission because it waits for the released mark, never because
// a fixed lifetime is long enough: a runner slow to reach its first supervision
// sample would otherwise see the child exit before any second owner existed.
type peakReviewCollector struct {
	root     string
	started  string
	released string
	second   *guard.Session
	acquire  error
}

func (collector *peakReviewCollector) Collect(ctx context.Context, previous policy.CPUState, _ string) (policy.Reading, error) {
	if err := ctx.Err(); err != nil {
		return policy.Reading{}, err
	}
	if _, launched := os.Stat(collector.started); launched == nil && collector.second == nil && collector.acquire == nil {
		collector.second, collector.acquire = runtimewiring.AcquireReservation(
			ctx, collector.root, "", policy.TaskService, profileBalanced, "", v04Plan(1, 256*policy.MiB), 20, 0,
		)
		if collector.acquire == nil {
			collector.acquire = os.WriteFile(collector.released, []byte("released"), 0o600)
		}
	}

	return policy.Reading{CPUState: previous, Sample: healthySample(time.Now())}, collector.acquire
}

// peakOwnerChildScript publishes its launch, then lives until the second owner is admitted.
const peakOwnerChildScript = `printf started > "$PEAK_CHILD_STARTED"; while [ ! -e "$PEAK_CHILD_RELEASED" ]; do sleep 0.01; done`

func (driver *Driver) risingOwnerCountV04() error { return driver.preparePendingV04() }

func (driver *Driver) sampleLifetimeOwnerPeakV04() error {
	if driver.mode == contract.E2E {
		return driver.sampleCompiledOwnerPeak()
	}

	return driver.sampleLifetimeOwnerPeakInProcessV04()
}

func (driver *Driver) sampleLifetimeOwnerPeakInProcessV04() error {
	collector := &peakReviewCollector{
		root: driver.evidenceRoot, started: filepath.Join(driver.evidenceRoot, "peak-child-started"),
		released: filepath.Join(driver.evidenceRoot, "peak-child-released"),
	}
	policySettings := v04FastPolicy()
	policySettings.SampleInterval = 2 * time.Millisecond
	policySettings.AdmissionWindow = evidenceDecidesAdmission
	exitCode, runError := RunGuard(context.Background(), guard.RunConfig{
		Command: shellPath, Arguments: []string{"-c", peakOwnerChildScript}, TaskClass: policy.TaskEphemeral,
		Environment:  append(os.Environ(), "PEAK_CHILD_STARTED="+collector.started, "PEAK_CHILD_RELEASED="+collector.released),
		EvidenceRoot: driver.evidenceRoot, Collector: collector, Policy: policySettings,
		Resolution:        policy.Resolution{RequestedProfile: profileBalanced, ResolvedProfile: profileBalanced, Concurrency: 1},
		ReservationPolicy: v04ReservationPolicy(), ReservationPlan: v04Plan(1, 256*policy.MiB),
		ChildStdin: bytes.NewBuffer(nil), ChildStdout: &bytes.Buffer{}, ChildStderr: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
	})
	if collector.second != nil {
		defer func() { _ = guard.ReleaseReservation(driver.evidenceRoot, collector.second) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	}
	if runError != nil || exitCode != 0 {
		driver.v04Error = fmt.Errorf("peak-owner guarded run: exit=%d error=%w", exitCode, runError)

		return nil
	}
	entries, err := os.ReadDir(driver.evidenceRoot)
	if err != nil {
		driver.v04Error = err

		return nil
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".summary.json") {
			continue
		}
		data, readError := os.ReadFile(filepath.Join(driver.evidenceRoot, entry.Name()))
		if readError != nil {
			driver.v04Error = readError

			return nil
		}
		var summary evidencedomain.RunSummary
		if decodeError := json.Unmarshal(data, &summary); decodeError != nil {
			driver.v04Error = decodeError

			return nil
		}
		if summary.PeakOwnerCount != 2 {
			driver.v04Error = fmt.Errorf("lifetime peak owners=%d, want 2", summary.PeakOwnerCount)
		}

		return nil
	}
	driver.v04Error = errors.New("development summary was not written")

	return nil
}

func (driver *Driver) requireLifetimeOwnerPeakV04() error { return driver.v04Error }
