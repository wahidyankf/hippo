package application

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wahidyankf/hippo/internal/domain/coordination"
	evidencedomain "github.com/wahidyankf/hippo/internal/domain/evidence"
	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
)

const (
	// victimReleasePoll is how often a run checks whether the victim it selected has released its reservation.
	victimReleasePoll = 10 * time.Millisecond
	// trendWindowMarginSamples are the two samples that bracket the trend window.
	trendWindowMarginSamples = 2
	// victimObservationRounds is how many sample intervals and termination graces a victim gets to stop.
	victimObservationRounds = 2
)

// EnvironmentValue resolves name against the duplicate-key semantics the child
// actually observes: os/exec dedupes Cmd.Env keeping the last occurrence, and
// WithEnvironment produces that same layout by stripping prior matches before
// appending. Reading the first match instead would let an ambient value shadow a
// caller's explicit override — append(os.Environ(), "K=v") is the ordinary way to
// set one variable — and the guard would then admit against a value the child
// never sees.
func EnvironmentValue(environment []string, name string) string {
	prefix := name + "="
	value := ""
	for _, entry := range environment {
		if len(entry) >= len(prefix) && entry[:len(prefix)] == prefix {
			value = entry[len(prefix):]
		}
	}

	return value
}

// WithEnvironment replaces all values of a named environment entry.
func WithEnvironment(environment []string, name, value string) []string {
	result := make([]string, 0, len(environment)+1)
	prefix := name + "="
	for _, entry := range environment {
		if len(entry) < len(prefix) || entry[:len(prefix)] != prefix {
			result = append(result, entry)
		}
	}

	return append(result, prefix+value)
}

// WithEnvironmentIfMissing preserves an existing entry or sets its default.
func WithEnvironmentIfMissing(environment []string, name, value string) []string {
	if EnvironmentValue(environment, name) != "" {
		return environment
	}

	return WithEnvironment(environment, name, value)
}

func isASCIILetter(character byte) bool {
	return character >= 'A' && character <= 'Z' || character >= 'a' && character <= 'z'
}

func validEnvironmentName(name string) bool {
	if name == "" || name[0] != '_' && !isASCIILetter(name[0]) {
		return false
	}

	for index := 1; index < len(name); index++ {
		character := name[index]
		if character != '_' && !isASCIILetter(character) && (character < '0' || character > '9') {
			return false
		}
	}

	return true
}

func reservedConcurrencyEnvironment(name string) bool {
	return strings.HasPrefix(name, "HIPPO_")
}

// NormalizeConcurrencyEnvironment validates and deduplicates caller-selected concurrency names.
func NormalizeConcurrencyEnvironment(names []string) ([]string, error) {
	seen := map[string]bool{}
	result := make([]string, 0, len(names))

	for _, name := range names {
		// Both are the caller naming something hippo cannot accept, which is a
		// usage mistake and not a request that a different host could admit.
		if !validEnvironmentName(name) {
			return nil, status.Fail(status.CodeArgsInvalid,
				"concurrency environment name %q is not a POSIX identifier", name)
		}
		if reservedConcurrencyEnvironment(name) {
			return nil, status.Fail(status.CodeArgsInvalid, "concurrency environment name %q is reserved", name)
		}
		if !seen[name] {
			result = append(result, name)
			seen[name] = true
		}
	}

	return result, nil
}

// ResolvedEnvironment applies fixed profile concurrency to the child environment.
func ResolvedEnvironment(environment []string, resolution policy.Resolution, forceConcurrency bool, names []string) []string {
	if resolution.ResolvedProfile == "" || resolution.Concurrency <= 0 {
		return environment
	}

	concurrency := strconv.Itoa(resolution.Concurrency)
	environment = WithEnvironment(environment, "HIPPO_PROFILE", string(resolution.ResolvedProfile))
	environment = WithEnvironment(environment, "HIPPO_CONCURRENCY", concurrency)
	for _, name := range names {
		if forceConcurrency {
			environment = WithEnvironment(environment, name, concurrency)
		} else {
			environment = WithEnvironmentIfMissing(environment, name, concurrency)
		}
	}

	return environment
}

// ReservationEnvironment exports a fixed allocation and safely clamps mapped worker variables.
func ReservationEnvironment(
	environment []string,
	resolution policy.Resolution,
	allocation coordination.ReservationVector,
	names []string,
) ([]string, error) {
	if allocation.CPU < coordination.MinimumReservationCPU || allocation.MemoryBytes < coordination.MinimumReservationMemoryBytes {
		return nil, errReservationAllocationIsBelowThe
	}

	concurrency := strconv.Itoa(allocation.CPU)
	environment = WithEnvironment(environment, "HIPPO_PROFILE", string(resolution.ResolvedProfile))
	environment = WithEnvironment(environment, "HIPPO_CONCURRENCY", concurrency)
	environment = WithEnvironment(environment, "HIPPO_RESERVED_MEMORY_BYTES", strconv.FormatInt(allocation.MemoryBytes, 10))
	for _, name := range names {
		value := EnvironmentValue(environment, name)
		if value == "" {
			environment = WithEnvironment(environment, name, concurrency)

			continue
		}
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("concurrency environment %q %w", name, errMustBeAPositiveInteger)
		}
		if parsed > allocation.CPU {
			environment = WithEnvironment(environment, name, concurrency)
		}
	}

	return environment, nil
}

// lostAfterLaunch keeps a failure after the child started the supervision
// failure it is. The reasons for an unreadable host or a refused evidence
// write say that nothing was started, and here something was.
func lostAfterLaunch(err error) error {
	if failure, classified := errors.AsType[status.Failure](err); classified {
		return launchLossError{message: failure.Message}
	}

	return err
}

// launchLossError keeps a classified failure's message and drops its status code, because the child had already started.
type launchLossError struct{ message string }

func (loss launchLossError) Error() string { return loss.message }

// FinalOutcome is the outcome a run's lifetime summary records. A run whose
// lifetime ended with no outcome decided is a supervision failure, never a
// deferral: the deferral was once the default every unlabelled path fell into,
// and a summary that said capacity-deferred about a run that was not deferred is
// what 41bda15 and 529b506 had to repair.
func FinalOutcome(outcome evidencedomain.Outcome) (evidencedomain.Outcome, error) {
	if outcome != evidencedomain.OutcomeUnset {
		return outcome, nil
	}

	return evidencedomain.OutcomeSupervisionFailed, status.Fail(
		status.CodeSupervisionFailed, "the run ended without deciding its outcome; its summary records %s",
		evidencedomain.OutcomeSupervisionFailed,
	)
}

// PromoteRelease decides what the caller sees once the ownership release has
// failed. A run that already failed keeps its own failure, and so does a stop
// that carries an error, as the (74, stopError) it replaces did. A run that said
// nothing beyond its reason reports the failure with exit status 1, except that a
// storage or capacity deferral keeps its reason beside the failure, as it kept
// its exit status: nothing started, so retrying after the cleanup is still right.
// A pressure shed, a replan, and a protocol mismatch do not; the failure is the
// news.
func PromoteRelease(exitCode int, returnError, releaseError error) (int, error) {
	if !policy.CarriesNoError(returnError) || releaseError == nil {
		return exitCode, returnError
	}
	if stop, bare := policy.BareStop(returnError); bare &&
		(stop.Reason == policy.ReasonStorageBlocked || stop.Reason == policy.ReasonCapacityDeferred) {
		return exitCode, policy.Stopped(stop.Reason, releaseError)
	}

	return 1, releaseError
}

// PromoteFinalize decides what the caller sees once the lifetime summary has
// been finalized. A run that already failed keeps its own failure, and so does a
// run whose summary was written. A stop with no error of its own counts as no
// failure of the run's own. Otherwise the summary's failure becomes the run's,
// with exit status 1; before anything launched, a write the evidence root
// refused is named as one.
//
// This is how the supervision failure finalOutcome returns for a run that ended
// with its outcome unset reaches the caller: it is the finalize error here, so
// the command-line boundary reports hippo.supervision.failed and exit 125.
func (services RunServices) PromoteFinalize(exitCode int, returnError, finalizeError error, launched bool) (int, error) {
	if !policy.CarriesNoError(returnError) || finalizeError == nil {
		return exitCode, returnError
	}
	if !launched {
		return 1, services.refusedEvidenceWrite("recording the lifetime summary", finalizeError)
	}

	return 1, finalizeError
}

// noteDeferralf reports why admission was deferred. The run returns after this
// notice; callers use the recorded receipt to decide whether a later retry is
// safe instead of blindly replaying a 124 naming hippo.limit.capacity-deferred.
func (config RunConfig) noteDeferralf(format string, arguments ...any) {
	_, _ = fmt.Fprintf(config.Stderr, format, arguments...) //nolint:errcheck // A diagnostic on stderr has nowhere to report its own write failure.
}

// childUsage is the waited child's CPU and launch-to-reap wall time, as the
// lifetime summary records them. The zero value is unmeasured.
type childUsage struct {
	cpu, wall time.Duration
	measured  bool
}

// usageOf translates a child completion and its wall time into the usage the
// summary records.
func usageOf(completion ChildCompletion, wall time.Duration) childUsage {
	return childUsage{cpu: completion.CPU, wall: wall, measured: completion.CPUMeasured}
}

func childStatus(config RunConfig, completion ChildCompletion) int {
	if config.ObserveChildStatus != nil {
		config.ObserveChildStatus(completion.ExitCode)
	}
	return completion.ExitCode
}

func (services RunServices) refusedEvidenceWrite(action string, err error) error {
	if err == nil || !services.Evidence.WriteRefused(err) {
		return err
	}
	return status.Fail(status.CodeEvidenceUnwritable, "%s: %v", action, err)
}

func (services RunServices) resolveActivationFailure(config RunConfig, runID string, activationError error, stop func() (ChildCompletion, error)) (int, error) {
	_, stopError := stop()
	reason := "coordination-activation-failure"
	if errors.Is(activationError, coordination.ErrCoordinationDeferred) {
		reason = "coordination-contention"
	}
	receiptError := services.Coordination.Receipt(config.EvidenceRoot, runID, "started-activation-failure", reason, config.ReservationMetadata, config.TaskClass, config.Now())
	failure := status.Fail(status.CodeSupervisionFailed, "task failed after launch: %v", errors.Join(activationError, stopError, receiptError))
	return failure.Status(), failure
}

// WaitVictimRelease observes a selected remote owner until retirement or deadline.
func (services RunServices) WaitVictimRelease(parent context.Context, root string, victim coordination.ReservationOwner, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), max(timeout, time.Millisecond))
	defer cancel()
	for {
		present, err := services.Coordination.VictimPresent(ctx, root, victim)
		if err != nil || !present {
			return err
		}
		if err = services.Clock.Wait(ctx, victimReleasePoll, nil); err != nil {
			return errSelectedReservationVictimRemainedOwned
		}
	}
}

// runPhase is what one phase of a run reports: either the run goes on to its next phase, or it ends with the exit
// status and error the caller sees.
type runPhase struct {
	exitCode int
	err      error
	ended    bool
}

// endRun is a phase result that ends the run with exitCode and err.
func endRun(exitCode int, err error) runPhase {
	return runPhase{exitCode: exitCode, err: err, ended: true}
}

// goOn is the phase result that lets the run continue.
func goOn() runPhase {
	return runPhase{exitCode: 0, err: nil, ended: false}
}

// Run admits, supervises, and records one child process without touching unrelated processes.
func (services RunServices) Run(ctx context.Context, config RunConfig) (exitCode int, returnError error) { //nolint:nonamedreturns // The deferred release and finalize promotions rewrite the result on the way out, which needs named results.
	config, phase := services.prepareRun(ctx, config)
	if phase.ended {
		return phase.exitCode, phase.err
	}
	// joinCoordination returns a session exactly when the run goes on.
	session, phase := services.joinCoordination(ctx, &config)
	if session == nil {
		return phase.exitCode, phase.err
	}
	run := &guardedRun{services: services, config: config, session: session, ownershipRetired: true}
	defer func() { exitCode, returnError = run.retireOwnership(exitCode, returnError) }()

	if config.LeasePort != 0 {
		if phase := run.acquirePortLease(); phase.ended {
			return phase.exitCode, phase.err
		}
		defer func() { exitCode, returnError = run.retirePortLease(exitCode, returnError) }()
	}

	if session.Inherited {
		return run.superviseInherited(ctx)
	}

	if phase := run.openEvidence(ctx); phase.ended {
		return phase.exitCode, phase.err
	}
	defer func() {
		exitCode, returnError = services.PromoteFinalize(exitCode, returnError, run.finalize(ctx), run.launched)
	}()

	if phase := run.admit(ctx); phase.ended {
		return phase.exitCode, phase.err
	}
	if phase := run.launch(ctx); phase.ended {
		return phase.exitCode, phase.err
	}

	return run.supervise(ctx)
}

// prepareRun validates the request and fills in every default the run depends on, before anything is acquired.
func (services RunServices) prepareRun(ctx context.Context, config RunConfig) (RunConfig, runPhase) {
	config, phase := services.validateRunRequest(ctx, config)
	if phase.ended {
		return config, phase
	}

	config = services.Workload.Normalize(config)
	if config.Now == nil {
		config.Now = services.Clock.Now
	}

	concurrencyEnvironment, concurrencyError := NormalizeConcurrencyEnvironment(config.ConcurrencyEnvironment)
	if concurrencyError != nil {
		if config.ReservationPolicy.Enabled {
			return config, endRun(0, policy.Stopped(policy.ReasonReplanRequired, concurrencyError))
		}

		return config, endRun(1, concurrencyError)
	}
	config.ConcurrencyEnvironment = concurrencyEnvironment
	if !config.ReservationPolicy.Enabled {
		config.Environment = ResolvedEnvironment(config.Environment, config.Resolution, false, config.ConcurrencyEnvironment)
	}
	config.DiskPath = runDiskPath(config)

	if err := services.Evidence.Cleanup(config.EvidenceRoot, config.Now()); err != nil {
		return config, endRun(1, services.refusedEvidenceWrite("preparing the evidence root", err))
	}

	return config, goOn()
}

// validateRunRequest refuses a request no host could run, and gives an unset task class and policy their defaults.
func (services RunServices) validateRunRequest(ctx context.Context, config RunConfig) (RunConfig, runPhase) {
	if err := ctx.Err(); err != nil {
		return config, endRun(1, fmt.Errorf("%w", err))
	}
	if config.Command == "" {
		return config, endRun(1, errGuardedCommandIsEmpty)
	}
	if failure := services.Workload.ValidateCommand(config.Command); failure != nil {
		return config, endRun(failure.Status(), *failure)
	}
	if config.TaskClass == "" {
		config.TaskClass = policy.TaskEphemeral
	}
	if !runnableTaskClass(config.TaskClass) {
		return config, endRun(1, errClassMustBeEphemeralService)
	}

	if config.Policy.SampleInterval == 0 {
		config.Policy = policy.DefaultPolicy()
	}
	if !validPolicyDurations(config.Policy) {
		return config, endRun(1, errResourcePolicyDurationsAreInvalid)
	}

	if config.Collector == nil {
		return config, endRun(1, errHostCollectorIsRequired)
	}

	return config, goOn()
}

// runnableTaskClass reports whether class is one of the classes a run supervises.
func runnableTaskClass(class policy.TaskClass) bool {
	return class == policy.TaskEphemeral || class == policy.TaskService || class == policy.TaskTransactional
}

// validPolicyDurations reports whether every duration the run waits on is usable.
func validPolicyDurations(resourcePolicy policy.Policy) bool {
	return resourcePolicy.SampleInterval > 0 && resourcePolicy.TerminationGrace >= 0 &&
		resourcePolicy.AdmissionWindow >= 0 && resourcePolicy.LeaseWait >= 0
}

// runDiskPath is the path whose storage the run samples: the one asked for, else the working directory, else here.
func runDiskPath(config RunConfig) string {
	if config.DiskPath != "" {
		return config.DiskPath
	}
	if config.WorkingDirectory != "" {
		return config.WorkingDirectory
	}

	return "."
}

// joinCoordination acquires the run's place in shared coordination and, for a reservation, exports its allocation
// into config.
func (services RunServices) joinCoordination(ctx context.Context, config *RunConfig) (*Lease, runPhase) {
	session, err := services.acquire(ctx, *config)
	if err != nil {
		return nil, services.acquireFailure(*config, err)
	}
	if session == nil {
		if config.ReservationPolicy.Enabled {
			config.noteDeferralf("HIPPO deferred task: reservation capacity remained exhausted through the bounded wait.\n")
		} else {
			config.noteDeferralf(
				"HIPPO deferred task: %s; it must exit before this work is admitted.\n",
				services.Coordination.DescribeHeavy(config.EvidenceRoot),
			)
		}

		return nil, endRun(0, policy.Stopped(policy.ReasonCapacityDeferred, nil))
	}
	if !config.ReservationPolicy.Enabled {
		return session, goOn()
	}

	config.Environment, err = ReservationEnvironment(
		config.Environment,
		config.Resolution,
		session.Allocation,
		config.ConcurrencyEnvironment,
	)
	if err != nil {
		_ = services.Coordination.Release(*config, session) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return nil, endRun(0, policy.Stopped(policy.ReasonReplanRequired, err))
	}
	config.Resolution.Concurrency = session.Allocation.CPU

	return session, goOn()
}

// acquireFailure is how a run that could not join shared coordination ends.
func (services RunServices) acquireFailure(config RunConfig, err error) runPhase {
	switch {
	case errors.Is(err, coordination.ErrReservationReplan):
		return endRun(0, policy.Stopped(policy.ReasonReplanRequired, nil))
	case errors.Is(err, coordination.ErrCoordinationProtocolMismatch):
		config.noteDeferralf("HIPPO protocol mismatch: %s.\n", err)

		return endRun(0, policy.Stopped(policy.ReasonProtocolMismatch, nil))
	case errors.Is(err, coordination.ErrReservationDeferred):
		config.noteDeferralf("HIPPO deferred task: reservation capacity remained exhausted through the bounded wait.\n")

		return endRun(0, policy.Stopped(policy.ReasonCapacityDeferred, nil))
	case errors.Is(err, coordination.ErrCoordinationDeferred):
		config.noteDeferralf("HIPPO deferred task: %s.\n", err)

		return endRun(0, policy.Stopped(policy.ReasonCapacityDeferred, nil))
	default:
		// Coordination state lives in the evidence root, and nothing has
		// started yet, so a refused lock, ledger, identity, or session write
		// is that root refusing a write.
		return endRun(1, services.refusedEvidenceWrite("joining shared coordination", err))
	}
}

// guardedRun is the state one admitted run carries from joining coordination to its last deferred cleanup.
type guardedRun struct {
	services RunServices
	config   RunConfig
	session  *Lease

	portLease *PortLease
	// ownershipRetired is false while a launched child may still hold the run's ownership.
	ownershipRetired bool

	writer RunSink
	// No outcome is decided yet: every way out of this lifetime names its own,
	// and finalOutcome refuses to record one that never did.
	outcome evidencedomain.Outcome
	// The child's usage is captured by whichever path reaps it, so every
	// outcome records it. A run that never launched stays unmeasured.
	child               childUsage
	launched, finalized bool

	previous   policy.CPUState
	samples    []policy.Sample
	lifetime   *Workload
	launchedAt time.Time

	warningSince *time.Time
	swapNotice   swapAllowanceNotice
}

// retireOwnership releases the run's coordination place, or abandons it while a child may still hold it, and
// decides what the caller sees once that is done.
func (run *guardedRun) retireOwnership(exitCode int, returnError error) (int, error) {
	if !run.ownershipRetired {
		if abandonError := run.services.Coordination.Abandon(run.session); policy.CarriesNoError(returnError) && abandonError != nil {
			returnError = abandonError
		}

		return exitCode, returnError
	}
	releaseError := run.services.Coordination.Release(run.config, run.session)
	// A peer holding the shared lock at cleanup time already left a
	// reconcilable owner mark, so the caller's completed work must not be
	// reported as a failure.
	if errors.Is(releaseError, coordination.ErrCoordinationCleanupDeferred) && policy.CarriesNoError(returnError) {
		_, _ = fmt.Fprintf(run.config.Stderr, "HIPPO deferred coordination cleanup: %s.\n", releaseError) //nolint:errcheck // A diagnostic on stderr has nowhere to report its own write failure.

		return exitCode, returnError
	}

	return PromoteRelease(exitCode, returnError, releaseError)
}

// acquirePortLease takes the port lease the run asked for.
func (run *guardedRun) acquirePortLease() runPhase {
	portLease, err := run.services.AcquirePort(run.config)
	run.portLease = portLease
	if errors.Is(err, coordination.ErrCoordinationDeferred) {
		run.config.noteDeferralf("HIPPO deferred task: %s.\n", err)

		return endRun(0, policy.Stopped(policy.ReasonCapacityDeferred, nil))
	}
	if err != nil && run.services.Evidence.WriteRefused(err) {
		// Nothing has started, and the lease root is not the state root,
		// so a refused lease write has its own reason.
		return endRun(1, status.Fail(status.CodeLeaseUnwritable, "acquiring the port lease: %v", err))
	}
	if err != nil {
		return endRun(1, err)
	}

	return goOn()
}

// retirePortLease releases the port lease, or abandons it while a child may still hold it.
func (run *guardedRun) retirePortLease(exitCode int, returnError error) (int, error) {
	if !run.ownershipRetired {
		if abandonError := run.services.Ports.AbandonPort(run.portLease); policy.CarriesNoError(returnError) && abandonError != nil {
			returnError = abandonError
		}

		return exitCode, returnError
	}
	if releaseError := run.services.Ports.ReleasePort(run.config, run.portLease); policy.CarriesNoError(returnError) && releaseError != nil {
		return 1, releaseError
	}

	return exitCode, returnError
}

// superviseInherited runs a child under a session it inherited, which records no evidence of its own.
func (run *guardedRun) superviseInherited(ctx context.Context) (int, error) {
	lifetime, launchError := run.services.Workload.Start(ctx, run.config, run.session, run.portLease)
	if launchError != nil {
		if lifetime != nil {
			run.ownershipRetired = false
		}

		return 1, launchError
	}
	run.ownershipRetired = false
	select {
	case completion := <-lifetime.Done:
		run.ownershipRetired = true

		return childStatus(run.config, completion), nil
	case <-ctx.Done():
		completion, stopError := run.services.Workload.Stop(run.config, lifetime)
		run.ownershipRetired = !errors.Is(stopError, ErrChildRetirementUnconfirmed)
		if stopError != nil {
			return 1, stopError
		}

		return childStatus(run.config, completion), nil
	}
}

// openEvidence opens the run's evidence stream and records what it was admitted under.
func (run *guardedRun) openEvidence(ctx context.Context) runPhase {
	writer, err := run.services.Evidence.Open(run.config)
	if err != nil {
		return endRun(1, run.services.refusedEvidenceWrite("opening the evidence stream", err))
	}
	run.writer = writer

	writer.SetIdentity(run.config.ReservationMetadata)
	writer.SetContext(run.config.Resolution, run.config.ConfigHash)
	if !run.config.ReservationPolicy.Enabled {
		return goOn()
	}
	totals, statusError := run.services.Coordination.Snapshot(ctx, run.config.EvidenceRoot, "reservation")
	// A peer holding the shared lock here is contention, and no child has
	// started yet. The caller receives exit 124 naming
	// hippo.limit.capacity-deferred with a never-started receipt.
	if errors.Is(statusError, coordination.ErrCoordinationDeferred) {
		run.config.noteDeferralf("HIPPO deferred task: %s.\n", statusError)

		return endRun(0, policy.Stopped(policy.ReasonCapacityDeferred, nil))
	}
	if statusError != nil {
		return endRun(1, statusError)
	}
	writer.SetReservationContext(run.session, totals.ActiveOwners, evidencedomain.BudgetOutcomeAdmitted)

	return goOn()
}

// finalize records the run's lifetime summary once, whichever way the run ended.
func (run *guardedRun) finalize(ctx context.Context) error {
	if run.finalized {
		return nil
	}
	run.finalized = true
	if run.config.ReservationPolicy.Enabled {
		peakOwners, peakError := run.services.Coordination.OwnerPeak(context.WithoutCancel(ctx), run.config.EvidenceRoot, run.session)
		// The owner peak is evidence metadata: a contended shared root costs
		// the summary one observation, never the completed run its outcome.
		if peakError != nil && !errors.Is(peakError, coordination.ErrCoordinationDeferred) {
			return peakError
		}
		if peakError == nil {
			run.writer.ObserveReservationOwners(peakOwners)
		}
	}
	recorded, outcomeError := FinalOutcome(run.outcome)
	run.writer.SetChildUsage(run.child.cpu, run.child.wall, run.child.measured)
	finalizeError := run.writer.Finalize(run.config.TaskClass, recorded, 0)
	cleanupError := run.services.Evidence.Cleanup(run.config.EvidenceRoot, run.config.Now())

	return errors.Join(outcomeError, finalizeError, cleanupError)
}

// cancelledBeforeLaunch ends a run whose caller cancelled while the host was
// still being sampled. That cancels work that never started, exactly as one
// that cancels a queued waiter does, and leaves the same receipt so it may
// requeue once.
func (run *guardedRun) cancelledBeforeLaunch(cause error) runPhase {
	run.outcome = evidencedomain.OutcomeAdmissionCancelled
	// The receipt's reason is the outcome's own word, so the two records agree.
	receiptError := run.services.Coordination.Receipt(
		run.config.EvidenceRoot, run.writer.RunID, "never-started", run.outcome.String(),
		run.config.ReservationMetadata, run.config.TaskClass, run.config.Now(),
	)
	if receiptError != nil {
		run.outcome = evidencedomain.OutcomeAdmissionFailed
	}

	return endRun(1, errors.Join(cause, run.services.refusedEvidenceWrite("writing the never-started receipt", receiptError)))
}

// deferAtTheDeadline ends a run whose admission window closed before the host
// was safe: the work never started, and the receipt says so for a caller
// deciding whether to retry.
func (run *guardedRun) deferAtTheDeadline() runPhase {
	run.outcome = evidencedomain.OutcomeCapacityDeferred
	run.config.noteDeferralf("HIPPO deferred task: safe admission was not reached.\n")
	if receiptError := run.services.Coordination.Receipt(
		run.config.EvidenceRoot, run.writer.RunID, "never-started", "host-admission",
		run.config.ReservationMetadata, run.config.TaskClass, run.config.Now(),
	); receiptError != nil {
		run.outcome = evidencedomain.OutcomeAdmissionFailed

		return endRun(1, run.services.refusedEvidenceWrite("writing the never-started receipt", receiptError))
	}

	return endRun(0, policy.Stopped(policy.ReasonCapacityDeferred, nil))
}

// admit samples the host until it is safe to launch the child, or until the run ends without launching it.
func (run *guardedRun) admit(ctx context.Context) runPhase {
	deadline := run.config.Now().Add(run.config.Policy.AdmissionWindow)
	run.samples = []policy.Sample{}
	for {
		phase, admitted := run.admissionRound(ctx, deadline)
		if phase.ended || admitted {
			return phase
		}
		if err := run.services.Clock.Wait(ctx, run.config.Policy.SampleInterval, run.config.Sleep); err != nil {
			return run.cancelledBeforeLaunch(err)
		}
	}
}

// admissionRound takes one host sample and acts on the admission path it decides.
func (run *guardedRun) admissionRound(ctx context.Context, deadline time.Time) (runPhase, bool) {
	if err := ctx.Err(); err != nil {
		return run.cancelledBeforeLaunch(err), false
	}

	reading, collectError := run.config.Collector.Collect(ctx, run.previous, run.config.DiskPath)
	if collectError != nil {
		if ctx.Err() != nil {
			return run.cancelledBeforeLaunch(ctx.Err()), false
		}
		run.outcome = evidencedomain.OutcomeAdmissionFailed

		return endRun(1, collectError), false
	}

	run.previous = reading.CPUState
	run.samples = append(run.samples, reading.Sample)
	if appendError := run.writer.Append(reading.Sample); appendError != nil {
		run.outcome = evidencedomain.OutcomeAdmissionFailed

		return endRun(1, run.services.refusedEvidenceWrite("recording a host sample", appendError)), false
	}

	path, decisionError := policy.DecideAdmission(policy.AdmissionInput{
		Resolution: run.config.Resolution, TaskClass: run.config.TaskClass, Samples: run.samples,
		Policy: run.config.Policy, Window: policy.WindowSampling,
	})
	// A refused decision is a fault whatever path came beside its error, and no path at
	// all is a fault too: refuse both here, before any path is acted on.
	if decisionError != nil || path == policy.AdmissionUnset {
		run.outcome = evidencedomain.OutcomeAdmissionFailed

		return endRun(1, status.Fail(status.CodeSupervisionFailed, "the admission decision was refused: %v", decisionError)), false
	}

	return run.followAdmissionPath(path, deadline)
}

// followAdmissionPath acts on one admission decision. It reports whether the child may launch now; a run that
// neither ends nor launches samples again.
func (run *guardedRun) followAdmissionPath(path policy.AdmissionPath, deadline time.Time) (runPhase, bool) {
	switch path {
	case policy.AdmissionCleanup:
		return run.blockOnStorage(), false
	case policy.AdmissionReplan:
		run.outcome = evidencedomain.OutcomeAdmissionFailed

		return endRun(0, policy.Stopped(policy.ReasonReplanRequired, nil)), false
	case policy.AdmissionNormal:
		return goOn(), true
	case policy.AdmissionDegraded:
		run.admitDegraded()

		return goOn(), true
	case policy.AdmissionWait:
		if !run.config.Now().Before(deadline) {
			return run.deferAtTheDeadline(), false
		}
	case policy.AdmissionUnset:
		// Refused before this switch, with the error DecideAdmission returns beside it.
	}

	return goOn(), false
}

// blockOnStorage ends a run whose host needs storage cleanup before it may admit anything.
func (run *guardedRun) blockOnStorage() runPhase {
	run.outcome = evidencedomain.OutcomeStorageBlocked
	// A resolution already at cleanup decided its own path before any sample was
	// read, so its reason, not the assessment of a host that may be healthy, is why.
	cause := policy.ResourceAssessment(run.samples, run.config.Policy).Reason
	if run.config.Resolution.Decision == policy.DecisionCleanup {
		cause = run.config.Resolution.Reason.String()
	}
	_, _ = fmt.Fprintf(run.config.Stderr, "HIPPO blocked task: %s; storage inspection or cleanup is required.\n", cause) //nolint:errcheck // A diagnostic on stderr has nowhere to report its own write failure.

	return endRun(0, policy.Stopped(policy.ReasonStorageBlocked, nil))
}

// admitDegraded admits the child under stable warning pressure, with a fixed concurrency of 1 unless a
// reservation already fixed it.
func (run *guardedRun) admitDegraded() {
	if !run.config.ReservationPolicy.Enabled {
		run.config.Resolution.Concurrency = 1
		run.config.Environment = ResolvedEnvironment(run.config.Environment, run.config.Resolution, true, run.config.ConcurrencyEnvironment)
	}
	run.writer.SetContext(run.config.Resolution, run.config.ConfigHash)
	_, _ = fmt.Fprintln(run.config.Stderr, "HIPPO admitting ephemeral child under stable macOS warning pressure with concurrency 1.") //nolint:errcheck // A diagnostic on stderr has nowhere to report its own write failure.
}

// launch starts the admitted child and, for a reservation, activates its ownership.
func (run *guardedRun) launch(ctx context.Context) runPhase {
	lifetime, launchError := run.services.Workload.Start(ctx, run.config, run.session, run.portLease)
	if launchError != nil {
		run.outcome = evidencedomain.OutcomeAdmissionFailed
		if lifetime != nil {
			run.ownershipRetired = false
		}

		return endRun(1, launchError)
	}
	run.launched = true
	run.ownershipRetired = false
	run.launchedAt = run.config.Now()
	run.lifetime = lifetime
	if !run.config.ReservationPolicy.Enabled {
		return goOn()
	}
	if activationError := run.services.Workload.Activate(run.config, run.session, lifetime); activationError != nil {
		run.outcome = evidencedomain.OutcomeTaskFailed

		return endRun(run.services.resolveActivationFailure(run.config, run.writer.RunID, activationError, run.stopLifetime))
	}

	return goOn()
}

// stopLifetime stops the launched child and records its usage.
func (run *guardedRun) stopLifetime() (ChildCompletion, error) {
	completion, stopError := run.services.Workload.Stop(run.config, run.lifetime)
	run.ownershipRetired = !errors.Is(stopError, ErrChildRetirementUnconfirmed)
	run.child = usageOf(completion, run.config.Now().Sub(run.launchedAt))

	return completion, stopError
}

// supervise watches the launched child until it exits, the caller cancels, or a host sample ends the run.
func (run *guardedRun) supervise(ctx context.Context) (int, error) {
	ticker := run.services.Clock.Ticker(run.config.Policy.SampleInterval)
	defer ticker.Stop()

	for {
		select {
		case completion := <-run.lifetime.Done:
			return run.childExited(completion)
		case <-ctx.Done():
			return run.stopForCancellation()
		case <-ticker.Ticks:
			if phase := run.observe(ctx); phase.ended {
				return phase.exitCode, phase.err
			}
		}
	}
}

// childExited records a child that exited on its own.
func (run *guardedRun) childExited(completion ChildCompletion) (int, error) {
	run.ownershipRetired = true
	run.child = usageOf(completion, run.config.Now().Sub(run.launchedAt))
	if !completion.Failed {
		run.outcome = evidencedomain.OutcomePassed
	} else {
		run.outcome = evidencedomain.OutcomeTaskFailed
	}

	return childStatus(run.config, completion), nil
}

// stopForCancellation stops the child because the caller cancelled the run.
func (run *guardedRun) stopForCancellation() (int, error) {
	completion, stopError := run.stopLifetime()
	run.outcome = evidencedomain.OutcomeTaskFailed
	if stopError != nil {
		return 1, stopError
	}

	return childStatus(run.config, completion), nil
}

// stopAfter stops the child because err ended its supervision, and reports both failures.
func (run *guardedRun) stopAfter(err error) runPhase {
	_, stopError := run.stopLifetime()

	return endRun(1, errors.Join(err, stopError))
}

// failSupervision records that supervision itself failed with err, and stops the child.
func (run *guardedRun) failSupervision(err error) runPhase {
	run.outcome = evidencedomain.OutcomeSupervisionFailed

	return run.stopAfter(err)
}

// observe takes one supervision sample and sheds the child when the host or its owner requires it.
func (run *guardedRun) observe(ctx context.Context) runPhase {
	if run.config.ReservationPolicy.Enabled {
		if phase := run.shedIfMarked(); phase.ended {
			return phase
		}
	}
	reading, collectError := run.config.Collector.Collect(ctx, run.previous, run.config.DiskPath)
	if collectError != nil {
		return run.collectFailed(ctx, collectError)
	}
	run.recordSupervisionSample(reading)
	if appendError := run.writer.Append(reading.Sample); appendError != nil {
		return run.failSupervision(appendError)
	}
	if run.config.ReservationPolicy.Enabled {
		if phase := run.observeOwnerPeak(ctx); phase.ended {
			return phase
		}
	}

	assessment := policy.ResourceAssessment(run.samples, run.config.Policy)
	run.swapNotice.observe(run.config.Stderr, assessment)
	run.trackWarning(assessment)

	if run.config.TaskClass == policy.TaskTransactional && !run.config.ReservationPolicy.Enabled {
		return goOn()
	}
	if !run.pressureExceeded(assessment) {
		return goOn()
	}

	return run.shedUnderPressure(ctx, reading.Sample, assessment)
}

// shedIfMarked stops the child when an owning guard has marked it for shedding. Owner-side marked shedding stays
// ahead of fresh pressure collection.
func (run *guardedRun) shedIfMarked() runPhase {
	selected, selectedCause, selectionError := run.services.Coordination.SheddingSelection(run.config.EvidenceRoot, run.session)
	// A contended shared root defers this observation to the next
	// sample instead of costing the caller a healthy child.
	if selectionError != nil && !errors.Is(selectionError, coordination.ErrCoordinationDeferred) {
		return run.failSupervision(selectionError)
	}
	if selectionError != nil || !selected {
		return goOn()
	}
	run.outcome = markedShedOutcome(run.config.TaskClass, selectedCause)
	_, _ = fmt.Fprintln(run.config.Stderr, "HIPPO shedding this selected child from its owning guard.") //nolint:errcheck // A diagnostic on stderr has nowhere to report its own write failure.

	return run.shed(selectedCause)
}

// markedShedOutcome is the outcome of a child its owning guard marked for shedding.
func markedShedOutcome(class policy.TaskClass, cause coordination.ShedCause) evidencedomain.Outcome {
	if cause == coordination.ShedCauseStorage {
		return evidencedomain.OutcomeStorageShed
	}
	if class == policy.TaskTransactional {
		return evidencedomain.OutcomeEmergencySafetyStop
	}

	return evidencedomain.OutcomePressureShed
}

// shed stops the child for cause, leaving a safety-stop receipt when the stop was an emergency.
func (run *guardedRun) shed(cause coordination.ShedCause) runPhase {
	_, stopError := run.stopLifetime()
	if run.outcome == evidencedomain.OutcomeEmergencySafetyStop {
		stopError = errors.Join(stopError, run.services.Coordination.Receipt(
			run.config.EvidenceRoot, run.session.Token, "started-safety-stop", "emergency-pressure",
			run.config.ReservationMetadata, run.config.TaskClass, run.config.Now(),
		))
	}

	return endRun(0, policy.Stopped(cause.Reason(), stopError))
}

// collectFailed ends supervision after a host sample failed: a cancelled caller stops the child as any
// cancellation does, and any other failure is a supervision failure.
func (run *guardedRun) collectFailed(ctx context.Context, collectError error) runPhase {
	if ctx.Err() != nil {
		return endRun(run.stopForCancellation())
	}

	return run.failSupervision(lostAfterLaunch(collectError))
}

// recordSupervisionSample keeps a sample, holding only the samples the trend window needs.
func (run *guardedRun) recordSupervisionSample(reading policy.Reading) {
	run.previous = reading.CPUState
	run.samples = append(run.samples, reading.Sample)
	limit := int(run.config.Policy.TrendWindow/run.config.Policy.SampleInterval) + trendWindowMarginSamples
	if len(run.samples) > limit {
		run.samples = run.samples[len(run.samples)-limit:]
	}
}

// observeOwnerPeak records how many reservation owners share the host.
func (run *guardedRun) observeOwnerPeak(ctx context.Context) runPhase {
	peakOwners, statusError := run.services.Coordination.OwnerPeak(ctx, run.config.EvidenceRoot, run.session)
	// The owner peak is evidence metadata. A contended shared root,
	// or a caller cancelling mid-observation, costs this sample its
	// observation: never the child, and never the caller's exit.
	if statusError != nil && !errors.Is(statusError, coordination.ErrCoordinationDeferred) && ctx.Err() == nil {
		return run.failSupervision(statusError)
	}
	if statusError == nil {
		run.writer.ObserveReservationOwners(peakOwners)
	}

	return goOn()
}

// trackWarning notes when warning pressure began, and forgets it once the host recovers.
func (run *guardedRun) trackWarning(assessment policy.Assessment) {
	// A stable macOS warning never counts toward the grace of a running
	// ephemeral child whose profile may use degraded admission, however
	// that child was admitted: the same warning would admit it now.
	stableWarning := policy.SparesStableWarning(run.config.TaskClass, run.config.Resolution, run.samples, run.config.Policy)
	if assessment.State == policy.StateNormal || stableWarning {
		run.warningSince = nil
	} else if assessment.State == policy.StateWarning && run.warningSince == nil {
		value := run.config.Now()
		run.warningSince = &value
	}
}

// pressureExceeded reports whether the host is critical, or has warned for longer than the child's class allows.
func (run *guardedRun) pressureExceeded(assessment policy.Assessment) bool {
	grace := run.config.Policy.EphemeralWarningGrace
	if run.config.TaskClass == policy.TaskService {
		grace = run.config.Policy.ServiceWarningGrace
	}

	return assessment.State == policy.StateCritical || (run.warningSince != nil && run.config.Now().Sub(*run.warningSince) >= grace)
}

// shedUnderPressure sheds work because the host stayed under pressure: this child directly, or under a
// reservation, the victim an atomic election selects.
func (run *guardedRun) shedUnderPressure(ctx context.Context, sample policy.Sample, assessment policy.Assessment) runPhase {
	shedCause := coordination.ShedCausePressure
	if assessment.StorageBlocked {
		shedCause, run.outcome = coordination.ShedCauseStorage, evidencedomain.OutcomeStorageShed
	} else {
		run.outcome = evidencedomain.OutcomePressureShed
	}

	if !run.config.ReservationPolicy.Enabled {
		_, _ = fmt.Fprintf(run.config.Stderr, "HIPPO shedding %s child after %s.\n", run.config.TaskClass, assessment.Reason) //nolint:errcheck // A diagnostic on stderr has nowhere to report its own write failure.

		return run.shed(shedCause)
	}

	return run.shedElectedVictim(ctx, shedCause, sample, assessment)
}

// shedElectedVictim elects a victim among the reservation owners, then sheds this child if it was elected, or
// waits for an elected peer to release its reservation.
func (run *guardedRun) shedElectedVictim(ctx context.Context, shedCause coordination.ShedCause, sample policy.Sample, assessment policy.Assessment) runPhase {
	emergency := run.emergencyShed(sample, assessment)
	victim, selected, selectionError := run.services.Coordination.SelectVictim(run.config.EvidenceRoot, shedCause, emergency)
	// Pressure persists across samples, so a contended shared
	// root re-elects on the next one rather than shedding work
	// no one has been selected for.
	if errors.Is(selectionError, coordination.ErrCoordinationDeferred) {
		return goOn()
	}
	if selectionError != nil {
		return run.stopAfter(selectionError)
	}
	if !selected {
		return goOn()
	}
	_, _ = fmt.Fprintf(run.config.Stderr, "HIPPO shedding selected %s child after %s.\n", victim.Class, assessment.Reason) //nolint:errcheck // A diagnostic on stderr has nowhere to report its own write failure.
	if victim.Class == policy.TaskTransactional {
		run.outcome = evidencedomain.OutcomeEmergencySafetyStop
		_, _ = fmt.Fprintln(run.config.Stderr, "HIPPO emergency safety stop selected transactional work; it will not retry automatically.") //nolint:errcheck // A diagnostic on stderr has nowhere to report its own write failure.
	}
	if victim.Token != run.session.Token {
		return run.awaitRemoteVictim(ctx, victim)
	}

	return run.shed(shedCause)
}

// emergencyShed reports whether pressure is an emergency: counted memory below the emergency floor, or critical
// pressure that is not a storage block.
func (run *guardedRun) emergencyShed(sample policy.Sample, assessment policy.Assessment) bool {
	if run.config.EmergencyAvailableMemoryBytes <= 0 {
		return false
	}
	// The floor reads counted memory, so swap within its allowance
	// keeps the floor from firing; PSI critical still counts beside it.
	available := policy.CountedAvailableMemory(sample)
	belowFloor := available != nil && *available < run.config.EmergencyAvailableMemoryBytes

	return belowFloor || assessment.State == policy.StateCritical && !assessment.StorageBlocked
}

// awaitRemoteVictim waits for an elected peer to release its reservation. The next pressure decision requires a
// fresh host sample after owned release.
func (run *guardedRun) awaitRemoteVictim(ctx context.Context, victim coordination.ReservationOwner) runPhase {
	observation := victimObservationRounds*run.config.Policy.SampleInterval + victimObservationRounds*run.config.Policy.TerminationGrace
	if remoteError := run.services.WaitVictimRelease(ctx, run.config.EvidenceRoot, victim, observation); remoteError != nil {
		return run.stopAfter(remoteError)
	}

	return goOn()
}
