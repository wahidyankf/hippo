package runtime //nolint:testpackage // The containment tests drive the unexported launcher seams, as run_test.go does.

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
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

func TestSweepDescendantsSkipsNonProcessEntriesAndRefusesBadRecords(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: 100, pgrp: 101, start: 1})
	if err := os.MkdirAll(filepath.Join(kernel.root, "self"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(kernel.root, "555"), 0o700); err != nil {
		t.Fatal(err)
	}
	found, err := sweepDescendants(kernel.supervision())
	if err != nil || !slices.Equal(sortedPIDs(found), []int{101}) {
		t.Fatalf("sweep with stray entries = %v, %v, want [101]", sortedPIDs(found), err)
	}
	if err = os.WriteFile(filepath.Join(kernel.root, "101", "stat"), []byte("101 (x) S up"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = sweepDescendants(kernel.supervision()); err == nil {
		t.Fatal("sweep over a malformed record = nil, want error")
	}
}

func TestDeliverPropagatesThePinFailure(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: 100, pgrp: 101, start: 1})
	sup := kernel.supervision()
	sup.pin = func(int, func() bool, syscall.Signal) error { return errors.New("pin refused") }
	target := procInfo{pid: 101, ppid: 100, pgrp: 101, start: 1}
	if err := deliverToDescendant(sup, target, []procInfo{target}, syscall.SIGTERM); err == nil {
		t.Fatal("deliver with a refused pin = nil, want the pin failure")
	}
}

func TestRetireDescendantsPropagatesDeliveryFailures(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: 100, pgrp: 101, start: 1})
	sup := kernel.supervision()
	sup.pin = func(int, func() bool, syscall.Signal) error { return errors.New("pin refused") }
	if err := retireDescendants(sup, kernel.clock); err == nil {
		t.Fatal("retire with a refused delivery = nil, want error")
	}
}

func TestDetachedDescendantsRefusesAMissingProcTable(t *testing.T) {
	t.Parallel()

	sup := launcherSupervision{procRoot: filepath.Join(t.TempDir(), "absent"), self: 100}
	if _, err := detachedDescendants(sup, 101); err == nil {
		t.Fatal("detached over a missing proc table = nil, want error")
	}
}

func TestWaitForGroupQuietPropagatesASweepFailure(t *testing.T) {
	t.Parallel()

	sup := launcherSupervision{procRoot: filepath.Join(t.TempDir(), "absent"), self: 100, sleep: func(time.Duration) {}}
	if err := waitForGroupQuiet(sup, 1<<30); err == nil {
		t.Fatal("quiet wait over a missing proc table = nil, want error")
	}
}

func TestRetireAfterPayloadLegacyAndForcedStop(t *testing.T) {
	t.Parallel()

	const group = 1 << 30
	legacy := launcherSupervision{warn: io.Discard}
	if err := retireAfterPayload(legacy, group, &stopRecord{}, nil); err != nil {
		t.Fatalf("legacy retirement of an absent group: %v", err)
	}

	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: 100, pgrp: 101, start: 1})
	kernel.dieOn[101] = syscall.SIGTERM
	var stopped stopRecord
	stopped.mark(kernel.clock)
	if err := retireAfterPayload(kernel.supervision(), group, &stopped, nil); err != nil {
		t.Fatalf("forced retirement: %v", err)
	}
	if !slices.Equal(kernel.sent, []signalRecord{{101, syscall.SIGTERM}}) {
		t.Fatalf("forced retirement sent %+v, want one TERM", kernel.sent)
	}
}

func TestRetireAfterPayloadCleanExitWarnsOnce(t *testing.T) {
	t.Parallel()

	const group = 1 << 30
	clean := newFakeKernel(t, procInfo{pid: 102, ppid: 100, pgrp: 700, start: 2})
	var warnings bytes.Buffer
	sup := clean.supervision()
	sup.warn = &warnings
	if err := retireAfterPayload(sup, group, &stopRecord{}, nil); err != nil {
		t.Fatalf("clean retirement with a detached descendant: %v", err)
	}
	if !strings.Contains(warnings.String(), "1 process") || strings.Count(warnings.String(), "\n") != 1 {
		t.Fatalf("clean warning = %q, want one line naming 1 process", warnings.String())
	}
	if len(clean.sent) != 0 {
		t.Fatalf("clean retirement signalled %+v, want none", clean.sent)
	}

	quiet := newFakeKernel(t)
	warnings.Reset()
	sup = quiet.supervision()
	sup.warn = &warnings
	if err := retireAfterPayload(sup, group, &stopRecord{}, nil); err != nil || warnings.Len() != 0 {
		t.Fatalf("clean retirement without descendants = %v, warnings %q, want silence", err, warnings.String())
	}
}

func TestRetireAfterPayloadFailsOnAMissingProcTable(t *testing.T) {
	t.Parallel()

	const group = 1 << 30
	failing := newFakeKernel(t, procInfo{pid: 102, ppid: 100, pgrp: 700, start: 2})
	sup := failing.supervision()
	sup.procRoot = filepath.Join(t.TempDir(), "absent")
	if err := retireAfterPayload(sup, group, &stopRecord{}, nil); err == nil {
		t.Fatal("clean retirement over a missing proc table = nil, want error")
	}
	forced := launcherSupervision{tree: true, procRoot: filepath.Join(t.TempDir(), "absent"), self: 1, now: time.Now, sleep: func(time.Duration) {}}
	if err := retireAfterPayload(forced, group, &stopRecord{}, errors.New("failed")); err == nil {
		t.Fatal("forced retirement over a missing proc table = nil, want error")
	}
}

func TestLauncherGraceRefusesANegativeDuration(t *testing.T) {
	t.Parallel()

	if _, err := launcherGrace([]string{lifetimeGraceEnvironment + "=-1"}); err == nil {
		t.Fatal("negative grace = nil, want error")
	}
}

func TestPinnedSignalSkipsAVanishedPidAndRespectsTheVerifier(t *testing.T) {
	t.Parallel()

	if err := pinnedSignal(1<<30, func() bool { return true }, syscall.SIGTERM); err != nil {
		t.Fatalf("pin of an absent pid: %v", err)
	}
	child := exec.CommandContext(t.Context(), "/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() }) //nolint:errcheck // Teardown only: the child is this test's own.
	if err := pinnedSignal(child.Process.Pid, func() bool { return false }, syscall.SIGTERM); err != nil {
		t.Fatalf("pin with a refusing verifier: %v", err)
	}
	if syscall.Kill(child.Process.Pid, 0) != nil {
		t.Fatal("a refused pin signalled the process")
	}
	if err := pinnedSignal(child.Process.Pid, func() bool { return true }, syscall.SIGTERM); err != nil {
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
		sup.self != os.Getpid() || sup.oomScorePath != "/proc/self/oom_score_adj" {
		t.Fatalf("production supervision = %+v, want the Linux launcher", sup)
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
	if !slices.Equal(kernel.sent, []signalRecord{{101, syscall.SIGTERM}}) {
		t.Fatalf("abandon sent %+v, want one TERM to the descendant", kernel.sent)
	}
}
