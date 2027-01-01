package runtime //nolint:testpackage // The supervision tests drive the unexported loop through the fake proc tree, as the containment tests do.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec" //nolint:depguard // The legacy and abandon paths reap a real payload, so these tests start one.
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
)

// withSleepHook runs hook before each sleep of the supervisor, counting from one.
func withSleepHook(sup launcherSupervision, hook func(int)) launcherSupervision {
	sleeps := 0
	base := sup.sleep
	sup.sleep = func(duration time.Duration) {
		sleeps++
		hook(sleeps)
		base(duration)
	}

	return sup
}

// signalAt returns the first time sig reached pid, and whether it did.
func signalAt(kernel *fakeKernel, pid int, sig syscall.Signal) (time.Time, bool) {
	for _, sent := range kernel.sent {
		if sent.pid == pid && sent.sig == sig {
			return sent.at, true
		}
	}

	return time.Time{}, false
}

// TestSuperviseTreeEndsOnlyWhenTheKernelHasNoChild: a forced run is over when wait4 reports ECHILD, not when one sweep
// sees nothing live. Every member, the payload included, is reaped, and its status kept.
func TestSuperviseTreeEndsOnlyWhenTheKernelHasNoChild(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t,
		procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1},
		procInfo{pid: 102, ppid: 101, pgrp: 101, start: 2},
		procInfo{pid: 103, ppid: fakeLauncherPID, pgrp: 103, start: 3},
		procInfo{pid: 104, ppid: 103, pgrp: 103, start: 4},
	)
	for _, pid := range []int{101, 102, 103, 104} {
		kernel.dieOn[pid] = syscall.SIGKILL
	}
	kernel.statuses[101] = syscall.WaitStatus(3 << 8)
	stop := &stopRecord{}
	stop.mark(kernel.clock)
	status, err := superviseTree(kernel.supervision(), 101, stop, func() error { return nil })
	if err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if status.ExitStatus() != 3 {
		t.Fatalf("payload status = %d, want its exit 3 kept", status.ExitStatus())
	}
	if _, _, err = kernel.reap(); !errors.Is(err, syscall.ECHILD) {
		t.Fatalf("reap after supervision = %v, want ECHILD", err)
	}
	if len(kernel.procs) != 0 {
		t.Fatalf("processes left after supervision: %v", kernel.procs)
	}
}

// TestSuperviseTreeKillsAMemberOnlyAfterItsOwnGrace: a member that ignores SIGTERM gets SIGKILL once its own grace from
// its own SIGTERM has passed, not sooner.
func TestSuperviseTreeKillsAMemberOnlyAfterItsOwnGrace(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 102, ppid: fakeLauncherPID, pgrp: 102, start: 2})
	kernel.dieOn[102] = syscall.SIGKILL
	stop := &stopRecord{}
	stop.mark(kernel.clock)
	if _, err := superviseTree(kernel.supervision(), 101, stop, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	term, termSent := signalAt(kernel, 102, syscall.SIGTERM)
	kill, killSent := signalAt(kernel, 102, syscall.SIGKILL)
	if !termSent || !killSent {
		t.Fatalf("signals = %+v, want a SIGTERM then a SIGKILL", kernel.sent)
	}
	if kill.Sub(term) < time.Second {
		t.Fatalf("SIGKILL after %v of its own SIGTERM, want at least the grace of 1s", kill.Sub(term))
	}
}

// TestSuperviseTreeSignalsAMemberFirstSeenAfterTheDeadlineAtOnce: a new process that appears after the stop's deadline
// gets SIGKILL straight away, so a fork chain that ignores SIGTERM cannot outrun the stop.
func TestSuperviseTreeSignalsAMemberFirstSeenAfterTheDeadlineAtOnce(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 102, ppid: fakeLauncherPID, pgrp: 102, start: 2})
	kernel.dieOn[102] = syscall.SIGKILL
	stop := &stopRecord{}
	stop.mark(kernel.clock.Add(-time.Hour))
	if _, err := superviseTree(kernel.supervision(), 101, stop, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if len(kernel.sent) == 0 || kernel.sent[0].sig != syscall.SIGKILL {
		t.Fatalf("first signal = %+v, want an immediate SIGKILL after the deadline", kernel.sent)
	}
}

// TestSuperviseTreeNamesAnUnsignallableMemberOnceAndKeepsWaiting: a member the launcher cannot signal is named once, and
// the launcher keeps waiting for it rather than exiting and releasing the run.
func TestSuperviseTreeNamesAnUnsignallableMemberOnceAndKeepsWaiting(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 102, ppid: fakeLauncherPID, pgrp: 102, start: 2})
	kernel.dieOn[102] = syscall.SIGTERM
	warned := &bytes.Buffer{}
	sup := kernel.supervision()
	sup.warn = warned
	pinned := sup.pin
	refusals := 4
	sup.pin = func(pid int, verify func() bool, sig syscall.Signal) (bool, error) {
		if pid == 102 && refusals > 0 {
			refusals--

			return false, errors.New("operation not permitted")
		}

		return pinned(pid, verify, sig)
	}
	stop := &stopRecord{}
	stop.mark(kernel.clock)
	if _, err := superviseTree(sup, 101, stop, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if count := strings.Count(warned.String(), "process 102"); count != 1 {
		t.Fatalf("warnings = %q, want the process named once", warned.String())
	}
	if _, sent := signalAt(kernel, 102, syscall.SIGTERM); !sent {
		t.Fatal("the launcher never signalled the member after it became signallable")
	}
}

// TestSuperviseTreeLeavesDetachedDescendantsAfterACleanExit: a zero exit signals nothing, warns once about the detached
// process, and reaps the orphan zombie it finds along the way.
func TestSuperviseTreeLeavesDetachedDescendantsAfterACleanExit(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t,
		procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1},
		procInfo{pid: 102, ppid: fakeLauncherPID, pgrp: 102, start: 2},
		procInfo{pid: 103, ppid: fakeLauncherPID, pgrp: 103, start: 3, zombie: true},
	)
	warned := &bytes.Buffer{}
	sup := withSleepHook(kernel.supervision(), func(sleeps int) {
		if sleeps == 1 {
			kernel.exit(101)
		}
	})
	sup.warn = warned
	if _, err := superviseTree(sup, 101, &stopRecord{}, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if len(kernel.sent) != 0 {
		t.Fatalf("signals = %+v after a clean exit, want none", kernel.sent)
	}
	if _, ok := kernel.procs[103]; ok {
		t.Fatal("the orphan zombie was not reaped")
	}
	if !strings.Contains(warned.String(), "1 process descending") {
		t.Fatalf("warning = %q, want one line naming the detached process", warned.String())
	}
}

// TestSuperviseTreeWaitsForAZombieGroupMemberWithLiveThreads: a group member in state Z whose threads still run is not
// gone, so a clean exit keeps waiting for it.
func TestSuperviseTreeWaitsForAZombieGroupMemberWithLiveThreads(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t,
		procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1},
		procInfo{pid: 102, ppid: 104, pgrp: 101, start: 2, zombie: true},
		procInfo{pid: 104, ppid: fakeLauncherPID, pgrp: 104, start: 4},
	)
	sleeps := 0
	sup := withSleepHook(kernel.supervision(), func(count int) {
		sleeps = count
		switch count {
		case 1:
			kernel.exit(101)
		case 5:
			kernel.exit(102)
		}
	})
	if _, err := superviseTree(sup, 101, &stopRecord{}, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if sleeps < 5 {
		t.Fatalf("supervision returned after %d sleeps, want it to wait for the zombie's threads", sleeps)
	}
}

// TestSuperviseTreeStopDuringTheGroupWaitForcesRetirement: a stop that arrives while a clean exit waits for its group
// retires the detached descendant too.
func TestSuperviseTreeStopDuringTheGroupWaitForcesRetirement(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t,
		procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1},
		procInfo{pid: 102, ppid: fakeLauncherPID, pgrp: 101, start: 2},
		procInfo{pid: 103, ppid: fakeLauncherPID, pgrp: 103, start: 3},
	)
	// The forwarded stop signals the payload group, so member 102 exits on that signal; the test models it with KILL.
	kernel.dieOn[102] = syscall.SIGKILL
	kernel.dieOn[103] = syscall.SIGTERM
	stop := &stopRecord{}
	sup := withSleepHook(kernel.supervision(), func(count int) {
		switch count {
		case 1:
			kernel.exit(101)
		case 2:
			stop.mark(kernel.clock)
		}
	})
	if _, err := superviseTree(sup, 101, stop, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if _, sent := signalAt(kernel, 103, syscall.SIGTERM); !sent {
		t.Fatalf("detached descendant was not signalled; signals = %+v", kernel.sent)
	}
}

// TestSuperviseTreeForcesARunThatFailed: a payload that exits non-zero retires the whole tree, with no stop needed.
func TestSuperviseTreeForcesARunThatFailed(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t,
		procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1},
		procInfo{pid: 103, ppid: fakeLauncherPID, pgrp: 103, start: 3},
	)
	kernel.dieOn[103] = syscall.SIGTERM
	kernel.statuses[101] = syscall.WaitStatus(1 << 8)
	sup := withSleepHook(kernel.supervision(), func(count int) {
		if count == 1 {
			kernel.exit(101)
		}
	})
	status, err := superviseTree(sup, 101, &stopRecord{}, func() error { return nil })
	if err != nil || status.ExitStatus() != 1 {
		t.Fatalf("supervise = %v, %v; want exit 1 and no error", status, err)
	}
	if _, sent := signalAt(kernel, 103, syscall.SIGTERM); !sent {
		t.Fatal("a failed run left its descendant unsignalled")
	}
}

// TestNextPollIntervalBacksOffWhileIdle: an idle supervisor sleeps longer each time, up to the ceiling, and progress
// returns it to the fastest interval.
func TestNextPollIntervalBacksOffWhileIdle(t *testing.T) {
	t.Parallel()

	if got := nextPollInterval(lifetimeGroupPollInterval, false); got != 2*lifetimeGroupPollInterval {
		t.Fatalf("first idle interval = %v, want doubled", got)
	}
	if got := nextPollInterval(lifetimeBackoffCeiling, false); got != lifetimeBackoffCeiling {
		t.Fatalf("idle interval at the ceiling = %v, want the ceiling", got)
	}
	if got := nextPollInterval(lifetimeBackoffCeiling, true); got != lifetimeGroupPollInterval {
		t.Fatalf("interval after progress = %v, want the fastest", got)
	}
}

// TestDeliverRefusesAParentWhoseStartChanged: a descendant whose parent pid was reused is not the run's tree, even when
// the reused pid is a member by pid alone.
func TestDeliverRefusesAParentWhoseStartChanged(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t,
		procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 7},
		procInfo{pid: 102, ppid: 101, pgrp: 101, start: 9},
	)
	target := procInfo{pid: 102, ppid: 101, pgrp: 101, start: 9}
	members := []procInfo{{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 5}, target}
	if _, err := deliverToDescendant(kernel.supervision(), target, members, syscall.SIGTERM); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if len(kernel.sent) != 0 {
		t.Fatalf("sent = %+v through a parent with a changed start, want none", kernel.sent)
	}
}

// TestLauncherRefusesWithoutPidfdBeforeStartingThePayload: a kernel without pidfd support is refused before any payload
// starts, with the reason in the handshake the parent reads.
//
//nolint:paralleltest // containmentLauncherPipes sets the capability environment, which a parallel test cannot use.
func TestLauncherRefusesWithoutPidfdBeforeStartingThePayload(t *testing.T) {
	report, capability, reportReader := containmentLauncherPipes(t)
	sup := launcherSupervision{
		subreaper: func() error { return nil },
		probe:     func() error { return errors.New("pidfd_open: function not implemented") },
		warn:      io.Discard,
	}
	if code := runLifetimeLauncherSupervised(sup, report, capability, t.TempDir(), "/bin/true", nil); code != 1 {
		t.Fatalf("launcher exit = %d, want 1 without pidfd support", code)
	}
	var handshake lifetimeHandshake
	if err := json.NewDecoder(reportReader).Decode(&handshake); err != nil {
		t.Fatalf("report: %v", err)
	}
	if handshake.ProcessGroup != 0 || !strings.Contains(handshake.Failure, "pidfd") {
		t.Fatalf("handshake = %+v, want a pidfd refusal and no payload", handshake)
	}
}

// reapFailures makes the first reap calls fail the way wait4 can, then reaps from the fake kernel.
func reapFailures(kernel *fakeKernel, failures ...error) func() (int, syscall.WaitStatus, error) {
	return func() (int, syscall.WaitStatus, error) {
		if len(failures) > 0 {
			failure := failures[0]
			failures = failures[1:]

			return 0, 0, failure
		}

		return kernel.reap()
	}
}

// TestSuperviseTreeRetriesAnInterruptedReapAndNamesAnUnexpectedError: an interrupted wait4 is retried at once, and an
// unexpected one is named once and tried again on the next pass.
func TestSuperviseTreeRetriesAnInterruptedReapAndNamesAnUnexpectedError(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1})
	kernel.dieOn[101] = syscall.SIGKILL
	warned := &bytes.Buffer{}
	sup := kernel.supervision()
	sup.warn = warned
	sup.reap = reapFailures(kernel, syscall.EINTR, errors.New("resource temporarily unavailable"))
	stop := &stopRecord{}
	stop.mark(kernel.clock)
	if _, err := superviseTree(sup, 101, stop, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if count := strings.Count(warned.String(), "could not collect exited processes"); count != 1 {
		t.Fatalf("warnings = %q, want the unexpected reap error named once", warned.String())
	}
}

// TestSuperviseTreeWaitsThroughAnUnreadableProcessTable: a missing proc table is named once and retried, in both the
// clean path and the forced path, and supervision ends once the table is readable again.
func TestSuperviseTreeWaitsThroughAnUnreadableProcessTable(t *testing.T) {
	t.Parallel()

	t.Run("clean", func(t *testing.T) {
		t.Parallel()

		kernel := newFakeKernel(t,
			procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1},
			procInfo{pid: 103, ppid: fakeLauncherPID, pgrp: 103, start: 3},
		)
		warned := &bytes.Buffer{}
		sup := withSleepHook(kernel.supervision(), func(sleeps int) {
			switch sleeps {
			case 1:
				kernel.exit(101)
				_ = os.RemoveAll(kernel.root) //nolint:errcheck // The test removes its own fake proc table to make it unreadable.
			case 3:
				kernel.sync()
			}
		})
		sup.warn = warned
		if _, err := superviseTree(sup, 101, &stopRecord{}, func() error { return nil }); err != nil {
			t.Fatalf("supervise: %v", err)
		}
		if count := strings.Count(warned.String(), "could not read the process table"); count != 1 {
			t.Fatalf("warnings = %q, want the unreadable table named once", warned.String())
		}
	})

	t.Run("forced", func(t *testing.T) {
		t.Parallel()

		kernel := newFakeKernel(t,
			procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1},
			procInfo{pid: 103, ppid: fakeLauncherPID, pgrp: 103, start: 3},
		)
		// The payload is a group member, and a stop forwarded to the group is not modelled here, so it leaves on KILL.
		kernel.dieOn[101] = syscall.SIGKILL
		kernel.dieOn[103] = syscall.SIGTERM
		warned := &bytes.Buffer{}
		sup := withSleepHook(kernel.supervision(), func(sleeps int) {
			switch sleeps {
			case 1:
				_ = os.RemoveAll(kernel.root) //nolint:errcheck // The test removes its own fake proc table to make it unreadable.
			case 3:
				kernel.sync()
			}
		})
		sup.warn = warned
		stop := &stopRecord{}
		stop.mark(kernel.clock)
		if _, err := superviseTree(sup, 101, stop, func() error { return nil }); err != nil {
			t.Fatalf("supervise: %v", err)
		}
		if count := strings.Count(warned.String(), "could not read the process table"); count != 1 {
			t.Fatalf("warnings = %q, want the unreadable table named once", warned.String())
		}
		if _, sent := signalAt(kernel, 103, syscall.SIGTERM); !sent {
			t.Fatal("the forced path never signalled the descendant after the table came back")
		}
	})
}

// TestSweepDescendantsSkipsEntriesThatAreNotLiveProcesses: a directory that is not a pid, a pid with no record, and a
// record that does not parse are all skipped, and only the run's live descendant is found.
func TestSweepDescendantsSkipsEntriesThatAreNotLiveProcesses(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 102, ppid: fakeLauncherPID, pgrp: 102, start: 2})
	for _, name := range []string{"abc", "0", "7"} {
		if err := os.MkdirAll(filepath.Join(kernel.root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(kernel.root, "8"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kernel.root, "8", "stat"), []byte("8 (garbled) R\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	found, err := sweepDescendants(kernel.supervision())
	if err != nil || len(found) != 1 || found[0].pid != 102 {
		t.Fatalf("sweep = %+v, %v; want only process 102", found, err)
	}
}

// TestSupervisionWakesAndSleepsOnItsSeams: the wake channel ends a pause early, a full one is not blocked on, a nil one
// only waits out the timer, and a real SIGCHLD wakes the watch.
func TestSupervisionWakesAndSleepsOnItsSeams(t *testing.T) {
	t.Parallel()

	wake := make(chan struct{}, 1)
	wakeSupervisor(wake)
	wakeSupervisor(wake)
	pauseOrWake(wake, time.Hour)
	pauseOrWake(nil, time.Millisecond)
	wakeSupervisor(nil)

	watched := make(chan struct{}, 1)
	stopWatch := notifyChildExits(watched)
	if err := syscall.Kill(os.Getpid(), syscall.SIGCHLD); err != nil {
		t.Fatalf("signal self: %v", err)
	}
	select {
	case <-watched:
	case <-time.After(5 * time.Second):
		t.Fatal("no wake after SIGCHLD")
	}
	stopWatch()
	notifyChildExits(nil)()
	productionSupervision().sleep(time.Millisecond)
}

// TestSuperviseLifetimeReturnsTheExitCodeOfEitherPath: the tree path returns the payload's status; the legacy path waits
// for the payload command itself and returns its exit code.
func TestSuperviseLifetimeReturnsTheExitCodeOfEitherPath(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1})
	kernel.statuses[101] = syscall.WaitStatus(2 << 8)
	sup := withSleepHook(kernel.supervision(), func(sleeps int) {
		if sleeps == 1 {
			kernel.exit(101)
		}
	})
	code, err := superviseLifetime(sup, &exec.Cmd{}, 101, &stopRecord{}, prepareTerminalForeground(system.Production, os.Stdin))
	if err != nil || code != 2 {
		t.Fatalf("tree path = %d, %v; want exit 2", code, err)
	}

	command := exec.CommandContext(t.Context(), "/bin/sh", "-c", "exit 3")
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	code, err = superviseLifetime(launcherSupervision{warn: io.Discard}, command, command.Process.Pid, &stopRecord{}, prepareTerminalForeground(system.Production, os.Stdin))
	if err != nil || code != 3 {
		t.Fatalf("legacy path = %d, %v; want exit 3", code, err)
	}
}

// TestAbandonPayloadRestoresTheTerminalOnceTheGroupIsReaped: a payload whose start could not be reported is stopped and
// reaped through the tree. Its group leader is a group member, so it gets the one signal that ends it.
func TestAbandonPayloadRestoresTheTerminalOnceTheGroupIsReaped(t *testing.T) {
	t.Parallel()

	const group = 1 << 30
	kernel := newFakeKernel(t, procInfo{pid: group, ppid: fakeLauncherPID, pgrp: group, start: 9})
	kernel.dieOn[group] = syscall.SIGKILL
	command := exec.CommandContext(t.Context(), "true") // Found on PATH: macOS keeps it in /usr/bin.
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Wait() }) //nolint:errcheck // The test only reaps its own payload stand-in.
	abandonPayload(kernel.supervision(), command, group, prepareTerminalForeground(system.Production, os.Stdin))
	if len(kernel.sent) != 1 || kernel.sent[0].pid != group || kernel.sent[0].sig != syscall.SIGKILL {
		t.Fatalf("abandon sent %+v, want one SIGKILL to the group leader", kernel.sent)
	}
}

// TestSuperviseTreeKeepsWaitingForAMemberThatSurvivesKill: a member that outlives its SIGKILL is signalled once and
// waited for, not signalled again on every pass.
func TestSuperviseTreeKeepsWaitingForAMemberThatSurvivesKill(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 102, ppid: fakeLauncherPID, pgrp: 102, start: 2})
	sup := withSleepHook(kernel.supervision(), func(sleeps int) {
		if sleeps == 5 {
			kernel.exit(102)
		}
	})
	stop := &stopRecord{}
	stop.mark(kernel.clock.Add(-time.Hour))
	if _, err := superviseTree(sup, 101, stop, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	kills := 0
	for _, sent := range kernel.sent {
		if sent.pid == 102 && sent.sig == syscall.SIGKILL {
			kills++
		}
	}
	if kills != 1 {
		t.Fatalf("SIGKILL count = %d, want one for the member that survived it", kills)
	}
}

// TestSuperviseTreeRestoresTheTerminalOnlyOnceTheGroupIsQuiet: a payload that exits zero can leave a background member of
// its group running, and that member may still read the terminal. The terminal stays with the group until the group is
// quiet, so the member is not stopped by SIGTTIN when the launcher gives the terminal back.
func TestSuperviseTreeRestoresTheTerminalOnlyOnceTheGroupIsQuiet(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t,
		procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1},
		procInfo{pid: 102, ppid: 101, pgrp: 101, start: 2},
	)
	sup := withSleepHook(kernel.supervision(), func(sleeps int) {
		switch sleeps {
		case 1:
			kernel.exit(101)
		case 4:
			kernel.exit(102)
		}
	})
	restores, memberAliveAtRestore := 0, false
	restore := func() error {
		restores++
		_, memberAliveAtRestore = kernel.procs[102]

		return nil
	}
	if _, err := superviseTree(sup, 101, &stopRecord{}, restore); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if restores != 1 {
		t.Fatalf("terminal restores = %d, want exactly one", restores)
	}
	if memberAliveAtRestore {
		t.Fatal("the terminal was restored while a background member of the payload group still ran")
	}
}

// TestSuperviseTreeSignalsAGroupMemberFirstSeenAfterTheDeadlineAtOnce: the stop's SIGTERM reached only the payload group
// members that existed when it was sent. A group member first seen after the deadline gets SIGKILL at once, as any other
// member does, so a TERM-ignoring chain inside the group cannot outlast its grace.
func TestSuperviseTreeSignalsAGroupMemberFirstSeenAfterTheDeadlineAtOnce(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t,
		procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1},
		procInfo{pid: 102, ppid: 101, pgrp: 101, start: 2},
	)
	kernel.dieOn[101] = syscall.SIGKILL
	kernel.dieOn[102] = syscall.SIGKILL
	start := kernel.clock
	stop := &stopRecord{}
	stop.mark(kernel.clock.Add(-time.Hour))
	if _, err := superviseTree(kernel.supervision(), 101, stop, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	for _, sent := range kernel.sent {
		if sent.pid == 102 {
			if sent.sig != syscall.SIGKILL || !sent.at.Equal(start) {
				t.Fatalf("first signal to the group member = %v at %v, want an immediate SIGKILL at the first sweep", sent.sig, sent.at.Sub(start))
			}

			return
		}
	}
	t.Fatalf("the group member was never signalled; signals = %+v", kernel.sent)
}

// TestSuperviseTreeWarnsAboutLiveDetachedProcessesOnly: a zombie whose parent is a detached process that has not reaped it
// is not a process left running, so the clean exit's warning counts the live detached process alone.
func TestSuperviseTreeWarnsAboutLiveDetachedProcessesOnly(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t,
		procInfo{pid: 101, ppid: fakeLauncherPID, pgrp: 101, start: 1},
		procInfo{pid: 102, ppid: fakeLauncherPID, pgrp: 102, start: 2},
		procInfo{pid: 103, ppid: 102, pgrp: 102, start: 3, zombie: true},
	)
	warned := &bytes.Buffer{}
	sup := withSleepHook(kernel.supervision(), func(sleeps int) {
		if sleeps == 1 {
			kernel.exit(101)
		}
	})
	sup.warn = warned
	if _, err := superviseTree(sup, 101, &stopRecord{}, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if !strings.Contains(warned.String(), "1 process descending from the command outlived it") {
		t.Fatalf("warning = %q, want one live detached process", warned.String())
	}
}

// TestSuperviseTreeNamesAMemberThatSurvivesKillAndWarnsPastTheGrace: a member that outlives its SIGKILL, as a process in
// uninterruptible sleep does, is named once on standard error once its grace has passed. Retirement that runs past the
// grace is named once as well, and the launcher keeps waiting for both.
func TestSuperviseTreeNamesAMemberThatSurvivesKillAndWarnsPastTheGrace(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 102, ppid: fakeLauncherPID, pgrp: 102, start: 2})
	warned := &bytes.Buffer{}
	sup := withSleepHook(kernel.supervision(), func(sleeps int) {
		if sleeps == 200 {
			kernel.exit(102)
		}
	})
	sup.warn = warned
	stop := &stopRecord{}
	stop.mark(kernel.clock)
	if _, err := superviseTree(sup, 101, stop, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if count := strings.Count(warned.String(), "process 102"); count != 1 {
		t.Fatalf("warnings = %q, want the surviving member named once", warned.String())
	}
	if !strings.Contains(warned.String(), "uninterruptible sleep") {
		t.Fatalf("warnings = %q, want the surviving member named as possibly in uninterruptible sleep", warned.String())
	}
	if count := strings.Count(warned.String(), "past the termination grace"); count != 1 {
		t.Fatalf("warnings = %q, want the overrun named once", warned.String())
	}
}

// TestPayloadStartsWithNoNegativeOOMScore: the payload copies the launcher's oom_score_adj when it forks, so a score the
// launcher holds negative must not be the one the payload forks with. The launcher raises its own score to zero for the
// start, and restores the original once the payload has started. A process the payload forks at once therefore gets zero.
func TestPayloadStartsWithNoNegativeOOMScore(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	score := filepath.Join(root, strconv.Itoa(fakeLauncherPID), "oom_score_adj")
	if err := os.MkdirAll(filepath.Dir(score), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, []byte("-1000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sup := launcherSupervision{oomScoreRoot: root, self: fakeLauncherPID, warn: io.Discard}
	read := func() string {
		data, err := os.ReadFile(score)
		if err != nil {
			t.Fatal(err)
		}

		return strings.TrimSpace(string(data))
	}
	atStart := ""
	if err := startPayloadShielded(sup, func() error {
		atStart = read()

		return nil
	}); err != nil {
		t.Fatalf("start: %v", err)
	}
	if atStart != "0" {
		t.Fatalf("launcher score when the payload started = %q, want 0 so the payload inherits no negative score", atStart)
	}
	if after := read(); after != "-1000" {
		t.Fatalf("launcher score after the start = %q, want the original -1000 restored", after)
	}
}

// TestPayloadStartFailureStillRestoresTheLauncherScore: a payload that fails to start does not leave the launcher at zero.
func TestPayloadStartFailureStillRestoresTheLauncherScore(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	score := filepath.Join(root, strconv.Itoa(fakeLauncherPID), "oom_score_adj")
	if err := os.MkdirAll(filepath.Dir(score), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, []byte("-500\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sup := launcherSupervision{oomScoreRoot: root, self: fakeLauncherPID, warn: io.Discard}
	want := errors.New("no such executable")
	if err := startPayloadShielded(sup, func() error { return want }); !errors.Is(err, want) {
		t.Fatalf("start error = %v, want %v", err, want)
	}
	if data, _ := os.ReadFile(score); strings.TrimSpace(string(data)) != "-500" { //nolint:errcheck // The comparison checks the content.
		t.Fatalf("launcher score after a failed start = %q, want -500 restored", data)
	}
}

// TestSuperviseTreeMarksAMemberOnlyWhenItsSignalWasSent: a member the verifier refuses was not signalled, so it is not marked
// as termed. Its first signal once the verifier allows it is SIGTERM, not a SIGKILL after a grace it never started.
func TestSuperviseTreeMarksAMemberOnlyWhenItsSignalWasSent(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 102, ppid: fakeLauncherPID, pgrp: 102, start: 2})
	kernel.dieOn[102] = syscall.SIGTERM
	sup := kernel.supervision()
	pinned := sup.pin
	refusals := 3
	sup.pin = func(pid int, verify func() bool, sig syscall.Signal) (bool, error) {
		if pid == 102 && refusals > 0 {
			refusals--

			return false, nil
		}

		return pinned(pid, verify, sig)
	}
	stop := &stopRecord{}
	stop.mark(kernel.clock)
	if _, err := superviseTree(sup, 101, stop, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if len(kernel.sent) == 0 || kernel.sent[0].sig != syscall.SIGTERM {
		t.Fatalf("signals = %+v, want the first delivered signal to be SIGTERM", kernel.sent)
	}
}

// TestLateForwardedStopStillRetiresADetachedDescendant: the payload exits zero and the supervision decides a clean exit,
// while a stop is still buffered in the forwarded signals. The stop is not lost: the detached descendant is retired.
func TestLateForwardedStopStillRetiresADetachedDescendant(t *testing.T) {
	t.Parallel()

	// A group no real process holds, so the forwarder's group signal reaches nothing.
	const group = 1 << 30
	kernel := newFakeKernel(t,
		procInfo{pid: group, ppid: fakeLauncherPID, pgrp: group, start: 9},
		procInfo{pid: 103, ppid: fakeLauncherPID, pgrp: 103, start: 3},
	)
	kernel.dieOn[103] = syscall.SIGTERM
	sup := withSleepHook(kernel.supervision(), func(sleeps int) {
		if sleeps == 1 {
			kernel.exit(group)
		}
	})
	sup.warn = io.Discard
	forwarded := make(chan os.Signal, 2)
	forwarded <- syscall.SIGTERM
	code, err := superviseForwarded(sup, &exec.Cmd{}, group, prepareTerminalForeground(system.Production, os.Stdin), forwarded)
	if err != nil || code != 0 {
		t.Fatalf("superviseForwarded = %d, %v; want exit 0 and no error", code, err)
	}
	if _, sent := signalAt(kernel, 103, syscall.SIGTERM); !sent {
		t.Fatalf("the buffered stop did not retire the detached descendant; signals = %+v", kernel.sent)
	}
}

// shieldRoot writes the launcher's score file under a fresh root, unless content is nil, and returns the supervision and
// the file's path with the buffer its warnings go to.
func shieldRoot(t *testing.T, content *string) (launcherSupervision, string, *bytes.Buffer) {
	t.Helper()
	root := t.TempDir()
	score := filepath.Join(root, strconv.Itoa(fakeLauncherPID), "oom_score_adj")
	if content != nil {
		if err := os.MkdirAll(filepath.Dir(score), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(score, []byte(*content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	warned := &bytes.Buffer{}

	return launcherSupervision{oomScoreRoot: root, self: fakeLauncherPID, warn: warned}, score, warned
}

// TestPayloadStartRunsWhateverTheScoreWarningOnce: a score that cannot be read or parsed is warned once and the payload still
// starts; a score that is already not negative is left alone, with no warning.
func TestPayloadStartRunsWhateverTheScoreWarningOnce(t *testing.T) {
	t.Parallel()

	junk, zero := "not a number\n", "500\n"
	for _, test := range []struct {
		name, want string
		content    *string
	}{
		{name: "unreadable", want: "could not read oom_score_adj"},
		{name: "unparsable", want: "could not parse oom_score_adj", content: &junk},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			sup, _, warned := shieldRoot(t, test.content)
			started := false
			if err := startPayloadShielded(sup, func() error { started = true; return nil }); err != nil {
				t.Fatalf("start: %v", err)
			}
			if !started || strings.Count(warned.String(), test.want) != 1 {
				t.Fatalf("started = %t, warnings = %q; want the payload started and %q warned once", started, warned.String(), test.want)
			}
		})
	}
	t.Run("not negative", func(t *testing.T) {
		t.Parallel()

		sup, score, warned := shieldRoot(t, &zero)
		if err := startPayloadShielded(sup, func() error { return nil }); err != nil {
			t.Fatalf("start: %v", err)
		}
		if data, _ := os.ReadFile(score); string(data) != zero || warned.Len() != 0 { //nolint:errcheck // The comparison checks the content.
			t.Fatalf("score = %q, warnings = %q; want 500 kept and no warning", data, warned.String())
		}
	})
}

// TestPayloadStartWarnsWhenTheRaiseOrTheRestoreIsRefused: a score file the launcher cannot write is warned once, and the
// payload starts anyway. A root user writes any file, so the refusal cannot be arranged there and the test skips.
func TestPayloadStartWarnsWhenTheRaiseOrTheRestoreIsRefused(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only score file, so a refused write cannot be arranged")
	}
	negative := "-1000\n"
	t.Run("raise refused", func(t *testing.T) {
		t.Parallel()

		sup, score, warned := shieldRoot(t, &negative)
		if err := os.Chmod(score, 0o400); err != nil {
			t.Fatal(err)
		}
		started := false
		if err := startPayloadShielded(sup, func() error { started = true; return nil }); err != nil || !started {
			t.Fatalf("start = %v, started = %t; want the payload to start", err, started)
		}
		if strings.Count(warned.String(), "could not raise oom_score_adj") != 1 {
			t.Fatalf("warnings = %q, want the refused raise named once", warned.String())
		}
	})
	t.Run("restore refused", func(t *testing.T) {
		t.Parallel()

		sup, score, warned := shieldRoot(t, &negative)
		if err := startPayloadShielded(sup, func() error {
			return os.Chmod(score, 0o400)
		}); err != nil {
			t.Fatalf("start: %v", err)
		}
		if strings.Count(warned.String(), "could not restore the launcher's oom_score_adj") != 1 {
			t.Fatalf("warnings = %q, want the refused restore named once", warned.String())
		}
	})
}

// TestShieldSeamsRunTheStartAndWarnOnAnAbsentScore: the exported seams run the start even when the score is absent.
func TestShieldSeamsRunTheStartAndWarnOnAnAbsentScore(t *testing.T) {
	t.Parallel()

	var warned bytes.Buffer
	started := false
	if err := ShieldPayloadStart(filepath.Join(t.TempDir(), "absent"), &warned, func() error { started = true; return nil }); err != nil || !started {
		t.Fatalf("ShieldPayloadStart = %v, started = %t; want the start to run", err, started)
	}
	if strings.Count(warned.String(), "could not read oom_score_adj") != 1 {
		t.Fatalf("warnings = %q, want the unreadable score named once", warned.String())
	}
}

// TestRetireDoesNotWarnForATermIgnorerKilledOnTime: a process that ignores TERM and dies to the KILL sent at the grace is
// not an overrun. It is gone within the settle margin, so the run warns about nothing.
func TestRetireDoesNotWarnForATermIgnorerKilledOnTime(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 102, ppid: fakeLauncherPID, pgrp: 102, start: 2})
	kernel.dieOn[102] = syscall.SIGKILL
	warned := &bytes.Buffer{}
	sup := kernel.supervision()
	sup.warn = warned
	stop := &stopRecord{}
	stop.mark(kernel.clock)
	if _, err := superviseTree(sup, 101, stop, func() error { return nil }); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if strings.Contains(warned.String(), "past the termination grace") {
		t.Fatalf("warnings = %q, want no overrun for a member killed on time", warned.String())
	}
}

// TestForwarderKeepsRoutingSignalsUntilItEnds: a signal sent after one drain is still forwarded by the next drain, so the
// launcher keeps routing its signals through a later retirement pass.
func TestForwarderKeepsRoutingSignalsUntilItEnds(t *testing.T) {
	t.Parallel()

	const group = 1 << 30 // No real process holds this group, so the group signal reaches nothing.
	forwarded := make(chan os.Signal, 2)
	stop := &stopRecord{}
	drain, end := forwardSignalsToGroup(forwarded, group, stop)
	t.Cleanup(end)
	drain()
	if stop.requested() {
		t.Fatal("a stop was marked before any signal arrived")
	}
	forwarded <- syscall.SIGINT
	drain()
	if !stop.requested() {
		t.Fatal("a signal buffered before the drain did not mark the stop")
	}

	later := &stopRecord{}
	lateSignals := make(chan os.Signal, 2)
	lateDrain, lateEnd := forwardSignalsToGroup(lateSignals, group, later)
	lateDrain()
	lateSignals <- syscall.SIGTERM
	lateDrain()
	lateEnd()
	if !later.requested() {
		t.Fatal("a signal sent after a drain was not forwarded; the forwarder stopped routing")
	}
}

// TestForwarderEndsWhenItsSignalsClose: a forwarder whose channel closes finishes on its own, so draining it afterwards
// returns at once instead of waiting for a signal.
func TestForwarderEndsWhenItsSignalsClose(t *testing.T) {
	t.Parallel()

	signals := make(chan os.Signal)
	drain, end := forwardSignalsToGroup(signals, 1<<30, &stopRecord{})
	close(signals)
	// Each drain gives the forwarder one more chance to see the closed channel; 100 chances leave no practical room for it to
	// keep running, and the drain after it ends returns at once.
	for range 100 {
		drain()
	}
	end()
}
