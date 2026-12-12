package host

import (
	"context"
	"errors"
	"os/exec" //nolint:depguard // The reader maps real exit errors and wait statuses, which only real processes produce.
	"syscall"
	"testing"
)

func TestFIFOCommandAlreadyCancelledStartsNothing(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	operations := fifoCommandOperations{
		start:  func() error { t.Error("cancelled reader started a child"); return nil },
		wait:   func() error { t.Error("cancelled reader waited an unstarted child"); return nil },
		output: func() []byte { t.Error("cancelled reader exposed bytes"); return nil },
	}
	data, err := runDarwinFIFOCommand(ctx, "/absolute/evidence", operations)
	if data != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled reader: %q/%v", data, err)
	}
}

func TestFIFOCommandAccountsStartWaitAndOutput(t *testing.T) {
	t.Parallel()

	for _, row := range []struct {
		name                               string
		startError, waitError              error
		wantStarts, wantWaits, wantOutputs int
	}{
		{"success", nil, nil, 1, 1, 1},
		{"start failure", syscall.EACCES, nil, 1, 0, 0},
		{"true wait failure", nil, syscall.ECHILD, 1, 1, 0},
		{"ordinary native reader failure", nil, &exec.ExitError{}, 1, 1, 0},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			starts, waits, outputs := 0, 0, 0
			operations := fifoCommandOperations{start: func() error { starts++; return row.startError }, wait: func() error { waits++; return row.waitError }, output: func() []byte { outputs++; return []byte("private bytes") }}
			data, err := runDarwinFIFOCommand(t.Context(), "/absolute/evidence", operations)
			if starts != row.wantStarts || waits != row.wantWaits || outputs != row.wantOutputs {
				t.Fatalf("ownership counts %d/%d/%d", starts, waits, outputs)
			}
			fifoCommandAccountsStartWaitAndOutputChecks(t, row, data, err)
		})
	}
}

// fifoCommandAccountsStartWaitAndOutputChecks is the checks TestFIFOCommandAccountsStartWaitAndOutput makes.
func fifoCommandAccountsStartWaitAndOutputChecks(t *testing.T, row struct {
	name        string
	startError  error
	waitError   error
	wantStarts  int
	wantWaits   int
	wantOutputs int
}, data []byte, err error,
) {
	t.Helper()

	if row.startError != nil {
		if data != nil || !errors.Is(err, row.startError) {
			t.Fatalf("start identity: %q/%v", data, err)
		}
		return
	}
	if row.waitError != nil {
		if data != nil || !errors.Is(err, row.waitError) {
			t.Fatalf("wait identity: %q/%v", data, err)
		}
		return
	}
	if err != nil || string(data) != "private bytes" {
		t.Fatalf("successful private bytes: %q/%v", data, err)
	}
}

func TestFIFOCommandCancellationStillWaitsAndDiscardsOutput(t *testing.T) {
	t.Parallel()

	for _, when := range []string{"during start", "during EOF wait", "during failed wait"} {
		fifoCommandCancellationStillWaitsAndDiscardsOutputStep1(t, when)
	}
}

// fifoCommandCancellationStillWaitsAndDiscardsOutputStep1 is one step of TestFIFOCommandCancellationStillWaitsAndDiscardsOutput.
func fifoCommandCancellationStillWaitsAndDiscardsOutputStep1(t *testing.T, when string) {
	t.Helper()

	t.Run(when, func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		starts, waits, outputs := 0, 0, 0
		operations := fifoCommandOperations{
			start: func() error {
				starts++
				if when == "during start" {
					cancel()
				}
				return nil
			},
			wait: func() error {
				waits++
				cancel()
				if when == "during failed wait" {
					return syscall.ECHILD
				}
				return nil
			},
			output: func() []byte { outputs++; return []byte("partial private output") },
		}
		data, err := runDarwinFIFOCommand(ctx, "/absolute/evidence", operations)
		if data != nil || !errors.Is(err, context.Canceled) || starts != 1 || waits != 1 || outputs != 0 {
			t.Fatalf("cancellation ownership: %q/%v counts=%d/%d/%d", data, err, starts, waits, outputs)
		}
		if when == "during failed wait" && !errors.Is(err, syscall.ECHILD) {
			t.Fatalf("genuine wait failure hidden: %v", err)
		}
	})
}

func TestFIFOCommandCancelledStartFailureWaitsForNothing(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	starts, waits := 0, 0
	operations := fifoCommandOperations{
		start: func() error {
			starts++
			cancel()

			return syscall.EACCES
		},
		wait: func() error {
			waits++

			return nil
		},
		output: func() []byte { t.Error("cancelled start exposed bytes"); return nil },
	}
	data, err := runDarwinFIFOCommand(ctx, "/absolute/cancelled", operations)
	if data != nil || !errors.Is(err, context.Canceled) || starts != 1 || waits != 0 {
		t.Fatalf("cancelled failed start: %q/%v counts=%d/%d", data, err, starts, waits)
	}
}

func TestFIFOContextKillRequiresTerminalNativeStatus(t *testing.T) {
	t.Parallel()

	for _, err := range []error{syscall.ECHILD, &exec.ExitError{}, errors.New("private copying failure")} {
		if expectedFIFOContextKill(err) {
			t.Fatalf("unknown wait/copy failure falsely earned terminal kill proof: %v", err)
		}
	}
}

func TestFIFOContextKillReadsTheRealWaitStatus(t *testing.T) {
	t.Parallel()

	// A child that kills itself with SIGKILL earns the terminal proof; one that exits with status 1 does not.
	killed := exec.CommandContext(t.Context(), "/bin/sh", "-c", "kill -KILL $$").Run()
	exited := exec.CommandContext(t.Context(), "/bin/false").Run()
	if !expectedFIFOContextKill(killed) || expectedFIFOContextKill(exited) {
		t.Fatalf("kill proof: self-kill=%t exit-status=%t", expectedFIFOContextKill(killed), expectedFIFOContextKill(exited))
	}
}
