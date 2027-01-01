package runtime //nolint:testpackage // The containment tests drive the unexported launcher seams, as run_test.go does.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec" //nolint:depguard // Real processes are the subject: they test the group, pidfd, and subreaper seams.
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/policy"
)

// containmentGrace is the termination grace these tests give a payload, short so a forced stop finishes quickly.
const containmentGrace = 200 * time.Millisecond

// containmentDetached is a descendant that leaves the payload's process group and session, then reports its own pid.
// The descendant writes the pid itself, after setsid, and the payload waits for that report, so a stop never reaches it
// while it is still in the group. PIDFILE is replaced atomically so a reader never sees a partial number.
const containmentDetached = "setsid sh -c 'echo $$ > %[1]s.tmp; mv %[1]s.tmp %[1]s; exec sleep 300' </dev/null >/dev/null 2>&1 & i=0; while [ ! -f %[1]s ] && [ $i -lt 500 ]; do sleep 0.01; i=$((i+1)); done"

// containmentStart launches a real launcher whose payload is the given shell script.
func containmentStart(t *testing.T, script string) (*supervisedLifetime, *bytes.Buffer) {
	t.Helper()
	stderr := &bytes.Buffer{}
	config := RunConfig{
		WorkingDirectory: t.TempDir(), Arguments: []string{"-c", script},
		ChildStdin: strings.NewReader(""), ChildStdout: io.Discard, ChildStderr: stderr,
	}
	config.Policy = policy.DefaultPolicy()
	config.Policy.TerminationGrace = containmentGrace
	lifetime, err := startSupervisedLifetime(system.Production, context.Background(), config, "/bin/sh", os.Environ())
	if err != nil {
		t.Fatalf("start launcher: %v", err)
	}

	return lifetime, stderr
}

// containmentPID waits for the payload to report a descendant's pid through the file.
func containmentPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if data, err := os.ReadFile(path); err == nil {
			if pid, convError := strconv.Atoi(strings.TrimSpace(string(data))); convError == nil && pid > 0 {
				t.Cleanup(func() { containmentReap(pid) })

				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("payload never reported a descendant pid")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// containmentReap ends a test-owned sleep if it is still running. A test that fails before the code under test
// retires its descendant must still leave nothing behind, and the process is only ever one this test started.
func containmentReap(pid int) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return
	}
	if strings.Contains(string(data), "(sleep)") {
		_ = syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck // Teardown only: the process may already be gone.
	}
}

// containmentGone reports whether the process has ended. A zombie has ended too: it waits only for its reaper.
func containmentGone(pid int) bool {
	deadline := time.Now().Add(time.Second)
	for {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return true
		}
		if data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat")); err == nil &&
			strings.Contains(string(data), ") Z ") {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// containmentScript writes a payload whose detached descendant reports its pid, then runs the tail.
func containmentScript(pidPath, tail string) string {
	return fmt.Sprintf(containmentDetached, pidPath) + "; " + tail
}

//nolint:paralleltest // The test runs real launcher processes and reads their process table.
func TestForcedStopRetiresADetachedDescendant(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "pid")
	lifetime, _ := containmentStart(t, containmentScript(pidPath, "exec sleep 300"))
	descendant := containmentPID(t, pidPath)
	waitError, stopError := terminateAndWait(system.Production, lifetime, containmentGrace, 5*time.Second)
	if stopError != nil {
		t.Fatalf("forced stop = %v, want confirmed retirement (wait %v)", stopError, waitError)
	}
	if !containmentGone(descendant) {
		t.Fatalf("detached descendant %d survived the forced stop", descendant)
	}
}

//nolint:paralleltest // The test runs real launcher processes and reads their process table.
func TestForcedStopRetiresATermIgnoringDoubleForkedDescendant(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "pid")
	script := "trap '' TERM; (" + fmt.Sprintf(containmentDetached, pidPath) + "); exec sleep 300"
	lifetime, _ := containmentStart(t, script)
	descendant := containmentPID(t, pidPath)
	if waitError, stopError := terminateAndWait(system.Production, lifetime, containmentGrace, 5*time.Second); stopError != nil {
		t.Fatalf("forced stop = %v, want confirmed retirement (wait %v)", stopError, waitError)
	}
	if !containmentGone(descendant) {
		t.Fatalf("TERM-ignoring double-forked descendant %d survived the forced stop", descendant)
	}
}

//nolint:paralleltest // The test runs real launcher processes and reads their process table.
func TestFailedRunRetiresADetachedDescendant(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "pid")
	lifetime, _ := containmentStart(t, containmentScript(pidPath, "exit 3"))
	descendant := containmentPID(t, pidPath)
	if exitError := <-lifetime.exited; waitStatusCode(exitError) != 3 {
		t.Fatalf("launcher exit = %v, want the payload's status 3", exitError)
	}
	if !containmentGone(descendant) {
		t.Fatalf("detached descendant %d survived a failed run", descendant)
	}
}

//nolint:paralleltest // The test runs real launcher processes and reads their process table.
func TestSuccessfulRunWarnsOnceAboutDetachedDescendants(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "pid")
	lifetime, stderr := containmentStart(t, containmentScript(pidPath, "exit 0"))
	descendant := containmentPID(t, pidPath)
	if exitError := <-lifetime.exited; exitError != nil {
		t.Fatalf("successful run exit = %v, want 0", exitError)
	}
	if syscall.Kill(descendant, 0) != nil {
		t.Fatalf("detached descendant %d was stopped after a zero exit, want it left running", descendant)
	}
	lines := strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "1 process") {
		t.Fatalf("standard error = %q, want one warning naming 1 process", stderr.String())
	}
}

//nolint:paralleltest // The test runs real launcher processes and reads their process table.
func TestSuccessfulRunWithoutDescendantsStaysSilent(t *testing.T) {
	lifetime, stderr := containmentStart(t, "exit 0")
	if exitError := <-lifetime.exited; exitError != nil {
		t.Fatalf("successful run exit = %v, want 0", exitError)
	}
	if stderr.Len() != 0 {
		t.Fatalf("standard error = %q, want none", stderr.String())
	}
}

//nolint:paralleltest // The test runs real launcher processes and reads their process table.
func TestForcedStopNeverSignalsAProcessOutsideTheRun(t *testing.T) {
	unrelated := exec.CommandContext(t.Context(), "/bin/sleep", "300")
	if err := unrelated.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unrelated.Process.Kill(); _ = unrelated.Wait() }) //nolint:errcheck // Teardown only.
	pidPath := filepath.Join(t.TempDir(), "pid")
	lifetime, _ := containmentStart(t, containmentScript(pidPath, "exec sleep 300"))
	descendant := containmentPID(t, pidPath)
	if waitError, stopError := terminateAndWait(system.Production, lifetime, containmentGrace, 5*time.Second); stopError != nil {
		t.Fatalf("forced stop = %v, want confirmed retirement (wait %v)", stopError, waitError)
	}
	if syscall.Kill(unrelated.Process.Pid, 0) != nil {
		t.Fatal("an unrelated process was stopped with the run")
	}
	if !containmentGone(descendant) {
		t.Fatalf("detached descendant %d survived the forced stop", descendant)
	}
}
