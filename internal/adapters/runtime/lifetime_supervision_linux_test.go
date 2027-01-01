package runtime //nolint:testpackage // The containment tests drive the unexported launcher seams, as run_test.go does.

import (
	"os/exec" //nolint:depguard // Real processes are the subject: they test the group, pidfd, and subreaper seams.
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// TestPinnedSignalFailsClosedOnAPidfdFailure covers the pidfd open and the pidfd signal failure paths.
func TestPinnedSignalFailsClosedOnAPidfdFailure(t *testing.T) {
	t.Parallel()

	if err := pinnedSignal(0, func() bool { return true }, syscall.SIGTERM); err == nil {
		t.Fatal("pidfd open of pid 0 = nil, want the open failure")
	}
	child := exec.CommandContext(t.Context(), "/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() }) //nolint:errcheck // Teardown only: the child is this test's own.
	if err := pinnedSignal(child.Process.Pid, func() bool { return true }, syscall.Signal(0x7fff)); err == nil {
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
