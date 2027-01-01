package runtime //nolint:testpackage // The containment tests drive the unexported launcher seams, as run_test.go does.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/policy"
)

// chainGenerationLimit bounds the fork chain. A fix that fails to retire the chain still ends, at this many generations.
const chainGenerationLimit = 5000

// chainScript is one generation of a setsid fork chain. Each generation records its pid, starts the next generation
// detached, and exits, so every later generation is orphaned and reparents to the launcher.
const chainScript = `n=$1
dir=$2
echo "$n $$" >> "$dir/generations"
if [ "$n" -ge %d ]; then exec sleep 300; fi
setsid sh "$0" $((n + 1)) "$dir" </dev/null >/dev/null 2>&1 &
exit 0
`

// readGenerations returns the (generation, pid) pairs the chain has recorded so far.
func readGenerations(t *testing.T, path string) [][2]int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var pairs [][2]int
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		generation, genError := strconv.Atoi(fields[0])
		pid, pidError := strconv.Atoi(fields[1])
		if genError != nil || pidError != nil {
			t.Fatalf("malformed generation record %q", line)
		}
		pairs = append(pairs, [2]int{generation, pid})
	}

	return pairs
}

// containmentRetired reports whether a process is gone and not a live or zombie process of this run. Unlike
// containmentGone it does not accept a zombie: a zombie still holds a pid and a process-table slot.
func containmentRetired(pid int) bool {
	deadline := time.Now().Add(time.Second)
	for {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitForExit waits for the launcher to exit, and fails the test rather than hang if it does not.
func waitForExit(t *testing.T, lifetime *supervisedLifetime) error {
	t.Helper()
	select {
	case err := <-lifetime.exited:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("the launcher did not exit within 20 seconds")

		return nil
	}
}

// runForkChainFailure runs a fork chain under a payload that exits 1. The chain's generations may ignore SIGTERM when
// ignoreTerm is set. The chain must end with the run: no generation may start after the launcher exits, and none may survive it.
func runForkChainFailure(t *testing.T, ignoreTerm bool) {
	t.Helper()
	directory := t.TempDir()
	script := filepath.Join(directory, "chain.sh")
	body := fmt.Sprintf(chainScript, chainGenerationLimit)
	if ignoreTerm {
		body = "trap '' TERM\n" + body
	}
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	payload := "sh " + script + " 0 " + directory + " & sleep 0.3; exit 1"
	lifetime, _ := containmentStart(t, payload)
	generationsPath := filepath.Join(directory, "generations")
	t.Cleanup(func() {
		for _, pair := range readGenerations(t, generationsPath) {
			containmentReap(pair[1])
		}
	})
	if err := waitForExit(t, lifetime); err == nil {
		t.Fatal("a payload that exits 1 must end with a failing status")
	}
	atExit := len(readGenerations(t, generationsPath))
	time.Sleep(500 * time.Millisecond)
	if after := len(readGenerations(t, generationsPath)); after != atExit {
		t.Fatalf("the fork chain grew from %d to %d generations after the launcher exited", atExit, after)
	}
	for _, pair := range readGenerations(t, generationsPath) {
		if !containmentRetired(pair[1]) {
			t.Fatalf("generation %d (pid %d) survived the launcher", pair[0], pair[1])
		}
	}
}

// TestForkChainIsRetiredWhenARunFails: a failed payload leaves a fork chain behind, and the run must retire it.
//
//nolint:paralleltest // The test runs real launcher processes and reads their process table.
func TestForkChainIsRetiredWhenARunFails(t *testing.T) {
	runForkChainFailure(t, false)
}

// TestForkChainIgnoringTermIsRetiredWhenARunFails: generations that ignore SIGTERM still end with the run, because each
// one is killed after its own grace, and any generation that appears after the deadline is killed at once.
//
//nolint:paralleltest // The test runs real launcher processes and reads their process table.
func TestForkChainIgnoringTermIsRetiredWhenARunFails(t *testing.T) {
	runForkChainFailure(t, true)
}

// TestStopDuringGroupWaitRetiresDetachedDescendant: a clean exit waits for its group; a stop that arrives while it
// waits must retire the detached descendant too, not only the group.
//
//nolint:paralleltest // The test runs real launcher processes and reads their process table.
func TestStopDuringGroupWaitRetiresDetachedDescendant(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "pid")
	script := "sleep 30 & " + fmt.Sprintf(containmentDetached, pidPath) + "; exit 0"
	lifetime, _ := containmentStart(t, script)
	descendant := containmentPID(t, pidPath)
	time.Sleep(300 * time.Millisecond)
	waitError, stopError := terminateAndWait(system.Production, lifetime, containmentGrace, 5*time.Second)
	if stopError != nil {
		t.Fatalf("stop during the group wait = %v (wait %v), want confirmed retirement", stopError, waitError)
	}
	if !containmentRetired(descendant) {
		t.Fatalf("detached descendant %d survived a stop that arrived during the group wait", descendant)
	}
}

// TestOrphanZombiesAreReapedWhileThePayloadRuns: an orphan that exits while the payload runs must not stay a zombie
// for the rest of the run, because it would keep its pid and count against the process limits.
//
//nolint:paralleltest // The test runs real launcher processes and reads their process table.
func TestOrphanZombiesAreReapedWhileThePayloadRuns(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "pid")
	script := fmt.Sprintf("(sleep 0.1 & echo $! > %[1]s.tmp; mv %[1]s.tmp %[1]s); sleep 5", pidPath)
	lifetime, _ := containmentStart(t, script)
	orphan := containmentPID(t, pidPath)
	if !containmentRetired(orphan) {
		t.Fatalf("orphan %d stayed a zombie while the payload ran, want the launcher to reap it", orphan)
	}
	_, _ = terminateAndWait(system.Production, lifetime, containmentGrace, 5*time.Second) //nolint:errcheck // The test ends the payload; its outcome is not what is checked.
}

var _ = strconv.Itoa

// TestHandshakeFailureReachesTheParent: a launcher that reports why it refused surfaces that reason to the caller.
//
//nolint:paralleltest // The test runs a real launcher process and reads its report pipe.
func TestHandshakeFailureReachesTheParent(t *testing.T) {
	launcher := filepath.Join(t.TempDir(), "refusing-launcher")
	script := "#!/bin/sh\nprintf '%s\\n' '{\"failure\":\"launcher needs pidfd support\"}' >&3\nexit 1\n"
	if err := os.WriteFile(launcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	config := RunConfig{
		WorkingDirectory: t.TempDir(), Arguments: []string{"-c", "true"},
		ChildStdin: strings.NewReader(""), ChildStdout: io.Discard, ChildStderr: io.Discard,
	}
	config.Policy = policy.DefaultPolicy()
	_, err := startSupervisedLifetimeWithLauncher(
		system.Production, t.Context(), config, "/bin/sh", os.Environ(), launcher, 10*time.Second,
	)
	if !errors.Is(err, errLifetimeLauncherCouldNotActivate) || !strings.Contains(err.Error(), "pidfd") {
		t.Fatalf("start error = %v, want the activation failure carrying the launcher's reason", err)
	}
}

// TestHandshakeWithoutAGroupIsRefused: a launcher that reports neither a group nor a failure is refused, not trusted.
//
//nolint:paralleltest // The test runs a real launcher process and reads its report pipe.
func TestHandshakeWithoutAGroupIsRefused(t *testing.T) {
	launcher := filepath.Join(t.TempDir(), "silent-launcher")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nprintf '%s\\n' '{}' >&3\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := RunConfig{
		WorkingDirectory: t.TempDir(), Arguments: []string{"-c", "true"},
		ChildStdin: strings.NewReader(""), ChildStdout: io.Discard, ChildStderr: io.Discard,
	}
	config.Policy = policy.DefaultPolicy()
	_, err := startSupervisedLifetimeWithLauncher(system.Production, t.Context(), config, "/bin/sh", os.Environ(), launcher, 10*time.Second)
	if !errors.Is(err, errLifetimeLauncherCouldNotActivate) {
		t.Fatalf("start error = %v, want the activation refusal", err)
	}
}

// TestLauncherRefusesAnInvalidGraceBeforeAnythingStarts: a malformed grace from the guard is a refusal with status 1.
func TestLauncherRefusesAnInvalidGraceBeforeAnythingStarts(t *testing.T) {
	t.Setenv(lifetimeGraceEnvironment, "-5")
	if code := runLifetimeLauncher(t.TempDir(), "/bin/true", nil); code != 1 {
		t.Fatalf("launcher exit = %d, want 1 for a negative grace", code)
	}
}

// TestHandshakeThatIsNotJSONIsNotConfirmed: a launcher whose report cannot be read is not confirmed, so the run fails.
//
//nolint:paralleltest // The test runs a real launcher process and reads its report pipe.
func TestHandshakeThatIsNotJSONIsNotConfirmed(t *testing.T) {
	launcher := filepath.Join(t.TempDir(), "garbled-launcher")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nprintf 'not a report\\n' >&3\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := RunConfig{
		WorkingDirectory: t.TempDir(), Arguments: []string{"-c", "true"},
		ChildStdin: strings.NewReader(""), ChildStdout: io.Discard, ChildStderr: io.Discard,
	}
	config.Policy = policy.DefaultPolicy()
	_, err := startSupervisedLifetimeWithLauncher(system.Production, t.Context(), config, "/bin/sh", os.Environ(), launcher, 10*time.Second)
	if !errors.Is(err, errLifetimeLauncherDidNotConfirm) {
		t.Fatalf("start error = %v, want the unconfirmed activation", err)
	}
}
