package runtime //nolint:testpackage // The containment tests drive the unexported launcher seams, as run_test.go does.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"os/exec" //nolint:depguard // Real processes are the subject: they test the group, pidfd, and subreaper seams.

	"github.com/wahidyankf/hippo/internal/adapters/system"
)

func TestStopRecordKeepsTheFirstInstant(t *testing.T) {
	t.Parallel()

	var record stopRecord
	fallback := time.Unix(10, 0)
	if record.requested() || !record.instant(fallback).Equal(fallback) {
		t.Fatal("an unmarked record reports a stop or an instant other than the fallback")
	}
	first := time.Unix(20, 0)
	record.mark(first)
	record.mark(time.Unix(30, 0))
	if !record.requested() || !record.instant(fallback).Equal(first) {
		t.Fatalf("marked record instant = %v, want the first mark %v", record.instant(fallback), first)
	}
}

func TestOutlivedWarningCountsProcesses(t *testing.T) {
	t.Parallel()

	if got := outlivedWarning(1); !strings.Contains(got, "1 process") || !strings.Contains(got, "was left running") {
		t.Fatalf("one-process warning = %q", got)
	}
	if got := outlivedWarning(2); !strings.Contains(got, "2 processes") || !strings.Contains(got, "were left running") {
		t.Fatalf("two-process warning = %q", got)
	}
}

func TestWarnfWithoutAWriterIsSilent(t *testing.T) {
	t.Parallel()

	warnf(nil, "nothing to write %d", 1)
	raiseNegativeOOMScore(filepath.Join(t.TempDir(), "missing"), nil)
}

func TestRaiseNegativeOOMScoreWarnsWhenUnparsableWithoutAWriter(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "oom_score_adj")
	if err := os.WriteFile(path, []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	raiseNegativeOOMScore(path, nil)
}

func TestParseProcInfoRefusesMalformedFields(t *testing.T) {
	t.Parallel()

	for name, record := range map[string]string{
		"no command name":   "7 S 1 5 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 9",
		"parent not number": "7 (x) S up 5 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 9",
		"group not number":  "7 (x) S 3 down 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 9",
		"start not number":  "7 (x) S 3 5 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 later",
	} {
		if _, err := parseProcInfo(7, record); err == nil {
			t.Errorf("%s: parsed, want error", name)
		}
	}
}

func TestDeliverPropagatesThePinFailure(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: 100, pgrp: 101, start: 1})
	sup := kernel.supervision()
	sup.pin = func(int, func() bool, syscall.Signal) (bool, error) { return false, errors.New("pin refused") }
	target := procInfo{pid: 101, ppid: 100, pgrp: 101, start: 1}
	if _, err := deliverToDescendant(sup, target, []procInfo{target}, syscall.SIGTERM); err == nil {
		t.Fatal("deliver with a refused pin = nil, want the pin failure")
	}
}

func TestLauncherGraceRefusesANegativeDuration(t *testing.T) {
	t.Parallel()

	if _, err := launcherGrace([]string{lifetimeGraceEnvironment + "=-1"}); err == nil {
		t.Fatal("negative grace = nil, want error")
	}
}

//nolint:paralleltest // The test starts a real child whose exit the abandon path reaps.
func TestAbandonPayloadRetiresDescendantsOfATreeSupervisor(t *testing.T) {
	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: 100, pgrp: 101, start: 1})
	kernel.dieOn[101] = syscall.SIGTERM
	command := exec.CommandContext(t.Context(), "/bin/true")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	abandonPayload(kernel.supervision(), command, 1<<30, prepareTerminalForeground(system.Production, os.Stdin))
	if len(kernel.sent) != 1 || kernel.sent[0].pid != 101 || kernel.sent[0].sig != syscall.SIGTERM {
		t.Fatalf("abandon sent %+v, want one TERM to the descendant", kernel.sent)
	}
}
