//go:build linux

package support

import (
	"os"
	"os/exec" //nolint:depguard // The test runs the real payload script, which starts and detaches a real sleep.
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// TestDetachedPayloadEndsOnlyAfterTheDescendantLeavesItsGroup: this detach is slow, so a payload that takes the pid of
// its background job too early still finds the descendant in its own group. The payload must not end until the
// descendant has reported its pid from its new session.
//
//nolint:paralleltest // The test runs real shell processes and reads the process table.
func TestDetachedPayloadEndsOnlyAfterTheDescendantLeavesItsGroup(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "detached-pid")
	slowDetach := "sh -c 'sleep 0.3; exec setsid \"$@\"' sh"
	script, _ := detachedRunScriptUsing(slowDetach, pidPath, detachedClean)
	if err := exec.CommandContext(t.Context(), "/bin/sh", "-c", script).Run(); err != nil {
		t.Fatalf("payload: %v", err)
	}
	data, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatalf("descendant never reported: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("descendant reported %q, want a pid", data)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) }) //nolint:errcheck // Teardown ends the test's own sleep.
	group, err := syscall.Getpgid(pid)
	if err != nil {
		t.Fatalf("descendant %d: %v", pid, err)
	}
	if own, _ := syscall.Getpgid(0); group == own { //nolint:errcheck // Getpgid(0) names this process, which always exists.
		t.Fatalf("descendant %d is still in the payload's group when the payload ended", pid)
	}
}
