package support

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	runtimeadapter "github.com/wahidyankf/hippo/internal/adapters/runtime"
	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/tests/contract"
)

// containmentBindings binds the scenarios that prove no process descending from a guarded child outlives the run it
// was part of, and that a launcher raises the payload's negative oom_score_adj after it starts.
func (driver *Driver) containmentBindings() []contract.StepBinding {
	prepare, assert := driver.prepareV04Scenario, driver.assertV04Scenario

	return []contract.StepBinding{
		step(`^a reserved child that leaves a detached descendant outside its process group and runs until stopped$`,
			prepare("detached stop", func(root string) error { return requireV04DetachedDescendant(root, "stop") })),
		step(`^its owning guard is stopped$`, driver.exerciseReservationScenarioV04),
		step(`^the detached descendant has ended before the guard returns$`, assert("detached stop")),
		step(`^a reserved child that leaves a detached descendant outside its process group and exits with code 3$`,
			prepare("detached failure", func(root string) error { return requireV04DetachedDescendant(root, "fail") })),
		step(`^the guard reports the child exit$`, driver.exerciseReservationScenarioV04),
		step(`^the guard exits with code 3 and the detached descendant has ended before it returns$`, assert("detached failure")),
		step(`^a reserved child that leaves a detached descendant outside its process group and exits zero$`,
			prepare("detached clean", func(root string) error { return requireV04DetachedDescendant(root, "clean") })),
		step(`^the detached descendant keeps running and standard error names one outlived process$`, assert("detached clean")),
		step(`^a caller whose oom_score_adj is -1000$`, prepare("oom raise", requireV04OOMRaise)),
		step(`^the launcher prepares its payload start$`, driver.exerciseReservationScenarioV04),
		step(`^the inherited oom_score_adj is 0 with no warning$`, assert("oom raise")),
		step(`^a caller whose oom_score_adj cannot be read$`, prepare("oom unreadable", requireV04OOMUnreadable)),
		step(`^the launcher warns once and does not fail the run$`, assert("oom unreadable")),
	}
}

// requireV04DetachedDescendant runs a guarded child whose descendant leaves the payload's process group and session.
// The mode names the outcome: a stop, a failing exit, or a clean exit. The check ends the descendant in every mode, so
// a failed assertion leaves no process behind.
func requireV04DetachedDescendant(root, mode string) error {
	pidPath := filepath.Join(root, "detached-pid")
	script, wantCode := detachedRunScript(pidPath, mode)
	stderr := &bytes.Buffer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := startDetachedGuard(ctx, root, script, stderr)
	descendant, err := awaitDetachedPID(pidPath)
	if err != nil {
		cancel()

		return err
	}
	defer killDetachedIfAlive(descendant)
	if mode == detachedStop {
		cancel()
	}
	run, err := awaitDetachedGuard(done)
	if err != nil {
		return err
	}

	return assessDetachedExit(mode, descendant, run, wantCode, stderr.String())
}

// The modes name the outcome a detached-descendant check drives.
const (
	detachedStop  = "stop"
	detachedFail  = "fail"
	detachedClean = "clean"
)

// detachedRunScript is the payload that leaves a sleeping descendant outside its group, then stops, fails, or exits 0.
func detachedRunScript(pidPath, mode string) (string, int) {
	script := fmt.Sprintf("setsid sleep 300 </dev/null >/dev/null 2>&1 & echo $! > %[1]s.tmp; mv %[1]s.tmp %[1]s", pidPath)
	switch mode {
	case detachedStop:
		return script + "; exec sleep 300", 0
	case detachedFail:
		return script + "; exit 3", 3
	default:
		return script + "; exit 0", 0
	}
}

// startDetachedGuard runs the guard in the background and reports its result on the returned channel.
func startDetachedGuard(ctx context.Context, root, script string, stderr *bytes.Buffer) <-chan v04GuardResult {
	done := make(chan v04GuardResult, 1)
	go func() {
		code, runError := RunGuard(ctx, runtimeadapter.RunConfig{
			Command: "/bin/sh", Arguments: []string{"-c", script}, TaskClass: policy.TaskEphemeral,
			EvidenceRoot: filepath.Join(root, "shared"), Environment: os.Environ(),
			Collector: &sequenceCollector{samples: []policy.Sample{healthySample(time.Now())}}, Policy: v04FastPolicy(),
			Resolution:        policy.Resolution{RequestedProfile: profileMinimal, ResolvedProfile: profileMinimal, Concurrency: 1},
			ReservationPolicy: v04ReservationPolicy(), ReservationPlan: v04Plan(1, 256*policy.MiB),
			ChildStdin: bytes.NewBuffer(nil), ChildStdout: &bytes.Buffer{}, ChildStderr: stderr, Stderr: &bytes.Buffer{},
		})
		done <- v04GuardResult{code: code, err: runError}
	}()

	return done
}

// awaitDetachedGuard waits for the guard to return, and fails if it does not return in time.
func awaitDetachedGuard(done <-chan v04GuardResult) (v04GuardResult, error) {
	select {
	case run := <-done:
		return run, nil
	case <-time.After(fixtureLivenessWait):
		return v04GuardResult{}, errors.New("guard did not return")
	}
}

// killDetachedIfAlive ends the test's own sleep on every path.
func killDetachedIfAlive(pid int) {
	if syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck // Teardown: ends the test's own sleep on every path.
	}
}

// assessDetachedExit judges the guard's exit and the descendant's fate for one mode.
func assessDetachedExit(mode string, descendant int, run v04GuardResult, wantCode int, stderr string) error {
	if mode != detachedStop {
		if run.err != nil {
			return fmt.Errorf("guard error: %w", run.err)
		}
		if run.code != wantCode {
			return fmt.Errorf("guard exit = %d, want code %d", run.code, wantCode)
		}
	}
	if mode == detachedClean {
		return assessDetachedCleanExit(descendant, stderr)
	}
	if !awaitDetachedGone(descendant) {
		return errors.New("detached descendant outlived the run")
	}

	return nil
}

// assessDetachedCleanExit checks that a clean exit left the descendant running and printed one warning line.
func assessDetachedCleanExit(descendant int, stderr string) error {
	if syscall.Kill(descendant, 0) != nil {
		return errors.New("detached descendant was stopped after a clean exit")
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "1 process") {
		return fmt.Errorf("standard error = %q, want one line naming 1 process", stderr)
	}

	return nil
}

// awaitDetachedPID waits for the payload to report its detached descendant's pid through the file.
func awaitDetachedPID(path string) (int, error) {
	deadline := time.Now().Add(fixtureLivenessWait)
	for {
		if data, err := os.ReadFile(path); err == nil {
			if pid, convError := strconv.Atoi(strings.TrimSpace(string(data))); convError == nil && pid > 0 {
				return pid, nil
			}
		}
		if time.Now().After(deadline) {
			return 0, errors.New("detached descendant was not reported")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// awaitDetachedGone reports whether the process ended. A zombie has ended: only its reaper is outside this run.
func awaitDetachedGone(pid int) bool {
	deadline := time.Now().Add(2 * time.Second)
	for {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return true
		}
		if data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat")); err == nil && strings.Contains(string(data), ") Z ") {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// requireV04OOMRaise checks that a negative caller score is raised to zero with no warning.
func requireV04OOMRaise(root string) error {
	path := filepath.Join(root, "oom_score_adj")
	if err := os.WriteFile(path, []byte("-1000\n"), 0o600); err != nil {
		return err
	}
	var warnings bytes.Buffer
	runtimeadapter.RaiseNegativeOOMScore(path, &warnings)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(data)) != "0" {
		return fmt.Errorf("oom_score_adj = %q after the raise, want 0", data)
	}
	if warnings.Len() != 0 {
		return fmt.Errorf("the raise warned: %q", warnings.String())
	}

	return nil
}

// requireV04OOMUnreadable checks that an unreadable score yields exactly one warning and no failure.
func requireV04OOMUnreadable(root string) error {
	var warnings bytes.Buffer
	runtimeadapter.RaiseNegativeOOMScore(filepath.Join(root, "absent", "oom_score_adj"), &warnings)
	if lines := strings.Count(warnings.String(), "\n"); lines != 1 {
		return fmt.Errorf("warnings = %q, want one line", warnings.String())
	}

	return nil
}
