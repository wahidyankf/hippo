package support

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/wahidyankf/hippo/internal/bootstrap"
	"github.com/wahidyankf/hippo/tests/support/runtimewiring"

	"github.com/wahidyankf/hippo/internal/adapters/cli"
	"github.com/wahidyankf/hippo/internal/adapters/evidence"
	guard "github.com/wahidyankf/hippo/internal/adapters/runtime"
	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
	"github.com/wahidyankf/hippo/tests/contract"
)

const (
	// historyWindow is the thirty days of history the history scenarios ask for.
	historyWindow    = "30d"
	hippoFixtureName = "hippo"
	standardTierName = "standard"
	worktreeTagValue = "worktree"
)

func (driver *Driver) labeledReservationOwnerV05() error {
	if driver.mode == contract.E2E {
		return driver.holdCompiledLabeledOwner()
	}
	if err := driver.emptyCoordinationRoot(); err != nil {
		return err
	}
	plan := guard.ReservationPlan{
		Capacity:  guard.ReservationVector{CPU: 4, MemoryBytes: 8 * policy.GiB},
		Requested: guard.ReservationVector{CPU: 2, MemoryBytes: 3 * policy.GiB},
		Allocated: guard.ReservationVector{CPU: 2, MemoryBytes: 3 * policy.GiB},
		Minimum:   guard.ReservationVector{CPU: 2, MemoryBytes: 3 * policy.GiB},
		Maximum:   guard.ReservationVector{CPU: 4, MemoryBytes: 6 * policy.GiB},
		Tier:      standardTierName,
	}
	session, err := runtimewiring.AcquireReservationWithOptions(
		context.Background(), driver.leaseRoot, "", policy.TaskEphemeral, "balanced", "hash", plan, 2, time.Minute,
		guard.ReservationAdmissionOptions{Metadata: guard.ReservationMetadata{
			Source: hippoFixtureName, Tags: map[string]string{"checkout": worktreeTagValue}, Tier: standardTierName,
		}},
	)
	if err != nil {
		return err
	}
	driver.admissionSession = session
	base := time.Now()
	driver.samples = []policy.Sample{healthySample(base), healthySample(base.Add(time.Second))}

	return nil
}

func (driver *Driver) filteredLabeledStatusV05() error {
	if driver.mode == contract.E2E {
		return driver.filteredCompiledLabeledStatus()
	}
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	code, err := bootstrap.WithDefaults(system.Production, cli.Application{
		Stdout: stdout, Stderr: stderr, Environment: []string{"HIPPO_ROOT=" + driver.leaseRoot},
		Collector: &sequenceCollector{samples: driver.samples}, Sleep: func(time.Duration) {},
	}).Run(context.Background(), []string{
		"status", jsonFlag, sourceFlagName, hippoFixtureName, tagFlagName, "checkout=worktree",
	})
	driver.exitCode, driver.output, driver.errorOutput = code, stdout.String(), stderr.String()

	return err
}

func (driver *Driver) requireFilteredLabeledStatusV05() error {
	if driver.exitCode != 0 {
		return fmt.Errorf("status exit=%d stderr=%s", driver.exitCode, driver.errorOutput)
	}
	var payload struct {
		SchemaVersion int `json:"schemaVersion"`
		Coordination  struct {
			Owners []guard.ReservationEntry `json:"owners"`
		} `json:"coordination"`
	}
	if err := json.Unmarshal([]byte(driver.output), &payload); err != nil {
		return err
	}
	if payload.SchemaVersion != 5 || len(payload.Coordination.Owners) != 1 {
		return fmt.Errorf("unexpected labeled status: %s", driver.output)
	}
	owner := payload.Coordination.Owners[0]
	if owner.Source != hippoFixtureName || owner.Tier != standardTierName || owner.Tags["checkout"] != worktreeTagValue {
		return fmt.Errorf("unexpected owner labels: %+v", owner)
	}
	for _, forbidden := range []string{"command", "argument", "workingDirectory", driver.leaseRoot} {
		if strings.Contains(driver.output, forbidden) {
			return fmt.Errorf("status exposed forbidden %q: %s", forbidden, driver.output)
		}
	}

	return nil
}

func (driver *Driver) labeledHistoryV05() error {
	root, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	driver.leaseRoot = root
	now := time.Now().UTC()
	for _, source := range []string{hippoFixtureName, "rhino"} {
		row := evidence.Summary{
			SchemaVersion: 5, RunID: source, Source: source, Tags: map[string]string{"checkout": worktreeTagValue},
			TaskClass: policy.RecordedClass(policy.TaskEphemeral), ResourceTier: standardTierName,
			Outcome:    evidence.Recorded(evidence.OutcomePassed),
			FinishedAt: now.Format(time.RFC3339Nano),
		}
		encoded, encodeError := json.Marshal(row)
		if encodeError != nil {
			return encodeError
		}
		if err = os.WriteFile(filepath.Join(root, source+".summary.json"), append(encoded, '\n'), 0o600); err != nil {
			return err
		}
	}

	return nil
}

func (driver *Driver) filteredHistoryV05() error {
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	code, err := bootstrap.WithDefaults(system.Production, cli.Application{
		Stdout: stdout, Stderr: stderr, Environment: []string{"HIPPO_ROOT=" + driver.leaseRoot},
	}).Run(context.Background(), []string{historyCommandName, sinceFlagName, historyWindow, "--source", hippoFixtureName, jsonFlag})
	driver.exitCode, driver.output, driver.errorOutput = code, stdout.String(), stderr.String()

	return err
}

func (driver *Driver) requireFilteredHistoryV05() error {
	if driver.exitCode != 0 {
		return errors.New(driver.errorOutput)
	}
	if !strings.Contains(driver.output, `"runId":"hippo"`) || strings.Contains(driver.output, `"runId":"rhino"`) {
		return fmt.Errorf("history filter mismatch: %s", driver.output)
	}
	for _, forbidden := range []string{"command", "argument", "workingDirectory", driver.leaseRoot} {
		if strings.Contains(driver.output, forbidden) {
			return fmt.Errorf("history exposed forbidden %q: %s", forbidden, driver.output)
		}
	}

	return nil
}

func (driver *Driver) stableWatchV05() error {
	root, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	driver.leaseRoot = root
	base := time.Now().UTC()
	driver.samples = []policy.Sample{healthySample(base), healthySample(base)}

	return nil
}

func (driver *Driver) jsonWatchV05() error {
	ctx, interrupt := context.WithCancelCause(context.Background())
	defer interrupt(nil)
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	sleeps := 0
	code, err := bootstrap.WithDefaults(system.Production, cli.Application{
		Stdout: stdout, Stderr: stderr, Environment: []string{"HIPPO_ROOT=" + driver.leaseRoot},
		Collector: &sequenceCollector{samples: driver.samples},
		Sleep: func(time.Duration) {
			sleeps++
			if sleeps == 2 {
				interrupt(status.Interruption{Signal: int(syscall.SIGINT)})
			}
		},
	}).Run(ctx, []string{watchCommandName, jsonFlag, intervalFlagName, "1s"})
	driver.exitCode, driver.output, driver.errorOutput = code, stdout.String(), stderr.String()

	return err
}

func (driver *Driver) requireJSONWatchV05() error {
	if driver.exitCode != 130 || driver.errorOutput != "" {
		return fmt.Errorf("watch exit=%d stderr=%s, want 130 and no diagnostic", driver.exitCode, driver.errorOutput)
	}
	trimmed := strings.TrimSpace(driver.output)
	if strings.Count(trimmed, "\n") != 0 || !strings.Contains(trimmed, `"`+schemaVersionField+`":5`) {
		return fmt.Errorf("unexpected watch snapshots: %q", driver.output)
	}

	return nil
}

func requireEmergencyPressureV05(root string) error {
	transactional, err := acquireV04Victim(root, policy.TaskTransactional, 25_001)
	if err != nil {
		return err
	}
	defer func() { _ = guard.ReleaseReservation(root, transactional) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	service, err := acquireV04Victim(root, policy.TaskService, 25_002)
	if err != nil {
		return err
	}
	defer func() { _ = guard.ReleaseReservation(root, service) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	ephemeral, err := acquireV04Victim(root, policy.TaskEphemeral, 25_003)
	if err != nil {
		return err
	}
	defer func() { _ = guard.ReleaseReservation(root, ephemeral) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.

	victim, selected, err := guard.SelectEmergencyPressureVictim(root, guard.ShedCausePressure)
	if err != nil || !selected || victim.Token != ephemeral.Token {
		return fmt.Errorf("emergency ephemeral victim=%+v selected=%v error=%w", victim, selected, err)
	}
	if err = guard.ReleaseReservation(root, ephemeral); err != nil {
		return err
	}
	return requireEmergencyPressureV05Step1(root, service, transactional)
}

// requireEmergencyPressureV05Step1 is one step of requireEmergencyPressureV05.
func requireEmergencyPressureV05Step1(root string, service, transactional *guard.Session) error {
	var err error
	var victim guard.ReservationOwner
	var selected bool
	victim, selected, err = guard.SelectEmergencyPressureVictim(root, guard.ShedCausePressure)
	if err != nil || !selected || victim.Token != service.Token {
		return fmt.Errorf("emergency service victim=%+v selected=%v error=%w", victim, selected, err)
	}
	if err = guard.ReleaseReservation(root, service); err != nil {
		return err
	}
	if _, selected, err = guard.SelectPressureVictim(root, guard.ShedCausePressure); err != nil || selected {
		return fmt.Errorf("ordinary pressure selected transaction: selected=%v error=%w", selected, err)
	}
	victim, selected, err = guard.SelectEmergencyPressureVictim(root, guard.ShedCausePressure)
	if err != nil || !selected || victim.Token != transactional.Token {
		return fmt.Errorf("emergency transaction victim=%+v selected=%v error=%w", victim, selected, err)
	}

	return runInternalGuardRegressionV04("TestRunEmergencyTransactionalStopWritesReceiptWithoutRetry")
}

// corruptHistoryArchiveBytes is what the corrupt archive holds, so the
// assertion can prove the query left it exactly as it was.
const (
	corruptHistoryArchiveBytes = "not gzip"
	historyArchiveDirectory    = "history"
)

func (driver *Driver) corruptHistoryArchive() error {
	root, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	driver.leaseRoot = root
	if err = os.Mkdir(filepath.Join(root, historyArchiveDirectory), 0o700); err != nil {
		return err
	}
	archive := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly) + ".jsonl.gz"

	return os.WriteFile(filepath.Join(root, historyArchiveDirectory, archive), []byte(corruptHistoryArchiveBytes), 0o600)
}

func (driver *Driver) queryHistory() error {
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	code, _ := bootstrap.WithDefaults(system.Production, cli.Application{ //nolint:errcheck // The exit status is what this check asserts; the error carries the same outcome.
		Stdout: stdout, Stderr: stderr, Environment: []string{"HIPPO_ROOT=" + driver.leaseRoot},
	}).Run(context.Background(), []string{historyCommandName, sinceFlagName, historyWindow})
	driver.exitCode, driver.output, driver.errorOutput = code, stdout.String(), stderr.String()

	return nil
}

func (driver *Driver) requireUnreadableHistory() error {
	if driver.exitCode != status.GuardFailed || !strings.Contains(driver.errorOutput, "hippo: [hippo.evidence.unreadable]") {
		return fmt.Errorf("exit=%d stderr=%q", driver.exitCode, driver.errorOutput)
	}
	archives, err := filepath.Glob(filepath.Join(driver.leaseRoot, historyArchiveDirectory, "*.jsonl.gz"))
	if err != nil || len(archives) != 1 {
		return fmt.Errorf("archives=%v error=%w", archives, err)
	}
	data, err := os.ReadFile(archives[0])
	if err != nil || string(data) != corruptHistoryArchiveBytes {
		return fmt.Errorf("the query changed the corrupt archive: %q error=%w", data, err)
	}

	return nil
}

// recordedOutcomeRun and recordedTaskClassRun name the one summary each
// recorded-word scenario writes.
const (
	recordedOutcomeRun   = "recorded-outcome"
	recordedTaskClassRun = "recorded-task-class"
)

// summaryRecordingOutcome leaves, in a root of its own, the bytes a run wrote
// with the given outcome. It writes plain JSON rather than an evidence.Summary,
// because the point is a word another HIPPO version recorded and this one has
// no name for: the typed summary could not even hold it.
func (driver *Driver) summaryRecordingOutcome(outcome string) error {
	return driver.writeRecordedSummary(recordedOutcomeRun, string(policy.TaskEphemeral), outcome)
}

// summaryRecordingTaskClass is summaryRecordingOutcome for the task class: the
// bytes a run wrote with a class this version has no name for.
func (driver *Driver) summaryRecordingTaskClass(class string) error {
	return driver.writeRecordedSummary(recordedTaskClassRun, class, "passed")
}

// writeRecordedSummary stages one current summary, as plain JSON, in a root of
// the scenario's own.
func (driver *Driver) writeRecordedSummary(runID, class, outcome string) error {
	root, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	driver.leaseRoot = root
	encoded, err := json.Marshal(map[string]any{
		schemaVersionField: 5, runIDField: runID, "source": hippoFixtureName,
		"taskClass": class, "resourceTier": standardTierName, "outcome": outcome,
		"finishedAt": time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(root, runID+".summary.json"), append(encoded, '\n'), 0o600)
}

// requestJSONHistory asks for thirty days of history as JSON from the root the
// scenario staged: in process at the unit and integration boundaries, through
// the compiled binary at the end-to-end one.
func (driver *Driver) requestJSONHistory() error {
	arguments := []string{historyCommandName, sinceFlagName, historyWindow, jsonFlag}
	if driver.mode == e2eMode {
		return driver.runBinaryInRoot(driver.leaseRoot, arguments...)
	}
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	code, err := bootstrap.WithDefaults(system.Production, cli.Application{
		Stdout: stdout, Stderr: stderr, Environment: []string{hippoRootEnvironment + "=" + driver.leaseRoot},
	}).Run(context.Background(), arguments)
	driver.exitCode, driver.output, driver.errorOutput = code, stdout.String(), stderr.String()

	return err
}

// runBinaryInRoot runs the compiled binary with root as its shared evidence
// root, and records its exit status and both streams.
func (driver *Driver) runBinaryInRoot(root string, arguments ...string) error {
	return driver.runBinaryWith(map[string]string{hippoRootEnvironment: root}, arguments...)
}

// runBinaryWith runs the compiled binary with the given variables set over the
// fixed quiet host evidence, and records its exit status and both streams. The
// callers' subject is never host admission, so the runner's own load must not
// decide whether the run is admitted.
func (driver *Driver) runBinaryWith(values map[string]string, arguments ...string) error {
	environment, err := driver.quietHostEnvironment(environmentWith(values))
	if err != nil {
		return err
	}
	command := exec.CommandContext(context.Background(), driver.binary, arguments...)
	command.Env = environment
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	command.Stdout, command.Stderr = stdout, stderr
	err = command.Run()
	driver.exitCode, driver.output, driver.errorOutput = 0, stdout.String(), stderr.String()
	if exitError, failed := errors.AsType[*exec.ExitError](err); failed {
		driver.exitCode = exitError.ExitCode()

		return nil
	}

	return err
}

func (driver *Driver) requireHistoryRowOutcome(outcome string) error {
	row, err := driver.onlyHistoryRow(recordedOutcomeRun)
	if err != nil {
		return err
	}
	if row.Outcome != outcome {
		return fmt.Errorf("history row %+v, want its outcome to read %s", row, outcome)
	}

	return nil
}

func (driver *Driver) requireHistoryRowTaskClass(class string) error {
	row, err := driver.onlyHistoryRow(recordedTaskClassRun)
	if err != nil {
		return err
	}
	if row.TaskClass != class {
		return fmt.Errorf("history row %+v, want its task class to read %s", row, class)
	}

	return nil
}

// historyRow is the part of one history row the recorded-word scenarios read.
type historyRow struct {
	RunID     string `json:"runId"`
	Outcome   string `json:"outcome"`
	TaskClass string `json:"taskClass"`
}

// onlyHistoryRow returns the single row history listed, which must be the
// summary the scenario staged under runID, after history exited 0.
func (driver *Driver) onlyHistoryRow(runID string) (historyRow, error) {
	if driver.exitCode != 0 {
		return historyRow{}, fmt.Errorf("history exit=%d stderr=%s", driver.exitCode, driver.errorOutput)
	}
	var payload struct {
		Rows []historyRow `json:"rows"`
	}
	if err := json.Unmarshal([]byte(driver.output), &payload); err != nil {
		return historyRow{}, err
	}
	if len(payload.Rows) != 1 || payload.Rows[0].RunID != runID {
		return historyRow{}, fmt.Errorf("history rows %+v, want one %s row", payload.Rows, runID)
	}

	return payload.Rows[0], nil
}
