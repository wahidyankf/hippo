package runtime //nolint:testpackage // Deterministic launcher and lifecycle seams are intentionally exercised inside the production package.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec" //nolint:depguard // Lifetime supervision, descriptor inheritance and process groups only show with real processes.
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/application"
	"github.com/wahidyankf/hippo/internal/domain/coordination"

	"golang.org/x/sys/unix"

	"github.com/wahidyankf/hippo/internal/adapters/evidence"
	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/adapters/system/systemtest"
	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
)

// forcedStopExitCode is the shell convention for a child killed by SIGKILL.
const forcedStopExitCode = 137

// evidenceDecidesAdmission is an admission window no runner exhausts, for tests
// whose controlled evidence admits. A short window also timed the runner: one
// too slow to take the consecutive samples inside it deferred the run before
// the lifetime under test ever started.
const evidenceDecidesAdmission = time.Hour

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestContextualReleaseRetainsBoundedOwnershipCleanup(t *testing.T) {
	//nolint:paralleltest // Each case replaces package-level state that a parallel test would observe.
	for _, kind := range []string{"session", "reservation"} {
		for _, variant := range []string{"legacy", "explicit", "cancelled", "expired"} {
			t.Run(kind+"/"+variant, func(t *testing.T) {
				requireContextualReleaseOwnership(t, kind, variant)
			})
		}
	}
}

func requireContextualReleaseOwnership(t *testing.T, kind, variant string) {
	t.Helper()
	root := t.TempDir()
	session := acquireContextualReleaseOwner(t, root, kind)
	t.Cleanup(func() {
		if session.identityLock != nil {
			if err := releaseReservationOrSession(root, session, kind); err != nil {
				t.Error(err)
			}
		}
	})
	lock, err := lockCoordinationForRelease(system.Production, root)
	if err != nil {
		t.Fatal(err)
	}
	var released <-chan error
	if variant == "legacy" {
		released = startLegacyOwnedRelease(root, session, kind)
	} else {
		released = startContextualOwnedRelease(t, root, session, kind, variant)
	}
	// An already cancelled caller must not abandon the real bounded retirement
	// while another actual operation owns the coordination lock.
	probe := time.NewTimer(20 * time.Millisecond)
	var premature error
	finished := false
	select {
	case premature = <-released:
		finished = true
	case <-probe.C:
	}
	requireContextualReleaseOwnershipStep1(t, probe, lock, finished, premature, released, session, root)
}

// requireContextualReleaseOwnershipStep1 is one step of requireContextualReleaseOwnership.
func requireContextualReleaseOwnershipStep1(t *testing.T, probe *time.Timer, lock *os.File, finished bool, premature error, released <-chan error, session *Session, root string) {
	t.Helper()

	var err error
	probe.Stop()
	if releaseCoordinationLockError := releaseCoordinationLock(system.Production, lock); releaseCoordinationLockError != nil {
		t.Error(releaseCoordinationLockError)
	}
	if finished {
		t.Fatalf("cleanup returned before its real lock was released: %v", premature)
	}
	bound := time.NewTimer(time.Second)
	defer bound.Stop()
	select {
	case err = <-released:
		if err != nil {
			t.Fatal(err)
		}
	case <-bound.C:
		t.Fatal("cleanup exceeded the existing finite coordination allowance")
	}
	if session.identityLock != nil || InheritedSession(root, session.Token) {
		t.Fatal("released owner retained its liveness identity")
	}
	totals, err := ReservationStatus(t.Context(), root)
	if err != nil || totals.ActiveOwners != 0 {
		t.Fatalf("retired root still has ownership: %+v error=%v", totals, err)
	}
}

func startLegacyOwnedRelease(root string, session *Session, kind string) <-chan error {
	released := make(chan error, 1)
	go func() { released <- releaseReservationOrSession(root, session, kind) }()
	return released
}

func startContextualOwnedRelease(t *testing.T, root string, session *Session, kind, variant string) <-chan error {
	t.Helper()
	parent, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	if variant == "cancelled" {
		cancel()
	}
	if variant == "expired" {
		var expire context.CancelFunc
		parent, expire = context.WithDeadline(parent, time.Now().Add(-time.Second))
		t.Cleanup(expire)
	}
	released := make(chan error, 1)
	go func() {
		if kind == "reservation" {
			released <- ReleaseReservationContext(parent, root, session)
			return
		}
		released <- ReleaseSessionContext(parent, root, session)
	}()
	return released
}

func acquireContextualReleaseOwner(t *testing.T, root, kind string) *Session {
	t.Helper()
	var session *Session
	var err error
	if kind == "reservation" {
		plan := ReservationPlan{
			Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
			Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
		}
		session, err = AcquireReservation(t.Context(), root, "", policy.TaskEphemeral, "minimal", "context-release", plan, 1, 0)
	} else {
		session, err = AcquireSession(t.Context(), root, "", policy.TaskEphemeral, time.Second)
	}
	if err != nil || session == nil {
		t.Fatalf("acquire actual cleanup owner: %v", err)
	}
	return session
}

func releaseReservationOrSession(root string, session *Session, kind string) error {
	if kind == "reservation" {
		return ReleaseReservation(root, session)
	}
	return ReleaseSession(root, session)
}

type controlledRunCollector struct{}

func (*controlledRunCollector) Collect(context.Context, policy.CPUState, string) (policy.Reading, error) {
	now := time.Now().UTC()

	return policy.Reading{Sample: policy.Sample{
		SchemaVersion: 3, MeasuredAt: now.Format(time.RFC3339Nano), Platform: "darwin",
		Capabilities:              []string{"compressor", "memory-pressure", "swap"},
		EffectiveMemoryLimitBytes: 32 * policy.GiB, AvailableMemoryBytes: new(12 * policy.GiB),
		AvailableNonCompressedEstimateBytes: new(12 * policy.GiB), MemoryPressureLevel: new(1),
		CompressorAvailable: new(true), CompressorPayloadBytes: new(7 * policy.GiB), PhysicalMemoryBytes: 32 * policy.GiB,
		AvailableParallelism: 8, CPUUtilizationPercent: new(20.0), DiskFreeBytes: new(40 * policy.GiB),
		DiskTotalBytes: new(512 * policy.GiB), PageSizeBytes: new(int64(16_384)), SwapIns: new(int64(10)),
		SwapOuts: new(int64(20)), SwapFreeBytes: new(2 * policy.GiB), SwapState: "idle",
	}}, nil
}

type emergencyRunCollector struct {
	calls int
}

type blockedAdmissionCollector struct{}

func (*blockedAdmissionCollector) Collect(ctx context.Context, previous policy.CPUState, diskPath string) (policy.Reading, error) {
	reading, err := (&controlledRunCollector{}).Collect(ctx, previous, diskPath)
	reading.Sample.CPUUtilizationPercent = new(100.0)

	return reading, err
}

// deadlineDeferral is what a guarded run left behind after the host never
// became safe before its admission window closed.
type deadlineDeferral struct {
	root   string
	code   int
	starts int
	err    error
}

// deferAtTheDeadline runs a command whose host never admits it, with an
// admission window of zero, so the run reaches its deadline deferral.
func deferAtTheDeadline(t *testing.T) deadlineDeferral {
	t.Helper()

	return deferAtTheDeadlineWith(t, time.Now, func(string) {})
}

// deferAtTheDeadlineWith is deferAtTheDeadline on a clock the caller chooses,
// after prepare has had the evidence root to itself.
func deferAtTheDeadlineWith(t *testing.T, now func() time.Time, prepare func(root string)) deadlineDeferral {
	t.Helper()
	root := t.TempDir()
	prepare(root)
	settings := policy.DefaultPolicy()
	settings.AdmissionWindow = 0
	settings.LeaseWait = 100 * time.Millisecond
	settings.SampleInterval = time.Millisecond
	plan := ReservationPlan{
		Capacity:  ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
		Requested: ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
		Allocated: ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
		Minimum:   ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
		Maximum:   ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
		Tier:      "light",
	}
	starts := 0
	code, err := Run(context.Background(), RunConfig{
		Command: "true", TaskClass: policy.TaskEphemeral, EvidenceRoot: root,
		Collector: &blockedAdmissionCollector{}, Policy: settings,
		Resolution: policy.Resolution{
			RequestedProfile: "balanced", ResolvedProfile: "balanced", Concurrency: 1,
		},
		ReservationPolicy: ReservationPolicy{
			Enabled: true, MaxCPU: 1, MaxMemoryBytes: policy.GiB, MaxActiveOwners: 1,
		},
		ReservationPlan: plan,
		ReservationMetadata: ReservationMetadata{
			Source: "hippo", Tags: map[string]string{"plan": "admission-test"}, Tier: "light",
		},
		EvidenceLimits: evidence.DefaultLimits(), Now: now, Stderr: &bytes.Buffer{},
		startLifetime: func(context.Context, RunConfig, string, []string, ...*os.File) (*supervisedLifetime, error) {
			starts++

			return nil, errors.New("payload must not start")
		},
	})

	return deadlineDeferral{root: root, code: code, starts: starts, err: err}
}

// requireStop holds a run's result to a stop that says only its reason: no
// integer status beside it, since a stop carries what the status once did, and
// no error of its own.
func requireStop(t *testing.T, code int, err error, want policy.Reason) {
	t.Helper()
	if stop, bare := policy.BareStop(err); code != 0 || !bare || stop.Reason != want {
		t.Fatalf("result code=%d error=%v, want status 0 and a stop for reason %d", code, err, want)
	}
}

func TestRunHostAdmissionDeferralWritesNeverStartedReceipt(t *testing.T) {
	t.Parallel()

	deferral := deferAtTheDeadline(t)
	root := deferral.root
	requireStop(t, deferral.code, deferral.err, policy.ReasonCapacityDeferred)
	if deferral.starts != 0 {
		t.Fatalf("host-admission started %d payloads, want none", deferral.starts)
	}
	receipts, err := os.ReadDir(filepath.Join(root, "receipts"))
	if err != nil || len(receipts) != 1 {
		t.Fatalf("host-admission receipts=%d error=%v", len(receipts), err)
	}
	data, err := os.ReadFile(filepath.Join(root, "receipts", receipts[0].Name()))
	if err != nil || !strings.Contains(string(data), `"state":"never-started"`) ||
		!strings.Contains(string(data), `"reason":"host-admission"`) {
		t.Fatalf("host-admission receipt=%s error=%v", data, err)
	}
}

// TestDeadlineDeferralSummaryRecordsCapacityDeferred holds the summary of a run
// the deadline deferred to the word v0.8.4 wrote for it. The run starts with no
// outcome decided, so the deferral has to decide it.
func TestDeadlineDeferralSummaryRecordsCapacityDeferred(t *testing.T) {
	t.Parallel()

	deferral := deferAtTheDeadline(t)
	requireStop(t, deferral.code, deferral.err, policy.ReasonCapacityDeferred)
	summaryPaths, err := filepath.Glob(filepath.Join(deferral.root, "*.summary.json"))
	if err != nil || len(summaryPaths) != 1 {
		t.Fatalf("deadline deferral summary paths=%v error=%v", summaryPaths, err)
	}
	data, err := os.ReadFile(summaryPaths[0])
	if err != nil {
		t.Fatal(err)
	}
	var summary struct {
		Outcome string `json:"outcome"`
	}
	if err = json.Unmarshal(data, &summary); err != nil || summary.Outcome != "capacity-deferred" {
		t.Fatalf("deadline deferral summary outcome=%q error=%v, want capacity-deferred", summary.Outcome, err)
	}
}

// TestADeferralWhoseSummaryCannotBeWrittenReportsTheFailedWrite holds a
// deferral to the precedence it had when it travelled as a status: a stop with
// nothing to report beside its reason gives way to a summary the root refused,
// so a caller never reads a deferral for a run whose evidence was lost. The
// summary's name is fixed by the clock and the process, so a directory stands
// there: evidence cleanup passes it over, and the final link cannot replace it.
func TestADeferralWhoseSummaryCannotBeWrittenReportsTheFailedWrite(t *testing.T) {
	t.Parallel()

	now := time.Now()
	deferral := deferAtTheDeadlineWith(t, func() time.Time { return now }, func(root string) {
		summary := filepath.Join(root, evidence.Identifier("development-ephemeral", now, os.Getpid())+".summary.json")
		if err := os.Mkdir(summary, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	if _, stopped := errors.AsType[*policy.Stop](deferral.err); stopped || deferral.code != 1 ||
		!errors.Is(deferral.err, fs.ErrExist) {
		t.Fatalf("deferral whose summary write failed: code=%d error=%v, want status 1 and the failed write", deferral.code, deferral.err)
	}
	receipts, err := os.ReadDir(filepath.Join(deferral.root, "receipts"))
	if err != nil || len(receipts) != 1 {
		t.Fatalf("the deferral left receipts=%d error=%v, want its one never-started receipt", len(receipts), err)
	}
}

// stableWarningRunCollector samples a host that admits the run at once and then
// holds a macOS memory warning steady, one second apart by its own clock, so
// a one-second trend window is full from the first warning sample, with no
// waiting. Its child exits on the sample numbered finishAfter.
type stableWarningRunCollector struct {
	// start dates the first sample. It is the wall clock when the test starts,
	// never a fixed date: the run's evidence cleanup archives a summary dated
	// before its own day, and the test reads the loose summary the run left.
	start       time.Time
	calls       int
	finishAfter int
	exited      chan error
}

func (collector *stableWarningRunCollector) Collect(
	ctx context.Context, previous policy.CPUState, diskPath string,
) (policy.Reading, error) {
	reading, err := (&controlledRunCollector{}).Collect(ctx, previous, diskPath)
	reading.Sample.MeasuredAt = collector.start.Add(time.Duration(collector.calls) * time.Second).Format(time.RFC3339Nano)
	if collector.calls > 0 {
		reading.Sample.MemoryPressureLevel = new(2)
	}
	collector.calls++
	if collector.calls == collector.finishAfter {
		collector.exited <- nil
	}

	return reading, err
}

// TestARunSparesAStableWarningByThePolicyItAdmitsAgainst holds the supervision
// loop's exemption to RunConfig.Policy, the policy Run admits against and the
// caller sets apart from Resolution.Policy: under a stable warning that this
// policy admits but the resolution's own policy would not, the balanced child
// runs to its own exit instead of being shed once the warning outlasts its grace.
func TestARunSparesAStableWarningByThePolicyItAdmitsAgainst(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	settings := policy.DefaultPolicy()
	settings.AdmissionWindow = evidenceDecidesAdmission
	settings.SampleInterval = time.Millisecond
	settings.TrendWindow = time.Second
	settings.EphemeralWarningGrace = time.Nanosecond
	settings.ConsecutiveCPUSamples = 1
	unsparing := settings
	unsparing.WarningAdmissionMemoryBytes = 64 * policy.GiB
	collector := &stableWarningRunCollector{start: time.Now().UTC(), finishAfter: 20, exited: make(chan error, 1)}
	code, err := Run(context.Background(), RunConfig{
		Command: "true", TaskClass: policy.TaskEphemeral, EvidenceRoot: root,
		Collector: collector, Policy: settings,
		Resolution: policy.Resolution{
			RequestedProfile: "balanced", ResolvedProfile: "balanced", Concurrency: 1,
			Lineage: policy.LineageBalanced, Policy: unsparing,
		},
		EvidenceLimits: evidence.DefaultLimits(), Now: time.Now, Stderr: &bytes.Buffer{},
		startLifetime: func(context.Context, RunConfig, string, []string, ...*os.File) (*supervisedLifetime, error) {
			return &supervisedLifetime{processGroup: syscall.Getpgrp(), exited: collector.exited}, nil
		},
		//nolint:nilnil // Two nil results explicitly model a successfully reaped child and supervisor.
		stopLifetime: func(*supervisedLifetime, time.Duration) (error, error) { return nil, nil },
	})
	if code != 0 || err != nil {
		t.Fatalf("a stable warning shed the child it spares: code=%d error=%v after %d samples", code, err, collector.calls)
	}
	requireSummaryOutcome(t, root, evidence.OutcomePassed)
}

// TestARunWhoseResolutionAlreadyStopsNeverLaunches holds Run to the admission
// path DecideAdmission names for a resolution already at replan or cleanup, as
// the command line never hands Run one: nothing launches whatever the host
// evidence would admit, the stop carries the resolution's own reason, the
// summary records the word that path names, and what the run says about the
// stop is that reason, never the healthy host's assessment of "normal".
func TestARunWhoseResolutionAlreadyStopsNeverLaunches(t *testing.T) {
	t.Parallel()

	for _, row := range []struct {
		decision policy.Decision
		reason   policy.Reason
		outcome  evidence.Outcome
		stderr   string
	}{
		{policy.DecisionReplan, policy.ReasonReplanRequired, evidence.OutcomeAdmissionFailed, ""},
		{
			policy.DecisionCleanup, policy.ReasonStorageBlocked, evidence.OutcomeStorageBlocked,
			"HIPPO blocked task: storage blocked; storage inspection or cleanup is required.\n",
		},
	} {
		t.Run(string(row.decision), func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			settings := policy.DefaultPolicy()
			settings.AdmissionWindow = evidenceDecidesAdmission
			settings.SampleInterval = time.Millisecond
			settings.ConsecutiveCPUSamples = 1
			starts := 0
			stderr := &bytes.Buffer{}
			code, err := Run(context.Background(), RunConfig{
				Command: "true", TaskClass: policy.TaskEphemeral, EvidenceRoot: root,
				Collector: &controlledRunCollector{}, Policy: settings,
				Resolution: policy.Resolution{
					RequestedProfile: "balanced", ResolvedProfile: "balanced", Concurrency: 1,
					Decision: row.decision, Reason: row.reason, Lineage: policy.LineageBalanced,
				},
				EvidenceLimits: evidence.DefaultLimits(), Now: time.Now, Stderr: stderr,
				startLifetime: func(context.Context, RunConfig, string, []string, ...*os.File) (*supervisedLifetime, error) {
					starts++

					return nil, errors.New("payload must not start")
				},
			})
			requireStop(t, code, err, row.reason)
			if starts != 0 {
				t.Errorf("a run whose resolution is at %s started %d payloads, want none", row.decision, starts)
			}
			if stderr.String() != row.stderr {
				t.Errorf("a run whose resolution is at %s said %q, want %q", row.decision, stderr.String(), row.stderr)
			}
			requireSummaryOutcome(t, root, row.outcome)
		})
	}
}

// requireSummaryOutcome holds the one summary a run left in root to the outcome
// the run decided: the member, and the wire word recorded for it.
func requireSummaryOutcome(t *testing.T, root string, want evidence.Outcome) {
	t.Helper()
	summaryPaths, err := filepath.Glob(filepath.Join(root, "*.summary.json"))
	if err != nil || len(summaryPaths) != 1 {
		t.Fatalf("summary paths=%v error=%v, want one summary", summaryPaths, err)
	}
	data, err := os.ReadFile(summaryPaths[0])
	if err != nil {
		t.Fatal(err)
	}
	var summary evidence.Summary
	if err = json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Outcome != evidence.Recorded(want) {
		t.Fatalf("summary outcome=%q, want %q", summary.Outcome, want)
	}
}

// TestFinalOutcomeFailsAnUnsetOutcomeAsASupervisionFailure holds a run that
// ends with no outcome decided to a supervision failure. It must never read as
// a deferral, the default whose silent application produced 41bda15 and 529b506.
func TestFinalOutcomeFailsAnUnsetOutcomeAsASupervisionFailure(t *testing.T) {
	t.Parallel()

	for _, outcome := range evidence.Outcomes() {
		if final, err := finalOutcome(outcome); final != outcome || err != nil {
			t.Errorf("finalOutcome(%s) = %s (%v), want the outcome unchanged", outcome, final, err)
		}
	}
	final, err := finalOutcome(evidence.OutcomeUnset)
	if final != evidence.OutcomeSupervisionFailed {
		t.Errorf("finalOutcome(unset) = %s, want %s", final, evidence.OutcomeSupervisionFailed)
	}
	failure, classified := errors.AsType[status.Failure](err)
	if !classified || failure.Code != status.CodeSupervisionFailed {
		t.Fatalf("finalOutcome(unset) reported %v, want a failure naming %s", err, status.CodeSupervisionFailed)
	}
	if status.Status(failure.Code) != status.GuardFailed {
		t.Errorf("%s maps to %d, want %d", failure.Code, status.Status(failure.Code), status.GuardFailed)
	}
}

// TestPromoteFinalizeDecidesWhatTheCallerSees holds the deferred promotion of a
// finalize failure: a summary that could not be written changes a run's result
// only when the run had no failure of its own.
func TestPromoteFinalizeDecidesWhatTheCallerSees(t *testing.T) {
	t.Parallel()

	for _, test := range slices.Concat(promoteFinalizeRunErrorCases(), promoteFinalizeRefusalCases()) {
		promoteFinalizeDecidesWhatTheCallerSeesStep1(t, test)
	}
}

// promoteFinalizeCase is one finalize outcome and what the caller must see of it.
type promoteFinalizeCase struct {
	name          string
	exitCode      int
	returnError   error
	finalizeError error
	launched      bool
	wantExit      int
	check         func(error) string
}

// promoteFinalizeRunErrorCases are the cases where the run or a plain finalize error decides.
func promoteFinalizeRunErrorCases() []promoteFinalizeCase {
	runError := errors.New("child lifetime failed")
	finalizeError := errors.New("summary link failed")
	refusedWrite := fmt.Errorf("link the summary: %w", fs.ErrPermission)
	// A deferral says only its reason, as a shed with nothing to report does;
	// a shed whose child could not be confirmed stopped carries that error.
	deferral := policy.Stopped(policy.ReasonCapacityDeferred, nil)

	return []promoteFinalizeCase{
		{
			name: "no finalize error leaves a clean result", exitCode: 0, launched: true, wantExit: 0,
			check: requireNoError,
		},
		{
			name: "no finalize error leaves a deferral", returnError: deferral, wantExit: 0,
			check: func(err error) string { return requireSame(err, deferral) },
		},
		{
			name: "no finalize error leaves the run's own failure", exitCode: 7, returnError: runError, launched: true, wantExit: 7,
			check: func(err error) string { return requireSame(err, runError) },
		},
		{
			name: "an error the run returned stands over a finalize error", exitCode: 7, returnError: runError,
			finalizeError: finalizeError, launched: true, wantExit: 7,
			check: func(err error) string { return requireSame(err, runError) },
		},
		{
			name: "an error the run returned stands over a refused write before launch", exitCode: 1, returnError: runError,
			finalizeError: refusedWrite, wantExit: 1,
			check: func(err error) string { return requireSame(err, runError) },
		},
		{
			name: "a finalize error after launch becomes the run's error", exitCode: 0, finalizeError: finalizeError,
			launched: true, wantExit: 1,
			check: func(err error) string { return requireSame(err, finalizeError) },
		},
		{
			name: "a finalize error over a deferral becomes the run's error", returnError: deferral,
			finalizeError: finalizeError, launched: true, wantExit: 1,
			check: func(err error) string { return requireSame(err, finalizeError) },
		},
	}
}

// promoteFinalizeRefusalCases are the cases of refused writes, carried stops, and unset outcomes.
func promoteFinalizeRefusalCases() []promoteFinalizeCase {
	finalizeError := errors.New("summary link failed")
	refusedWrite := fmt.Errorf("link the summary: %w", fs.ErrPermission)
	// A deferral says only its reason, as a shed with nothing to report does;
	// a shed whose child could not be confirmed stopped carries that error.
	deferral := policy.Stopped(policy.ReasonCapacityDeferred, nil)
	shedWithCause := policy.Stopped(policy.ReasonPressureShed, errChildRetirementUnconfirmed)
	_, unsetFailure := finalOutcome(evidence.OutcomeUnset)

	return []promoteFinalizeCase{
		{
			name: "a refused write over a deferral before launch is named as one", returnError: deferral,
			finalizeError: refusedWrite, wantExit: 1, check: requireRefusedSummaryWrite,
		},
		{
			name: "a stop that carries an error stands over a finalize error", returnError: shedWithCause,
			finalizeError: finalizeError, launched: true, wantExit: 0,
			check: func(err error) string { return requireSame(err, shedWithCause) },
		},
		{
			name: "a finalize error before launch keeps its own shape unless the root refused a write", exitCode: 0,
			finalizeError: finalizeError, wantExit: 1,
			check: func(err error) string { return requireSame(err, finalizeError) },
		},
		{
			name: "a refused write before launch is named as one", exitCode: 0, finalizeError: refusedWrite, wantExit: 1,
			check: requireRefusedSummaryWrite,
		},
		{
			name: "a refused write after launch is the failure it is", exitCode: 0, finalizeError: refusedWrite,
			launched: true, wantExit: 1,
			check: func(err error) string { return requireSame(err, refusedWrite) },
		},
		{
			name: "an unset outcome reaches the caller as a supervision failure before launch", returnError: deferral,
			finalizeError: unsetFailure, wantExit: 1, check: requireUnsetSupervisionFailure,
		},
		{
			name: "an unset outcome reaches the caller as a supervision failure after launch", exitCode: 0,
			finalizeError: unsetFailure, launched: true, wantExit: 1, check: requireUnsetSupervisionFailure,
		},
	}
}

// promoteFinalizeDecidesWhatTheCallerSeesStep1 is one step of TestPromoteFinalizeDecidesWhatTheCallerSees.
func promoteFinalizeDecidesWhatTheCallerSeesStep1(t *testing.T, test promoteFinalizeCase) {
	t.Helper()

	t.Run(test.name, func(t *testing.T) {
		t.Parallel()

		code, err := promoteFinalize(test.exitCode, test.returnError, test.finalizeError, test.launched)
		if code != test.wantExit {
			t.Errorf("exit code %d, want %d", code, test.wantExit)
		}
		if problem := test.check(err); problem != "" {
			t.Error(problem)
		}
	})
}

// TestPromoteReleaseDecidesWhatTheCallerSeesOfAFailedRelease holds the deferred
// promotion of an ownership release failure: it changes a run's result only
// when the run said nothing beyond its reason, a storage or capacity deferral
// keeps that reason beside the failure, and every other stop reports the
// failure with exit status 1.
func TestPromoteReleaseDecidesWhatTheCallerSeesOfAFailedRelease(t *testing.T) {
	t.Parallel()

	for _, test := range slices.Concat(promoteReleaseReasonCases(), promoteReleaseStandingCases()) {
		promoteReleaseDecidesWhatTheCallerSeesOfAFailedReleaseStep3(t, test)
	}
}

// promoteReleaseCase is one release failure and what the caller must see of it.
type promoteReleaseCase struct {
	name         string
	exitCode     int
	returnError  error
	releaseError error
	wantExit     int
	check        func(error) string
}

// promoteReleaseReasonCases are the cases where the stop reason decides how a release failure is reported.
func promoteReleaseReasonCases() []promoteReleaseCase {
	releaseError := errors.New("ownership release failed")
	bareStop := func(reason policy.Reason) error { return policy.Stopped(reason, nil) }
	keepsReason := func(reason policy.Reason) func(error) string {
		return promoteReleaseDecidesWhatTheCallerSeesOfAFailedReleaseStep1(reason, releaseError)
	}
	reportsFailure := func(err error) string { return requireSame(err, releaseError) }

	return []promoteReleaseCase{
		{
			name: "a storage deferral keeps its reason beside the release failure", returnError: bareStop(policy.ReasonStorageBlocked),
			releaseError: releaseError, wantExit: 0, check: keepsReason(policy.ReasonStorageBlocked),
		},
		{
			name: "a capacity deferral keeps its reason beside the release failure", returnError: bareStop(policy.ReasonCapacityDeferred),
			releaseError: releaseError, wantExit: 0, check: keepsReason(policy.ReasonCapacityDeferred),
		},
		{
			name: "a pressure shed reports the release failure", returnError: bareStop(policy.ReasonPressureShed),
			releaseError: releaseError, wantExit: 1, check: reportsFailure,
		},
		{
			name: "a replan stop reports the release failure", returnError: bareStop(policy.ReasonReplanRequired),
			releaseError: releaseError, wantExit: 1, check: reportsFailure,
		},
		{
			name: "a protocol mismatch reports the release failure", returnError: bareStop(policy.ReasonProtocolMismatch),
			releaseError: releaseError, wantExit: 1, check: reportsFailure,
		},
		{
			name: "a stop that names no reason reports the release failure", returnError: bareStop(policy.ReasonNone),
			releaseError: releaseError, wantExit: 1, check: reportsFailure,
		},
		{
			name: "a stop that is no member reports the release failure", returnError: bareStop(policy.Reason(200)),
			releaseError: releaseError, wantExit: 1, check: reportsFailure,
		},
		{
			name: "a clean run reports the release failure", exitCode: 0, releaseError: releaseError,
			wantExit: 1, check: reportsFailure,
		},
	}
}

// promoteReleaseStandingCases are the cases where the run's own result stands.
func promoteReleaseStandingCases() []promoteReleaseCase {
	releaseError := errors.New("ownership release failed")
	runError := errors.New("child lifetime failed")
	shedWithCause := policy.Stopped(policy.ReasonPressureShed, errChildRetirementUnconfirmed)
	storageDeferral := policy.Stopped(policy.ReasonStorageBlocked, nil)
	bareStop := func(reason policy.Reason) error { return policy.Stopped(reason, nil) }

	return []promoteReleaseCase{
		{
			name: "no release failure leaves a deferral", returnError: storageDeferral, wantExit: 0,
			check: func(err error) string { return requireSame(err, storageDeferral) },
		},
		{
			name: "no release failure leaves a clean run", wantExit: 0, check: requireNoError,
		},
		{
			name: "an error the run returned stands over a release failure", exitCode: 7, returnError: runError,
			releaseError: releaseError, wantExit: 7, check: func(err error) string { return requireSame(err, runError) },
		},
		{
			name: "a stop that carries an error stands over a release failure", returnError: shedWithCause,
			releaseError: releaseError, wantExit: 0, check: func(err error) string { return requireSame(err, shedWithCause) },
		},
		{
			name: "a deferral inside a wrapper stands over a release failure", exitCode: 0,
			returnError:  fmt.Errorf("verify: %w", bareStop(policy.ReasonStorageBlocked)),
			releaseError: releaseError, wantExit: 0,
			check: func(err error) string {
				return promoteReleaseDecidesWhatTheCallerSeesOfAFailedReleaseStep2(err, releaseError)
			},
		},
	}
}

// promoteReleaseDecidesWhatTheCallerSeesOfAFailedReleaseStep1 is one step of TestPromoteReleaseDecidesWhatTheCallerSeesOfAFailedRelease.
func promoteReleaseDecidesWhatTheCallerSeesOfAFailedReleaseStep1(reason policy.Reason, releaseError error) func(error) string {
	return func(err error) string {
		stop, stopped := errors.AsType[*policy.Stop](err)
		if !stopped || stop.Reason != reason || stop.Cause != releaseError { //nolint:errorlint // Identity: the stop must carry this very failure.
			return fmt.Sprintf("reported %v, want a stop for reason %d carrying the release failure", err, reason)
		}

		return ""
	}
}

// promoteReleaseDecidesWhatTheCallerSeesOfAFailedReleaseStep2 is one step of TestPromoteReleaseDecidesWhatTheCallerSeesOfAFailedRelease.
func promoteReleaseDecidesWhatTheCallerSeesOfAFailedReleaseStep2(err, releaseError error) string {
	if _, stopped := errors.AsType[*policy.Stop](err); !stopped || errors.Is(err, releaseError) {
		return fmt.Sprintf("reported %v, want the wrapped stop left as it was", err)
	}

	return ""
}

// promoteReleaseDecidesWhatTheCallerSeesOfAFailedReleaseStep3 is one step of TestPromoteReleaseDecidesWhatTheCallerSeesOfAFailedRelease.
func promoteReleaseDecidesWhatTheCallerSeesOfAFailedReleaseStep3(t *testing.T, test promoteReleaseCase) {
	t.Helper()

	t.Run(test.name, func(t *testing.T) {
		t.Parallel()

		code, err := promoteRelease(test.exitCode, test.returnError, test.releaseError)
		if code != test.wantExit {
			t.Errorf("exit code %d, want %d", code, test.wantExit)
		}
		if problem := test.check(err); problem != "" {
			t.Error(problem)
		}
	})
}

// requireNoError, requireSame, requireRefusedSummaryWrite, and
// requireUnsetSupervisionFailure return what is wrong with an error, or the
// empty string when nothing is.
func requireNoError(err error) string {
	if err != nil {
		return fmt.Sprintf("reported %v, want no error", err)
	}

	return ""
}

func requireSame(got, want error) string {
	if !errors.Is(got, want) {
		return fmt.Sprintf("reported %v, want %v", got, want)
	}

	return ""
}

// requireRefusedSummaryWrite holds a refused summary write to the failure the
// caller reads: hippo.evidence.unwritable, naming the lifetime summary.
func requireRefusedSummaryWrite(err error) string {
	failure, classified := errors.AsType[status.Failure](err)
	if !classified || failure.Code != status.CodeEvidenceUnwritable ||
		!strings.Contains(failure.Message, "recording the lifetime summary") {
		return fmt.Sprintf("reported %v, want a failure naming %s and the lifetime summary", err, status.CodeEvidenceUnwritable)
	}

	return ""
}

// requireUnsetSupervisionFailure holds the failure finalOutcome returns for an
// unset outcome to the code and status the caller reads: hippo.supervision.failed,
// which the command-line boundary reports as 125.
func requireUnsetSupervisionFailure(err error) string {
	failure, classified := errors.AsType[status.Failure](err)
	if !classified || failure.Code != status.CodeSupervisionFailed {
		return fmt.Sprintf("reported %v, want a failure naming %s", err, status.CodeSupervisionFailed)
	}
	if status.Status(failure.Code) != status.GuardFailed {
		return fmt.Sprintf("%s maps to %d, want %d", failure.Code, status.Status(failure.Code), status.GuardFailed)
	}

	return ""
}

func (collector *emergencyRunCollector) Collect(ctx context.Context, previous policy.CPUState, diskPath string) (policy.Reading, error) {
	reading, err := (&controlledRunCollector{}).Collect(ctx, previous, diskPath)
	collector.calls++
	if collector.calls > 1 {
		reading.Sample.AvailableMemoryBytes = new(policy.GiB)
		reading.Sample.AvailableNonCompressedEstimateBytes = new(policy.GiB)
		reading.Sample.MemoryPressureLevel = new(4)
	}

	return reading, err
}

func TestRunEmergencyTransactionalStopWritesReceiptWithoutRetry(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	settings := policy.DefaultPolicy()
	settings.AdmissionWindow = 100 * time.Millisecond
	settings.LeaseWait = 100 * time.Millisecond
	settings.SampleInterval = time.Millisecond
	settings.TerminationGrace = time.Millisecond
	settings.ConsecutiveCPUSamples = 1
	plan := ReservationPlan{
		Capacity:  ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
		Requested: ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
		Allocated: ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
		Minimum:   ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
		Maximum:   ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
		Tier:      "light",
	}
	starts := 0
	code, err := Run(context.Background(), RunConfig{
		Command: "true", TaskClass: policy.TaskTransactional, EvidenceRoot: root,
		Collector: &emergencyRunCollector{}, Policy: settings,
		Resolution: policy.Resolution{
			RequestedProfile: "balanced", ResolvedProfile: "balanced", Concurrency: 1,
		},
		ReservationPolicy: ReservationPolicy{
			Enabled: true, MaxCPU: 1, MaxMemoryBytes: policy.GiB, MaxActiveOwners: 1,
		},
		ReservationPlan: plan,
		ReservationMetadata: ReservationMetadata{
			Source: "hippo", Tags: map[string]string{"plan": "emergency-test"}, Tier: "light",
		},
		EmergencyAvailableMemoryBytes: 6 * policy.GiB,
		EvidenceLimits:                evidence.DefaultLimits(),
		Now:                           time.Now,
		Stderr:                        &bytes.Buffer{},
		startLifetime: func(context.Context, RunConfig, string, []string, ...*os.File) (*supervisedLifetime, error) {
			starts++

			return &supervisedLifetime{processGroup: syscall.Getpgrp(), exited: make(chan error)}, nil
		},
		//nolint:nilnil // Two nil results explicitly model a successfully reaped child and supervisor.
		stopLifetime: func(*supervisedLifetime, time.Duration) (error, error) { return nil, nil },
	})
	requireStop(t, code, err, policy.ReasonPressureShed)
	if starts != 1 {
		t.Fatalf("emergency started %d children, want one", starts)
	}
	receipts, err := os.ReadDir(filepath.Join(root, "receipts"))
	if err != nil || len(receipts) != 1 {
		t.Fatalf("emergency receipts=%d error=%v", len(receipts), err)
	}
	data, err := os.ReadFile(filepath.Join(root, "receipts", receipts[0].Name()))
	if err != nil || !strings.Contains(string(data), `"state":"started-safety-stop"`) ||
		!strings.Contains(string(data), `"reason":"emergency-pressure"`) {
		t.Fatalf("emergency receipt=%s error=%v", data, err)
	}
	requireSummaryOutcome(t, root, evidence.OutcomeEmergencySafetyStop)
}

// lostSamplerCollector samples the host once, which admits the run, and fails
// every sample after: the host sampler the guard supervises with is lost.
type lostSamplerCollector struct {
	calls int
}

func (collector *lostSamplerCollector) Collect(
	ctx context.Context, previous policy.CPUState, diskPath string,
) (policy.Reading, error) {
	collector.calls++
	if collector.calls > 1 {
		return policy.Reading{}, errors.New("host sampler lost")
	}

	return (&controlledRunCollector{}).Collect(ctx, previous, diskPath)
}

// TestRunLosingSupervisionAfterLaunchRecordsSupervisionFailed holds a run whose
// host sampler is lost while its child runs to a summary that says so, with the
// child stopped and the failure handed to the caller.
func TestRunLosingSupervisionAfterLaunchRecordsSupervisionFailed(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	settings := policy.DefaultPolicy()
	settings.AdmissionWindow = evidenceDecidesAdmission
	settings.SampleInterval = time.Millisecond
	settings.TerminationGrace = time.Millisecond
	settings.ConsecutiveCPUSamples = 1
	starts, stops := 0, 0
	code, err := Run(context.Background(), RunConfig{
		Command: "true", TaskClass: policy.TaskEphemeral, EvidenceRoot: root,
		Collector: &lostSamplerCollector{}, Policy: settings,
		Resolution:     policy.Resolution{RequestedProfile: "balanced", ResolvedProfile: "balanced", Concurrency: 1},
		EvidenceLimits: evidence.DefaultLimits(), Now: time.Now, Stderr: &bytes.Buffer{},
		startLifetime: func(context.Context, RunConfig, string, []string, ...*os.File) (*supervisedLifetime, error) {
			starts++

			return &supervisedLifetime{processGroup: syscall.Getpgrp(), exited: make(chan error)}, nil
		},
		stopLifetime: func(*supervisedLifetime, time.Duration) (error, error) {
			stops++

			//nolint:nilnil // Two nil results explicitly model a successfully reaped child and supervisor.
			return nil, nil
		},
	})
	if code != 1 || err == nil || !strings.Contains(err.Error(), "host sampler lost") || starts != 1 || stops != 1 {
		t.Fatalf("lost supervision: code=%d starts=%d stops=%d error=%v", code, starts, stops, err)
	}
	requireSummaryOutcome(t, root, evidence.OutcomeSupervisionFailed)
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestCoordinationLockSerializesSameProcessByRoot(t *testing.T) {
	root := t.TempDir()
	first, err := acquireCoordinationLock(system.Production, context.Background(), root, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = releaseCoordinationLock(system.Production, first) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.

	started := make(chan struct{})
	acquired := make(chan *os.File, 1)
	failed := make(chan error, 1)
	go func() {
		close(started)
		lock, lockError := acquireCoordinationLock(system.Production, context.Background(), root, 200*time.Millisecond)
		if lockError != nil {
			failed <- lockError

			return
		}
		acquired <- lock
	}()
	<-started
	select {
	case lock := <-acquired:
		if releaseCoordinationLockError := releaseCoordinationLock(system.Production, lock); releaseCoordinationLockError != nil {
			t.Fatalf("releaseCoordinationLock: %v", releaseCoordinationLockError)
		}
		t.Fatal("same-process coordination acquisition bypassed the existing critical section")
	case err = <-failed:
		t.Fatalf("same-process coordination acquisition failed before release: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	if err = releaseCoordinationLock(system.Production, first); err != nil {
		t.Fatal(err)
	}
	first = nil
	coordinationLockSerializesSameProcessByRootStep1(t, acquired, failed)
}

// coordinationLockSerializesSameProcessByRootStep1 is one step of TestCoordinationLockSerializesSameProcessByRoot.
func coordinationLockSerializesSameProcessByRootStep1(t *testing.T, acquired chan *os.File, failed chan error) {
	t.Helper()

	var err error
	select {
	case lock := <-acquired:
		if err = releaseCoordinationLock(system.Production, lock); err != nil {
			t.Fatal(err)
		}
	case err = <-failed:
		t.Fatalf("same-process coordination acquisition did not resume after release: %v", err)
	case <-time.After(time.Second):
		t.Fatal("same-process coordination acquisition remained blocked after release")
	}
}

// A bounded wait that is already spent when the free gate is examined must
// still take the gate. The reservation wait loop reaches this state on its
// last pass, with nanoseconds of budget left, and a lost race there turned a
// capacity deferral into a coordination deferral with no never-started receipt.
//
//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestCoordinationLockGrantsFreeRootWhenBudgetIsNearlySpent(t *testing.T) {
	root := t.TempDir()
	for attempt := range 200 {
		lock, err := acquireCoordinationLock(system.Production, context.Background(), root, time.Nanosecond)
		if err != nil {
			t.Fatalf("attempt %d: uncontended coordination lock refused with a spent budget: %v", attempt, err)
		}
		if err = releaseCoordinationLock(system.Production, lock); err != nil {
			t.Fatal(err)
		}
	}
}

// Distinct roots must not contend. A zero wait takes a free lock at once and
// refuses a held one at once, so the verdict comes from the refusal and never
// from the runner's speed. The control at the end keeps the first check honest:
// it means "no contention" only while a zero wait refuses a held lock.
//
//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestCoordinationLockAllowsDistinctRootsInParallel(t *testing.T) {
	held := t.TempDir()
	first, err := acquireCoordinationLock(system.Production, context.Background(), held, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = releaseCoordinationLock(system.Production, first) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.

	second, err := acquireCoordinationLock(system.Production, context.Background(), t.TempDir(), 0)
	if err != nil {
		t.Fatalf("distinct-root coordination was serialized: %v", err)
	}
	if err = releaseCoordinationLock(system.Production, second); err != nil {
		t.Fatal(err)
	}

	contended, err := acquireCoordinationLock(system.Production, context.Background(), held, 0)
	if contended != nil || !IsCoordinationDeferred(err) {
		if contended != nil {
			if releaseCoordinationLockError := releaseCoordinationLock(system.Production, contended); releaseCoordinationLockError != nil {
				t.Fatalf("releaseCoordinationLock: %v", releaseCoordinationLockError)
			}
		}
		t.Fatalf("a zero wait did not refuse the held root: lock=%v error=%v", contended, err)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestCoordinationLockRejectsPreCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	lock, err := acquireCoordinationLock(system.Production, ctx, t.TempDir(), time.Second)
	if lock != nil || !errors.Is(err, context.Canceled) {
		if lock != nil {
			if releaseCoordinationLockError := releaseCoordinationLock(system.Production, lock); releaseCoordinationLockError != nil {
				t.Fatalf("releaseCoordinationLock: %v", releaseCoordinationLockError)
			}
		}
		t.Fatalf("pre-cancelled coordination acquisition succeeded: lock=%v error=%v", lock, err)
	}
}

// A cancelled waiter's cleanup may start late, with its whole wait already spent
// by a stalled goroutine. It must still take a lock nobody holds: only a lock
// found held may be refused.
//
//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestCancelledWaiterCleanupTakesAFreeLockWithItsBudgetSpent(t *testing.T) {
	root := t.TempDir()
	if err := ensureReservationCoordination(system.Production, root); err != nil {
		t.Fatal(err)
	}
	value, err := token(system.Production)
	if err != nil {
		t.Fatal(err)
	}
	oneOwner := ReservationVector{CPU: MinimumReservationCPU, MemoryBytes: MinimumReservationMemoryBytes}
	if err = writeReservationLedger(root, reservationLedger{
		SchemaVersion: reservationLedgerSchemaVersion,
		Capacity:      oneOwner,
		NextSequence:  1,
		Waiters: []reservationWaiter{{
			Token: value, PID: os.Getpid(), Class: policy.TaskEphemeral, Profile: "minimal",
			Requested: oneOwner, Sequence: 1, MaxOwners: 20,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	if err = removeReservationWaiterAfterCancellation(system.Production, root, value, 0); err != nil {
		t.Fatalf("cleanup refused a free coordination lock: %v", err)
	}
	ledger, err := readReservationLedger(system.Production, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Waiters) != 0 {
		t.Fatalf("cleanup left %d waiter(s) in the ledger", len(ledger.Waiters))
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestCoordinationLockUsesOneBoundedWaitBudget(t *testing.T) {
	root := t.TempDir()
	first, err := acquireCoordinationLock(system.Production, context.Background(), root, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = releaseCoordinationLock(system.Production, first) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.

	start := time.Now()
	second, err := acquireCoordinationLock(system.Production, context.Background(), root, 30*time.Millisecond)
	if second != nil || !IsCoordinationDeferred(err) {
		if second != nil {
			if releaseCoordinationLockError := releaseCoordinationLock(system.Production, second); releaseCoordinationLockError != nil {
				t.Fatalf("releaseCoordinationLock: %v", releaseCoordinationLockError)
			}
		}
		t.Fatalf("same-root deadline did not defer: lock=%v error=%v", second, err)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("coordination layers exceeded one wait budget: %s", elapsed)
	}
}

func TestCoordinationIdentityProbeHelper(t *testing.T) {
	t.Parallel()

	path := os.Getenv("HIPPO_COORDINATION_IDENTITY_PROBE")
	if path == "" {
		return
	}
	identity, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = identity.Close() }) //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
	err = unix.Flock(int(identity.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return
	}
	if err == nil {
		if flockError := unix.Flock(int(identity.Fd()), unix.LOCK_UN); flockError != nil {
			t.Fatalf("unix.Flock: %v", flockError)
		}
		t.Fatal("reservation identity was not externally locked")
	}
	t.Fatal(err)
}

func probeReservationIdentityExternallyLocked(identityPath string) error {
	//nolint:gosec // The fixture invokes only the current test binary with fixed arguments.
	probe := exec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestCoordinationIdentityProbeHelper$")
	probe.Env = append(os.Environ(), "HIPPO_COORDINATION_IDENTITY_PROBE="+identityPath)
	if output, probeError := probe.CombinedOutput(); probeError != nil {
		return fmt.Errorf("reservation identity was not retained: %s: %w", output, probeError)
	}

	return nil
}

func assertReservationIdentityExternallyLocked(t *testing.T, identityPath string) {
	t.Helper()
	if err := probeReservationIdentityExternallyLocked(identityPath); err != nil {
		t.Fatal(err)
	}
}

// requireDeferredCleanupOutcome states the contract for a cancelled owner whose
// release found the shared lock held: the owner mark is retained for the
// automatic retry, so the caller sees its child's own outcome and no failure.
func requireDeferredCleanupOutcome(code int, runError error) error {
	if runError != nil {
		return fmt.Errorf("deferred coordination cleanup was reported as a failure: code=%d error=%w", code, runError)
	}
	if code != forcedStopExitCode {
		return fmt.Errorf("cancelled owner exited %d, want the force-stopped child code %d", code, forcedStopExitCode)
	}

	return nil
}

// awaitActiveReservationOwner waits up to ten seconds for the ledger to show one owner with a process group, and
// returns the ledger's bytes with what they decode to.
func awaitActiveReservationOwner(t *testing.T, ledgerPath string) ([]byte, reservationLedger) {
	t.Helper()
	var ledger reservationLedger
	deadline := time.Now().Add(10 * time.Second)
	for {
		before, _ := os.ReadFile(ledgerPath) //nolint:errcheck // A ledger still being written reads as unparsable, and the loop reads it again until its deadline.
		if json.Unmarshal(before, &ledger) == nil && len(ledger.Owners) == 1 && ledger.Owners[0].ProcessGroup > 0 {
			return before, ledger
		}
		if time.Now().After(deadline) {
			t.Fatal("reservation owner did not activate")
		}
		time.Sleep(time.Millisecond)
	}
}

//nolint:paralleltest // The test installs or sends process-wide signals that a parallel test would receive.
func TestOwnerCancellationRetainsIdentityAcrossSameProcessCoordination(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "child-pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	config := ownerCancellationRunConfig(root, marker)
	type runResult struct {
		code int
		err  error
	}
	done := make(chan runResult, 1)
	go func() {
		code, runError := Run(ctx, config)
		done <- runResult{code: code, err: runError}
	}()

	// These bounds are liveness maxima, not the property under test. A loaded host
	// routinely needs more than a second to launch the child, clear admission, and
	// publish the ledger, and a bound below that jitter reports a correct guard as
	// broken. A healthy run never spends them.
	deadline := time.Now().Add(10 * time.Second)
	ledgerPath := ownerCancellationRetainsIdentityAcrossSameProcessCoordinationStep3(t, marker, deadline, root)
	before, ledger := awaitActiveReservationOwner(t, ledgerPath)
	identityPath, err := reservationIdentityPath(root, ledger.Owners[0].Token)
	if err != nil {
		t.Fatal(err)
	}
	assertReservationIdentityExternallyLocked(t, identityPath)

	coordination, err := acquireCoordinationLock(system.Production, context.Background(), root, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	var run runResult
	select {
	case run = <-done:
		if outcomeError := requireDeferredCleanupOutcome(run.code, run.err); outcomeError != nil {
			releaseHeldCoordinationLock(t, coordination)
			t.Fatal(outcomeError)
		}
	// The property is that cancellation returns at all while this test holds the
	// coordination lock; an owner that waited on that lock would wait for the whole
	// test, so a generous bound still proves it. The guard must deliver TERM, spend
	// the 200 ms termination grace, force-stop, and reap before it returns, and
	// the bound outlasts that grace plus the configured confirmation window.
	case <-time.After(2 * guardLivenessLimit):
		releaseHeldCoordinationLock(t, coordination)
		t.Fatal("owner cancellation blocked on same-process coordination")
	}
	ownerCancellationRetainsIdentityAcrossSameProcessCoordinationStep2(t, marker, coordination, ledgerPath, before)
	if probeError := probeReservationIdentityExternallyLocked(identityPath); probeError != nil {
		releaseHeldCoordinationLock(t, coordination)
		t.Fatalf("%v; release error=%v", probeError, run.err)
	}
	ownerCancellationRetainsIdentityAcrossSameProcessCoordinationStep1(t, coordination, root)
}

// ownerCancellationRunConfig runs a reserved child that ignores TERM and publishes its process ID at marker.
func ownerCancellationRunConfig(root, marker string) RunConfig {
	settings := policy.DefaultPolicy()
	settings.AdmissionWindow = evidenceDecidesAdmission
	settings.LeaseWait = 50 * time.Millisecond
	settings.SampleInterval = 2 * time.Millisecond
	settings.TerminationGrace = 200 * time.Millisecond
	plan := ReservationPlan{
		Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
		Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
		Allocated: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
	}
	return RunConfig{
		// The marker is the only readiness signal the test waits on, so the trap
		// must be installed before it is published. Published first, a child that
		// stalls between the two statements takes the guard's TERM while that
		// signal still kills it, and a correct bounded force-stop is reported as
		// exit 143 instead of the 137 this scenario requires.
		Command: "/bin/sh", Arguments: []string{"-c", `trap '' TERM; printf '%s' "$$" > "$CHILD_PID"; while :; do sleep 0.01; done`},
		TaskClass: policy.TaskEphemeral, Environment: append(os.Environ(), "CHILD_PID="+marker), EvidenceRoot: root,
		Collector: &controlledRunCollector{}, Policy: settings,
		Resolution: policy.Resolution{RequestedProfile: "balanced", ResolvedProfile: "balanced", Concurrency: 1},
		ReservationPolicy: ReservationPolicy{
			Enabled: true, MaxCPU: plan.Capacity.CPU, MaxMemoryBytes: plan.Capacity.MemoryBytes, MaxActiveOwners: 1,
		},
		ReservationPlan: plan,
		// The deliberate forced stop is judged by the killed group's real
		// exit, bounded only as a hang, not by how quickly a loaded host
		// reaps it.
		RetirementConfirmation: guardLivenessLimit,
		ChildStdin:             bytes.NewBuffer(nil), ChildStdout: &bytes.Buffer{}, ChildStderr: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
	}
}

// releaseHeldCoordinationLock releases the coordination lock the test holds before it fails.
func releaseHeldCoordinationLock(t *testing.T, coordination *os.File) {
	t.Helper()
	if releaseCoordinationLockError := releaseCoordinationLock(system.Production, coordination); releaseCoordinationLockError != nil {
		t.Fatalf("releaseCoordinationLock: %v", releaseCoordinationLockError)
	}
}

// ownerCancellationRetainsIdentityAcrossSameProcessCoordinationStep1 is one step of TestOwnerCancellationRetainsIdentityAcrossSameProcessCoordination.
func ownerCancellationRetainsIdentityAcrossSameProcessCoordinationStep1(t *testing.T, coordination *os.File, root string) {
	t.Helper()

	var deadline time.Time
	var err error
	if err = releaseCoordinationLock(system.Production, coordination); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(time.Second)
	for {
		totals, statusError := ReservationStatus(context.Background(), root)
		if statusError == nil && totals.ActiveOwners == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("automatic release retry did not finish: totals=%+v error=%v", totals, statusError)
		}
		time.Sleep(time.Millisecond)
	}
}

// ownerCancellationRetainsIdentityAcrossSameProcessCoordinationStep2 is one step of TestOwnerCancellationRetainsIdentityAcrossSameProcessCoordination.
func ownerCancellationRetainsIdentityAcrossSameProcessCoordinationStep2(t *testing.T, marker string, coordination *os.File, ledgerPath string, before []byte) {
	t.Helper()

	pidData, err := os.ReadFile(marker)
	if err != nil {
		if releaseCoordinationLockError := releaseCoordinationLock(system.Production, coordination); releaseCoordinationLockError != nil {
			t.Fatalf("releaseCoordinationLock: %v", releaseCoordinationLockError)
		}
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(string(pidData))
	if err != nil {
		if releaseCoordinationLockError := releaseCoordinationLock(system.Production, coordination); releaseCoordinationLockError != nil {
			t.Fatalf("releaseCoordinationLock: %v", releaseCoordinationLockError)
		}
		t.Fatal(err)
	}
	if signalError := syscall.Kill(-childPID, 0); !errors.Is(signalError, syscall.ESRCH) {
		if releaseCoordinationLockError := releaseCoordinationLock(system.Production, coordination); releaseCoordinationLockError != nil {
			t.Fatalf("releaseCoordinationLock: %v", releaseCoordinationLockError)
		}
		t.Fatalf("cancelled child group remains live after reap: %v", signalError)
	}
	after, err := os.ReadFile(ledgerPath)
	if err != nil || !bytes.Equal(before, after) {
		if releaseCoordinationLockError := releaseCoordinationLock(system.Production, coordination); releaseCoordinationLockError != nil {
			t.Fatalf("releaseCoordinationLock: %v", releaseCoordinationLockError)
		}
		t.Fatalf("release failure changed ledger bytes: equal=%v error=%v", bytes.Equal(before, after), err)
	}
}

// ownerCancellationRetainsIdentityAcrossSameProcessCoordinationStep3 is one step of TestOwnerCancellationRetainsIdentityAcrossSameProcessCoordination.
func ownerCancellationRetainsIdentityAcrossSameProcessCoordinationStep3(t *testing.T, marker string, deadline time.Time, root string) string {
	t.Helper()

	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("reserved child did not start")
		}
		time.Sleep(time.Millisecond)
	}
	ledgerPath := reservationLedgerPath(root)

	return ledgerPath
}

func TestCompiledGuardHelper(t *testing.T) {
	t.Parallel()

	mode := os.Getenv("HIPPO_COMPILED_GUARD_HELPER")
	if mode != "supervisor-death" && mode != "port-supervisor-death" && mode != "schema1-heavy" && mode != "schema1-service" {
		return
	}
	compiledGuardHelperStep1(t, mode)
}

// compiledGuardHelperStep1 is one step of TestCompiledGuardHelper.
func compiledGuardHelperStep1(t *testing.T, mode string) {
	t.Helper()

	policyValue := policy.DefaultPolicy()
	policyValue.AdmissionWindow = evidenceDecidesAdmission
	policyValue.LeaseWait = 100 * time.Millisecond
	policyValue.SampleInterval = 10 * time.Millisecond
	policyValue.TerminationGrace = 50 * time.Millisecond
	plan := ReservationPlan{
		Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
		Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
	}
	config := RunConfig{
		// Install the trap before publishing the marker, so readiness means the
		// child already ignores TERM and only the bounded KILL can stop it.
		Command: "/bin/sh", Arguments: []string{"-c", `trap '' TERM; printf '%s' "$$" > "$LONG_CHILD_PID"; while :; do sleep 0.05; done`},
		TaskClass: policy.TaskEphemeral, EvidenceRoot: os.Getenv("HIPPO_COMPILED_GUARD_ROOT"),
		Environment: os.Environ(), Collector: &controlledRunCollector{}, Policy: policyValue,
		Resolution:        policy.Resolution{RequestedProfile: "minimal", ResolvedProfile: "minimal", Concurrency: 1},
		ReservationPolicy: ReservationPolicy{Enabled: true, MaxActiveOwners: 1}, ReservationPlan: plan,
		EvidenceLimits: evidence.DefaultLimits(),
	}
	if mode != "supervisor-death" { //nolint:nestif // The self-exec helper dispatches isolated process-boundary fixture modes.
		if mode == "port-supervisor-death" {
			port, parseError := strconv.Atoi(os.Getenv("HIPPO_COMPILED_GUARD_PORT"))
			if parseError != nil {
				t.Fatal(parseError)
			}
			config.LeasePort, config.LeaseMinimum, config.LeaseMaximum = port, port, port
			config.LeaseOwner = "fixture"
			config.PortLeaseRoot = os.Getenv("HIPPO_COMPILED_GUARD_PORT_ROOT")
		} else {
			config.ReservationPolicy = ReservationPolicy{}
			if mode == "schema1-service" {
				config.TaskClass = policy.TaskService
			}
		}
	}
	exitCode, err := Run(context.Background(), config)
	if err != nil || exitCode != 0 {
		t.Fatalf("compiled guard helper exit=%d error=%v", exitCode, err)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestAwaitLifetimeHandshakeIsBounded(t *testing.T) {
	started := time.Now()
	_, err := awaitLifetimeHandshake(context.Background(), io.LimitReader(&neverLifetimeReader{}, 1), 10*time.Millisecond)
	if !errors.Is(err, errLifetimeHandshakeDeadline) {
		t.Fatalf("expected bounded handshake deadline, got %v", err)
	}
	if time.Since(started) > 250*time.Millisecond {
		t.Fatal("lifetime handshake exceeded its bounded deadline")
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestAwaitLifetimeHandshakeHonoursAReportThatRacesCancellation(t *testing.T) {
	// The launcher reports activation before the payload runs, so a caller that
	// interrupts once its payload is alive routinely cancels while that report is
	// written but not yet decoded. Treating the cancellation as the answer blames
	// the launcher for the caller's own interrupt and abandons a started payload,
	// and because a ready peer case is selected uniformly it did so intermittently
	// rather than never. An already-delivered report is the truth about activation.
	report := `{"processGroup":4242}` + "\n"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for attempt := range 50 {
		handshake, err := awaitLifetimeHandshake(ctx, strings.NewReader(report), time.Second)
		if err != nil {
			t.Fatalf("attempt %d reported %v for a report that had already been written", attempt, err)
		}

		if handshake.ProcessGroup != 4242 {
			t.Fatalf("attempt %d decoded process group %d, want 4242", attempt, handshake.ProcessGroup)
		}
	}
}

//nolint:paralleltest // The test writes and then runs a fixture executable; a parallel fork could hold it open (ETXTBSY).
func TestStalledLifetimeHandshakeRetainsOwnershipUntilLauncherExit(t *testing.T) {
	root := t.TempDir()
	reservationRoot := filepath.Join(root, "reservation")
	portRoot := filepath.Join(root, "ports")
	plan := ReservationPlan{
		Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
		Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
	}
	session, err := AcquireReservation(
		context.Background(), reservationRoot, "", policy.TaskEphemeral, "minimal", "fixture", plan, 1, time.Second,
	)
	if err != nil || session == nil {
		t.Fatalf("acquire reservation: %v", err)
	}
	const port = 23_747
	lease, err := AcquirePortLease(portRoot, port, "fixture", port, port)
	if err != nil {
		t.Fatal(err)
	}
	// The launcher stalls on a read of its standard input and exits only once
	// the test closes the other end. End of file is level-triggered: it reaches
	// the launcher however late the host schedules its shell, so nothing here
	// depends on observing the launcher's state before releasing it. A stop
	// signal answered by a continue was edge-triggered, which forced the test to
	// poll the process table against a wall-clock deadline before it could
	// safely send the continue.
	release, holdOpen, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holdOpen.Close() }() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
	lifetime := stalledLifetimeHandshakeRetainsOwnershipUntilLauncherExitStep1(t, root, release, session, lease)
	defer func() {
		if lifetime.command.Process != nil {
			_ = lifetime.command.Process.Kill() //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
		}
	}()
	stalledLifetimeHandshakeRetainsOwnershipUntilLauncherExitChecks2(t, session, lease, reservationRoot)
	if competitor, acquireError := AcquirePortLease(portRoot, port, "competitor", port, port); acquireError == nil {
		if releasePortLeaseError := ReleasePortLease(portRoot, competitor); releasePortLeaseError != nil {
			t.Fatalf("ReleasePortLease: %v", releasePortLeaseError)
		}
		t.Fatal("stalled launcher port was released")
	}
	stalledLifetimeHandshakeRetainsOwnershipUntilLauncherExitChecks(t, holdOpen, lifetime, reservationRoot)
	competitor, err := AcquirePortLease(portRoot, port, "competitor", port, port)
	if err != nil {
		t.Fatalf("exited launcher port was not reclaimed: %v", err)
	}
	if err = ReleasePortLease(portRoot, competitor); err != nil {
		t.Fatal(err)
	}
}

// stalledLifetimeHandshakeRetainsOwnershipUntilLauncherExitChecks is the checks TestStalledLifetimeHandshakeRetainsOwnershipUntilLauncherExit makes.
func stalledLifetimeHandshakeRetainsOwnershipUntilLauncherExitChecks(t *testing.T, holdOpen *os.File, lifetime *supervisedLifetime, reservationRoot string) {
	t.Helper()

	var err error
	// Releasing the launcher is the only way it exits, so its exit is awaited
	// without a deadline of its own: a hang is reported by the test binary's
	// timeout, and no scheduling delay can turn a correct run into a failure.
	if err = holdOpen.Close(); err != nil {
		t.Fatal(err)
	}
	if exitError := <-lifetime.exited; exitError != nil {
		t.Fatalf("released launcher did not exit cleanly: %v", exitError)
	}
	if totals, statusError := ReservationStatus(context.Background(), reservationRoot); statusError != nil || totals.ActiveOwners != 0 {
		t.Fatalf("exited launcher reservation was not reclaimed: totals=%+v error=%v", totals, statusError)
	}
}

// stalledLifetimeHandshakeRetainsOwnershipUntilLauncherExitChecks2 is the checks TestStalledLifetimeHandshakeRetainsOwnershipUntilLauncherExit makes.
func stalledLifetimeHandshakeRetainsOwnershipUntilLauncherExitChecks2(t *testing.T, session *Session, lease *PortLease, reservationRoot string) {
	t.Helper()

	var err error
	if err = errors.Join(abandonReservationIdentity(session), abandonPortLeaseIdentity(lease)); err != nil {
		t.Fatal(err)
	}
	if totals, statusError := ReservationStatus(context.Background(), reservationRoot); statusError != nil || totals.ActiveOwners != 1 {
		t.Fatalf("stalled launcher reservation was released: totals=%+v error=%v", totals, statusError)
	}
}

// stalledLifetimeHandshakeRetainsOwnershipUntilLauncherExitStep1 is one step of TestStalledLifetimeHandshakeRetainsOwnershipUntilLauncherExit.
func stalledLifetimeHandshakeRetainsOwnershipUntilLauncherExitStep1(t *testing.T, root string, release *os.File, session *Session, lease *PortLease) *supervisedLifetime {
	t.Helper()

	var err error
	launcher := filepath.Join(root, "stalled-launcher")
	if err = os.WriteFile(launcher, []byte("#!/bin/sh\nread -r _\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	lifetime, launchError := startSupervisedLifetimeWithLauncher(
		system.Production, context.Background(), RunConfig{ChildStdin: release}, "/bin/true", os.Environ(), launcher,
		10*time.Millisecond, session.identityLock, lease.identityLock,
	)
	if closeError := release.Close(); closeError != nil {
		t.Fatalf("release.Close: %v", closeError)
	}
	if lifetime == nil || launchError == nil {
		t.Fatalf("stalled launcher result lifetime=%v error=%v", lifetime, launchError)
	}

	return lifetime
}

func TestLifetimeLauncherRequiresParentCapability(t *testing.T) {
	t.Parallel()

	if lifetimeLauncherInputsAuthorized([]string{"hippo", lifetimeLauncherArgument, "", "/bin/true"}, []string{
		lifetimeLauncherEnvironment + "=1",
		lifetimeCapabilityEnvironment + "=0123456789abcdef0123456789abcdef",
	}, false, false) {
		t.Fatal("launcher mode accepted an invocation without parent capability pipes")
	}
}

type neverLifetimeReader struct{}

func (*neverLifetimeReader) Read([]byte) (int, error) {
	select {}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestAbandonedLocalHandlesPermitLaterSameProcessReclaim(t *testing.T) {
	root := t.TempDir()
	reservationRoot := filepath.Join(root, "reservation")
	portRoot := filepath.Join(root, "ports")
	plan := ReservationPlan{
		Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
		Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
	}
	session, err := AcquireReservation(
		context.Background(), reservationRoot, "", policy.TaskEphemeral, "minimal", "fixture", plan, 1, time.Second,
	)
	if err != nil || session == nil {
		t.Fatalf("acquire reservation: %v", err)
	}
	const port = 23_744
	lease, err := AcquirePortLease(portRoot, port, "fixture", port, port)
	if err != nil {
		t.Fatalf("acquire port: %v", err)
	}
	holder := abandonedLocalHandlesPermitLaterSameProcessReclaimStep1(t, session, lease, reservationRoot)
	if competitor, acquireError := AcquirePortLease(portRoot, port, "competitor", port, port); acquireError == nil {
		if releasePortLeaseError := ReleasePortLease(portRoot, competitor); releasePortLeaseError != nil {
			t.Fatalf("ReleasePortLease: %v", releasePortLeaseError)
		}
		t.Fatal("live holder port was reclaimed")
	}
	abandonedLocalHandlesPermitLaterSameProcessReclaimChecks(t, holder, reservationRoot)
	competitor, err := AcquirePortLease(portRoot, port, "competitor", port, port)
	if err != nil {
		t.Fatalf("retired holder port was not reclaimed: %v", err)
	}
	if err = ReleasePortLease(portRoot, competitor); err != nil {
		t.Fatal(err)
	}
}

// abandonedLocalHandlesPermitLaterSameProcessReclaimChecks is the checks TestAbandonedLocalHandlesPermitLaterSameProcessReclaim makes.
func abandonedLocalHandlesPermitLaterSameProcessReclaimChecks(t *testing.T, holder *retainedHolder, reservationRoot string) {
	t.Helper()

	var err error
	if err = holder.release(); err != nil {
		t.Fatal(err)
	}
	if totals, statusError := ReservationStatus(context.Background(), reservationRoot); statusError != nil || totals.ActiveOwners != 0 {
		t.Fatalf("retired holder reservation was not reclaimed: totals=%+v error=%v", totals, statusError)
	}
}

// abandonedLocalHandlesPermitLaterSameProcessReclaimStep1 is one step of TestAbandonedLocalHandlesPermitLaterSameProcessReclaim.
func abandonedLocalHandlesPermitLaterSameProcessReclaimStep1(t *testing.T, session *Session, lease *PortLease, reservationRoot string) *retainedHolder {
	t.Helper()

	var err error
	holder := newRetainedHolder(t)
	if err = holder.start(session.identityLock, lease.identityLock); err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(abandonReservationIdentity(session), abandonPortLeaseIdentity(lease)); err != nil {
		t.Fatalf("abandon local handles: %v", err)
	}
	if totals, statusError := ReservationStatus(context.Background(), reservationRoot); statusError != nil || totals.ActiveOwners != 1 {
		t.Fatalf("live holder reservation was not retained: totals=%+v error=%v", totals, statusError)
	}

	return holder
}

func TestTokenizedPortIdentityCorruptionFailClosed(t *testing.T) {
	t.Parallel()

	for _, fault := range []string{"missing", "replaced"} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			const port = 23_745
			lease, err := AcquirePortLease(root, port, "fixture", port, port)
			if err != nil {
				t.Fatal(err)
			}
			markerPath := filepath.Join(lease.Path, "owner.json")
			markerBefore, err := os.ReadFile(markerPath)
			if err != nil {
				t.Fatal(err)
			}
			identityPath := filepath.Join(lease.Path, "identity.lock")
			if fault == "replaced" {
				if err = os.Rename(identityPath, identityPath+".original"); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(identityPath, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			} else if err = os.Remove(identityPath); err != nil {
				t.Fatal(err)
			}
			if competitor, acquireError := AcquirePortLease(root, port, "competitor", port, port); acquireError == nil {
				if releasePortLeaseError := ReleasePortLease(root, competitor); releasePortLeaseError != nil {
					t.Fatalf("ReleasePortLease: %v", releasePortLeaseError)
				}
				t.Fatal("corrupt tokenized identity was reclaimed")
			}
			tokenizedPortIdentityCorruptionFailClosedStep1(t, markerPath, markerBefore, root, lease)
		})
	}
}

// tokenizedPortIdentityCorruptionFailClosedStep1 is one step of TestTokenizedPortIdentityCorruptionFailClosed.
func tokenizedPortIdentityCorruptionFailClosedStep1(t *testing.T, markerPath string, markerBefore []byte, root string, lease *PortLease) {
	t.Helper()

	markerAfter, err := os.ReadFile(markerPath)
	if err != nil || string(markerAfter) != string(markerBefore) {
		t.Fatalf("corrupt tokenized marker changed: error=%v", err)
	}
	if err = ReleasePortLease(root, lease); err != nil {
		t.Fatal(err)
	}
}

func TestStaleSameProcessPortHandleCannotReleaseReplacement(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	const port = 23_746
	oldLease, err := AcquirePortLease(root, port, "fixture", port, port)
	if err != nil {
		t.Fatal(err)
	}
	staleHandle := *oldLease
	if err = ReleasePortLease(root, oldLease); err != nil {
		t.Fatal(err)
	}
	replacement, err := AcquirePortLease(root, port, "fixture", port, port)
	if err != nil {
		t.Fatal(err)
	}
	if err = ReleasePortLease(root, &staleHandle); err == nil {
		t.Fatal("stale handle released a replacement lease")
	}
	if err = ReleasePortLease(root, replacement); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyTokenlessPortMarkerCompatibility(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	const livePort = 23_748
	livePath := filepath.Join(root, "23748.lock")
	if err := os.Mkdir(livePath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeLeaseOwner(livePath, leaseOwner{
		SchemaVersion: 1, PID: os.Getpid(), Port: livePort, Owner: "legacy",
	}); err != nil {
		t.Fatal(err)
	}
	if competitor, err := AcquirePortLease(root, livePort, "competitor", livePort, livePort); err == nil {
		if err := ReleasePortLease(root, competitor); err != nil {
			t.Fatalf("ReleasePortLease: %v", err)
		}
		t.Fatal("live tokenless port marker was reclaimed")
	}
	const stalePort = 23_749
	stalePath := filepath.Join(root, "23749.lock")
	if err := os.Mkdir(stalePath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeLeaseOwner(stalePath, leaseOwner{
		SchemaVersion: 1, PID: 1 << 30, Port: stalePort, Owner: "legacy",
	}); err != nil {
		t.Fatal(err)
	}
	competitor, err := AcquirePortLease(root, stalePort, "competitor", stalePort, stalePort)
	if err != nil {
		t.Fatalf("positively stale tokenless port marker was not reclaimed: %v", err)
	}
	if err = ReleasePortLease(root, competitor); err != nil {
		t.Fatal(err)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestLegacySchemaOnePIDOnlyOwnershipCompatibility(t *testing.T) {
	const legacyToken = "0123456789abcdef0123456789abcdef"
	plan := ReservationPlan{
		Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
		Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
	}
	seed := func(t *testing.T, root, class string, pid int) string {
		t.Helper()
		legacySchemaOnePIDOnlyOwnershipCompatibilityChecks(t, root)
		owner := leaseOwner{
			SchemaVersion: 1, PID: pid, Token: legacyToken, Class: policy.RecordedClass(policy.TaskClass(class)),
		}
		return legacySchemaOnePIDOnlyOwnershipCompatibilityStep1(t, class, root, owner)
	}
	//nolint:paralleltest // Each case replaces package-level state that a parallel test would observe.
	for _, class := range []string{"heavy", "service"} {
		t.Run(class, func(t *testing.T) {
			liveRoot := filepath.Join(t.TempDir(), "live")
			livePath := seed(t, liveRoot, class, os.Getpid())
			before, err := os.ReadFile(livePath)
			if err != nil {
				t.Fatal(err)
			}
			reservation, takeoverError := AcquireReservation(
				context.Background(), liveRoot, "", policy.TaskEphemeral, "minimal", "replacement", plan, 1, 0,
			)
			if reservation != nil {
				if releaseReservationError := ReleaseReservation(liveRoot, reservation); releaseReservationError != nil {
					t.Fatalf("ReleaseReservation: %v", releaseReservationError)
				}
			}
			legacySchemaOnePIDOnlyOwnershipCompatibilityStep3(t, livePath, reservation, takeoverError, before, class)
			if class == "heavy" {
				legacySchemaOnePIDOnlyOwnershipCompatibilityStep4(t, liveRoot)
			} else if !InheritedSession(liveRoot, legacyToken) {
				t.Fatal("live legacy service ownership was not inheritable")
			}
			legacySchemaOnePIDOnlyOwnershipCompatibilityStep2(t, seed, class, plan)
		})
	}
}

// legacySchemaOnePIDOnlyOwnershipCompatibilityStep1 is one step of TestLegacySchemaOnePIDOnlyOwnershipCompatibility.
func legacySchemaOnePIDOnlyOwnershipCompatibilityStep1(t *testing.T, class, root string, owner leaseOwner) string {
	t.Helper()

	if class == "heavy" {
		path := filepath.Join(root, "heavy.lock")
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeLeaseOwner(path, owner); err != nil {
			t.Fatal(err)
		}

		return filepath.Join(path, "owner.json")
	}
	path, err := writeSessionRecord(root, owner)
	if err != nil {
		t.Fatal(err)
	}

	return path
}

// legacySchemaOnePIDOnlyOwnershipCompatibilityChecks is the checks TestLegacySchemaOnePIDOnlyOwnershipCompatibility makes.
func legacySchemaOnePIDOnlyOwnershipCompatibilityChecks(t *testing.T, root string) {
	t.Helper()

	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeCoordinationMarker(root, coordinationMarker{
		SchemaVersion: coordinationSchemaVersion, Mode: coordinationModeExclusive,
	}); err != nil {
		t.Fatal(err)
	}
}

// legacySchemaOnePIDOnlyOwnershipCompatibilityStep2 is one step of TestLegacySchemaOnePIDOnlyOwnershipCompatibility.
func legacySchemaOnePIDOnlyOwnershipCompatibilityStep2(t *testing.T, seed func(t *testing.T, root, class string, pid int) string, class string, plan ReservationPlan) {
	t.Helper()

	var err error
	var reservation *Session
	var takeoverError error

	staleCompatibilityRoot := filepath.Join(t.TempDir(), "stale-compatibility")
	seed(t, staleCompatibilityRoot, class, 1<<30)
	compatibilityClass := policy.TaskEphemeral
	if class == "service" {
		compatibilityClass = policy.TaskService
	}
	compatibility, compatibilityError := AcquireSession(
		context.Background(), staleCompatibilityRoot, "", compatibilityClass, 0,
	)
	if compatibilityError != nil || compatibility == nil {
		t.Fatalf("stale legacy %s ownership was not reclaimed by compatibility: %v", class, compatibilityError)
	}
	if err = ReleaseSession(staleCompatibilityRoot, compatibility); err != nil {
		t.Fatal(err)
	}

	staleReservationRoot := filepath.Join(t.TempDir(), "stale-reservation")
	seed(t, staleReservationRoot, class, 1<<30)
	reservation, takeoverError = AcquireReservation(
		context.Background(), staleReservationRoot, "", policy.TaskEphemeral, "minimal", "replacement", plan, 1, time.Second,
	)
	if takeoverError != nil || reservation == nil {
		t.Fatalf("stale legacy %s ownership was not reclaimed by reservation takeover: %v", class, takeoverError)
	}
	if err = ReleaseReservation(staleReservationRoot, reservation); err != nil {
		t.Fatal(err)
	}
}

// legacySchemaOnePIDOnlyOwnershipCompatibilityStep3 is one step of TestLegacySchemaOnePIDOnlyOwnershipCompatibility.
func legacySchemaOnePIDOnlyOwnershipCompatibilityStep3(t *testing.T, livePath string, reservation *Session, takeoverError error, before []byte, class string) {
	t.Helper()

	after, readError := os.ReadFile(livePath)
	if reservation != nil || !IsCoordinationProtocolMismatch(takeoverError) || readError != nil || !bytes.Equal(before, after) {
		t.Fatalf("live legacy %s ownership was not retained: session=%v takeover=%v read=%v", class, reservation != nil, takeoverError, readError)
	}
}

// legacySchemaOnePIDOnlyOwnershipCompatibilityStep4 is one step of TestLegacySchemaOnePIDOnlyOwnershipCompatibility.
func legacySchemaOnePIDOnlyOwnershipCompatibilityStep4(t *testing.T, liveRoot string) {
	t.Helper()

	competitor, acquireError := AcquireSession(context.Background(), liveRoot, "", policy.TaskTransactional, 0)
	if competitor != nil {
		if releaseSessionError := ReleaseSession(liveRoot, competitor); releaseSessionError != nil {
			t.Fatalf("ReleaseSession: %v", releaseSessionError)
		}
	}
	if competitor != nil || acquireError != nil {
		t.Fatalf("live legacy heavy ownership admitted a competitor: %v", acquireError)
	}
}

// inodeKey identifies one file by the device and inode it lives on. The key is
// textual because the two fields are signed on Darwin and unsigned on Linux, and
// a formatted key compares them without a conversion that is only safe by
// accident.
func inodeKey(status unix.Stat_t) string {
	return fmt.Sprintf("%d:%d", status.Dev, status.Ino)
}

// coordinationInodes collects every file living under the given coordination
// roots. A payload descriptor pointing at one of them was inherited from the
// launcher; anything else belongs to the payload itself.
func coordinationInodes(roots string) (map[string]struct{}, error) {
	owned := map[string]struct{}{}

	for _, root := range filepath.SplitList(roots) {
		if root == "" {
			continue
		}

		walkError := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				// A root the fixture has not finished populating is not a probe
				// failure; the emptiness check downstream catches a root that
				// never appears.
				return nil //nolint:nilerr // Absent coordination state is an expected walk outcome here.
			}
			if entry.IsDir() {
				return nil
			}

			var status unix.Stat_t
			if statError := unix.Stat(path, &status); statError != nil {
				// A file that disappeared between the walk and the stat cannot be
				// the target of an inherited descriptor.
				return nil //nolint:nilerr // A vanished coordination file is not a probe failure.
			}
			owned[inodeKey(status)] = struct{}{}

			return nil
		})
		if walkError != nil {
			return nil, walkError
		}
	}

	return owned, nil
}

// inheritedCoordinationDescriptors counts the payload descriptors that point at
// a coordination-owned file, and unlocks each one so a real leak also breaks the
// ownership assertions the fixture makes afterwards.
func inheritedCoordinationDescriptors(private map[string]struct{}) int {
	inherited := 0

	for descriptor := 3; descriptor < 32; descriptor++ {
		var status unix.Stat_t
		if unix.Fstat(descriptor, &status) != nil {
			continue
		}
		if _, owned := private[inodeKey(status)]; !owned {
			continue
		}
		inherited++
		_ = unix.Flock(descriptor, unix.LOCK_UN) //nolint:errcheck // Teardown in this step: its result is already decided, and the code under test may have released it.
	}

	return inherited
}

//nolint:paralleltest // The test changes the test process's own process group.
func TestLifetimeIdentityPayloadHelper(t *testing.T) {
	if os.Getenv("HIPPO_LIFETIME_IDENTITY_KEEPER") == "1" { //nolint:nestif // This isolated helper owns its descendant startup, report, and bounded teardown.
		// The keeper ignores TERM like its shell, so only the retirement grace can end it.
		signal.Ignore(syscall.SIGTERM)
		// The descendant must outlive this helper test function, so its context never cancels.
		descendant := exec.CommandContext(context.WithoutCancel(t.Context()), "/bin/sh", "-c", "trap '' TERM; while :; do sleep 1; done")
		if err := descendant.Start(); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Setpgid(0, 0); err != nil {
			_ = descendant.Process.Kill() //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
			_ = descendant.Wait()         //nolint:errcheck // Reaping a child that was killed or failed reports that as an error, which this test expects.
			t.Fatal(err)
		}
		pids := strconv.Itoa(os.Getpid()) + " " + strconv.Itoa(descendant.Process.Pid)
		if err := os.WriteFile(os.Getenv("HIPPO_IDENTITY_KEEPER_PIDS"), []byte(pids), 0o600); err != nil {
			_ = descendant.Process.Kill() //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
			_ = descendant.Wait()         //nolint:errcheck // Reaping a child that was killed or failed reports that as an error, which this test expects.
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			if _, err := os.Stat(os.Getenv("HIPPO_IDENTITY_KEEPER_RELEASE")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				_ = descendant.Process.Kill() //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
				_ = descendant.Wait()         //nolint:errcheck // Reaping a child that was killed or failed reports that as an error, which this test expects.
				t.Fatal("identity keeper release timed out")
			}
			time.Sleep(time.Millisecond)
		}
		if err := descendant.Wait(); err == nil {
			t.Fatal("identity keeper descendant was not terminated")
		}

		return
	}
	if lifetimeIdentityPayloadHelperStep2(t) {
		return
	}
	lifetimeIdentityPayloadHelperStep1(t)
}

// lifetimeIdentityPayloadHelperStep1 is one step of TestLifetimeIdentityPayloadHelper.
func lifetimeIdentityPayloadHelperStep1(t *testing.T) {
	t.Helper()

	// Counting every descriptor that merely accepts an unlock says nothing about
	// inheritance: a payload's own runtime descriptors accept it too, and on
	// Linux the Go runtime holds four of them (a cgroup file, an eventpoll, an
	// eventfd, and a pidfd). The launcher's private descriptors are identified by
	// the files they point at instead, so this counts inheritance and nothing
	// else, then still attempts the unlock so a real leak also breaks the
	// ownership assertions downstream.
	private, inodeError := coordinationInodes(os.Getenv("HIPPO_LIFETIME_PRIVATE_ROOTS"))
	if inodeError != nil {
		t.Fatal(inodeError)
	}
	if len(private) == 0 {
		// A probe that knows no private descriptor cannot witness a leak, so it
		// must fail loudly rather than report a vacuous zero.
		if err := os.WriteFile(os.Getenv("HIPPO_IDENTITY_RESULT"), []byte("no-private-descriptors"), 0o600); err != nil {
			t.Fatal(err)
		}

		return
	}
	result := strconv.Itoa(inheritedCoordinationDescriptors(private))
	if os.Getenv("HIPPO_LIFETIME_REPORT_FORGE") == "1" {
		if _, err := unix.Write(3, []byte("{\"processGroup\":1}\n")); err == nil {
			result += ":wrote"
		} else {
			result += ":closed"
		}
	}
	if err := os.WriteFile(os.Getenv("HIPPO_IDENTITY_RESULT"), []byte(result), 0o600); err != nil {
		t.Fatal(err)
	}
}

// lifetimeIdentityPayloadHelperStep2 is one step of TestLifetimeIdentityPayloadHelper.
func lifetimeIdentityPayloadHelperStep2(t *testing.T) bool {
	t.Helper()

	if os.Getenv("HIPPO_LIFETIME_IDENTITY_PAYLOAD") != "1" {
		return true
	}
	if keeperPIDs := os.Getenv("HIPPO_IDENTITY_KEEPER_PIDS"); keeperPIDs != "" { //nolint:nestif // The helper owns bounded startup and cleanup of its nested descendant fixture.
		//nolint:gosec // The fixture invokes only the current test binary with fixed arguments.
		// The keeper must outlive this helper test function, so its context never cancels.
		keeper := exec.CommandContext(context.WithoutCancel(t.Context()), os.Args[0], "-test.run=^TestLifetimeIdentityPayloadHelper$", "-test.v=false")
		keeper.Env = withEnvironment(os.Environ(), "HIPPO_LIFETIME_IDENTITY_KEEPER", "1")
		if err := keeper.Start(); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			if data, err := os.ReadFile(keeperPIDs); err == nil && len(data) > 0 {
				break
			}
			if time.Now().After(deadline) {
				_ = keeper.Process.Kill() //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
				t.Fatal("identity keeper did not report its process")
			}
			time.Sleep(time.Millisecond)
		}
	} else {
		// The descendant must outlive this helper test function, so its context never cancels.
		descendant := exec.CommandContext(context.WithoutCancel(t.Context()), "/bin/sh", "-c", "sleep 0.4")
		if err := descendant.Start(); err != nil {
			t.Fatal(err)
		}
	}

	return false
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestPayloadCannotInheritLifetimeIdentityDescriptors(t *testing.T) {
	//nolint:paralleltest // Each case replaces package-level state that a parallel test would observe.
	for index, mode := range []string{"ordinary", "inherited"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			reservationRoot := filepath.Join(root, "reservation")
			portRoot := filepath.Join(root, "ports")
			plan := ReservationPlan{
				Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
				Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
			}
			payloadCannotInheritLifetimeIdentityDescriptorsStep2(t, mode, reservationRoot, plan, root, portRoot, index)
		})
	}
}

// payloadCannotInheritLifetimeIdentityDescriptorsStep2 is one step of TestPayloadCannotInheritLifetimeIdentityDescriptors.
func payloadCannotInheritLifetimeIdentityDescriptorsStep2(t *testing.T, mode, reservationRoot string, plan ReservationPlan, root, portRoot string, index int) {
	t.Helper()

	var base *Session
	var err error
	environment := append([]string{}, os.Environ()...)
	if mode == "inherited" {
		base, err = AcquireReservation(
			context.Background(), reservationRoot, "", policy.TaskEphemeral, "minimal", "fixture", plan, 1, time.Second,
		)
		if err != nil || base == nil {
			t.Fatalf("base reservation: %v", err)
		}
		environment = append(environment, "HIPPO_SESSION="+base.Token)
	}
	resultPath := filepath.Join(root, "payload-result")
	environment = append(environment,
		"HIPPO_LIFETIME_IDENTITY_PAYLOAD=1", "HIPPO_IDENTITY_RESULT="+resultPath,
		"HIPPO_LIFETIME_PRIVATE_ROOTS="+reservationRoot+string(os.PathListSeparator)+portRoot,
	)
	policyValue := policy.DefaultPolicy()
	policyValue.AdmissionWindow = evidenceDecidesAdmission
	policyValue.LeaseWait = 50 * time.Millisecond
	policyValue.SampleInterval = 10 * time.Millisecond
	port := 23_760 + index
	type runResult struct {
		code int
		err  error
	}
	done := make(chan runResult, 1)
	go func() {
		code, runError := Run(context.Background(), RunConfig{
			Command: os.Args[0], Arguments: []string{"-test.run=^TestLifetimeIdentityPayloadHelper$", "-test.v=false"},
			TaskClass: policy.TaskEphemeral, EvidenceRoot: reservationRoot, Environment: environment,
			Collector: &controlledRunCollector{}, Policy: policyValue,
			Resolution:        policy.Resolution{RequestedProfile: "minimal", ResolvedProfile: "minimal", Concurrency: 1},
			ReservationPolicy: ReservationPolicy{Enabled: true, MaxActiveOwners: 1}, ReservationPlan: plan,
			LeasePort: port, LeaseMinimum: port, LeaseMaximum: port, LeaseOwner: "fixture", PortLeaseRoot: portRoot,
			ChildStdin: nil, ChildStdout: os.Stdout, ChildStderr: os.Stderr,
		})
		done <- runResult{code: code, err: runError}
	}()
	payloadResult := payloadCannotInheritLifetimeIdentityDescriptorsStep1(t, resultPath)
	totals, statusError := ReservationStatus(context.Background(), reservationRoot)
	competitor, portError := AcquirePortLease(portRoot, port, "competitor", port, port)
	if competitor != nil {
		if err := ReleasePortLease(portRoot, competitor); err != nil {
			t.Fatalf("ReleasePortLease: %v", err)
		}
	}
	result := <-done
	payloadCannotInheritLifetimeIdentityDescriptorsChecks(t, base, reservationRoot, payloadResult, statusError, totals, portError)
	if result.err != nil || result.code != 0 {
		t.Fatalf("guard result code=%d error=%v", result.code, result.err)
	}
}

// payloadCannotInheritLifetimeIdentityDescriptorsChecks is the checks TestPayloadCannotInheritLifetimeIdentityDescriptors makes.
func payloadCannotInheritLifetimeIdentityDescriptorsChecks(t *testing.T, base *Session, reservationRoot string, payloadResult []byte, statusError error, totals ReservationTotals, portError error) {
	t.Helper()

	if base != nil {
		if releaseError := ReleaseReservation(reservationRoot, base); releaseError != nil {
			t.Fatal(releaseError)
		}
	}
	if string(payloadResult) != "0" {
		t.Fatalf("payload inherited %s launcher identity descriptors", payloadResult)
	}
	if statusError != nil || totals.ActiveOwners != 1 {
		t.Fatalf("payload released reservation ownership: totals=%+v error=%v", totals, statusError)
	}
	if portError == nil {
		t.Fatal("payload released port ownership")
	}
}

// payloadCannotInheritLifetimeIdentityDescriptorsStep1 is one step of TestPayloadCannotInheritLifetimeIdentityDescriptors.
func payloadCannotInheritLifetimeIdentityDescriptorsStep1(t *testing.T, resultPath string) []byte {
	t.Helper()

	var err error
	deadline := time.Now().Add(3 * time.Second)
	var payloadResult []byte
	for {
		payloadResult, err = os.ReadFile(resultPath)
		if err == nil && len(payloadResult) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("payload did not report descriptor result: %v", err)
		}
		time.Sleep(time.Millisecond)
	}

	return payloadResult
}

//nolint:paralleltest // The test installs or sends process-wide signals that a parallel test would receive.
func TestFailedActivationReportRetainsLauncherIdentity(t *testing.T) { //nolint:cyclop,funlen,gocognit,gocyclo,maintidx // One regression checks launcher activation, descendants, retained identities, and later recovery.
	root := t.TempDir()
	reservationRoot := filepath.Join(root, "reservation")
	portRoot := filepath.Join(root, "ports")
	plan := ReservationPlan{
		Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
		Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
	}
	session, err := AcquireReservation(
		context.Background(), reservationRoot, "", policy.TaskEphemeral, "minimal", "fixture", plan, 1, time.Second,
	)
	if err != nil || session == nil {
		t.Fatalf("reservation acquire: %v", err)
	}
	const port = 23_769
	lease, err := AcquirePortLease(portRoot, port, "fixture", port, port)
	if err != nil {
		t.Fatal(err)
	}
	reportReader, reportWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	filler := make([]byte, 4096)
	fillProgress := make(chan struct{}, 1)
	fillDone := make(chan error, 1)
	go func() {
		for {
			if _, writeError := reportWriter.Write(filler); writeError != nil {
				fillDone <- writeError

				return
			}
			select {
			case fillProgress <- struct{}{}:
			default:
			}
		}
	}()
	quiet := time.NewTimer(20 * time.Millisecond)
	for {
		select {
		case <-fillProgress:
			if !quiet.Stop() {
				<-quiet.C
			}
			quiet.Reset(20 * time.Millisecond)
		case fillError := <-fillDone:
			t.Fatalf("report filler stopped before the pipe was full: %v", fillError)
		case <-quiet.C:
			goto reportPipeFull
		}
	}
reportPipeFull:
	capabilityReader, capabilityWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	capability := "0123456789abcdef0123456789abcdef"
	if _, err = capabilityWriter.WriteString(capability); err != nil {
		t.Fatal(err)
	}
	if closeError := capabilityWriter.Close(); closeError != nil {
		t.Fatalf("capabilityWriter.Close: %v", closeError)
	}
	resultPath := filepath.Join(root, "failed-report-payload")
	keeperPIDsPath := filepath.Join(root, "failed-report-keeper-pids")
	keeperReleasePath := filepath.Join(root, "failed-report-keeper-release")
	//nolint:gosec // The fixture invokes only the current test binary with fixed arguments.
	command := exec.CommandContext(t.Context(),
		os.Args[0], lifetimeLauncherArgument, "", os.Args[0],
		"-test.run=^TestLifetimeIdentityPayloadHelper$", "-test.v=false",
	)
	command.Env = withEnvironment(os.Environ(), lifetimeLauncherEnvironment, "1")
	command.Env = withEnvironment(command.Env, lifetimeCapabilityEnvironment, capability)
	command.Env = withEnvironment(command.Env, "HIPPO_LIFETIME_IDENTITY_PAYLOAD", "1")
	command.Env = withEnvironment(command.Env, "HIPPO_IDENTITY_RESULT", resultPath)
	command.Env = withEnvironment(
		command.Env, "HIPPO_LIFETIME_PRIVATE_ROOTS", reservationRoot+string(os.PathListSeparator)+portRoot,
	)
	command.Env = withEnvironment(command.Env, "HIPPO_IDENTITY_KEEPER_PIDS", keeperPIDsPath)
	command.Env = withEnvironment(command.Env, "HIPPO_IDENTITY_KEEPER_RELEASE", keeperReleasePath)
	// A one-second grace keeps the retained window observable: the keeper ignores TERM, so it outlives the window.
	command.Env = withEnvironment(command.Env, lifetimeGraceEnvironment, "1000000000")
	command.ExtraFiles = []*os.File{reportWriter, capabilityReader, session.identityLock, lease.identityLock}
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	if closeError := capabilityReader.Close(); closeError != nil {
		t.Fatalf("capabilityReader.Close: %v", closeError)
	}
	deadline := time.Now().Add(3 * time.Second)
	var payloadResult []byte
	for {
		payloadResult, err = os.ReadFile(resultPath)
		if err == nil && len(payloadResult) > 0 {
			break
		}
		if time.Now().After(deadline) {
			if closeError := reportReader.Close(); closeError != nil {
				t.Fatalf("reportReader.Close: %v", closeError)
			}
			_ = command.Process.Kill() //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
			_ = command.Wait()         //nolint:errcheck // Reaping a child that was killed or failed reports that as an error, which this test expects.
			t.Fatalf("failed-report payload did not start: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	keeperPIDsData, err := os.ReadFile(keeperPIDsPath)
	if err != nil {
		t.Fatal(err)
	}
	keeperPIDs := strings.Fields(string(keeperPIDsData))
	if len(keeperPIDs) != 2 {
		t.Fatalf("invalid identity keeper process report: %q", keeperPIDsData)
	}
	keeperPID, err := strconv.Atoi(keeperPIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	descendantPID, err := strconv.Atoi(keeperPIDs[1])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if writeFileError := os.WriteFile(keeperReleasePath, []byte("release"), 0o600); writeFileError != nil {
			t.Errorf("os.WriteFile: %v", writeFileError)
		}
		_ = syscall.Kill(keeperPID, syscall.SIGKILL)     //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
		_ = syscall.Kill(descendantPID, syscall.SIGKILL) //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
	})
	if err = errors.Join(abandonReservationIdentity(session), abandonPortLeaseIdentity(lease)); err != nil {
		t.Fatal(err)
	}
	if closeError := reportReader.Close(); closeError != nil {
		t.Fatalf("reportReader.Close: %v", closeError)
	}
	<-fillDone //nolint:errcheck // This waits for the goroutine to finish; the value it reports is not what this test asserts.
	if closeError := reportWriter.Close(); closeError != nil {
		t.Fatalf("reportWriter.Close: %v", closeError)
	}
	launcherExited := make(chan error, 1)
	go func() { launcherExited <- command.Wait() }()
	select {
	case waitError := <-launcherExited:
		if writeFileError := os.WriteFile(keeperReleasePath, []byte("release"), 0o600); writeFileError != nil {
			t.Fatalf("os.WriteFile: %v", writeFileError)
		}
		t.Fatalf("launcher exited before positive group retirement: %v", waitError)
	case <-time.After(100 * time.Millisecond):
	}
	totals, statusError := ReservationStatus(context.Background(), reservationRoot)
	portCompetitor, portError := AcquirePortLease(portRoot, port, "competitor", port, port)
	if portCompetitor != nil {
		if releasePortLeaseError := ReleasePortLease(portRoot, portCompetitor); releasePortLeaseError != nil {
			t.Fatalf("ReleasePortLease: %v", releasePortLeaseError)
		}
	}
	if string(payloadResult) != "0" {
		t.Fatalf("failed-report payload unlocked %s launcher identity descriptors", payloadResult)
	}
	if statusError != nil || totals.ActiveOwners != 1 || portError == nil {
		t.Fatalf("failed activation reporting released ownership early: totals=%+v status=%v port=%v", totals, statusError, portError)
	}
	if err = os.WriteFile(keeperReleasePath, []byte("release"), 0o600); err != nil {
		t.Fatal(err)
	}
	var waitError error
	select {
	case waitError = <-launcherExited:
	case <-time.After(3 * time.Second):
		t.Fatal("launcher did not retire after its process group became empty")
	}
	if waitError == nil {
		t.Fatal("launcher unexpectedly succeeded after activation report failure")
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		totals, statusError = ReservationStatus(context.Background(), reservationRoot)
		portCompetitor, portError = AcquirePortLease(portRoot, port, "competitor", port, port)
		if statusError == nil && totals.ActiveOwners == 0 && portError == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("failed activation ownership did not reconcile: totals=%+v status=%v port=%v", totals, statusError, portError)
		}
		time.Sleep(time.Millisecond)
	}
	if err = ReleasePortLease(portRoot, portCompetitor); err != nil {
		t.Fatal(err)
	}
}

//nolint:paralleltest // The test installs or sends process-wide signals that a parallel test would receive.
func TestRunFailedActivationReportRetainsLauncherIdentity(t *testing.T) { //nolint:cyclop,funlen,gocognit,gocyclo,maintidx // One regression checks Run, retained identities, competing admission, and later reclamation.
	root := t.TempDir()
	reservationRoot := filepath.Join(root, "reservation")
	portRoot := filepath.Join(root, "ports")
	resultPath := filepath.Join(root, "run-failed-report-payload")
	keeperPIDsPath := filepath.Join(root, "run-failed-report-keeper-pids")
	keeperReleasePath := filepath.Join(root, "run-failed-report-keeper-release")
	var lifetime *supervisedLifetime
	starter := func(
		_ context.Context, config RunConfig, executable string, environment []string, identities ...*os.File,
	) (*supervisedLifetime, error) {
		reportReader, reportWriter, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		filler := make([]byte, 4096)
		fillProgress := make(chan struct{}, 1)
		fillDone := make(chan error, 1)
		go func() {
			for {
				if _, writeError := reportWriter.Write(filler); writeError != nil {
					fillDone <- writeError

					return
				}
				select {
				case fillProgress <- struct{}{}:
				default:
				}
			}
		}()
		quiet := time.NewTimer(20 * time.Millisecond)
		for {
			select {
			case <-fillProgress:
				if !quiet.Stop() {
					<-quiet.C
				}
				quiet.Reset(20 * time.Millisecond)
			case fillError := <-fillDone:
				return nil, fillError
			case <-quiet.C:
				goto reportPipeFull
			}
		}
	reportPipeFull:
		capabilityReader, capabilityWriter, err := os.Pipe()
		if err != nil {
			_ = reportReader.Close() //nolint:errcheck // Cleanup on a failure path: the error returned below already decides the result.
			_ = reportWriter.Close() //nolint:errcheck // Cleanup on a failure path: the error returned below already decides the result.

			return nil, err
		}
		capability := "0123456789abcdef0123456789abcdef"
		if _, err = capabilityWriter.WriteString(capability); err != nil {
			return nil, err
		}
		_ = capabilityWriter.Close() //nolint:errcheck // The test is done with this descriptor; closing it cannot change what was already checked.
		launcher, err := os.Executable()
		if err != nil {
			return nil, err
		}
		arguments := []string{lifetimeLauncherArgument, config.WorkingDirectory, executable}
		arguments = append(arguments, config.Arguments...)
		command := exec.Command(launcher, arguments...) //nolint:noctx // The fake mirrors the supervised start, whose owner signals and reaps the process group.
		command.Env = withEnvironment(environment, lifetimeLauncherEnvironment, "1")
		command.Env = withEnvironment(command.Env, lifetimeCapabilityEnvironment, capability)
		command.Stdin, command.Stdout, command.Stderr = config.ChildStdin, config.ChildStdout, config.ChildStderr
		command.ExtraFiles = []*os.File{reportWriter, capabilityReader}
		command.ExtraFiles = append(command.ExtraFiles, identities...)
		if err = command.Start(); err != nil {
			return nil, err
		}
		_ = reportWriter.Close()     //nolint:errcheck // The test is done with this descriptor; closing it cannot change what was already checked.
		<-fillDone                   //nolint:errcheck // This waits for the goroutine to finish; the value it reports is not what this test asserts.
		_ = capabilityReader.Close() //nolint:errcheck // The test is done with this descriptor; closing it cannot change what was already checked.
		lifetime = &supervisedLifetime{command: command, exited: make(chan error, 1)}
		go func() { lifetime.exited <- command.Wait() }()
		deadline := time.Now().Add(3 * time.Second)
		for {
			if data, readError := os.ReadFile(resultPath); readError == nil && len(data) > 0 {
				break
			}
			if time.Now().After(deadline) {
				_ = reportReader.Close() //nolint:errcheck // Cleanup on a failure path: the error returned below already decides the result.

				return lifetime, errors.New("failed-report payload did not start")
			}
			time.Sleep(time.Millisecond)
		}
		_ = reportReader.Close() //nolint:errcheck // The test is done with this descriptor; closing it cannot change what was already checked.

		return lifetime, errors.New("lifetime launcher could not activate the payload")
	}
	policyValue := policy.DefaultPolicy()
	policyValue.AdmissionWindow = evidenceDecidesAdmission
	policyValue.LeaseWait = 50 * time.Millisecond
	policyValue.SampleInterval = 10 * time.Millisecond
	policyValue.TerminationGrace = time.Second
	plan := ReservationPlan{
		Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
		Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
	}
	const port = 23_767
	type runResult struct {
		code int
		err  error
	}
	done := make(chan runResult, 1)
	go func() {
		code, err := Run(context.Background(), RunConfig{
			Command: os.Args[0], Arguments: []string{"-test.run=^TestLifetimeIdentityPayloadHelper$", "-test.v=false"},
			TaskClass: policy.TaskEphemeral, EvidenceRoot: reservationRoot,
			Environment: append(os.Environ(),
				"HIPPO_LIFETIME_IDENTITY_PAYLOAD=1", "HIPPO_IDENTITY_RESULT="+resultPath,
				"HIPPO_IDENTITY_KEEPER_PIDS="+keeperPIDsPath, "HIPPO_IDENTITY_KEEPER_RELEASE="+keeperReleasePath,
			),
			Collector: &controlledRunCollector{}, Policy: policyValue,
			Resolution:        policy.Resolution{RequestedProfile: "minimal", ResolvedProfile: "minimal", Concurrency: 1},
			ReservationPolicy: ReservationPolicy{Enabled: true, MaxActiveOwners: 1}, ReservationPlan: plan,
			LeasePort: port, LeaseMinimum: port, LeaseMaximum: port, LeaseOwner: "fixture", PortLeaseRoot: portRoot,
			EvidenceLimits: evidence.DefaultLimits(), ChildStdout: os.Stdout, ChildStderr: os.Stderr,
			startLifetime: starter,
		})
		done <- runResult{code: code, err: err}
	}()
	result := <-done
	if result.code != 1 || result.err == nil || lifetime == nil {
		t.Fatalf("failed-report Run result code=%d error=%v lifetime=%v", result.code, result.err, lifetime != nil)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if data, err := os.ReadFile(resultPath); err == nil && len(data) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("failed-report Run payload did not start")
		}
		time.Sleep(time.Millisecond)
	}
	keeperPIDsData, err := os.ReadFile(keeperPIDsPath)
	if err != nil {
		t.Fatal(err)
	}
	keeperPIDs := strings.Fields(string(keeperPIDsData))
	if len(keeperPIDs) != 2 {
		t.Fatalf("invalid failed-report Run keeper process report: %q", keeperPIDsData)
	}
	keeperPID, err := strconv.Atoi(keeperPIDs[0])
	if err != nil {
		t.Fatalf("strconv.Atoi: %v", err)
	}
	descendantPID, err := strconv.Atoi(keeperPIDs[1])
	if err != nil {
		t.Fatalf("strconv.Atoi: %v", err)
	}
	t.Cleanup(func() {
		if writeFileError := os.WriteFile(keeperReleasePath, []byte("release"), 0o600); writeFileError != nil {
			t.Errorf("os.WriteFile: %v", writeFileError)
		}
		_ = syscall.Kill(keeperPID, syscall.SIGKILL)     //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
		_ = syscall.Kill(descendantPID, syscall.SIGKILL) //nolint:errcheck // The process may already have exited; this only makes sure it is gone.
	})
	ledgerBefore, ledgerError := os.ReadFile(reservationLedgerPath(reservationRoot))
	portMarker := filepath.Join(portRoot, strconv.Itoa(port)+".lock", "owner.json")
	portBefore, portError := os.ReadFile(portMarker)
	select {
	case waitError := <-lifetime.exited:
		t.Fatalf("failed-report Run launcher exited before group retirement: %v", waitError)
	case <-time.After(100 * time.Millisecond):
	}
	ledgerAfter, ledgerAfterError := os.ReadFile(reservationLedgerPath(reservationRoot))
	portAfter, portAfterError := os.ReadFile(portMarker)
	totals, statusError := ReservationStatus(context.Background(), reservationRoot)
	portCompetitor, portAcquireError := AcquirePortLease(portRoot, port, "competitor", port, port)
	if portCompetitor != nil {
		if releasePortLeaseError := ReleasePortLease(portRoot, portCompetitor); releasePortLeaseError != nil {
			t.Fatalf("ReleasePortLease: %v", releasePortLeaseError)
		}
	}
	reservationCompetitor, reservationAcquireError := AcquireReservation(
		context.Background(), reservationRoot, "", policy.TaskService, "minimal", "competitor", plan, 1, 0,
	)
	if reservationCompetitor != nil {
		if releaseReservationError := ReleaseReservation(reservationRoot, reservationCompetitor); releaseReservationError != nil {
			t.Fatalf("ReleaseReservation: %v", releaseReservationError)
		}
	}
	if ledgerError != nil || ledgerAfterError != nil || !bytes.Equal(ledgerBefore, ledgerAfter) ||
		portError != nil || portAfterError != nil || !bytes.Equal(portBefore, portAfter) ||
		statusError != nil || totals.ActiveOwners != 1 || portAcquireError == nil ||
		reservationCompetitor != nil || !errors.Is(reservationAcquireError, ErrReservationDeferred) {
		t.Fatalf("failed-report Run did not retain exact ownership: ledger=%v/%v port=%v/%v totals=%+v status=%v portAcquire=%v reservationAcquire=%v",
			ledgerError, ledgerAfterError, portError, portAfterError, totals, statusError, portAcquireError, reservationAcquireError)
	}
	if err = os.WriteFile(keeperReleasePath, []byte("release"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case waitError := <-lifetime.exited:
		if waitError == nil {
			t.Fatal("failed-report Run launcher unexpectedly succeeded")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("failed-report Run launcher did not retire")
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		totals, statusError = ReservationStatus(context.Background(), reservationRoot)
		portCompetitor, portAcquireError = AcquirePortLease(portRoot, port, "competitor", port, port)
		if statusError == nil && totals.ActiveOwners == 0 && portAcquireError == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("failed-report Run ownership did not reconcile: totals=%+v status=%v port=%v", totals, statusError, portAcquireError)
		}
		time.Sleep(time.Millisecond)
	}
	if err = ReleasePortLease(portRoot, portCompetitor); err != nil {
		t.Fatal(err)
	}
	reservationCompetitor, reservationAcquireError = AcquireReservation(
		context.Background(), reservationRoot, "", policy.TaskService, "minimal", "competitor", plan, 1, time.Second,
	)
	if reservationAcquireError != nil || reservationCompetitor == nil {
		t.Fatalf("failed-report Run retired reservation was not admitted: session=%v error=%v", reservationCompetitor != nil, reservationAcquireError)
	}
	if err = ReleaseReservation(reservationRoot, reservationCompetitor); err != nil {
		t.Fatal(err)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestPayloadCannotForgeLifetimeActivationReport(t *testing.T) {
	root := t.TempDir()
	reservationRoot := filepath.Join(root, "reservation")
	portRoot := filepath.Join(root, "ports")
	plan := ReservationPlan{
		Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
		Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
	}
	session, err := AcquireReservation(
		context.Background(), reservationRoot, "", policy.TaskEphemeral, "minimal", "fixture", plan, 1, time.Second,
	)
	if err != nil || session == nil {
		t.Fatalf("reservation acquire: %v", err)
	}
	const port = 23_768
	lease, err := AcquirePortLease(portRoot, port, "fixture", port, port)
	if err != nil {
		t.Fatal(err)
	}
	reportReader, reportWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	resultPath, command := payloadCannotForgeLifetimeActivationReportStep2(t, root, reservationRoot, portRoot, reportWriter, session, lease)
	payloadCannotForgeLifetimeActivationReportStep1(t, session, lease, reportReader, command, resultPath, reservationRoot)
	competitor, acquireError := AcquirePortLease(portRoot, port, "competitor", port, port)
	if acquireError != nil {
		t.Fatalf("retired activation probe port: %v", acquireError)
	}
	if err = ReleasePortLease(portRoot, competitor); err != nil {
		t.Fatal(err)
	}
}

// payloadCannotForgeLifetimeActivationReportStep1 is one step of TestPayloadCannotForgeLifetimeActivationReport.
func payloadCannotForgeLifetimeActivationReportStep1(t *testing.T, session *Session, lease *PortLease, reportReader *os.File, command *exec.Cmd, resultPath, reservationRoot string) {
	t.Helper()

	var err error
	if err = errors.Join(abandonReservationIdentity(session), abandonPortLeaseIdentity(lease)); err != nil {
		t.Fatal(err)
	}
	report, readError := io.ReadAll(reportReader)
	if closeError := reportReader.Close(); closeError != nil {
		t.Fatalf("reportReader.Close: %v", closeError)
	}
	waitError := command.Wait()
	result, resultError := os.ReadFile(resultPath)
	if readError != nil || waitError != nil || resultError != nil {
		t.Fatalf("activation report fixture: read=%v wait=%v result=%v", readError, waitError, resultError)
	}
	if string(result) != "0:closed" || bytes.Contains(report, []byte(`{"processGroup":1}`)) {
		t.Fatalf("payload influenced launcher activation report: result=%q report=%q", result, report)
	}
	if totals, statusError := ReservationStatus(context.Background(), reservationRoot); statusError != nil || totals.ActiveOwners != 0 {
		t.Fatalf("retired activation probe reservation: totals=%+v error=%v", totals, statusError)
	}
}

// payloadCannotForgeLifetimeActivationReportStep2 is one step of TestPayloadCannotForgeLifetimeActivationReport.
func payloadCannotForgeLifetimeActivationReportStep2(t *testing.T, root, reservationRoot, portRoot string, reportWriter *os.File, session *Session, lease *PortLease) (string, *exec.Cmd) {
	t.Helper()

	capabilityReader, capabilityWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	capability := "0123456789abcdef0123456789abcdef"
	if _, err = capabilityWriter.WriteString(capability); err != nil {
		t.Fatal(err)
	}
	if closeError := capabilityWriter.Close(); closeError != nil {
		t.Fatalf("capabilityWriter.Close: %v", closeError)
	}
	resultPath := filepath.Join(root, "activation-report-probe")
	//nolint:gosec // The fixture invokes only the current test binary with fixed arguments.
	command := exec.CommandContext(t.Context(),
		os.Args[0], lifetimeLauncherArgument, "", os.Args[0],
		"-test.run=^TestLifetimeIdentityPayloadHelper$", "-test.v=false",
	)
	command.Env = withEnvironment(os.Environ(), lifetimeLauncherEnvironment, "1")
	command.Env = withEnvironment(command.Env, lifetimeCapabilityEnvironment, capability)
	command.Env = withEnvironment(command.Env, "HIPPO_LIFETIME_IDENTITY_PAYLOAD", "1")
	command.Env = withEnvironment(command.Env, "HIPPO_LIFETIME_REPORT_FORGE", "1")
	command.Env = withEnvironment(command.Env, "HIPPO_IDENTITY_RESULT", resultPath)
	command.Env = withEnvironment(
		command.Env, "HIPPO_LIFETIME_PRIVATE_ROOTS", reservationRoot+string(os.PathListSeparator)+portRoot,
	)
	command.ExtraFiles = []*os.File{reportWriter, capabilityReader, session.identityLock, lease.identityLock}
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	if closeError := reportWriter.Close(); closeError != nil {
		t.Fatalf("reportWriter.Close: %v", closeError)
	}
	if closeError := capabilityReader.Close(); closeError != nil {
		t.Fatalf("capabilityReader.Close: %v", closeError)
	}

	return resultPath, command
}

func mutateReservationIdentityPathForTest(t *testing.T, root, value, fault string) func() {
	t.Helper()
	path, err := reservationIdentityPath(root, value)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if fault == "replaced" {
		if err = os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return func() {
		_ = os.Remove(path) //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestReservationIdentityPathCorruptionFailClosed(t *testing.T) {
	//nolint:paralleltest // Each case replaces package-level state that a parallel test would observe.
	for _, record := range []string{"owner", "waiter"} {
		for _, fault := range []string{"missing", "replaced"} {
			t.Run(record+"/"+fault, func(t *testing.T) {
				root := t.TempDir()
				plan := ReservationPlan{
					Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
					Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
				}
				owner := reservationIdentityPathCorruptionFailClosedStep2(t, root, plan)
				var waiterCancel context.CancelFunc
				var waiterDone chan error
				value := owner.Token
				if record == "waiter" {
					waiterContext, cancel := context.WithCancel(context.Background())
					t.Cleanup(cancel)
					waiterCancel = cancel
					waiterDone = make(chan error, 1)
					reservationIdentityPathCorruptionFailClosedStep3(waiterContext, t, root, plan, waiterDone)
					ledger, readError := readReservationLedger(system.Production, root)
					if readError != nil || len(ledger.Waiters) != 1 {
						t.Fatalf("waiter did not enqueue: waiters=%d error=%v", len(ledger.Waiters), readError)
					}
					value = ledger.Waiters[0].Token
				}
				cleanupCorruptIdentity := mutateReservationIdentityPathForTest(t, root, value, fault)
				defer cleanupCorruptIdentity()
				before, err := os.ReadFile(reservationLedgerPath(root))
				if err != nil {
					t.Fatal(err)
				}
				totals, statusError := ReservationStatus(context.Background(), root)
				after, readError := os.ReadFile(reservationLedgerPath(root))
				bytesStable := readError == nil && bytes.Equal(before, after)
				ownerCount, waiterCount := reservationIdentityPathCorruptionFailClosedStep1(t, totals, root, plan, waiterCancel, waiterDone, owner)
				replacement, acquireError := AcquireReservation(
					context.Background(), root, "", policy.TaskEphemeral, "minimal", "replacement", plan, 1, time.Second,
				)
				if acquireError == nil && replacement != nil {
					acquireError = ReleaseReservation(root, replacement)
				}
				reservationIdentityPathCorruptionFailClosedChecks(t, statusError, ownerCount, record, waiterCount, totals, bytesStable, readError, acquireError)
			})
		}
	}
}

// reservationIdentityPathCorruptionFailClosedChecks is the checks TestReservationIdentityPathCorruptionFailClosed makes.
func reservationIdentityPathCorruptionFailClosedChecks(t *testing.T, statusError error, ownerCount int, record string, waiterCount int, totals ReservationTotals, bytesStable bool, readError, acquireError error) {
	t.Helper()

	if statusError != nil || ownerCount != 1 || (record == "waiter" && waiterCount != 1) ||
		(record == "owner" && waiterCount != 0) {
		t.Fatalf("corrupt live identity was treated stale: totals=%+v error=%v", totals, statusError)
	}
	if !bytesStable {
		t.Fatalf("corrupt identity reconciliation changed ledger bytes: read=%v", readError)
	}
	if acquireError != nil {
		t.Fatalf("retired identity was not later reclaimed: %v", acquireError)
	}
}

// reservationIdentityPathCorruptionFailClosedStep1 is one step of TestReservationIdentityPathCorruptionFailClosed.
func reservationIdentityPathCorruptionFailClosedStep1(t *testing.T, totals ReservationTotals, root string, plan ReservationPlan, waiterCancel context.CancelFunc, waiterDone chan error, owner *Session) (int, int) {
	t.Helper()

	ownerCount, waiterCount := totals.ActiveOwners, totals.WaitingOwners
	blocked, blockedError := AcquireReservation(
		context.Background(), root, "", policy.TaskEphemeral, "minimal", "blocked", plan, 1, 0,
	)
	if blocked != nil {
		if err := ReleaseReservation(root, blocked); err != nil {
			t.Fatalf("ReleaseReservation: %v", err)
		}
	}
	if blocked != nil || !errors.Is(blockedError, ErrReservationDeferred) {
		t.Fatalf("competing admission bypassed corrupt live identity: session=%v error=%v", blocked != nil, blockedError)
	}
	if waiterCancel != nil {
		waiterCancel()
		if waiterError := <-waiterDone; !errors.Is(waiterError, context.Canceled) {
			t.Fatalf("corrupt waiter cancellation: %v", waiterError)
		}
	}
	if releaseError := ReleaseReservation(root, owner); releaseError != nil {
		t.Fatal(releaseError)
	}

	return ownerCount, waiterCount
}

// reservationIdentityPathCorruptionFailClosedStep2 is one step of TestReservationIdentityPathCorruptionFailClosed.
func reservationIdentityPathCorruptionFailClosedStep2(t *testing.T, root string, plan ReservationPlan) *Session {
	t.Helper()

	owner, err := AcquireReservation(
		context.Background(), root, "", policy.TaskEphemeral, "minimal", "owner", plan, 1, time.Second,
	)
	if err != nil || owner == nil {
		t.Fatalf("owner acquire: %v", err)
	}

	return owner
}

// reservationIdentityPathCorruptionFailClosedStep3 is one step of TestReservationIdentityPathCorruptionFailClosed.
func reservationIdentityPathCorruptionFailClosedStep3(waiterContext context.Context, t *testing.T, root string, plan ReservationPlan, waiterDone chan error) {
	t.Helper()

	// The waiter parks in its retry pause, which it reaches only after
	// releasing the coordination lock, so the competing admission below
	// meets a free lock and is decided by the ledger alone.
	parked := make(chan struct{})
	options := ReservationAdmissionOptions{Pause: func(pauseContext context.Context, _ time.Duration) error {
		close(parked)
		<-pauseContext.Done()

		return pauseContext.Err()
	}}
	go func() {
		_, waiterError := AcquireReservationWithOptions(
			waiterContext, root, "", policy.TaskService, "minimal", "waiter", plan, 1, guardLivenessLimit, options,
		)
		waiterDone <- waiterError
	}()
	select {
	case <-parked:
	case waiterError := <-waiterDone:
		t.Fatalf("waiter returned before parking: %v", waiterError)
	case <-time.After(guardLivenessLimit):
		t.Fatal("waiter did not park")
	}
}

// guardLivenessLimit bounds a wait for something that must happen: a child to
// report its PID, a retired group to become reclaimable, a forced stop to be
// confirmed. It is a liveness maximum, not the property under test, and a
// healthy run never spends it.
const guardLivenessLimit = 30 * time.Second

func waitForGuardPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(guardLivenessLimit)
	for {
		data, err := os.ReadFile(path)
		pid, parseError := strconv.Atoi(string(data))
		if err == nil && parseError == nil && pid > 0 {
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("guard child did not report its PID: read=%v parse=%v", err, parseError)
		}
		time.Sleep(time.Millisecond)
	}
}

//nolint:paralleltest // The test installs or sends process-wide signals that a parallel test would receive.
func TestSchemaOneOwnershipSurvivesSupervisorDeath(t *testing.T) {
	//nolint:paralleltest // Each case installs or sends process-wide signals that a parallel test would receive.
	for _, class := range []string{"heavy", "service"} {
		t.Run(class, func(t *testing.T) {
			root := t.TempDir()
			sharedRoot := filepath.Join(root, "shared")
			pidPath := filepath.Join(root, "child-pid")
			stderr, err := os.OpenFile(filepath.Join(root, "guard.stderr"), os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = stderr.Close() }() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
			//nolint:gosec // The fixture invokes only the current test binary with fixed arguments.
			command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCompiledGuardHelper$", "-test.v=false")
			command.Env = append(os.Environ(),
				"HIPPO_COMPILED_GUARD_HELPER=schema1-"+class,
				"HIPPO_COMPILED_GUARD_ROOT="+sharedRoot,
				"LONG_CHILD_PID="+pidPath,
			)
			command.Stdout, command.Stderr = stderr, stderr
			if err = command.Start(); err != nil {
				t.Fatal(err)
			}
			childPID := waitForGuardPIDFile(t, pidPath)
			if err = command.Process.Signal(syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			if err = command.Wait(); err == nil {
				t.Fatal("schema-one supervisor did not report SIGKILL")
			}
			plan := ReservationPlan{
				Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
				Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
			}
			competitor, acquireError := AcquireReservation(
				context.Background(), sharedRoot, "", policy.TaskEphemeral, "minimal", "competitor", plan, 1, 0,
			)
			if competitor != nil {
				if releaseReservationError := ReleaseReservation(sharedRoot, competitor); releaseReservationError != nil {
					t.Fatalf("ReleaseReservation: %v", releaseReservationError)
				}
			}
			if competitor != nil || !IsCoordinationProtocolMismatch(acquireError) {
				t.Fatalf("live schema-one %s owner returned session=%v error=%v, want protocol mismatch", class, competitor != nil, acquireError)
			}
			schemaOneOwnershipSurvivesSupervisorDeathStep1(t, childPID, sharedRoot, plan)
		})
	}
}

// schemaOneOwnershipSurvivesSupervisorDeathStep1 is one step of TestSchemaOneOwnershipSurvivesSupervisorDeath.
func schemaOneOwnershipSurvivesSupervisorDeathStep1(t *testing.T, childPID int, sharedRoot string, plan ReservationPlan) {
	t.Helper()

	var err error
	var competitor *Session
	var acquireError error
	if err = syscall.Kill(-childPID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		t.Fatal(err)
	}
	deadline := time.Now().Add(guardLivenessLimit)
	var lastAcquireError error
	for {
		var reclaimed bool
		competitor, acquireError = AcquireReservation(
			context.Background(), sharedRoot, "", policy.TaskEphemeral, "minimal", "competitor", plan, 1, 0,
		)
		reclaimed = acquireError == nil && competitor != nil
		lastAcquireError = acquireError
		if competitor != nil {
			if err := ReleaseReservation(sharedRoot, competitor); err != nil {
				t.Fatalf("ReleaseReservation: %v", err)
			}
		}
		if reclaimed {
			break
		}
		if time.Now().After(deadline) {
			entries, directoryError := os.ReadDir(filepath.Join(sharedRoot, "reservation-identities"))
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			t.Fatalf(
				"retired schema-one child group remained owned: %v; identity entries=%v directory error=%v",
				lastAcquireError, names, directoryError,
			)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// embeddedIdentityHolder stands in for the supervised start: it hands the lifetime identity files to a long
// sleep, which holds them until the test kills it.
type embeddedIdentityHolder struct {
	started    chan struct{}
	holder     *exec.Cmd
	identities int
}

func (embedded *embeddedIdentityHolder) start(
	_ context.Context, _ RunConfig, _ string, _ []string, identityFiles ...*os.File,
) (*supervisedLifetime, error) {
	// The fixture, not scheduler speed, decides when the inherited identity
	// retires. A short sleep can finish while a loaded CI runner is still
	// returning from cancellation and falsely look like premature release.
	embedded.holder = exec.Command("/bin/sleep", "30") //nolint:noctx // The fake mirrors the supervised start, whose owner signals and reaps the process group.
	for _, identity := range identityFiles {
		if identity == nil {
			continue
		}
		embedded.holder.ExtraFiles = append(embedded.holder.ExtraFiles, identity)
		embedded.identities++
	}
	if err := embedded.holder.Start(); err != nil {
		return nil, err
	}
	close(embedded.started)

	return &supervisedLifetime{processGroup: os.Getpid(), exited: make(chan error)}, nil
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestSchemaOneEmbeddedOwnershipRetiresAfterHolder(t *testing.T) {
	root := t.TempDir()
	embedded := &embeddedIdentityHolder{started: make(chan struct{})}
	contextValue, cancel := context.WithCancel(context.Background())
	starter := embedded.start
	policyValue := policy.DefaultPolicy()
	policyValue.AdmissionWindow = evidenceDecidesAdmission
	policyValue.LeaseWait = 50 * time.Millisecond
	policyValue.SampleInterval = 10 * time.Millisecond
	type runResult struct {
		code int
		err  error
	}
	done := make(chan runResult, 1)
	go func() {
		code, err := Run(contextValue, RunConfig{
			Command: "true", TaskClass: policy.TaskEphemeral, EvidenceRoot: root,
			Collector: &controlledRunCollector{}, Policy: policyValue,
			Resolution:     policy.Resolution{RequestedProfile: "minimal", ResolvedProfile: "minimal", Concurrency: 1},
			EvidenceLimits: evidence.DefaultLimits(), startLifetime: starter,
			stopLifetime: func(*supervisedLifetime, time.Duration) (error, error) {
				return nil, errChildRetirementUnconfirmed
			},
		})
		done <- runResult{code: code, err: err}
	}()
	select {
	case <-embedded.started:
	case result := <-done:
		t.Fatalf("embedded run exited before lifetime start: code=%d error=%v", result.code, result.err)
	case <-time.After(time.Second):
		t.Fatal("embedded run did not reach lifetime start")
	}
	cancel()
	result := <-done
	premature := schemaOneEmbeddedOwnershipRetiresAfterHolderStep2(t, root)
	holder, identityCount := embedded.holder, embedded.identities
	if holder == nil || holder.Process == nil {
		t.Fatal("embedded run signalled its lifetime start without starting the holder")
	}
	killError := holder.Process.Kill()
	waitError := holder.Wait()
	schemaOneEmbeddedOwnershipRetiresAfterHolderStep1(t, killError, waitError, root)
	if result.code != 1 || !errors.Is(result.err, errChildRetirementUnconfirmed) {
		t.Fatalf("unexpected bounded embedded result code=%d error=%v", result.code, result.err)
	}
	if identityCount == 0 {
		t.Fatal("schema-one launcher received no lifetime identity")
	}
	if premature {
		t.Fatal("embedded caller released ownership before its holder retired")
	}
}

// schemaOneEmbeddedOwnershipRetiresAfterHolderStep1 is one step of TestSchemaOneEmbeddedOwnershipRetiresAfterHolder.
func schemaOneEmbeddedOwnershipRetiresAfterHolderStep1(t *testing.T, killError, waitError error, root string) {
	t.Helper()

	if killError != nil && !errors.Is(killError, os.ErrProcessDone) {
		t.Fatal(killError)
	}
	var exitError *exec.ExitError
	if waitError != nil && !errors.As(waitError, &exitError) {
		t.Fatal(waitError)
	}
	deadline := time.Now().Add(time.Second)
	var replacement *Session
	for {
		acquireSessionError, err := AcquireSession(context.Background(), root, "", policy.TaskEphemeral, 0)
		if err == nil && acquireSessionError != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("retired schema-one holder remained tied to caller PID: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	if err := ReleaseSession(root, replacement); err != nil {
		t.Fatal(err)
	}
}

// schemaOneEmbeddedOwnershipRetiresAfterHolderStep2 is one step of TestSchemaOneEmbeddedOwnershipRetiresAfterHolder.
func schemaOneEmbeddedOwnershipRetiresAfterHolderStep2(t *testing.T, root string) bool {
	t.Helper()

	competitor, acquireError := AcquireSession(context.Background(), root, "", policy.TaskEphemeral, 0)
	premature := acquireError == nil && competitor != nil
	if competitor != nil {
		if err := ReleaseSession(root, competitor); err != nil {
			t.Fatalf("ReleaseSession: %v", err)
		}
	}

	return premature
}

// unconfirmedRetirementHangLimit only detects a run that never returns. It is
// not a speed budget: boundedness is proved by returning while the holder is
// still retained and the termination grace is an hour.
const unconfirmedRetirementHangLimit = 30 * time.Second

// retainedHolder is a process that inherits lifetime identities and keeps them
// until the test releases it, so the test, not a fixed child lifetime, decides
// when ownership retires.
type retainedHolder struct {
	command      *exec.Cmd
	releaseRead  *os.File
	releaseWrite *os.File
	once         sync.Once
	releaseError error
}

// newRetainedHolder prepares a holder whose release also runs at cleanup, so an
// assertion that fails early never leaks it.
func newRetainedHolder(t *testing.T) *retainedHolder {
	t.Helper()
	releaseRead, releaseWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	holder := &retainedHolder{
		command:      exec.CommandContext(t.Context(), "/bin/sh", "-c", "read -r released || true"),
		releaseRead:  releaseRead,
		releaseWrite: releaseWrite,
	}
	holder.command.Stdin = releaseRead
	t.Cleanup(func() { _ = holder.release() }) //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.

	return holder
}

func (holder *retainedHolder) start(identities ...*os.File) error {
	for _, identity := range identities {
		if identity != nil {
			holder.command.ExtraFiles = append(holder.command.ExtraFiles, identity)
		}
	}

	return holder.command.Start()
}

// release closes the only write end of the holder's input: the holder reads
// end-of-file, exits, and is reaped, which retires its inherited identities.
func (holder *retainedHolder) release() error {
	holder.once.Do(func() {
		holder.releaseError = holder.releaseWrite.Close()
		if holder.command.Process != nil {
			holder.releaseError = errors.Join(holder.releaseError, holder.command.Wait())
		}
		holder.releaseError = errors.Join(holder.releaseError, holder.releaseRead.Close())
	})

	return holder.releaseError
}

// awaitReservationActivation observes the ledger until Run records the single
// owner's process group; the hang limit only detects an activation that never
// happens.
func awaitReservationActivation(t *testing.T, reservationRoot string) {
	t.Helper()
	deadline := time.Now().Add(unconfirmedRetirementHangLimit)
	for {
		ledger, ledgerError := readReservationLedger(system.Production, reservationRoot)
		if ledgerError == nil && len(ledger.Owners) == 1 && ledger.Owners[0].ProcessGroup > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("reservation did not activate: ledger=%+v error=%v", ledger, ledgerError)
		}
		time.Sleep(time.Millisecond)
	}
}

// requireUnconfirmedRetirementResult holds a run whose child could not be
// confirmed stopped to what its shed cause promises: a cancelled run returns
// status 1 beside the error, and a shed run returns status 0 beside a stop for
// the cause's reason, the error carried inside it.
func requireUnconfirmedRetirementResult(t *testing.T, code int, err error, cause ShedCause) {
	t.Helper()
	wantReason := cause.Reason()
	wantCode := 0
	if wantReason == policy.ReasonNone {
		wantCode = 1
	}
	stop, stopped := errors.AsType[*policy.Stop](err)
	if code != wantCode || stopped != (wantReason != policy.ReasonNone) ||
		stopped && stop.Reason != wantReason || !errors.Is(err, errChildRetirementUnconfirmed) {
		t.Fatalf("unconfirmed result code=%d error=%v, want status %d and reason %d", code, err, wantCode, wantReason)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestRunUnconfirmedRetirementPreservesOwnershipAndExit(t *testing.T) { //nolint:cyclop,funlen,gocognit,gocyclo // The table verifies every stable exit across reservation, port, holder, and competitor lifecycle assertions.
	cases := []struct {
		name string
		// cause is why the owner is marked for shedding; ShedCauseNone is a run
		// that is cancelled, not shed, and returns status 1 beside its error.
		cause   ShedCause
		outcome evidence.Outcome
	}{
		{name: "cancellation", cause: ShedCauseNone, outcome: evidence.OutcomeTaskFailed},
		{name: "storage", cause: ShedCauseStorage, outcome: evidence.OutcomeStorageShed},
		{name: "capacity", cause: ShedCausePressure, outcome: evidence.OutcomePressureShed},
	}
	//nolint:paralleltest // Each case replaces package-level state that a parallel test would observe.
	for index, fixture := range cases {
		t.Run(fixture.name, func(t *testing.T) {
			root := t.TempDir()
			reservationRoot := filepath.Join(root, "reservation")
			portRoot := filepath.Join(root, "ports")
			started := make(chan struct{})
			holder := newRetainedHolder(t)
			starter := func(
				_ context.Context, _ RunConfig, _ string, _ []string, identities ...*os.File,
			) (*supervisedLifetime, error) {
				if err := holder.start(identities...); err != nil {
					return nil, err
				}
				close(started)

				return &supervisedLifetime{processGroup: os.Getpid(), exited: make(chan error)}, nil
			}
			contextValue, cancel := context.WithCancel(context.Background())
			policyValue := policy.DefaultPolicy()
			policyValue.AdmissionWindow = evidenceDecidesAdmission
			policyValue.LeaseWait = 10 * time.Millisecond
			policyValue.SampleInterval = 5 * time.Millisecond
			// Any wait on retirement, or on a window derived from the grace, would
			// outlast the hang limit below by orders of magnitude.
			policyValue.TerminationGrace = time.Hour
			plan := ReservationPlan{
				Capacity:  ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
				Requested: ReservationVector{CPU: 1, MemoryBytes: 256 * policy.MiB},
			}
			port := 23_770 + index
			type runResult struct {
				code int
				err  error
			}
			done := make(chan runResult, 1)
			finished := make(chan struct{})
			// Registered after the holder, so it runs first: Run has returned
			// before the holder is released and reaped.
			t.Cleanup(func() {
				cancel()
				select {
				case <-finished:
				case <-time.After(unconfirmedRetirementHangLimit):
					t.Error("run did not return after cleanup cancellation")
				}
			})
			go func() {
				defer close(finished)
				code, err := Run(contextValue, RunConfig{
					Command: "true", TaskClass: policy.TaskEphemeral, EvidenceRoot: reservationRoot,
					Collector: &controlledRunCollector{}, Policy: policyValue,
					Resolution:        policy.Resolution{RequestedProfile: "minimal", ResolvedProfile: "minimal", Concurrency: 1},
					ReservationPolicy: ReservationPolicy{Enabled: true, MaxActiveOwners: 1}, ReservationPlan: plan,
					LeasePort: port, LeaseMinimum: port, LeaseMaximum: port, LeaseOwner: "fixture", PortLeaseRoot: portRoot,
					EvidenceLimits: evidence.DefaultLimits(), startLifetime: starter,
					stopLifetime: func(*supervisedLifetime, time.Duration) (error, error) {
						return nil, errChildRetirementUnconfirmed
					},
				})
				done <- runResult{code: code, err: err}
			}()
			select {
			case <-started:
			case result := <-done:
				t.Fatalf("run exited before lifetime start: code=%d error=%v", result.code, result.err)
			case <-time.After(unconfirmedRetirementHangLimit):
				t.Fatal("run did not reach lifetime start")
			}
			awaitReservationActivation(t, reservationRoot)
			var ledgerBefore []byte
			var readError error
			if fixture.name == "cancellation" {
				ledgerBefore, readError = os.ReadFile(reservationLedgerPath(reservationRoot))
				cancel()
			} else {
				_, selected, selectionError := SelectPressureVictim(reservationRoot, fixture.cause)
				if selectionError != nil || !selected {
					t.Fatalf("select pressure victim: selected=%v error=%v", selected, selectionError)
				}
				ledgerBefore, readError = os.ReadFile(reservationLedgerPath(reservationRoot))
			}
			if readError != nil {
				t.Fatal(readError)
			}
			portMarker := filepath.Join(portRoot, strconv.Itoa(port)+".lock", "owner.json")
			portBefore, err := os.ReadFile(portMarker)
			if err != nil {
				t.Fatal(err)
			}
			// The holder retires only when released below, so Run returning at all
			// proves it did not wait for retirement; the limit only detects a hang.
			var result runResult
			select {
			case result = <-done:
			case <-time.After(unconfirmedRetirementHangLimit):
				t.Fatal("unconfirmed retirement did not return boundedly")
			}
			ledgerAfter, ledgerError := os.ReadFile(reservationLedgerPath(reservationRoot))
			portAfter, portError := os.ReadFile(portMarker)
			if ledgerError != nil || !bytes.Equal(ledgerBefore, ledgerAfter) || portError != nil || !bytes.Equal(portBefore, portAfter) {
				t.Fatalf("unconfirmed retirement changed ownership evidence: ledger=%v port=%v", ledgerError, portError)
			}
			totals, statusError := ReservationStatus(context.Background(), reservationRoot)
			portCompetitor, portAcquireError := AcquirePortLease(portRoot, port, "competitor", port, port)
			if portCompetitor != nil {
				if err := ReleasePortLease(portRoot, portCompetitor); err != nil {
					t.Fatalf("ReleasePortLease: %v", err)
				}
			}
			reservationCompetitor, reservationAcquireError := AcquireReservation(
				context.Background(), reservationRoot, "", policy.TaskService, "minimal", "competitor", plan, 1, 0,
			)
			if reservationCompetitor != nil {
				if err := ReleaseReservation(reservationRoot, reservationCompetitor); err != nil {
					t.Fatalf("ReleaseReservation: %v", err)
				}
			}
			if statusError != nil || totals.ActiveOwners != 1 || portAcquireError == nil ||
				reservationCompetitor != nil || !errors.Is(reservationAcquireError, ErrReservationDeferred) {
				t.Fatalf("unconfirmed ownership was not detectable: totals=%+v status=%v port=%v reservation=%v",
					totals, statusError, portAcquireError, reservationAcquireError)
			}
			requireUnconfirmedRetirementResult(t, result.code, result.err, fixture.cause)
			requireSummaryOutcome(t, reservationRoot, fixture.outcome)
			if releaseError := holder.release(); releaseError != nil {
				t.Fatal(releaseError)
			}
			if totals, statusError = ReservationStatus(context.Background(), reservationRoot); statusError != nil || totals.ActiveOwners != 0 {
				t.Fatalf("retired holder reservation remained: totals=%+v error=%v", totals, statusError)
			}
			reservationCompetitor, reservationAcquireError = AcquireReservation(
				context.Background(), reservationRoot, "", policy.TaskService, "minimal", "competitor", plan, 1, time.Second,
			)
			if reservationAcquireError != nil || reservationCompetitor == nil {
				t.Fatalf("retired holder reservation was not admitted: session=%v error=%v", reservationCompetitor != nil, reservationAcquireError)
			}
			if releaseError := ReleaseReservation(reservationRoot, reservationCompetitor); releaseError != nil {
				t.Fatal(releaseError)
			}
			portCompetitor, portAcquireError = AcquirePortLease(portRoot, port, "competitor", port, port)
			if portAcquireError != nil {
				t.Fatalf("retired holder port remained: %v", portAcquireError)
			}
			if releaseError := ReleasePortLease(portRoot, portCompetitor); releaseError != nil {
				t.Fatal(releaseError)
			}
		})
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestTerminateAndWaitBoundsUnconfirmedCancellation(t *testing.T) {
	assertTerminateAndWaitIsBounded(t)
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestTerminateAndWaitBoundsUnconfirmedPressureShed(t *testing.T) {
	assertTerminateAndWaitIsBounded(t)
}

func assertTerminateAndWaitIsBounded(t *testing.T) {
	t.Helper()
	host := systemtest.NewHost(time.Now())
	port := host.Port()
	host.Processes.Alive[-4242] = true
	done := make(chan error, 1)
	go func() {
		_, stopError := terminateAndWait(port, &supervisedLifetime{ //nolint:errcheck // The test asserts the stop error; after a stop the child exit error is expected.
			processGroup: 4242, exited: make(chan error),
		}, 10*time.Millisecond, 0)
		done <- stopError
	}()
	select {
	case stopError := <-done:
		if !errors.Is(stopError, errChildRetirementUnconfirmed) {
			t.Fatalf("expected unconfirmed retirement error, got %v", stopError)
		}
	// The bound under test is the retirement confirmation window, not the
	// caller's termination grace, so this deadline tracks the constant instead
	// of a hand-picked millisecond budget.
	case <-time.After(childRetirementConfirmation + time.Second):
		t.Fatal("post-KILL child retirement wait was unbounded")
	}
}

//nolint:paralleltest // The test installs or sends process-wide signals that a parallel test would receive.
func TestSignalGroupAcceptsAnExitedButUnreapedProcessGroup(t *testing.T) {
	// Darwin answers EPERM for every signal aimed at a process group whose
	// members have exited but have not been reaped yet, because no member is
	// left that the caller may signal. That state means the payload is already
	// gone, so supervision must never report it as a stop failure.
	command := exec.CommandContext(t.Context(), "/bin/sh", "-c", "sleep 60")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	processGroup := command.Process.Pid
	if err := syscall.Kill(-processGroup, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	// Darwin starts answering EPERM as soon as the group is zombie-only, while
	// Linux keeps answering success for the same state; this short bound settles
	// the first case without spending the second's time waiting for an answer
	// that never changes.
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if syscall.Kill(-processGroup, 0) != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}

	stopError := signalGroup(system.Production, processGroup, syscall.SIGTERM)
	_ = command.Wait() //nolint:errcheck // Reaping a child that was killed or failed reports that as an error, which this test expects.

	if stopError != nil {
		t.Fatalf("stopping an exited but unreaped process group reported %v", stopError)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestTerminateAndWaitConfirmsRetirementAfterAnAggressiveGrace(t *testing.T) {
	// The graceful window is the caller's shutdown policy; the window that
	// confirms a forced stop measures how long the operating system takes to
	// retire and reap a killed group. Deriving the second from the first makes
	// an aggressive policy report healthy force-stops as unconfirmed, which
	// leaves the reservation owned and leaks shared capacity.
	host := systemtest.NewHost(time.Now())
	port := host.Port()
	host.Processes.Alive[-4242] = true
	exited := make(chan error, 1)
	retireAfter(exited, 400*time.Millisecond, nil)

	_, stopError := terminateAndWait(port, &supervisedLifetime{ //nolint:errcheck // The test asserts the stop error; after a stop the child exit error is expected.
		processGroup: 4242, exited: exited,
	}, 10*time.Millisecond, 0)

	if errors.Is(stopError, errChildRetirementUnconfirmed) {
		t.Fatal("a child that retired well inside the confirmation window was reported unconfirmed")
	}
	if stopError != nil {
		t.Fatalf("force-stop reported %v", stopError)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestTerminateAndWaitHonoursAConfiguredRetirementConfirmation(t *testing.T) {
	// A caller that knows its host can outlast the fixed confirmation window
	// sets its own, so a forced stop is judged by the killed group's real exit
	// rather than by how quickly a loaded host reaps it.
	//nolint:paralleltest // Each case replaces package-level state that a parallel test would observe.
	t.Run("longer than the default confirms a slow retirement", func(t *testing.T) {
		host := systemtest.NewHost(time.Now())
		port := host.Port()
		host.Processes.Alive[-4242] = true
		exited := make(chan error, 1)
		retireAfter(exited, childRetirementConfirmation+300*time.Millisecond, nil)

		_, stopError := terminateAndWait(port, &supervisedLifetime{ //nolint:errcheck // The test asserts the stop error; after a stop the child exit error is expected.
			processGroup: 4242, exited: exited,
		}, 10*time.Millisecond, time.Hour)
		if stopError != nil {
			t.Fatalf("a retirement inside the configured window reported %v", stopError)
		}
	})
	//nolint:paralleltest // Each case replaces package-level state that a parallel test would observe.
	t.Run("shorter than the default bounds the wait", func(t *testing.T) {
		host := systemtest.NewHost(time.Now())
		port := host.Port()
		host.Processes.Alive[-4242] = true
		started := time.Now()

		_, stopError := terminateAndWait(port, &supervisedLifetime{ //nolint:errcheck // The test asserts the stop error; after a stop the child exit error is expected.
			processGroup: 4242, exited: make(chan error),
		}, 10*time.Millisecond, 100*time.Millisecond)
		if !errors.Is(stopError, errChildRetirementUnconfirmed) {
			t.Fatalf("expected unconfirmed retirement, got %v", stopError)
		}
		if elapsed := time.Since(started); elapsed >= childRetirementConfirmation {
			t.Fatalf("the configured window was ignored: waited %s", elapsed)
		}
	})
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestStopConfiguredLifetimeCarriesTheRetirementConfirmation(t *testing.T) {
	host := systemtest.NewHost(time.Now())
	port := host.Port()
	host.Processes.Alive[-4242] = true
	config := RunConfig{Policy: policy.DefaultPolicy(), RetirementConfirmation: 100 * time.Millisecond}
	config.Policy.TerminationGrace = 10 * time.Millisecond
	started := time.Now()

	_, stopError := stopConfiguredLifetime(port, config, &supervisedLifetime{ //nolint:errcheck // The test asserts the stop error; after a stop the child exit error is expected.
		processGroup: 4242, exited: make(chan error),
	})
	if !errors.Is(stopError, errChildRetirementUnconfirmed) {
		t.Fatalf("expected unconfirmed retirement, got %v", stopError)
	}
	if elapsed := time.Since(started); elapsed >= childRetirementConfirmation {
		t.Fatalf("RunConfig.RetirementConfirmation did not reach the stop: waited %s", elapsed)
	}
}

// contendedRoot is an evidence root for a contention fixture, which cannot use
// t.TempDir. Such a fixture returns as soon as the guard defers, while the child
// it started is still running and its launcher is still retiring into this
// directory. t.TempDir removes its directory once and fails the test when that
// racing writer makes it non-empty — reporting a cleanup race as a scenario
// failure after the scenario's own assertions already passed. Retiring is
// bounded, so a bounded retry is enough; nothing here weakens what the scenario
// asserts.
func contendedRoot(t *testing.T) string {
	t.Helper()
	//nolint:usetesting // t.TempDir is exactly what cannot be used here: it removes once and fails the test when the retiring launcher repopulates the directory.
	root, err := os.MkdirTemp("", "hippo-contended-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			if removeError := os.RemoveAll(root); removeError == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("contended root %s stayed non-empty past the retirement window", root)

				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	return root
}

func contendedReservationConfig(t *testing.T, root string, hold func(string)) RunConfig {
	t.Helper()
	settings := policy.DefaultPolicy()
	settings.SampleInterval = 10 * time.Millisecond
	settings.AdmissionWindow = evidenceDecidesAdmission
	settings.LeaseWait = time.Second
	settings.TerminationGrace = 50 * time.Millisecond

	return RunConfig{
		Command:      "/bin/sh",
		Arguments:    []string{"-c", "sleep 1"},
		TaskClass:    policy.TaskEphemeral,
		Environment:  os.Environ(),
		EvidenceRoot: root,
		DiskPath:     ".",
		Collector:    &controlledRunCollector{},
		Policy:       settings,
		Resolution:   policy.Resolution{RequestedProfile: "balanced", ResolvedProfile: "balanced", Concurrency: 1},
		ReservationPolicy: ReservationPolicy{
			Enabled: true, MaxCPU: 4, MaxMemoryBytes: 4 * policy.GiB, MaxActiveOwners: 4,
		},
		ReservationPlan: ReservationPlan{
			Capacity:  ReservationVector{CPU: 4, MemoryBytes: 4 * policy.GiB},
			Requested: ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
		},
		EvidenceLimits: evidence.DefaultLimits(),
		Sleep:          func(time.Duration) {},
		Now:            time.Now,
		Stderr:         &bytes.Buffer{},
		startLifetime: func(
			ctx context.Context,
			config RunConfig,
			executable string,
			environment []string,
			identities ...*os.File,
		) (*supervisedLifetime, error) {
			lifetime, err := startSupervisedLifetime(system.Production, ctx, config, executable, environment, identities...)
			hold(root)

			return lifetime, err
		},
	}
}

func holdCoordinationLock(t *testing.T, root string, after, duration time.Duration) {
	t.Helper()
	ready := make(chan struct{})
	go func() {
		time.Sleep(after)
		lock, err := acquireCoordinationLock(system.Production, context.Background(), root, 2*time.Second)
		close(ready)
		if err != nil {
			return
		}
		time.Sleep(duration)
		_ = releaseCoordinationLock(system.Production, lock) //nolint:errcheck // A helper goroutine tears down what it opened; the test observes the outcome elsewhere.
	}()
	if after == 0 {
		<-ready
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestActivationContentionWaitsWithoutCuttingStartedWork(t *testing.T) {
	// Several repositories share one coordination root, so a peer holding the
	// shared lock briefly while this guard activates its reservation is ordinary
	// contention. A started child must remain single-launch and finish normally.
	root := contendedRoot(t)
	config := contendedReservationConfig(t, root, func(sharedRoot string) {
		holdCoordinationLock(t, sharedRoot, 0, 400*time.Millisecond)
	})
	marker := filepath.Join(root, "started-once")
	config.Arguments = []string{"-c", `printf started >> "$1"; sleep 1`, "hippo-activation-probe", marker}
	config.ReservationMetadata = ReservationMetadata{Source: "activation-test"}

	code, err := Run(context.Background(), config)
	if err != nil {
		t.Fatalf("contended activation exited %d and reported %v", code, err)
	}
	if code != 0 {
		t.Fatalf("contended activation exited %d, want 0", code)
	}
	markerData, readError := os.ReadFile(marker)
	if readError != nil || string(markerData) != "started" {
		t.Fatalf("activation payload starts=%q error=%v", markerData, readError)
	}
	activationContentionWaitsWithoutCuttingStartedWorkStep1(t, root)
}

// activationContentionWaitsWithoutCuttingStartedWorkStep1 is one step of TestActivationContentionWaitsWithoutCuttingStartedWork.
func activationContentionWaitsWithoutCuttingStartedWorkStep1(t *testing.T, root string) {
	t.Helper()

	var err error
	summaryPaths, globError := filepath.Glob(filepath.Join(root, "*.summary.json"))
	if globError != nil || len(summaryPaths) != 1 {
		t.Fatalf("activation contention summary paths=%v error=%v", summaryPaths, globError)
	}
	summaryData, readError := os.ReadFile(summaryPaths[0])
	if readError != nil {
		t.Fatal(readError)
	}
	var summary evidence.Summary
	if err = json.Unmarshal(summaryData, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Outcome.Outcome() != evidence.OutcomePassed {
		t.Fatalf("activation contention summary=%+v", summary)
	}
	receipts, readError := os.ReadDir(filepath.Join(root, "receipts"))
	if readError != nil && !errors.Is(readError, os.ErrNotExist) {
		t.Fatal(readError)
	}
	if len(receipts) != 0 {
		t.Fatalf("successful activation wrote failure receipts: %v", receipts)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestStalledActivationContentionFailsAfterOwnedCleanup(t *testing.T) {
	// A coordination transaction that outlives the activation deadline remains
	// a fail-safe started failure: HIPPO stops its one child and never reports a
	// retryable never-started deferral.
	root := contendedRoot(t)
	config := contendedReservationConfig(t, root, func(sharedRoot string) {
		holdCoordinationLock(t, sharedRoot, 0, 2500*time.Millisecond)
	})
	config.ReservationMetadata = ReservationMetadata{Source: "activation-test"}

	// HIPPO failed while starting the child, so the caller gets HIPPO's own
	// failure status and reason. Status 1 is a result, never a failure.
	code, err := Run(context.Background(), config)
	failure, isFailure := errors.AsType[status.Failure](err)
	if !isFailure || failure.Code != status.CodeSupervisionFailed {
		t.Fatalf("stalled activation exited %d and reported %v, want %s", code, err, status.CodeSupervisionFailed)
	}
	if code != status.GuardFailed {
		t.Fatalf("stalled activation exited %d, want %d", code, status.GuardFailed)
	}
	stalledActivationContentionFailsAfterOwnedCleanupStep1(t, root)
}

// stalledActivationContentionFailsAfterOwnedCleanupStep1 is one step of TestStalledActivationContentionFailsAfterOwnedCleanup.
func stalledActivationContentionFailsAfterOwnedCleanupStep1(t *testing.T, root string) {
	t.Helper()

	var err error
	summaryPaths, globError := filepath.Glob(filepath.Join(root, "*.summary.json"))
	if globError != nil || len(summaryPaths) != 1 {
		t.Fatalf("stalled activation summary paths=%v error=%v", summaryPaths, globError)
	}
	summaryData, readError := os.ReadFile(summaryPaths[0])
	if readError != nil {
		t.Fatal(readError)
	}
	var summary evidence.Summary
	if err = json.Unmarshal(summaryData, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Outcome.Outcome() != evidence.OutcomeTaskFailed {
		t.Fatalf("stalled activation summary=%+v", summary)
	}
	receipts, readError := os.ReadDir(filepath.Join(root, "receipts"))
	if readError != nil || len(receipts) != 1 {
		t.Fatalf("stalled activation receipts=%d error=%v", len(receipts), readError)
	}
	receiptData, readError := os.ReadFile(filepath.Join(root, "receipts", receipts[0].Name()))
	if readError != nil || !bytes.Contains(receiptData, []byte(`"state":"started-activation-failure"`)) {
		t.Fatalf("stalled activation receipt=%s error=%v", receiptData, readError)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestSupervisionContentionDoesNotStopHealthyWork(t *testing.T) {
	// Once the child is running, every shared-root read is an observation. A
	// peer holding the lock through several sample intervals must never cost
	// the caller its healthy child.
	root := contendedRoot(t)
	config := contendedReservationConfig(t, root, func(sharedRoot string) {
		holdCoordinationLock(t, sharedRoot, 50*time.Millisecond, 400*time.Millisecond)
	})

	code, err := Run(context.Background(), config)
	if err != nil {
		t.Fatalf("contended supervision reported %v", err)
	}
	if code != 0 {
		t.Fatalf("contended supervision exited %d, want 0", code)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestReservationStatusWaitsOutABusyCoordinationRoot(t *testing.T) {
	// Reading the shared root is an inspection every repository performs while
	// its peers hold the lock for their own bounded transactions. Ordinary
	// contention must not turn that read into a failure.
	root := t.TempDir()
	marker := coordinationMarker{SchemaVersion: 1, Mode: coordinationModeReservation}
	if err := writeCoordinationMarker(root, marker); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireCoordinationLock(system.Production, context.Background(), root, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(300*time.Millisecond, func() {
		if err := releaseCoordinationLock(system.Production, lock); err != nil {
			t.Fatalf("releaseCoordinationLock: %v", err)
		}
	})

	totals, statusError := ReservationStatus(context.Background(), root)

	if statusError != nil {
		t.Fatalf("status of a briefly contended root reported %v", statusError)
	}
	if totals.Mode != "reservation" {
		t.Fatalf("status reported mode %q, want reservation", totals.Mode)
	}
}

func TestRunDefersWhenTheRequestedPortIsHeldByALiveOwner(t *testing.T) {
	t.Parallel()

	// A service port held by a live peer is retryable lease pressure: the guard
	// returns the internal capacity-deferral status, which the public contract
	// reports as exit 124 naming hippo.limit.capacity-deferred. A caller that
	// cannot tell it apart from a configuration or supervision failure has no
	// basis to retry.
	leaseRoot := t.TempDir()
	const port = 45_213
	held, err := AcquirePortLease(leaseRoot, port, "holder", 45_000, 46_000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ReleasePortLease(leaseRoot, held) }) //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.

	settings := policy.DefaultPolicy()
	settings.SampleInterval = 10 * time.Millisecond
	settings.AdmissionWindow = 200 * time.Millisecond
	settings.LeaseWait = 100 * time.Millisecond

	code, runError := Run(context.Background(), RunConfig{
		Command:       "/bin/sh",
		Arguments:     []string{"-c", "exit 0"},
		TaskClass:     policy.TaskService,
		Environment:   os.Environ(),
		EvidenceRoot:  t.TempDir(),
		DiskPath:      ".",
		LeasePort:     port,
		LeaseOwner:    "contender",
		LeaseMinimum:  45_000,
		LeaseMaximum:  46_000,
		PortLeaseRoot: leaseRoot,
		Collector:     &controlledRunCollector{},
		Policy:        settings,
		Resolution:    policy.Resolution{RequestedProfile: "balanced", ResolvedProfile: "balanced", Concurrency: 1},
		Sleep:         func(time.Duration) {},
		Now:           time.Now,
		Stderr:        &bytes.Buffer{},
	})

	requireStop(t, code, runError, policy.ReasonCapacityDeferred)
}

// TestEnvironmentValueResolvesLastDuplicate pins duplicate-key resolution to the
// semantics the child actually observes. os/exec dedupes Cmd.Env keeping the last
// occurrence of a key, and withEnvironment already produces that layout by stripping
// prior matches before appending. A first-match reader disagrees with both, so the
// guard would admit against one value while the child it launches reads another.
// The ordinary Go idiom for overriding one variable, append(os.Environ(), "K=v"),
// produces exactly this duplicate.
func TestEnvironmentValueResolvesLastDuplicate(t *testing.T) {
	t.Parallel()

	environment := []string{"HIPPO_SESSION=ambient", "OTHER=1", "HIPPO_SESSION=override"}

	if got := environmentValue(environment, "HIPPO_SESSION"); got != "override" {
		t.Fatalf("environmentValue resolved %q, want the last duplicate %q", got, "override")
	}

	// The reader must agree with the writer.
	written := withEnvironment(environment, "HIPPO_SESSION", "written")
	if got := environmentValue(written, "HIPPO_SESSION"); got != "written" {
		t.Fatalf("environmentValue after withEnvironment resolved %q, want %q", got, "written")
	}

	// withEnvironmentIfMissing reads through the same helper, so an ambient empty
	// first entry must not mask a real later value.
	unchanged := withEnvironmentIfMissing(
		[]string{"BUILD_WORKERS=", "BUILD_WORKERS=8"}, "BUILD_WORKERS", "11",
	)
	if got := environmentValue(unchanged, "BUILD_WORKERS"); got != "8" {
		t.Fatalf("withEnvironmentIfMissing produced %q, want the caller's %q", got, "8")
	}
}

func Run(ctx context.Context, config RunConfig) (int, error) {
	engine := NewEngine()
	engine.hooks = config
	return (application.RunServices{Coordination: engine, Workload: engine, Ports: engine, Evidence: evidence.RunRepository{}, Clock: RunClock{}}).Run(ctx, Input(config))
}

func finalOutcome(outcome evidence.Outcome) (evidence.Outcome, error) {
	return application.FinalOutcome(outcome)
}

func promoteRelease(code int, initial, release error) (int, error) {
	return application.PromoteRelease(code, initial, release)
}

func promoteFinalize(code int, initial, finalize error, launched bool) (int, error) {
	return (application.RunServices{Evidence: evidence.RunRepository{}}).PromoteFinalize(code, initial, finalize, launched)
}

func AcquireSession(ctx context.Context, root, inherited string, class policy.TaskClass, wait time.Duration) (*Session, error) {
	engine := NewEngine()
	config := application.RunConfig{EvidenceRoot: root, Environment: []string{"HIPPO_SESSION=" + inherited}, TaskClass: class, Now: time.Now}
	config.Policy.LeaseWait = wait
	lease, err := (application.RunServices{Coordination: engine, Clock: RunClock{}, Evidence: evidence.RunRepository{}}).Acquire(ctx, config)
	return engine.TakeSession(lease.Lease), err
}

func AcquireReservation(ctx context.Context, root, inherited string, class policy.TaskClass, profile policy.ProfileName, hash string, plan coordination.ReservationPlan, owners int, wait time.Duration) (*Session, error) {
	return AcquireReservationWithOptions(ctx, root, inherited, class, profile, hash, plan, owners, wait, ReservationAdmissionOptions{})
}

func AcquireReservationWithOptions(ctx context.Context, root, inherited string, class policy.TaskClass, profile policy.ProfileName, hash string, plan coordination.ReservationPlan, owners int, wait time.Duration, options ReservationAdmissionOptions) (*Session, error) {
	engine := NewEngine()
	config := application.RunConfig{EvidenceRoot: root, Environment: []string{"HIPPO_SESSION=" + inherited}, TaskClass: class, Now: options.Now, ConfigHash: hash, ReservationPlan: plan, ReservationPolicy: coordination.ReservationPolicy{Enabled: true, MaxActiveOwners: owners}, ReservationMetadata: options.Metadata, AdmissionPause: options.Pause, AdmissionHeartbeat: options.Heartbeat, AdmissionCleanupWait: options.CleanupWait}
	if config.Now == nil {
		config.Now = time.Now
	}
	config.Policy.LeaseWait = wait
	config.Resolution.ResolvedProfile = profile
	lease, err := (application.RunServices{Coordination: engine, Clock: RunClock{}, Evidence: evidence.RunRepository{}}).Acquire(ctx, config)
	return engine.TakeSession(lease.Lease), err
}

// AcquirePortLease exercises application retry policy through atomic runtime identity effects.
func AcquirePortLease(root string, port int, owner string, minimum, maximum int) (*PortLease, error) {
	engine := NewEngine()
	lease, err := (application.RunServices{Ports: engine}).AcquirePort(application.RunConfig{PortLeaseRoot: root, LeasePort: port, LeaseOwner: owner, LeaseMinimum: minimum, LeaseMaximum: maximum})
	return engine.TakePort(lease), err
}
