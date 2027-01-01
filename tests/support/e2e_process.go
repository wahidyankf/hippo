package support

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	guard "github.com/wahidyankf/hippo/internal/adapters/runtime"
	"github.com/wahidyankf/hippo/internal/status"
	"github.com/wahidyankf/hippo/tests/contract"
)

// Process scenarios use only what a caller has: real child processes, signals, the shared root, and host evidence.

// runCompiledChild runs one shell script under the built binary and keeps what the caller saw.
func (driver *Driver) runCompiledChild(script, input string, extra, unset []string, options ...string) error {
	arguments, err := driver.runArguments("", script, options...)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), compiledRunWait)
	defer cancel()
	command, err := driver.compiledCommand(ctx, driver.leaseRoot, extra, arguments...)
	if err != nil {
		return err
	}
	command.Env = withoutNames(command.Env, unset)
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	command.Stdin, command.Stdout, command.Stderr = strings.NewReader(input), stdout, stderr
	runError := command.Run()
	driver.exitCode, driver.output, driver.errorOutput = exitCode(runError), stdout.String(), stderr.String()

	return ctx.Err()
}

func withoutNames(environment, names []string) []string {
	kept := make([]string, 0, len(environment))
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		if !slices.Contains(names, name) {
			kept = append(kept, entry)
		}
	}

	return kept
}

// concurrencyProbe prints the profile, the canonical concurrency, and every mapping a scenario asks about.
const concurrencyProbe = `printf '%s:%s:%s:%s:%s:%s\n' "$HIPPO_PROFILE" "$HIPPO_CONCURRENCY" "${TOOL_WORKERS-unset}" ` +
	`"${CALLER_WORKERS-unset}" "${NX_PARALLEL-unset}" "${GOMAXPROCS-unset}"`

func (driver *Driver) inspectCompiledEnvironment() error {
	options := make([]string, 0, 2*len(driver.concurrencyEnvironment))
	for _, name := range driver.concurrencyEnvironment {
		options = append(options, "--concurrency-env", name)
	}
	var extra []string
	for _, entry := range driver.childEnvironment {
		if strings.HasPrefix(entry, callerWorkersName+"=") {
			extra = append(extra, entry)
		}
	}
	unset := []string{toolWorkersName, "NX_PARALLEL", "GOMAXPROCS"}
	if len(extra) == 0 {
		unset = append(unset, callerWorkersName)
	}

	return driver.runCompiledChild(concurrencyProbe, "", extra, unset, options...)
}

// requireCompiledConcurrency requires the probe line, where the host decides the concurrency the guard resolved.
func (driver *Driver) requireCompiledConcurrency(mapped bool) error {
	fields := strings.Split(strings.TrimSuffix(driver.output, "\n"), ":")
	if driver.exitCode != 0 || len(fields) != 6 {
		return fmt.Errorf("exit=%d stdout=%q stderr=%q", driver.exitCode, driver.output, driver.errorOutput)
	}
	concurrency, err := strconv.Atoi(fields[1])
	if err != nil || concurrency < 1 {
		return fmt.Errorf("canonical concurrency %q is not a positive number", fields[1])
	}
	want := []string{profileBalanced, fields[1], unsetValue, unsetValue, unsetValue, unsetValue}
	if mapped {
		want[2], want[3] = fields[1], "3"
	}
	if strings.Join(fields, ":") != strings.Join(want, ":") {
		return fmt.Errorf("child saw %q, want %q", driver.output, strings.Join(want, ":"))
	}

	return nil
}

func (driver *Driver) requestCompiledInvalidMappings() {
	driver.invalidMappingsRejected = true
	for _, name := range []string{"9INVALID", sessionVariable} {
		_, err := driver.requireRefusedCompiled(
			driver.leaseRoot, "", status.CallerError, status.CodeArgsInvalid, "--concurrency-env", name,
		)
		if err != nil {
			driver.invalidMappingsRejected = false
			driver.errorOutput = fmt.Sprintf("name=%q: %v", name, err)

			return
		}
	}
}

func (driver *Driver) copyCompiledStreams() error {
	return driver.runCompiledChild(
		`IFS= read -r value; printf 'stdout:%s\n' "$value"; printf 'stderr:%s\n' "$value" >&2`, driver.childInput, nil, nil,
	)
}

// stubbornScript records each termination request and keeps running, and publishes its process ID.
const stubbornScript = `trap 'printf t >> "$TERMINATIONS"' TERM; printf '%s' "$$" > "$CHILD_PID"; `

// holdStubborn holds a child that ignores termination, and returns the files it writes.
func (driver *Driver) holdStubborn(root, config string) (*heldRun, string, string, error) {
	directory, err := driver.temporaryRoot()
	if err != nil {
		return nil, "", "", err
	}
	terminations, pidPath := filepath.Join(directory, "terminations"), filepath.Join(directory, "pid")
	run, err := driver.holdCompiled(heldRequest{
		root: root, config: config, script: stubbornScript,
		environment: []string{"TERMINATIONS=" + terminations, "CHILD_PID=" + pidPath},
	})
	if err != nil {
		return nil, "", "", fmt.Errorf("hold a child that ignores termination: %w", err)
	}

	return run, terminations, pidPath, nil
}

// childGone reports whether the process whose ID is in pidPath has ended.
func childGone(pidPath string) (bool, error) {
	data, err := os.ReadFile(pidPath)
	if err != nil {
		return false, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return false, err
	}

	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH), nil
}

// interruptCompiledGuard interrupts the guard alone while its child ignores termination.
func (driver *Driver) interruptCompiledGuard() error {
	run, terminations, pidPath, err := driver.holdStubborn(driver.leaseRoot, "")
	if err != nil {
		return err
	}
	if err = run.signal(syscall.SIGINT); err != nil {
		return err
	}
	code, err := run.wait()
	if err != nil {
		return err
	}
	// 128 plus SIGKILL: the child ignored the request and was force-stopped.
	if code != 128+int(syscall.SIGKILL) {
		return fmt.Errorf("interrupted guard exit=%d stderr=%q", code, run.stderr)
	}
	signals, err := os.ReadFile(terminations)
	if err != nil {
		return err
	}
	gone, err := childGone(pidPath)
	driver.terminationSignals, driver.childCompleted = len(signals), !gone

	return err
}

// breakHostEvidence makes the host evidence one running guard reads unreadable.
func breakHostEvidence(environment []string) error {
	if runtime.GOOS == linuxPlatform {
		return os.Remove(filepath.Join(environmentEntry(environment, linuxEvidenceRootEnvironment), "proc", "meminfo"))
	}
	probes, _, _ := strings.Cut(environmentEntry(environment, "PATH"), string(os.PathListSeparator))
	var failures []error
	for name := range quietHostProbes {
		failures = append(failures, os.WriteFile(filepath.Join(probes, name), []byte("#!/bin/sh\nexit 1\n"), 0o700))
	}

	return errors.Join(failures...)
}

// loseCompiledHostEvidence takes the host evidence away while a child that ignores termination runs.
func (driver *Driver) loseCompiledHostEvidence() error {
	run, _, pidPath, err := driver.holdStubborn(driver.leaseRoot, "")
	if err != nil {
		return err
	}
	if err = breakHostEvidence(run.command.Env); err != nil {
		return err
	}
	code, err := run.wait()
	if err != nil {
		return err
	}
	driver.exitCode, driver.errorOutput = code, run.stderr.String()
	driver.childReaped, err = childGone(pidPath)

	return err
}

// requireCompiledSupervisionLost requires the caller's view: the child is gone and its lane can be taken again.
func (driver *Driver) requireCompiledSupervisionLost() error {
	if driver.exitCode != status.GuardFailed || !strings.Contains(driver.errorOutput, string(status.CodeSupervisionFailed)) {
		return fmt.Errorf("exit=%d stderr=%q", driver.exitCode, driver.errorOutput)
	}
	if !driver.childReaped {
		return errors.New("guarded child remained live after supervision returned")
	}

	return driver.requireAdmittedCompiled(driver.leaseRoot, "")
}

// boundedAllocationProbe prints what a child of a fixed allocation is given.
const boundedAllocationProbe = `printf '%s %s %s %s %s' "$HIPPO_CONCURRENCY" "$HIPPO_RESERVED_MEMORY_BYTES" "$MISSING" "$LOWER" "$HIGHER"`

func (driver *Driver) compiledFixedEnvironment(root string) error {
	driver.leaseRoot = root
	config := filepath.Join(root, "pool.json")
	if err := os.WriteFile(config, []byte(reservationPool(2, 1024)), 0o600); err != nil {
		return err
	}
	options := fixedVector(2, 512, configFlag, config)
	mapped := append(slices.Clone(options), "--concurrency-env", "MISSING", "--concurrency-env", "LOWER", "--concurrency-env", "HIGHER")
	if err := driver.runCompiledChild(boundedAllocationProbe, "", []string{lowerMapping, "HIGHER=9"}, []string{"MISSING"}, mapped...); err != nil {
		return err
	}
	if driver.exitCode != 0 || driver.output != "2 536870912 2 1 2" {
		return fmt.Errorf("fixed allocation: exit=%d stdout=%q stderr=%q", driver.exitCode, driver.output, driver.errorOutput)
	}
	malformed := append(slices.Clone(options), "--concurrency-env", "BAD")
	arguments, err := driver.runArguments("", childStartedScript, malformed...)
	if err != nil {
		return err
	}
	marker := filepath.Join(root, "malformed-started")
	result, err := driver.runCompiled(root, []string{"BAD=zero", "CHILD_MARKER=" + marker}, arguments...)
	if err != nil {
		return err
	}
	if result.exitCode != status.GuardFailed || !strings.Contains(result.stderr, string(status.CodePolicyReplanRequired)) {
		return fmt.Errorf("malformed mapping: exit=%d stderr=%q", result.exitCode, result.stderr)
	}

	return requireAbsent(marker)
}

// compiledLifetimeCapability starts the hidden launcher mode without the pipes a parent guard would give it.
func (driver *Driver) compiledLifetimeCapability(root string) error {
	marker := filepath.Join(root, "unauthorized-payload")
	capability := "0123456789abcdef0123456789abcdef"
	result, err := driver.runCompiled(root,
		[]string{"HIPPO_INTERNAL_LIFETIME_LAUNCHER=1", "HIPPO_INTERNAL_LIFETIME_CAPABILITY=" + capability, "UNAUTHORIZED_PAYLOAD=" + marker},
		"--hippo-internal-lifetime-launcher", "", shellPath, "-c", `: > "$UNAUTHORIZED_PAYLOAD"`,
	)
	if err != nil {
		return err
	}
	if result.exitCode != status.CallerError {
		return fmt.Errorf("unauthorized launcher exit=%d stderr=%q", result.exitCode, result.stderr)
	}
	if err = requireAbsent(marker); err != nil {
		return err
	}

	return requireNoPrivateText(result.stdout+result.stderr, capability, root)
}

// killSupervisor ends only the guard process, as a crash would, and leaves its child running.
func killSupervisor(run *heldRun) error {
	if err := run.signal(syscall.SIGKILL); err != nil {
		return err
	}
	_, err := run.wait()

	return err
}

// compiledSupervisorDeath kills a reservation guard and watches its reservation follow the child group.
func (driver *Driver) compiledSupervisorDeath(root string) error {
	owner, err := driver.holdCompiled(heldRequest{root: root, config: boundarySchemaTwo, options: reservationArguments()})
	if err != nil {
		return err
	}
	if err = killSupervisor(owner); err != nil {
		return err
	}
	totals, err := driver.compiledTotals(root)
	if err != nil || totals.ActiveOwners != 1 {
		return fmt.Errorf("the running child lost its reservation: totals=%+v error=%w", totals, err)
	}
	if err = owner.open(); err != nil {
		return err
	}

	return driver.awaitTotals(root, "the reservation reclaimed", func(totals guard.ReservationTotals) bool { return totals.ActiveOwners == 0 })
}

// freePort returns a port nothing listens on.
func freePort() (int, error) {
	var listener net.ListenConfig
	bound, err := listener.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	address, ok := bound.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.Join(errors.New("listener has no TCP port"), bound.Close())
	}

	return address.Port, bound.Close()
}

// awaitAdmitted retries until the binary admits a child, which follows the retirement of what held it back.
func (driver *Driver) awaitAdmitted(root, config string, environment []string, options ...string) error {
	deadline := time.Now().Add(fixtureLivenessWait)
	for {
		arguments, err := driver.runArguments(config, "exit 0", options...)
		if err != nil {
			return err
		}
		result, err := driver.runCompiled(root, environment, arguments...)
		if err != nil {
			return err
		}
		if result.exitCode == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("never admitted: exit=%d stderr=%q", result.exitCode, result.stderr)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// leaseOptions are the flags that lease exactly one port for an owner.
func leaseOptions(number, owner string) []string {
	return []string{
		leasePortFlagName, number, leaseMinimumFlagName, number, leaseMaximumFlagName, number, leaseOwnerFlagName, owner,
	}
}

// compiledPortSupervisorDeath kills the guard of a leased port and asks for the port while its child lives.
func (driver *Driver) compiledPortSupervisorDeath(root string) error {
	port, err := freePort()
	if err != nil {
		return err
	}
	leases, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	number := strconv.Itoa(port)
	options := leaseOptions(number, fixtureOwner)
	environment := []string{"TMPDIR=" + leases}
	owner, err := driver.holdCompiled(heldRequest{root: root, environment: environment, options: options})
	if err != nil {
		return err
	}
	if err = killSupervisor(owner); err != nil {
		return err
	}
	arguments, err := driver.runArguments("", "exit 0", append(options, taskClassFlag, taskClassService)...)
	if err != nil {
		return err
	}
	result, err := driver.runCompiled(filepath.Join(root, "competitor"), environment, arguments...)
	if err != nil {
		return err
	}
	if result.exitCode != status.LimitShed || !strings.Contains(result.stderr, string(status.CodeLimitCapacityDeferred)) {
		return fmt.Errorf("a competitor took a live port: exit=%d stderr=%q", result.exitCode, result.stderr)
	}
	if err = owner.open(); err != nil {
		return err
	}

	return driver.awaitAdmitted(filepath.Join(root, "competitor"), "", environment, append(options, taskClassFlag, taskClassService)...)
}

// compiledSchemaOneSupervisorDeath kills an exclusive-mode guard and asks for a reservation takeover.
func (driver *Driver) compiledSchemaOneSupervisorDeath(class string) error {
	root := driver.evidenceRoot
	taskClass := taskClassEphemeral
	if class == taskClassService {
		taskClass = class
	}
	owner, err := driver.holdCompiled(heldRequest{root: root, config: boundarySchemaOne, options: []string{taskClassFlag, taskClass}})
	if err != nil {
		return err
	}
	if err = killSupervisor(owner); err != nil {
		return err
	}
	if _, err = driver.requireRefusedCompiled(root, boundarySchemaTwo, status.GuardFailed, status.CodeCoordinationProtocolMismatch, reservationArguments()...); err != nil {
		return err
	}
	if err = owner.open(); err != nil {
		return err
	}

	return driver.awaitAdmitted(root, boundarySchemaTwo, nil, reservationArguments()...)
}

// queuedBehindOwner holds the whole pool and queues one waiter behind it.
func (driver *Driver) queuedBehindOwner(root string) (*heldRun, *heldRun, heldRequest, error) {
	request := heldRequest{root: root, config: reservationPool(1, 256), options: fixedVector(1, 256, waitFlag, "60s")}
	owner, err := driver.holdCompiled(request)
	if err != nil {
		return nil, nil, request, err
	}
	waiter, err := driver.queueCompiled(request)
	if err != nil {
		return nil, nil, request, err
	}
	err = driver.awaitTotals(root, "one waiter", func(totals guard.ReservationTotals) bool { return totals.WaitingOwners == 1 })

	return owner, waiter, request, err
}

// requireCancelledWaiter requires the signal status from a cancelled waiter, whose child never started.
func requireCancelledWaiter(waiter *heldRun) error {
	code, err := waiter.wait()
	if err != nil {
		return err
	}
	if code != 143 {
		return fmt.Errorf("cancelled waiter exit=%d stderr=%q", code, waiter.stderr)
	}

	return requireAbsent(waiter.ready)
}

// compiledCancelledWaiter cancels a queued run while another holder briefly holds the coordination lock.
func (driver *Driver) compiledCancelledWaiter(root string) error {
	owner, waiter, _, err := driver.queuedBehindOwner(root)
	if err != nil {
		return err
	}
	lock, err := holdCoordinationMutation(root)
	if err != nil {
		return err
	}
	signalled := waiter.signal(syscall.SIGTERM)
	time.Sleep(100 * time.Millisecond)
	if err = errors.Join(signalled, releaseHeldCoordination(lock), requireCancelledWaiter(waiter)); err != nil {
		return err
	}
	totals, err := driver.compiledTotals(root)
	if err != nil || totals.WaitingOwners != 0 || totals.ActiveOwners != 1 {
		return fmt.Errorf("the cancelled waiter stayed queued: totals=%+v error=%w", totals, err)
	}

	return owner.release()
}

// compiledFailedWaiterCleanup holds the coordination lock past the cancelled waiter's cleanup deadline.
func (driver *Driver) compiledFailedWaiterCleanup(root string) error {
	owner, waiter, request, err := driver.queuedBehindOwner(root)
	if err != nil {
		return err
	}
	queued, err := readLedger(root)
	if err != nil || len(queued.Waiters) != 1 {
		return fmt.Errorf("queued waiter: waiters=%d error=%w", len(queued.Waiters), err)
	}
	cancelled := queued.Waiters[0]
	lock, err := holdCoordinationMutation(root)
	if err != nil {
		return err
	}
	before, err := os.ReadFile(ledgerPath(root))
	if err != nil {
		return errors.Join(err, releaseHeldCoordination(lock))
	}
	identity := filepath.Join(root, "reservation-identities", cancelled.Token)
	checked := requireRetainedWaiter(waiter, ledgerPath(root), before, identity)
	follower, queueError := driver.queueCompiled(request)
	released := releaseHeldCoordination(lock)
	if queueError != nil {
		return errors.Join(checked, fmt.Errorf("queue a follower behind the cancelled waiter: %w", queueError), released)
	}
	if err = errors.Join(checked, released); err != nil {
		return err
	}
	if err = driver.requireQueuedBehind(root, cancelled, identity); err != nil {
		return err
	}

	return errors.Join(owner.release(), follower.awaitChild(), follower.release())
}

// requireRetainedWaiter cancels the waiter while its cleanup cannot take the lock, so its records must stay.
func requireRetainedWaiter(waiter *heldRun, ledger string, before []byte, identity string) error {
	checked := errors.Join(waiter.signal(syscall.SIGTERM), requireCancelledWaiter(waiter), requireFileBytes(ledger, before))
	for _, path := range []string{identity + ".lock", identity + ".anchor"} {
		_, statError := os.Stat(path)
		checked = errors.Join(checked, statError)
	}

	return checked
}

// requireQueuedBehind requires a later peer to have retired the cancelled waiter and queued the follower after it.
func (driver *Driver) requireQueuedBehind(root string, cancelled ledgerViewEntry, identity string) error {
	err := driver.awaitTotals(root, "only the follower queued", func(totals guard.ReservationTotals) bool { return totals.WaitingOwners == 1 })
	if err != nil {
		return err
	}
	current, err := readLedger(root)
	if err != nil || len(current.Waiters) != 1 || current.Waiters[0].Token == cancelled.Token || current.Waiters[0].Sequence <= cancelled.Sequence {
		return fmt.Errorf("the queue lost its order: %+v after %+v: %w", current.Waiters, cancelled, err)
	}

	return requireAbsent(identity + ".lock")
}

// compiledDetachedDescendant runs a guarded child whose descendant leaves the payload's process group and session.
func (driver *Driver) compiledDetachedDescendant(root, mode string) error {
	pidPath := filepath.Join(root, "detached-pid")
	script, wantCode := detachedRunScript(pidPath, mode)
	run, err := driver.queueCompiled(heldRequest{root: root, config: boundarySchemaTwo, script: script + "; ", options: reservationArguments()})
	if err != nil {
		return err
	}
	descendant, err := awaitDetachedPID(pidPath)
	if err != nil {
		return err
	}
	defer killDetachedIfAlive(descendant)
	if mode == detachedStop {
		if err = run.signal(syscall.SIGTERM); err != nil {
			return err
		}
	}
	code, err := run.wait()
	if err != nil {
		return err
	}

	return assessDetachedExit(runtime.GOOS, mode, descendant, v04GuardResult{code: code}, wantCode, run.stderr.String())
}

// detachedAction is the detached-descendant check of the selected adapter.
func (driver *Driver) detachedAction(mode string) func(string) error {
	if driver.mode == contract.E2E {
		return func(root string) error { return driver.compiledDetachedDescendant(root, mode) }
	}

	return func(root string) error { return requireV04DetachedDescendant(root, mode) }
}
