package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/application"
	"github.com/wahidyankf/hippo/internal/domain/coordination"
)

type admissionState struct {
	engine            *Engine
	system            system.System
	config            application.RunConfig
	minimum, maximum  coordination.ReservationVector
	value             string
	identity          *os.File
	queued            bool
	started, deadline time.Time
	cleanupWait       time.Duration
	closed            bool
	advisories        *application.DisplayAdvisories
}

func (engine *Engine) rememberSession(session *Session) *application.Lease {
	if session == nil {
		return nil
	}
	engine.leases[session.Token] = session
	return &application.Lease{Token: session.Token, Inherited: session.Inherited, Allocation: session.Allocation, Requested: session.Requested, WaitDuration: session.WaitDuration}
}

// BeginAdmission prepares one identity; each Attempt preserves one serialized transaction.
func (engine *Engine) BeginAdmission(ctx context.Context, config application.RunConfig) (application.Admission, error) {
	if err := ctx.Err(); err != nil {
		return application.Admission{}, fmt.Errorf("%w", err)
	}
	wait := config.Policy.LeaseWait
	if wait < 0 {
		return application.Admission{}, map[bool]error{true: errReservationWaitMustBeNonnegative, false: errLeaseWaitMustBeNonnegative}[config.ReservationPolicy.Enabled]
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	config.Label = application.ResolveDisplayLabel(config.Command, config.Label)
	state := &admissionState{
		engine: engine, system: system.Production, config: config, cleanupWait: coordinationLifecycleWait,
	}
	if config.AdmissionCleanupWait != 0 {
		state.cleanupWait = config.AdmissionCleanupWait
	}
	if !config.ReservationPolicy.Enabled {
		if err := os.MkdirAll(config.EvidenceRoot, system.OwnerAll); err != nil {
			return application.Admission{}, fmt.Errorf("%w", err)
		}
		return application.Admission{Attempt: state.attemptExclusive, Receipt: state.receipt, Close: state.close}, nil
	}

	return state.beginReservation(ctx, wait)
}

// beginReservation prepares a reservation admission: the request's bounds, its evidence root, and either the
// session it inherited or a new identity whose bounded wait starts now.
func (state *admissionState) beginReservation(ctx context.Context, wait time.Duration) (application.Admission, error) {
	config := state.config
	minimum, maximum, err := coordination.PlanBounds(config.ReservationPlan)
	if err != nil {
		return application.Admission{}, err
	}
	state.minimum, state.maximum = minimum, maximum
	if err = os.MkdirAll(config.EvidenceRoot, system.OwnerAll); err != nil {
		return application.Admission{}, fmt.Errorf("%w", err)
	}
	inheritedToken := environmentValue(config.Environment, "HIPPO_SESSION")
	if inheritedToken != "" {
		session, inheritError := state.inheritedAdmission(ctx, inheritedToken, wait)
		if inheritError != nil {
			return application.Admission{}, inheritError
		}
		if session != nil {
			return application.Admission{Admitted: state.engine.rememberSession(session), Close: func() {}}, nil
		}
	}
	state.value, err = token(state.system)
	if err != nil {
		return application.Admission{}, err
	}
	state.started = config.Now()
	state.deadline = state.started.Add(wait)
	return application.Admission{Attempt: state.attemptReservation, Receipt: state.receipt, Close: state.close}, nil
}

func (state *admissionState) inheritedAdmission(ctx context.Context, inheritedToken string, wait time.Duration) (*Session, error) {
	lock, lockError := acquireCoordinationLock(state.system, ctx, state.config.EvidenceRoot, wait)
	if lockError != nil {
		return nil, lockError
	}
	ledger, readError := readReservationLedger(state.system, state.config.EvidenceRoot)
	if readError == nil {
		readError = reconcileReservationLedger(state.system, state.config.EvidenceRoot, &ledger)
	}
	session, inheritError := inheritedReservation(state.system, state.config.EvidenceRoot, inheritedToken, ledger)
	var registeredSession *Session
	if readError == nil && inheritError == nil && session != nil {
		inheritError = application.RegisterDisplay(
			application.DisplayRegistration{RunID: session.Token, Label: state.config.Label, Kind: application.DisplayReservationRegistration, Ownership: application.DisplayOwnershipInherited},
			displayRegistrationEffects(state.config.EvidenceRoot, func() error { registeredSession = session; return nil }), state.displayAdvisories(),
		)
	}
	if err := errors.Join(readError, inheritError, releaseCoordinationLock(state.system, lock)); err != nil {
		return nil, err
	}
	return registeredSession, nil
}

func (state *admissionState) attemptExclusive(ctx context.Context, remaining time.Duration, _ time.Time) (application.AdmissionResult, error) {
	defer state.reportDisplayAdvisories()
	config := state.config
	lock, err := acquireCoordinationLock(state.system, ctx, config.EvidenceRoot, remaining)
	if err != nil {
		return application.AdmissionResult{}, err
	}
	housekeepDisplayLocked(state.system, config.EvidenceRoot, config.Now())
	session, deferred, acquireError := acquireSessionLocked(config.EvidenceRoot, environmentValue(config.Environment, "HIPPO_SESSION"), config.TaskClass, config.Label, state)
	if err = errors.Join(acquireError, releaseCoordinationLock(state.system, lock)); err != nil {
		return application.AdmissionResult{}, err
	}
	if !deferred {
		return application.AdmissionResult{Lease: state.engine.rememberSession(session)}, nil
	}
	return application.AdmissionResult{Waiting: true}, nil
}

func (state *admissionState) attemptReservation(ctx context.Context, remaining time.Duration, current time.Time) (application.AdmissionResult, error) {
	defer state.reportDisplayAdvisories()
	attempt := &reservationAttempt{state: state, current: current, identity: state.identity, queued: state.queued}
	defer func() { state.identity, state.queued = attempt.identity, attempt.queued }()
	if err := attempt.lockLedger(ctx, remaining); err != nil {
		return application.AdmissionResult{}, err
	}

	return attempt.admitOrWait()
}

// reservationAttempt is one serialized admission attempt: it holds the coordination lock and the ledger read
// under it. The identity and queue place it ends with become the admission's own when it returns.
type reservationAttempt struct {
	state    *admissionState
	current  time.Time
	lock     *os.File
	ledger   reservationLedger
	identity *os.File
	queued   bool
}

// releaseAfter releases the coordination lock on a failure path and returns the failure.
func (attempt *reservationAttempt) releaseAfter(err error) error {
	_ = releaseCoordinationLock(attempt.state.system, attempt.lock) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

	return err
}

// lockLedger takes the coordination lock, then reads and reconciles the ledger and opens the attempt's identity
// under it.
func (attempt *reservationAttempt) lockLedger(ctx context.Context, remaining time.Duration) error {
	state := attempt.state
	root := state.config.EvidenceRoot
	coordinationLock, lockError := acquireCoordinationLock(state.system, ctx, root, remaining)
	if lockError != nil {
		return neverStartedAtCoordinationLock(
			state.system, root, state.value, state.config.ReservationMetadata, state.config.TaskClass, attempt.current, lockError,
		)
	}
	attempt.lock = coordinationLock
	if lockError = ensureReservationCoordination(state.system, root); lockError != nil {
		return attempt.releaseAfter(lockError)
	}
	ledger, readError := readReservationLedger(state.system, root)
	if readError != nil {
		return attempt.releaseAfter(readError)
	}
	if reconcileError := reconcileReservationLedger(state.system, root, &ledger); reconcileError != nil {
		return attempt.releaseAfter(reconcileError)
	}
	attempt.ledger = ledger
	housekeepDisplayLocked(state.system, root, attempt.current)
	if attempt.identity == nil {
		attempt.identity, lockError = openReservationIdentity(state.system, root, state.value)
		if lockError != nil {
			return attempt.releaseAfter(lockError)
		}
	}

	return nil
}

// admitOrWait admits the request at the head of the queue when the pool fits it, else records its queue place, and
// releases the coordination lock.
func (attempt *reservationAttempt) admitOrWait() (application.AdmissionResult, error) {
	state := attempt.state
	if !coordination.UpdateCapacity(&attempt.ledger, state.config.ReservationPlan.Capacity) {
		return application.AdmissionResult{}, attempt.releaseAfter(ErrReservationDeferred)
	}
	if !coordination.FitsLedgerCapacity(attempt.ledger, state.minimum) {
		// Live owners keep the shared pool at its smaller size, so this request waits
		// without a queue place. The bounded wait still ends in a never-started receipt
		// and a capacity deferral, and the ledger is never written with an unfitting waiter.
		_ = releaseCoordinationLock(state.system, attempt.lock) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return application.AdmissionResult{Waiting: true, Status: coordination.ReservationWaitStatus{RunID: state.value, Remaining: max(state.deadline.Sub(attempt.current), 0)}}, nil
	}
	if err := attempt.writeWaiterMetadata(); err != nil {
		return application.AdmissionResult{}, err
	}
	allocation, admitted, err := attempt.registerAndAdmit()
	if err != nil {
		return application.AdmissionResult{}, err
	}
	if admitted {
		return attempt.admittedResult(allocation), nil
	}

	return attempt.waitingResult(), nil
}

// writeWaiterMetadata records a new waiter's metadata before it first joins the queue.
func (attempt *reservationAttempt) writeWaiterMetadata() error {
	state := attempt.state
	metadata := state.config.ReservationMetadata
	if attempt.queued || metadata.Source == "" {
		return nil
	}
	if err := writeReservationMetadata(
		state.system, state.config.EvidenceRoot, state.value, metadata, state.minimum, state.maximum, state.started, state.deadline,
	); err != nil {
		return attempt.releaseAfter(err)
	}

	return nil
}

// registerAndAdmit registers the waiter's display, queues it if it is not queued yet, admits the queue head when
// it fits, and writes the ledger, then releases the coordination lock.
func (attempt *reservationAttempt) registerAndAdmit() (coordination.ReservationVector, bool, error) {
	state := attempt.state
	config := state.config
	root := config.EvidenceRoot
	value, minimum, maximum := state.value, state.minimum, state.maximum
	maxActiveOwners := coordination.NormalizedOwnerLimit(config.ReservationPolicy.MaxActiveOwners)
	// reservationIdentityMetadata fails only on a missing identity, an invalid
	// descriptor, or a non-digit device number. The identity was opened
	// successfully and Fstat reports kernel-assigned non-negative
	// numbers, so none of those is possible here; the error is discarded, not
	// exempted.
	identityDevice, identityInode, _ := reservationIdentityMetadata(attempt.identity) //nolint:errcheck // The identity was just opened and Fstat reports non-negative numbers, so this cannot fail.
	var allocation coordination.ReservationVector
	admitted := false
	writeError := application.RegisterDisplay(
		application.DisplayRegistration{RunID: value, Label: config.Label, Kind: application.DisplayWaiterRegistration, Ownership: application.DisplayOwnershipOwned, Registered: attempt.queued},
		displayRegistrationEffects(root, func() error {
			if !attempt.queued {
				if enqueueError := coordination.Enqueue(&attempt.ledger, coordination.Waiter{Token: value, PID: os.Getpid(), Class: config.TaskClass, Profile: config.Resolution.ResolvedProfile, Requested: minimum, ConfigHash: config.ConfigHash, MaxOwners: maxActiveOwners, IdentityDevice: identityDevice, IdentityInode: identityInode}); enqueueError != nil {
					return enqueueError
				}
				attempt.queued = true
			}
			// The ledger was validated at read and only shrinks before this head
			// admission (reconciliation removes, Enqueue adds waiters, never
			// owners), so the owner sum stays within capacity and cannot
			// overflow; the error is discarded, not exempted.
			allocation, admitted, _ = coordination.AdmitHead(&attempt.ledger, value, minimum, maximum, maxActiveOwners) //nolint:errcheck // The validated ledger keeps the owner sum within capacity, so the checked addition cannot overflow.
			return writeReservationLedger(root, attempt.ledger)
		}), state.displayAdvisories(),
	)
	releaseError := releaseCoordinationLock(state.system, attempt.lock)
	if err := errors.Join(writeError, releaseError); err != nil {
		return coordination.ReservationVector{}, false, err
	}

	return allocation, admitted, nil
}

// admittedResult hands the admitted session to the engine; the identity now belongs to the session.
func (attempt *reservationAttempt) admittedResult(allocation coordination.ReservationVector) application.AdmissionResult {
	state := attempt.state
	attempt.queued = false
	session := &Session{
		Token: state.value, Allocation: allocation, Requested: state.minimum,
		WaitDuration: attempt.current.Sub(state.started), identityLock: attempt.identity,
		advisories: state.advisories,
	}
	attempt.identity = nil

	return application.AdmissionResult{Lease: state.engine.rememberSession(session)}
}

// waitingResult reports the waiter's place in the queue and the time left in its bounded wait.
func (attempt *reservationAttempt) waitingResult() application.AdmissionResult {
	state := attempt.state
	position := 0
	for index, waiter := range attempt.ledger.Waiters {
		if waiter.Token == state.value {
			position = index + 1
			break
		}
	}

	return application.AdmissionResult{Waiting: true, Status: coordination.ReservationWaitStatus{RunID: state.value, Position: position, Remaining: max(state.deadline.Sub(attempt.current), 0)}}
}

func (state *admissionState) receipt(reason string, now time.Time) error {
	if !state.config.ReservationPolicy.Enabled {
		return nil
	}
	return writeSafetyReceipt(
		state.system, state.config.EvidenceRoot, state.value, "never-started", reason,
		state.config.ReservationMetadata, state.config.TaskClass, now,
	)
}

func (state *admissionState) close() {
	defer state.reportDisplayAdvisories()
	if state.closed {
		return
	}
	state.closed = true
	if state.queued {
		cleanupError := removeReservationWaiterWithAdvisories(
			state.system, state.config.EvidenceRoot, state.value, state.cleanupWait, state.advisories,
		)
		if cleanupError != nil && state.identity != nil {
			retainReservationWaiterUntilCleanup(state.system, state.config.EvidenceRoot, state.value, state.identity)
			state.identity = nil
		}
	}
	if state.identity != nil {
		if !state.queued {
			retireUnregisteredDisplay(
				state.system, state.config.EvidenceRoot, state.value, state.cleanupWait, state.advisories,
			)
		}
		_ = state.system.Files.Flock(state.identity, unix.LOCK_UN)            //nolint:errcheck // Releasing the identity is best effort: the lock ends with the descriptor and leftovers are reconciled later.
		_ = state.identity.Close()                                            //nolint:errcheck // Releasing the identity is best effort: the lock ends with the descriptor and leftovers are reconciled later.
		_ = removeReservationIdentity(state.config.EvidenceRoot, state.value) //nolint:errcheck // Releasing the identity is best effort: the lock ends with the descriptor and leftovers are reconciled later.
		state.identity = nil
	}
}

// TakeSession transfers a positively acquired runtime identity to an outer owner.
func (engine *Engine) TakeSession(lease *application.Lease) *Session {
	if lease == nil {
		return nil
	}
	session := engine.leases[lease.Token]
	delete(engine.leases, lease.Token)
	return session
}
