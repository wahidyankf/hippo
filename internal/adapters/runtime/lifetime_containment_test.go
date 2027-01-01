package runtime //nolint:testpackage // The containment tests drive the unexported launcher seams, as run_test.go does.

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/policy"
)

// statRecord renders a process as the kernel writes /proc/<pid>/stat: a command name with a space in it, then the
// fields that follow the closing parenthesis, the start time last.
func statRecord(record procInfo) string {
	state := "S"
	if record.zombie {
		state = "Z"
	}
	// Fields 6 to 14 hold counters and priorities that the parser never reads.
	fields := []string{
		state, strconv.Itoa(record.ppid), strconv.Itoa(record.pgrp), "1", "0", "-1",
		"0", "0", "0", "0", "0", "0", "0", "0", "0",
		"20", "0", "1", "0", strconv.FormatUint(record.start, 10),
	}

	return strconv.Itoa(record.pid) + " (worker job) " + strings.Join(fields, " ") + "\n"
}

type signalRecord struct {
	pid int
	sig syscall.Signal
	at  time.Time
}

// fakeKernel is a proc tree the test controls. A process that dies is removed, and its children are handed to the
// launcher, as a subreaper receives them.
type fakeKernel struct {
	t     *testing.T
	root  string
	self  int
	procs map[int]procInfo
	sent  []signalRecord
	dieOn map[int]syscall.Signal
	// reapable lists exited children in the order the launcher reaps them.
	reapable []int
	// statuses holds the wait status each exited child reports.
	statuses map[int]syscall.WaitStatus
	clock    time.Time
	slept    time.Duration
}

// fakeLauncherPID is the launcher every fake proc tree is rooted under.
const fakeLauncherPID = 100

func newFakeKernel(t *testing.T, records ...procInfo) *fakeKernel {
	t.Helper()
	kernel := &fakeKernel{
		t: t, root: t.TempDir(), self: fakeLauncherPID, procs: map[int]procInfo{},
		dieOn: map[int]syscall.Signal{}, statuses: map[int]syscall.WaitStatus{}, clock: time.Unix(1700000000, 0),
	}
	for _, record := range records {
		kernel.procs[record.pid] = record
	}
	kernel.sync()

	return kernel
}

// sync writes every process as its stat file, removing files of processes that are gone.
func (kernel *fakeKernel) sync() {
	kernel.t.Helper()
	if err := os.RemoveAll(kernel.root); err != nil {
		kernel.t.Fatal(err)
	}
	if err := os.MkdirAll(kernel.root, 0o700); err != nil {
		kernel.t.Fatal(err)
	}
	for _, record := range kernel.procs {
		directory := filepath.Join(kernel.root, strconv.Itoa(record.pid))
		if err := os.MkdirAll(directory, 0o700); err != nil {
			kernel.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "stat"), []byte(statRecord(record)), 0o600); err != nil {
			kernel.t.Fatal(err)
		}
	}
}

// exit removes a process and reparents its children to the launcher.
func (kernel *fakeKernel) exit(pid int) {
	if record, ok := kernel.procs[pid]; ok && record.ppid == kernel.self {
		kernel.reapable = append(kernel.reapable, pid)
	}
	delete(kernel.procs, pid)
	for childPID, child := range kernel.procs {
		if child.ppid == pid {
			child.ppid = kernel.self
			kernel.procs[childPID] = child
		}
	}
	kernel.sync()
}

func (kernel *fakeKernel) supervision() launcherSupervision {
	return launcherSupervision{
		reap: kernel.reap,
		tree: true, procRoot: kernel.root, self: kernel.self, grace: time.Second, warn: io.Discard,
		pin: func(pid int, verify func() bool, sig syscall.Signal) (bool, error) {
			if !verify() {
				return false, nil
			}
			kernel.sent = append(kernel.sent, signalRecord{pid: pid, sig: sig, at: kernel.clock})
			if kernel.dieOn[pid] == sig {
				kernel.exit(pid)
			}

			return true, nil
		},
		now: func() time.Time { return kernel.clock },
		sleep: func(duration time.Duration) {
			kernel.clock = kernel.clock.Add(duration)
			kernel.slept += duration
			if kernel.slept > 10*time.Hour {
				kernel.t.Fatal("supervision did not end within ten simulated hours")
			}
		},
	}
}

func sortedPIDs(records []procInfo) []int {
	pids := make([]int, 0, len(records))
	for _, record := range records {
		pids = append(pids, record.pid)
	}
	slices.Sort(pids)

	return pids
}

func TestParseProcInfoReadsParentGroupAndStart(t *testing.T) {
	t.Parallel()

	want := procInfo{pid: 7, ppid: 3, pgrp: 5, start: 9001}
	got, err := parseProcInfo(7, statRecord(want))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got != want {
		t.Fatalf("parsed %+v, want %+v", got, want)
	}
}

func TestParseProcInfoRecognisesZombies(t *testing.T) {
	t.Parallel()

	got, err := parseProcInfo(7, statRecord(procInfo{pid: 7, ppid: 3, pgrp: 5, start: 9001, zombie: true}))
	if err != nil || !got.zombie {
		t.Fatalf("zombie parse = %+v, %v, want zombie", got, err)
	}
}

func TestParseProcInfoRefusesShortRecords(t *testing.T) {
	t.Parallel()

	if _, err := parseProcInfo(7, "7 (x) S 1"); err == nil {
		t.Fatal("short record parsed, want error")
	}
}

func TestSweepDescendantsFindsOnlyTheRunsTree(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t,
		procInfo{pid: 101, ppid: 100, pgrp: 101, start: 1},
		procInfo{pid: 102, ppid: 101, pgrp: 101, start: 2},
		procInfo{pid: 103, ppid: 100, pgrp: 103, start: 3, zombie: true},
		procInfo{pid: 200, ppid: 1, pgrp: 200, start: 4},
		procInfo{pid: 300, ppid: 200, pgrp: 200, start: 5},
	)
	found, err := sweepDescendants(kernel.supervision())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if got := sortedPIDs(found); !slices.Equal(got, []int{101, 102, 103}) {
		t.Fatalf("descendants = %v, want [101 102 103]", got)
	}
}

func TestSweepDescendantsRefusesAMissingProcTable(t *testing.T) {
	t.Parallel()

	sup := launcherSupervision{procRoot: filepath.Join(t.TempDir(), "absent"), self: 100}
	if _, err := sweepDescendants(sup); err == nil {
		t.Fatal("sweep of a missing proc table = nil, want error")
	}
}

func TestDeliverSendsToTheVerifiedDescendant(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: 100, pgrp: 101, start: 500})
	target := procInfo{pid: 101, ppid: 100, pgrp: 101, start: 500}
	if _, err := deliverToDescendant(kernel.supervision(), target, []procInfo{target}, syscall.SIGTERM); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if len(kernel.sent) != 1 || kernel.sent[0].pid != 101 || kernel.sent[0].sig != syscall.SIGTERM {
		t.Fatalf("sent = %+v, want one SIGTERM to 101", kernel.sent)
	}
}

func TestDeliverRefusesAReusedProcessIdentifier(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: 100, pgrp: 101, start: 999})
	target := procInfo{pid: 101, ppid: 100, pgrp: 101, start: 500}
	if _, err := deliverToDescendant(kernel.supervision(), target, []procInfo{target}, syscall.SIGKILL); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if len(kernel.sent) != 0 {
		t.Fatalf("sent = %+v to a reused identifier, want none", kernel.sent)
	}
}

func TestDeliverRefusesAProcessOutsideTheRun(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t, procInfo{pid: 101, ppid: 200, pgrp: 101, start: 500})
	target := procInfo{pid: 101, ppid: 100, pgrp: 101, start: 500}
	if _, err := deliverToDescendant(kernel.supervision(), target, []procInfo{target}, syscall.SIGKILL); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if len(kernel.sent) != 0 {
		t.Fatalf("sent = %+v to a process outside the run, want none", kernel.sent)
	}
}

func TestDeliverSkipsAGoneProcess(t *testing.T) {
	t.Parallel()

	kernel := newFakeKernel(t)
	target := procInfo{pid: 101, ppid: 100, pgrp: 101, start: 500}
	if _, err := deliverToDescendant(kernel.supervision(), target, []procInfo{target}, syscall.SIGTERM); err != nil {
		t.Fatalf("deliver to a gone process: %v", err)
	}
	if len(kernel.sent) != 0 {
		t.Fatalf("sent = %+v to a gone process, want none", kernel.sent)
	}
}

func TestLauncherGraceReadsTheEnvironment(t *testing.T) {
	t.Parallel()

	grace, err := launcherGrace([]string{lifetimeGraceEnvironment + "=250000000"})
	if err != nil || grace != 250*time.Millisecond {
		t.Fatalf("grace = %v, %v, want 250ms", grace, err)
	}
	grace, err = launcherGrace([]string{"PATH=/bin"})
	if err != nil || grace != policy.DefaultPolicy().TerminationGrace {
		t.Fatalf("missing grace = %v, %v, want the policy default", grace, err)
	}
	if _, err = launcherGrace([]string{lifetimeGraceEnvironment + "=soon"}); err == nil {
		t.Fatal("malformed grace = nil, want error")
	}
}

func TestPayloadCommandDropsTheGraceVariable(t *testing.T) {
	t.Setenv(lifetimeGraceEnvironment, "1")
	command := payloadCommand(t.TempDir(), "/bin/true", nil)
	for _, entry := range command.Env {
		if strings.HasPrefix(entry, lifetimeGraceEnvironment+"=") {
			t.Fatalf("payload environment carries the grace variable: %q", entry)
		}
	}
}

func TestLauncherCommandCarriesTheGrace(t *testing.T) {
	t.Parallel()

	config := lifetimeSliceConfig()
	config.Policy = policy.DefaultPolicy()
	config.Policy.TerminationGrace = 3 * time.Second
	command := launcherCommand(config, "/bin/tool", []string{"K=V"}, "/test/hippo", "capability")
	if !slices.Contains(command.Env, lifetimeGraceEnvironment+"=3000000000") {
		t.Fatalf("launcher environment lacks the grace: %v", command.Env)
	}
}

//nolint:nonamedreturns // The names say which pipe end each caller receives.
func containmentLauncherPipes(t *testing.T) (report, capability, reportReader *os.File) {
	t.Helper()
	const token = "0123456789abcdef0123456789abcdef"
	reportReader, reportWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	capabilityReader, capabilityWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = capabilityWriter.WriteString(token); err != nil {
		t.Fatal(err)
	}
	_ = capabilityWriter.Close() //nolint:errcheck // The token is already in the pipe.
	t.Setenv(lifetimeCapabilityEnvironment, token)
	t.Cleanup(func() { _ = reportReader.Close() }) //nolint:errcheck // Teardown only releases the descriptor.

	return reportWriter, capabilityReader, reportReader
}

//nolint:paralleltest // The test sets the capability variable the launcher reads.
func TestLauncherRefusesWhenItCannotBecomeASubreaper(t *testing.T) {
	report, capability, reportReader := containmentLauncherPipes(t)
	sup := launcherSupervision{
		subreaper: func() error { return errors.New("no subreaper") }, warn: io.Discard,
	}
	if code := runLifetimeLauncherSupervised(sup, report, capability, t.TempDir(), "/bin/true", nil); code != 1 {
		t.Fatalf("launcher exit = %d, want 1 without a subreaper", code)
	}
	var handshake lifetimeHandshake
	if err := json.NewDecoder(reportReader).Decode(&handshake); err != nil {
		t.Fatalf("report: %v", err)
	}
	if !strings.Contains(handshake.Failure, "subreaper") {
		t.Fatalf("failure = %q, want the subreaper refusal", handshake.Failure)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestTerminateAndWaitSignalsTheLauncherWhenItSupervisesDescendants(t *testing.T) {
	host, port := processSliceSystem()
	exited := make(chan error, 1)
	var launcherSignals []os.Signal
	lifetime := &supervisedLifetime{processGroup: 4242, exited: exited}
	lifetime.signalLauncher = func(signal os.Signal) error {
		launcherSignals = append(launcherSignals, signal)
		exited <- nil // The launcher retires its descendants, then exits.

		return nil
	}
	waitError, signalError := terminateAndWait(port, lifetime, time.Minute, time.Minute)
	if waitError != nil || signalError != nil {
		t.Fatalf("stop = %v, %v, want clean retirement", waitError, signalError)
	}
	if len(launcherSignals) != 1 || launcherSignals[0] != syscall.SIGTERM {
		t.Fatalf("launcher signals = %v, want one SIGTERM", launcherSignals)
	}
	if len(host.Processes.Sent) != 0 {
		t.Fatalf("group signalled directly = %+v, want none", host.Processes.Sent)
	}
}

// reap behaves like wait4(-1, WNOHANG): one exited child, or none while a child lives, and ECHILD once none is left.
func (kernel *fakeKernel) reap() (int, syscall.WaitStatus, error) {
	if len(kernel.reapable) > 0 {
		pid := kernel.reapable[0]
		kernel.reapable = kernel.reapable[1:]

		return pid, kernel.statuses[pid], nil
	}
	for pid, record := range kernel.procs {
		if record.ppid == kernel.self && record.zombie {
			delete(kernel.procs, pid)
			kernel.sync()

			return pid, 0, nil
		}
	}
	for _, record := range kernel.procs {
		if record.ppid == kernel.self {
			return 0, 0, nil
		}
	}

	return 0, 0, syscall.ECHILD
}

// TestSweepKeepsAZombieLeaderWithALiveThreadAlive: a process whose main thread has exited reads as a zombie leader, while
// its other threads still run. It is alive, so the sweep must not report it as ended.
func TestSweepKeepsAZombieLeaderWithALiveThreadAlive(t *testing.T) {
	t.Parallel()

	const payloadGroup, detachedPID = 300, 200
	root := t.TempDir()
	write := func(rel string, record procInfo) {
		t.Helper()
		directory := filepath.Join(root, rel)
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "stat"), []byte(statRecord(record)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(strconv.Itoa(detachedPID), procInfo{pid: detachedPID, ppid: fakeLauncherPID, pgrp: detachedPID, start: 2, zombie: true})
	write(filepath.Join(strconv.Itoa(detachedPID), "task", strconv.Itoa(detachedPID)), procInfo{pid: detachedPID, ppid: fakeLauncherPID, pgrp: detachedPID, start: 2, zombie: true})
	write(filepath.Join(strconv.Itoa(detachedPID), "task", "201"), procInfo{pid: 201, ppid: fakeLauncherPID, pgrp: detachedPID, start: 2})

	members, err := sweepDescendants(launcherSupervision{procRoot: root, self: fakeLauncherPID})
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if got := detachedCount(members, payloadGroup); got != 1 {
		t.Fatalf("detached count = %d, want the live leader counted once; members = %+v", got, members)
	}
}

// TestSettleZombieClearsOnlyALeaderWithALiveThread: a zombie leader whose threads have all ended stays a zombie, and a
// thread whose record has already gone is skipped rather than counted.
func TestSettleZombieClearsOnlyALeaderWithALiveThread(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	const leaderPID = 300
	leader := procInfo{pid: leaderPID, ppid: fakeLauncherPID, pgrp: leaderPID, start: 3, zombie: true}
	tasks := filepath.Join(root, strconv.Itoa(leaderPID), "task")
	if err := os.MkdirAll(filepath.Join(tasks, strconv.Itoa(leaderPID)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasks, strconv.Itoa(leaderPID), "stat"), []byte(statRecord(leader)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tasks, "301"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := settleZombie(root, leader); !got.zombie {
		t.Fatalf("settleZombie cleared a leader whose only thread ended: %+v", got)
	}
}
