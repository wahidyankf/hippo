package conformance //nolint:testpackage // Deterministic lifecycle seams are intentionally exercised inside the production package.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec" //nolint:depguard // The conformance runner signals and reaps whole process groups, which only real processes show.
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
)

func TestExecuteDoesNotStartWithPreCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var starts atomic.Int32
	runtime := commandRuntime{
		start: func(*exec.Cmd) error {
			starts.Add(1)

			return nil
		},
		wait: func(*exec.Cmd) error { return nil },
		signal: func(*os.Process, syscall.Signal) error {
			return nil
		},
	}
	err := executeWithRuntime(system.Production, ctx, ".", Command{Arguments: []string{"true"}}, nil, &bytes.Buffer{}, runtime)
	if err == nil || starts.Load() != 0 {
		t.Fatalf("pre-cancelled execution started %d commands with error %v", starts.Load(), err)
	}
}

func TestCleanCapacitySkipRequiresNeverStartedDiagnostic(t *testing.T) {
	t.Parallel()

	exit := &commandError{category: "exited", exitCode: 124}
	if cleanCapacitySkip(exit, nil, true) {
		t.Fatal("bare exit 124 was accepted as a capacity skip")
	}
	if cleanCapacitySkip(exit, []byte(capacityDeferralDiagnostic+"\n"), false) {
		t.Fatal("capacity diagnostic without a never-started receipt was accepted")
	}
	if !cleanCapacitySkip(exit, []byte(capacityDeferralDiagnostic+"\n"), true) {
		t.Fatal("documented never-started capacity deferral was rejected")
	}
	if cleanCapacitySkip(&commandError{category: "exited", exitCode: 125}, []byte(capacityDeferralDiagnostic+"\n"), true) {
		t.Fatal("protocol mismatch was accepted as a capacity skip")
	}
	if cleanCapacitySkip(errors.Join(exit, errors.New("integrity failure")), []byte(capacityDeferralDiagnostic+"\n"), true) {
		t.Fatal("joined capacity and integrity failure was accepted as a clean skip")
	}
}

func TestCleanCapacitySkipMatchesWhatHippoEmits(t *testing.T) {
	t.Parallel()

	// The exact stderr a v0.8 guard writes for a capacity deferral: its own
	// progress line, then the closed reason the exit-status contract names.
	// Pinned as literal bytes so the skip cannot drift from the binary again.
	deferral := []byte("HIPPO deferred task: reservation capacity remained exhausted through the bounded wait.\n" +
		"hippo: [hippo.limit.capacity-deferred] capacity deferred this work; retry when the host is quieter\n")
	if !cleanCapacitySkip(&commandError{category: "exited", exitCode: 124}, deferral, true) {
		t.Fatal("a current capacity deferral with a never-started receipt was not skipped")
	}
	retired := []byte("HIPPO deferred task: safe admission was not reached.\n")
	if cleanCapacitySkip(&commandError{category: "exited", exitCode: 75}, retired, true) {
		t.Fatal("the retired exit 75 was accepted as a capacity skip")
	}
	shed := []byte("hippo: [hippo.limit.pressure-shed] host pressure shed this work\n")
	if cleanCapacitySkip(&commandError{category: "exited", exitCode: 124}, shed, true) {
		t.Fatal("a pressure shed, which stops a started child, was accepted as a capacity skip")
	}
}

func TestNewNeverStartedReceiptRequiresANewValidReceipt(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	receipts := filepath.Join(root, "receipts")
	if err := os.Mkdir(receipts, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(receipts, "old.json"), []byte(`{"schemaVersion":1,"state":"never-started"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	newNeverStartedReceiptRequiresANewValidReceiptStep1(t, root, receipts)
}

// newNeverStartedReceiptRequiresANewValidReceiptStep1 is one step of TestNewNeverStartedReceiptRequiresANewValidReceipt.
func newNeverStartedReceiptRequiresANewValidReceiptStep1(t *testing.T, root, receipts string) {
	t.Helper()

	before, err := receiptSnapshot(system.Production, root)
	if err != nil {
		t.Fatal(err)
	}
	if verified, verifyError := newNeverStartedReceipt(system.Production, root, before); verifyError != nil || verified {
		t.Fatalf("old receipt verified=%t error=%v", verified, verifyError)
	}
	if err = os.WriteFile(filepath.Join(receipts, "new.json"), []byte(`{"schemaVersion":1,"state":"never-started"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if verified, verifyError := newNeverStartedReceipt(system.Production, root, before); verifyError != nil || !verified {
		t.Fatalf("new receipt verified=%t error=%v", verified, verifyError)
	}
	if err = os.WriteFile(filepath.Join(receipts, "started.json"), []byte(`{"schemaVersion":1,"state":"started-safety-stop"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if verified, verifyError := newNeverStartedReceipt(system.Production, root, before); verifyError == nil || verified {
		t.Fatalf("mixed started receipt verified=%t error=%v", verified, verifyError)
	}
}

func TestExecuteBoundsPostKillReapFailure(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	waitRelease := make(chan struct{})
	runtime := commandRuntime{
		start: func(*exec.Cmd) error {
			cancel()

			return nil
		},
		wait: func(*exec.Cmd) error {
			<-waitRelease

			return nil
		},
		signal: func(*os.Process, syscall.Signal) error {
			return nil
		},
	}
	done := make(chan error, 1)
	go func() {
		done <- executeWithRuntime(system.Production, ctx, ".", Command{Arguments: []string{"true"}}, nil, &bytes.Buffer{}, runtime)
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("unreaped force-stop returned no error")
		}
	// The bound under test is the reap window itself, so this deadline tracks
	// the constant rather than a hand-picked millisecond budget.
	case <-time.After(commandStopGrace + commandReapGrace + time.Second):
		close(waitRelease)
		<-done //nolint:errcheck // This waits for the goroutine to finish; the value it reports is not what this test asserts.
		t.Fatal("post-KILL reap observation was unbounded")
	}
	close(waitRelease)
}

func TestExecuteReportsForceStopSignalFailure(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	waitRelease := make(chan struct{})
	signalCount := 0
	runtime := commandRuntime{
		start: func(*exec.Cmd) error {
			cancel()

			return nil
		},
		wait: func(*exec.Cmd) error {
			<-waitRelease

			return nil
		},
		signal: func(*os.Process, syscall.Signal) error {
			signalCount++
			if signalCount == 2 {
				close(waitRelease)

				return errors.New("synthetic signal failure")
			}

			return nil
		},
	}
	err := executeWithRuntime(system.Production, ctx, ".", Command{Arguments: []string{"true"}}, nil, &bytes.Buffer{}, runtime)
	if err == nil || !strings.Contains(err.Error(), "force-stop signal failed") {
		t.Fatalf("force-stop signal failure was not reported: %v", err)
	}
}

func TestExecuteObservesLiveGroupAfterKillFailureAndLeaderReap(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	waitRelease := make(chan struct{})
	signalCount := 0
	runtime := commandRuntime{
		start: func(*exec.Cmd) error {
			cancel()

			return nil
		},
		wait: func(*exec.Cmd) error {
			<-waitRelease

			return nil
		},
		signal: func(*os.Process, syscall.Signal) error {
			signalCount++
			if signalCount == 2 {
				close(waitRelease)

				return errors.New("synthetic kill failure")
			}

			return nil
		},
		alive: func(*os.Process) (bool, error) { return true, nil },
	}
	start := time.Now()
	err := executeWithRuntime(system.Production, ctx, ".", Command{Arguments: []string{"true"}}, nil, &bytes.Buffer{}, runtime)
	if err == nil || !strings.Contains(err.Error(), "force-stop reap timed out") {
		t.Fatalf("live group after kill failure was not reported privately: %v", err)
	}
	if elapsed := time.Since(start); elapsed < commandStopGrace+commandReapGrace {
		t.Fatalf("kill failure returned before bounded group observation: %s", elapsed)
	}
}

func TestExecuteReturnsAfterTermReap(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	waitRelease := make(chan struct{})
	signalCount := 0
	runtime := commandRuntime{
		start: func(*exec.Cmd) error {
			cancel()

			return nil
		},
		wait: func(*exec.Cmd) error {
			<-waitRelease

			return nil
		},
		signal: func(*os.Process, syscall.Signal) error {
			signalCount++
			close(waitRelease)

			return nil
		},
	}
	err := executeWithRuntime(system.Production, ctx, ".", Command{Arguments: []string{"true"}}, nil, &bytes.Buffer{}, runtime)
	if err == nil || !strings.Contains(err.Error(), "cancelled") || signalCount != 1 {
		t.Fatalf("TERM completion returned %v after %d signals", err, signalCount)
	}
}

//nolint:paralleltest // The test installs or sends process-wide signals that a parallel test would receive.
func TestSignalProcessGroupAcceptsAnExitedButUnreapedGroup(t *testing.T) {
	// Darwin answers EPERM for every signal aimed at a process group whose
	// members have exited but have not been reaped yet, because no member is
	// left that the caller may signal. Retiring a group that is already gone is
	// not a failure of the conformance run that owned it.
	command := exec.CommandContext(t.Context(), "/bin/sh", "-c", "sleep 60")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	// Darwin starts answering EPERM as soon as the group is zombie-only, while
	// Linux keeps answering success for the same state; this short bound settles
	// the first case without spending the second's time waiting for an answer
	// that never changes.
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if syscall.Kill(-command.Process.Pid, 0) != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}

	signalError := signalProcessGroup(system.Production, command.Process, syscall.SIGTERM)
	_ = command.Wait() //nolint:errcheck // Reaping a child that was killed or failed reports that as an error, which this test expects.

	if signalError != nil {
		t.Fatalf("signalling an exited but unreaped group reported %v", signalError)
	}
}

func TestCommandGroupRetirementToleratesDelayedReaping(t *testing.T) {
	t.Parallel()

	// After SIGKILL the only remaining delay is the operating system reaping the
	// group, which a loaded host stretches well past the grace a cooperating
	// child is given. Retirement must wait for that reaping instead of calling a
	// killed group a timeout.
	retired := time.Now().Add(300 * time.Millisecond)
	runtime := commandRuntime{
		start:  func(*exec.Cmd) error { return nil },
		wait:   func(*exec.Cmd) error { return nil },
		signal: func(*os.Process, syscall.Signal) error { return nil },
		alive:  func(*os.Process) (bool, error) { return time.Now().Before(retired), nil },
	}

	if err := retireCompletedCommandGroup(system.Production, runtime, nil); err != nil {
		t.Fatalf("retiring a group reaped after the stop grace reported %v", err)
	}
}

func TestDeferralFixtureReleaseErrorsRemainPrivate(t *testing.T) {
	t.Parallel()

	sentinel := "private-deferral-root-sentinel"
	fixture := &deferralFixture{host: system.Production, root: filepath.Join(t.TempDir(), sentinel)}
	err := fixture.Release()
	if err == nil || strings.Contains(err.Error(), sentinel) {
		t.Fatalf("release error exposed fixture root or disappeared: %v", err)
	}
}
