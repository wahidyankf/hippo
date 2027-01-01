package runtime //nolint:testpackage // The containment tests drive the unexported launcher seams, as run_test.go does.

import (
	"os"
	"os/exec" //nolint:depguard // Real processes are the subject: they test the group, pidfd, and subreaper seams.
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// TestPinnedSignalFailsClosedOnAPidfdFailure covers the pidfd open and the pidfd signal failure paths.
func TestPinnedSignalFailsClosedOnAPidfdFailure(t *testing.T) {
	t.Parallel()

	if _, err := pinnedSignal(0, func() bool { return true }, syscall.SIGTERM); err == nil {
		t.Fatal("pidfd open of pid 0 = nil, want the open failure")
	}
	child := exec.CommandContext(t.Context(), "/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() }) //nolint:errcheck // Teardown only: the child is this test's own.
	if _, err := pinnedSignal(child.Process.Pid, func() bool { return true }, syscall.Signal(0x7fff)); err == nil {
		t.Fatal("pidfd signal with an invalid number = nil, want the send failure")
	}
}

// TestSetChildSubreaperBecomesASubreaper makes this test process a subreaper and clears the flag again.
//
//nolint:paralleltest // The subreaper flag is process-wide, so the test runs alone.
func TestSetChildSubreaperBecomesASubreaper(t *testing.T) {
	if err := setChildSubreaper(); err != nil {
		t.Fatalf("setChildSubreaper: %v", err)
	}
	t.Cleanup(func() { _ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 0, 0, 0, 0) }) //nolint:errcheck // Teardown clears the flag this test set.
}

func TestPinnedSignalSkipsAVanishedPidAndRespectsTheVerifier(t *testing.T) {
	t.Parallel()

	if _, err := pinnedSignal(1<<30, func() bool { return true }, syscall.SIGTERM); err != nil {
		t.Fatalf("pin of an absent pid: %v", err)
	}
	child := exec.CommandContext(t.Context(), "/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() }) //nolint:errcheck // Teardown only: the child is this test's own.
	if _, err := pinnedSignal(child.Process.Pid, func() bool { return false }, syscall.SIGTERM); err != nil {
		t.Fatalf("pin with a refusing verifier: %v", err)
	}
	if syscall.Kill(child.Process.Pid, 0) != nil {
		t.Fatal("a refused pin signalled the process")
	}
	if _, err := pinnedSignal(child.Process.Pid, func() bool { return true }, syscall.SIGTERM); err != nil {
		t.Fatalf("pin with a verified process: %v", err)
	}
	if err := child.Wait(); err == nil {
		t.Fatal("verified SIGTERM did not end the child")
	}
}

func TestProductionSupervisionIsTheLinuxLauncher(t *testing.T) {
	t.Parallel()

	sup := productionSupervision()
	if !sup.tree || sup.subreaper == nil || sup.pin == nil || sup.procRoot != "/proc" ||
		sup.self != os.Getpid() || sup.oomScoreRoot != "/proc" {
		t.Fatalf("production supervision = %+v, want the Linux launcher", sup)
	}
}

func TestProbePidfdSucceedsOnThisKernel(t *testing.T) {
	t.Parallel()

	if err := probePidfd(); err != nil {
		t.Fatalf("probe = %v, want a kernel that can signal through a pidfd", err)
	}
}

// TestProbePidfdRefusesAProcessTheKernelCannotOpen: a pid the kernel cannot open a pidfd for fails the probe.
func TestProbePidfdRefusesAProcessTheKernelCannotOpen(t *testing.T) {
	t.Parallel()

	if err := probePidfdOf(-1); err == nil {
		t.Fatal("probe of an invalid pid = nil, want the pidfd refusal")
	}
}

// TestPinnedSignalReportsAProcessThatEndedBeforeTheSignal: a process that ends after its pidfd opens and before the signal is
// not signalled, and is reported as not delivered.
func TestPinnedSignalReportsAProcessThatEndedBeforeTheSignal(t *testing.T) {
	t.Parallel()

	child := exec.CommandContext(t.Context(), "/bin/sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	delivered, err := pinnedSignal(child.Process.Pid, func() bool {
		_ = child.Process.Kill() //nolint:errcheck // The child is ended here on purpose, between the open and the signal.
		_ = child.Wait()         //nolint:errcheck // Its exit status is not the subject of this test.

		return true
	}, syscall.SIGTERM)
	if err != nil || delivered {
		t.Fatalf("pinnedSignal = %t, %v; want an ended process reported as not delivered", delivered, err)
	}
}
