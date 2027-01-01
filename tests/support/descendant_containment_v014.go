package support

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	runtimeadapter "github.com/wahidyankf/hippo/internal/adapters/runtime"
	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/tests/contract"
)

// containmentBindings binds the scenarios that prove no process descending from a guarded child outlives the run it
// was part of, and that a payload starts with no negative oom_score_adj from its launcher.
func (driver *Driver) containmentBindings() []contract.StepBinding {
	prepare, assert := driver.prepareV04Scenario, driver.assertV04Scenario

	return []contract.StepBinding{
		step(`^a reserved child that leaves a detached descendant outside its process group and runs until stopped$`,
			prepare("detached stop", func(root string) error { return requireV04DetachedDescendant(root, "stop") })),
		step(`^its owning guard is stopped$`, driver.exerciseReservationScenarioV04),
		step(`^the detached descendant has ended before the guard returns on Linux and keeps running on other platforms$`, assert("detached stop")),
		step(`^a reserved child that leaves a detached descendant outside its process group and exits with code 3$`,
			prepare("detached failure", func(root string) error { return requireV04DetachedDescendant(root, "fail") })),
		step(`^the guard reports the child exit$`, driver.exerciseReservationScenarioV04),
		step(`^the guard exits with code 3 and the detached descendant has ended before it returns on Linux and keeps running on other platforms$`, assert("detached failure")),
		step(`^a reserved child that leaves a detached descendant outside its process group and exits zero$`,
			prepare("detached clean", func(root string) error { return requireV04DetachedDescendant(root, "clean") })),
		step(`^the detached descendant keeps running, and standard error names one outlived process on Linux and nothing on other platforms$`, assert("detached clean")),
		step(`^a caller whose oom_score_adj is -1000$`, prepare("oom start", requireV04OOMStart)),
		step(`^the launcher prepares its payload start$`, driver.exerciseReservationScenarioV04),
		step(`^the payload starts at oom_score_adj 0 and the caller keeps -1000 with no warning$`, assert("oom start")),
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

	return assessDetachedExit(runtime.GOOS, mode, descendant, run, wantCode, stderr.String())
}

// The modes name the outcome a detached-descendant check drives.
const (
	detachedStop  = "stop"
	detachedFail  = "fail"
	detachedClean = "clean"
)

// detachCommand starts its argument in a new session. Linux has setsid(1); other platforms have no such command, so perl's
// POSIX::setsid does the same job there.
func detachCommand() string {
	if runtime.GOOS == linuxPlatform {
		return "setsid"
	}

	return `perl -MPOSIX -e 'POSIX::setsid(); exec @ARGV'`
}

// detachedRunScript is the payload that leaves a sleeping descendant outside its group, then stops, fails, or exits 0.
func detachedRunScript(pidPath, mode string) (string, int) {
	return detachedRunScriptUsing(detachCommand(), pidPath, mode)
}

// detachedReportPolls bounds how long a detached payload waits for its descendant's report: 500 polls of 10 ms.
const detachedReportPolls = 500

// detachedRunScriptUsing is detachedRunScript with the command that detaches the descendant given by the caller. The
// descendant writes its own pid only after it has left the payload's group, and the payload waits for that report before
// it stops, fails, or exits. A stop therefore never reaches a descendant that is still in the group. A descendant that
// never reports fails the payload with status 97.
func detachedRunScriptUsing(detach, pidPath, mode string) (string, int) {
	report := fmt.Sprintf("echo $$ > %[1]s.tmp; mv %[1]s.tmp %[1]s; exec sleep 300", pidPath)
	start := fmt.Sprintf("%[1]s sh -c '%[2]s' </dev/null >/dev/null 2>&1 &", detach, report)
	wait := fmt.Sprintf("i=0; while [ ! -f %[1]s ] && [ $i -lt %[2]d ]; do sleep 0.01; i=$((i+1)); done; [ -f %[1]s ] || exit 97", pidPath, detachedReportPolls)
	script := start + " " + wait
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

// assessDetachedExit judges the guard's exit and the descendant's fate for one mode on the named platform. On Linux the
// launcher retires the descendant; elsewhere only the payload's group is signalled, so the descendant keeps running and
// no warning names it.
func assessDetachedExit(goos, mode string, descendant int, run v04GuardResult, wantCode int, stderr string) error {
	if mode != detachedStop {
		if run.err != nil {
			return fmt.Errorf("guard error: %w", run.err)
		}
		if run.code != wantCode {
			return fmt.Errorf("guard exit = %d, want code %d", run.code, wantCode)
		}
	}
	if goos != linuxPlatform {
		if syscall.Kill(descendant, 0) != nil {
			return errors.New("detached descendant was stopped on a platform that signals only the payload group")
		}
		if strings.Contains(stderr, "outlived") {
			return fmt.Errorf("standard error = %q, want no outlived line outside Linux", stderr)
		}

		return nil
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

// requireV04OOMStart runs a payload start under a caller score of -1000 and checks that the payload starts at zero, that the
// caller's score is restored after the start, and that nothing is warned.
func requireV04OOMStart(root string) error {
	score := filepath.Join(root, strconv.Itoa(os.Getpid()), "oom_score_adj")
	if err := os.MkdirAll(filepath.Dir(score), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(score, []byte("-1000\n"), 0o600); err != nil {
		return err
	}
	var warnings bytes.Buffer
	atStart := ""
	err := runtimeadapter.ShieldPayloadStart(root, &warnings, func() error {
		data, readError := os.ReadFile(score)
		atStart = strings.TrimSpace(string(data))

		return readError
	})
	if err != nil {
		return err
	}
	if atStart != "0" {
		return fmt.Errorf("payload start saw oom_score_adj %q, want 0", atStart)
	}
	after, err := os.ReadFile(score)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(after)) != "-1000" {
		return fmt.Errorf("caller oom_score_adj = %q after the start, want -1000 restored", after)
	}
	if warnings.Len() != 0 {
		return fmt.Errorf("the start warned: %q", warnings.String())
	}

	return nil
}

// requireV04OOMUnreadable starts a payload whose caller score cannot be read: the start still happens, and exactly one
// warning is written.
func requireV04OOMUnreadable(root string) error {
	var warnings bytes.Buffer
	started := false
	err := runtimeadapter.ShieldPayloadStart(filepath.Join(root, "absent"), &warnings, func() error {
		started = true

		return nil
	})
	if err != nil {
		return fmt.Errorf("the start failed: %w", err)
	}
	if !started {
		return errors.New("the payload did not start")
	}
	if lines := strings.Count(warnings.String(), "\n"); lines != 1 {
		return fmt.Errorf("warnings = %q, want one line", warnings.String())
	}

	return nil
}
