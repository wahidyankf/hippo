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
	"slices"
	"strings"
	"syscall"
	"time"

	guard "github.com/wahidyankf/hippo/internal/adapters/runtime"
	"github.com/wahidyankf/hippo/internal/status"
	"github.com/wahidyankf/hippo/tests/contract"
)

// The compiled helpers drive only the built binary: what they arrange is files in the shared root, host evidence the
// binary reads, real child processes, and signals.

// compiledRunWait bounds one compiled command as a hang guard. It is not a property under test.
const compiledRunWait = 2 * time.Minute

// waitFlag bounds how long a run waits in the admission queue.
const waitFlag = "--wait-for-admission"

// heldChildScript publishes that the child started and then waits for its gate. The bound keeps a child from
// outliving an abandoned scenario.
const heldChildScript = `printf ready > "$HELD_READY"; n=0; while [ ! -e "$HELD_GATE" ] && [ "$n" -lt 6000 ]; do sleep 0.02; n=$((n+1)); done`

// reservationPool is a schema 2 configuration whose shared pool holds at most cpu CPUs and memoryMiB of memory.
func reservationPool(cpu, memoryMiB int) string {
	return fmt.Sprintf(`{"schemaVersion":2,"coordination":{"maxCpu":%d,"maxMemoryMiB":%d}}`, cpu, memoryMiB)
}

// byAdapter returns compiled for the end-to-end adapter, which drives only the built binary, and inProcess otherwise.
func (driver *Driver) byAdapter(inProcess, compiled func(string) error) func(string) error {
	if driver.mode == contract.E2E {
		return compiled
	}

	return inProcess
}

// compiledCommand builds one invocation of the built binary against root, with evidence of the scenario's described
// host, the quiet one unless a step described another. The extra variables are added after the inherited ones, so they
// win.
func (driver *Driver) compiledCommand(
	ctx context.Context, root string, extra []string, arguments ...string,
) (*exec.Cmd, error) {
	if driver.binary == "" {
		return nil, errors.New("HIPPO_BIN is required")
	}
	directory, err := driver.temporaryRoot()
	if err != nil {
		return nil, err
	}
	environment := append(os.Environ(), hippoRootEnvironment+"="+root)
	environment, err = driver.describedEnvironment(driver.host, append(environment, extra...))
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, driver.binary, arguments...)
	command.Env, command.Dir = environment, directory

	return command, nil
}

// compiledResult is what a caller of the built binary sees.
type compiledResult struct {
	exitCode       int
	stdout, stderr string
}

// runCompiled runs one command of the built binary to its end.
func (driver *Driver) runCompiled(root string, extra []string, arguments ...string) (compiledResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), compiledRunWait)
	defer cancel()
	command, err := driver.compiledCommand(ctx, root, extra, arguments...)
	if err != nil {
		return compiledResult{}, err
	}
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	command.Stdout, command.Stderr = stdout, stderr
	runError := command.Run()
	if ctx.Err() != nil {
		return compiledResult{}, fmt.Errorf("compiled command %v did not end: %w", arguments, ctx.Err())
	}

	return compiledResult{exitCode: exitCode(runError), stdout: stdout.String(), stderr: stderr.String()}, nil
}

// runArguments spells a `run` of one shell script, with the configuration written beside it when there is one.
func (driver *Driver) runArguments(config, script string, options ...string) ([]string, error) {
	arguments := []string{runCommandName, diskPathFlag, "."}
	if config != "" {
		directory, err := driver.temporaryRoot()
		if err != nil {
			return nil, err
		}
		path := filepath.Join(directory, "hippo.local.json")
		if err = os.WriteFile(path, []byte(config), 0o600); err != nil {
			return nil, err
		}
		arguments = append(arguments, configFlag, path)
	}
	arguments = append(arguments, options...)

	return append(arguments, "--", shellPath, "-c", script), nil
}

// admitCompiled asks the built binary to run a child that only marks that it started.
func (driver *Driver) admitCompiled(root, config string, options ...string) (boundaryOutcome, error) {
	directory, err := driver.temporaryRoot()
	if err != nil {
		return boundaryOutcome{}, err
	}
	marker := filepath.Join(directory, "child-started")
	arguments, err := driver.runArguments(config, childStartedScript, options...)
	if err != nil {
		return boundaryOutcome{}, err
	}
	result, err := driver.runCompiled(root, []string{"CHILD_MARKER=" + marker}, arguments...)
	if err != nil {
		return boundaryOutcome{}, err
	}
	_, statError := os.Stat(marker)

	return boundaryOutcome{exitCode: result.exitCode, stderr: result.stderr, childStarted: statError == nil}, nil
}

// requireAdmittedCompiled requires that the built binary launches a child and passes its status on.
func (driver *Driver) requireAdmittedCompiled(root, config string, options ...string) error {
	outcome, err := driver.admitCompiled(root, config, options...)
	if err != nil {
		return err
	}
	if outcome.exitCode != 0 || !outcome.childStarted {
		return fmt.Errorf("the request was not admitted: exit=%d stderr=%q", outcome.exitCode, outcome.stderr)
	}

	return nil
}

// requireRefusedCompiled requires one closed status and reason from a run, with no child.
func (driver *Driver) requireRefusedCompiled(
	root, config string, exit int, reason status.Code, options ...string,
) (boundaryOutcome, error) {
	outcome, err := driver.admitCompiled(root, config, options...)
	if err != nil {
		return outcome, err
	}

	return outcome, outcome.requireReason(exit, reason)
}

// requireDeferredCompiled requires a capacity deferral: exit 124 naming hippo.limit.capacity-deferred, and no child.
// A schema 2 run without a wait budget queues for minutes, so one that names none gets a short budget.
func (driver *Driver) requireDeferredCompiled(root, config string, options ...string) error {
	if !slices.Contains(options, waitFlag) {
		options = append(slices.Clone(options), waitFlag, "200ms")
	}
	_, err := driver.requireRefusedCompiled(root, config, status.LimitShed, status.CodeLimitCapacityDeferred, options...)

	return err
}

// compiledTotals reads the reservation totals `status --json` publishes for root.
func (driver *Driver) compiledTotals(root string) (guard.ReservationTotals, error) {
	result, err := driver.runCompiled(root, nil, statusCommandName, jsonFlag, diskPathFlag, ".")
	if err != nil {
		return guard.ReservationTotals{}, err
	}
	var payload struct {
		Coordination guard.ReservationTotals `json:"coordination"`
	}
	if result.exitCode != 0 {
		return payload.Coordination, fmt.Errorf("status exit=%d stderr=%q", result.exitCode, result.stderr)
	}

	return payload.Coordination, json.Unmarshal([]byte(result.stdout), &payload)
}

// awaitTotals waits until the totals `status --json` publishes satisfy ready.
func (driver *Driver) awaitTotals(root, want string, ready func(guard.ReservationTotals) bool) error {
	deadline := time.Now().Add(fixtureLivenessWait)
	for {
		totals, err := driver.compiledTotals(root)
		if err == nil && ready(totals) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("shared root never showed %s: totals=%+v error=%w", want, totals, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// heldRun is one compiled `run` that stays alive, as an owner or as a queued waiter, until its gate opens.
type heldRun struct {
	command       *exec.Cmd
	ready, gate   string
	stderr        *bytes.Buffer
	exited        chan struct{}
	waitError     error
	cancelContext context.CancelFunc
}

// heldRequest says which compiled run to start and how.
type heldRequest struct {
	root, config string
	// script runs before the child waits on its gate.
	script      string
	environment []string
	options     []string
}

// queueCompiled starts a compiled run without waiting for its child, which a waiter does not have yet.
func (driver *Driver) queueCompiled(request heldRequest) (*heldRun, error) {
	directory, err := driver.temporaryRoot()
	if err != nil {
		return nil, err
	}
	run := &heldRun{
		ready: filepath.Join(directory, "ready"), gate: filepath.Join(directory, "gate"),
		stderr: &bytes.Buffer{}, exited: make(chan struct{}),
	}
	arguments, err := driver.runArguments(request.config, request.script+heldChildScript, request.options...)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), compiledRunWait)
	extra := append([]string{"HELD_READY=" + run.ready, "HELD_GATE=" + run.gate}, request.environment...)
	run.command, err = driver.compiledCommand(ctx, request.root, extra, arguments...)
	if err != nil {
		cancel()

		return nil, err
	}
	run.cancelContext = cancel
	run.command.Stderr = run.stderr
	// A surviving descendant may hold the stderr pipe open after the guard is gone.
	run.command.WaitDelay = time.Second
	if err = run.command.Start(); err != nil {
		cancel()

		return nil, err
	}
	go func() {
		run.waitError = run.command.Wait()
		close(run.exited)
	}()
	driver.stops = append(driver.stops, run.stop)

	return run, nil
}

// holdCompiled starts a compiled run and waits until its child is running.
func (driver *Driver) holdCompiled(request heldRequest) (*heldRun, error) {
	run, err := driver.queueCompiled(request)
	if err != nil {
		return nil, err
	}

	return run, run.awaitChild()
}

// awaitChild waits until the guarded child is running, and fails if the guard ends first.
func (run *heldRun) awaitChild() error {
	deadline := time.Now().Add(fixtureLivenessWait)
	for {
		if _, err := os.Stat(run.ready); err == nil {
			return nil
		}
		select {
		case <-run.exited:
			return fmt.Errorf("held run ended before its child started: exit=%d stderr=%q", exitCode(run.waitError), run.stderr)
		default:
		}
		if time.Now().After(deadline) {
			return errors.New("held run did not start its child")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// open lets the guarded child exit.
func (run *heldRun) open() error { return os.WriteFile(run.gate, nil, 0o600) }

// wait returns the exit status of the guard once it has ended.
func (run *heldRun) wait() (int, error) {
	select {
	case <-run.exited:
		return exitCode(run.waitError), nil
	case <-time.After(fixtureLivenessWait):
		return 0, errors.New("held run did not end")
	}
}

// release opens the gate and requires the guard to pass the child's success on.
func (run *heldRun) release() error {
	if err := run.open(); err != nil {
		return err
	}
	code, err := run.wait()
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("held run exit=%d stderr=%q", code, run.stderr)
	}

	return nil
}

// signal delivers one signal to the guard process alone, never to its child.
func (run *heldRun) signal(signal syscall.Signal) error { return run.command.Process.Signal(signal) }

// stop ends whatever is left of the run during teardown.
func (run *heldRun) stop() {
	_ = run.open()                  //nolint:errcheck // Teardown: the child also ends on its own bound.
	_ = run.signal(syscall.SIGCONT) //nolint:errcheck // Teardown: a guard that already ended takes no signal.
	select {
	case <-run.exited:
	case <-time.After(fixtureLivenessWait):
		run.cancelContext()
		<-run.exited
	}
	run.cancelContext()
}

// ledgerPath is the reservation ledger of a shared root.
func ledgerPath(root string) string { return filepath.Join(root, "reservations.json") }

// rewriteLedger edits the reservation ledger of a shared root while the named guards are stopped, so none of them
// reads a half-written or not-yet-edited ledger. It takes the coordination lock first, so no guard is stopped while
// holding it. A nil edit only stops the guards. They stay stopped until thaw is called.
func rewriteLedger(root string, edit func(map[string]any), runs ...*heldRun) (func() error, error) {
	lock, err := holdCoordinationMutation(root)
	if err != nil {
		return nil, err
	}
	thaw := func() error {
		failures := make([]error, 0, len(runs))
		for _, run := range runs {
			failures = append(failures, run.signal(syscall.SIGCONT))
		}

		return errors.Join(failures...)
	}
	err = stopAndEdit(root, edit, runs)
	if err = errors.Join(err, releaseHeldCoordination(lock)); err != nil {
		return nil, errors.Join(err, thaw())
	}

	return thaw, nil
}

// stopAndEdit stops the guards and then replaces the ledger with its edited form, keeping every integer exact.
func stopAndEdit(root string, edit func(map[string]any), runs []*heldRun) error {
	for _, run := range runs {
		if err := run.signal(syscall.SIGSTOP); err != nil {
			return err
		}
	}
	if edit == nil {
		return nil
	}
	data, err := os.ReadFile(ledgerPath(root))
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var ledger map[string]any
	if err = decoder.Decode(&ledger); err != nil {
		return err
	}
	edit(ledger)
	if data, err = json.Marshal(ledger); err != nil {
		return err
	}

	return os.WriteFile(ledgerPath(root), append(data, '\n'), 0o600)
}

// requireNoPrivateText requires that a diagnostic repeats none of the private values.
func requireNoPrivateText(diagnostic string, private ...string) error {
	for _, value := range private {
		if value != "" && strings.Contains(diagnostic, value) {
			return errors.New("the diagnostic exposed a private path or token")
		}
	}

	return nil
}
