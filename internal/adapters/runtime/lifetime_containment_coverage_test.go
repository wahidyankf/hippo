package runtime //nolint:testpackage // The containment tests drive the unexported launcher seams, as run_test.go does.

import (
	"errors"
	"io"
	"os"
	"os/exec" //nolint:depguard // Real processes are the subject: they test the group, pidfd, and subreaper seams.
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// nonSyscallSignal is an os.Signal that is not a syscall.Signal, which the forwarder must ignore.
type nonSyscallSignal struct{}

func (nonSyscallSignal) String() string { return "non-syscall" }
func (nonSyscallSignal) Signal()        {}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestRequestStopReportsALauncherSignalFailure(t *testing.T) {
	_, port := processSliceSystem()
	lifetime := &supervisedLifetime{signalLauncher: func(os.Signal) error { return errors.New("launcher refused") }}
	if err := requestStop(port, lifetime, syscall.SIGTERM); err == nil {
		t.Fatal("requestStop with a refused launcher signal = nil, want the failure")
	}
}

func TestForwardSignalsToGroupForwardsOnlySyscallSignals(t *testing.T) {
	t.Parallel()

	child := exec.CommandContext(t.Context(), "/bin/sleep", "30")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-child.Process.Pid, syscall.SIGKILL); _ = child.Wait() }) //nolint:errcheck // Teardown only: the group is this test's own.

	forwarded := make(chan os.Signal, 2)
	var stop stopRecord
	done := forwardSignalsToGroup(forwarded, child.Process.Pid, &stop)
	forwarded <- nonSyscallSignal{}
	forwarded <- syscall.SIGTERM
	close(forwarded)
	<-done
	if !stop.requested() {
		t.Fatal("forwarded SIGTERM did not record a forced stop")
	}
	if err := child.Wait(); err == nil {
		t.Fatal("the forwarded SIGTERM did not end the group's process")
	}
}

func TestRaiseNegativeOOMScoreWarnsWhenTheWriteFails(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("a privileged process writes a read-only score file")
	}
	path := filepath.Join(t.TempDir(), "oom_score_adj")
	if err := os.WriteFile(path, []byte("-1000\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	var warnings strings.Builder
	raiseNegativeOOMScore(path, &warnings)
	if !strings.Contains(warnings.String(), "could not raise oom_score_adj") {
		t.Fatalf("warnings = %q, want the raise failure", warnings.String())
	}
}

func TestRetireAfterPayloadWaitsForAGroupMemberToLeave(t *testing.T) {
	t.Parallel()

	const group = 700
	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: 100, pgrp: group, start: 1})
	sup := kernel.supervision()
	sup.warn = io.Discard
	sup.sleep = func(time.Duration) { kernel.exit(101) }
	if err := retireAfterPayload(sup, group, &stopRecord{}, nil); err != nil {
		t.Fatalf("clean retirement while a group member leaves: %v", err)
	}
	if len(kernel.sent) != 0 {
		t.Fatalf("clean retirement signalled %+v, want none", kernel.sent)
	}
}

//nolint:paralleltest // The launcher pipes set the capability variable the launcher reads.
func TestLauncherReportsAFailedRetirement(t *testing.T) {
	report, capability, _ := containmentLauncherPipes(t)
	sup := launcherSupervision{
		tree: true, procRoot: filepath.Join(t.TempDir(), "absent"), self: 1, warn: io.Discard,
		now: time.Now, sleep: func(time.Duration) {},
	}
	if code := runLifetimeLauncherSupervised(sup, report, capability, t.TempDir(), "/bin/false", nil); code != 1 {
		t.Fatalf("launcher exit = %d after a failed retirement, want 1", code)
	}
}
