package runtime

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wahidyankf/hippo/internal/policy"
)

// lifetimeGraceEnvironment carries the termination grace from the guard to its launcher, in nanoseconds.
const lifetimeGraceEnvironment = "HIPPO_INTERNAL_LIFETIME_GRACE"

// procInfo is one process a launcher sweep saw in the proc tree.
type procInfo struct {
	pid, ppid, pgrp int
	start           uint64
	zombie          bool
}

// procKey names one process for as long as it lives: a pid alone can be reused.
type procKey struct {
	pid   int
	start uint64
}

// launcherSupervision is what a launcher reads from and does to the operating system. The zero value is the legacy
// launcher: no subreaper, no descendant sweep, and no oom_score_adj change. Production builds the supervising value
// with productionSupervision, and tests replace each part.
type launcherSupervision struct {
	// subreaper marks the launcher as the adopter of orphaned descendants. Nil where the platform has none.
	subreaper func() error
	// oomScoreRoot is the proc-style root whose <pid>/oom_score_adj is raised after the payload starts. Empty skips it.
	oomScoreRoot string
	// probe checks, before the payload starts, that the kernel can signal through pidfds. Nil skips the check.
	probe func() error
	// reap collects one exited child without blocking, as wait4(-1, WNOHANG) does. It reports ECHILD when none is left.
	reap func() (int, syscall.WaitStatus, error)
	// wake is signalled on a child exit or a stop, so a sleeping supervisor returns early.
	wake chan struct{}
	// tree turns on descendant supervision: the sweep, forced-stop retirement, and the detached count.
	tree     bool
	procRoot string
	self     int
	// pin delivers sig to pid only while verify holds, with the process pinned so that a reused pid cannot receive it.
	pin   func(pid int, verify func() bool, sig syscall.Signal) (bool, error)
	grace time.Duration
	now   func() time.Time
	sleep func(time.Duration)
	warn  io.Writer
}

// stopRecord notes whether the launcher received a stop signal, and when it first did.
type stopRecord struct {
	mutex  sync.Mutex
	marked bool
	at     time.Time
	wake   chan struct{}
}

func (record *stopRecord) mark(at time.Time) {
	record.mutex.Lock()
	defer record.mutex.Unlock()
	if !record.marked {
		record.marked, record.at = true, at
		wakeSupervisor(record.wake)
	}
}

func (record *stopRecord) requested() bool {
	record.mutex.Lock()
	defer record.mutex.Unlock()

	return record.marked
}

// instant is when the stop was first requested, or the fallback when none was.
func (record *stopRecord) instant(fallback time.Time) time.Time {
	record.mutex.Lock()
	defer record.mutex.Unlock()
	if record.marked {
		return record.at
	}

	return fallback
}

func warnf(warn io.Writer, format string, arguments ...any) {
	if warn == nil {
		return
	}
	_, _ = fmt.Fprintf(warn, "hippo: warning: %s\n", fmt.Sprintf(format, arguments...)) //nolint:errcheck // A warning that cannot be written has nowhere else to go.
}

// ShieldPayloadStart is the exported seam the behaviour corpus uses to exercise a payload start: it runs start with the
// launcher's oom_score_adj under root held at zero, as a launcher does for its payload, and writes warnings to warn.
func ShieldPayloadStart(root string, warn io.Writer, start func() error) error {
	return startPayloadShielded(launcherSupervision{oomScoreRoot: root, self: os.Getpid(), warn: warn}, start)
}

// procStatFields is the number of fields /proc/<pid>/stat holds after the command name.
const procStatFields = 20

var (
	errProcStat     = errors.New("malformed proc stat record")
	errInvalidGrace = errors.New("invalid launcher grace")
)

// parseProcInfo reads one /proc/<pid>/stat record. The command name may hold spaces and parentheses, so the fields
// are read after the last closing parenthesis.
func parseProcInfo(pid int, data string) (procInfo, error) {
	_, afterCommand, found := strings.CutLast(data, ")")
	if !found {
		return procInfo{}, fmt.Errorf("%w: process %d has no command name", errProcStat, pid)
	}
	fields := strings.Fields(afterCommand)
	if len(fields) < procStatFields {
		return procInfo{}, fmt.Errorf("%w: process %d has %d fields after the command, want %d", errProcStat, pid, len(fields), procStatFields)
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return procInfo{}, fmt.Errorf("process %d: parent: %w", pid, err)
	}
	pgrp, err := strconv.Atoi(fields[2])
	if err != nil {
		return procInfo{}, fmt.Errorf("process %d: group: %w", pid, err)
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return procInfo{}, fmt.Errorf("process %d: start time: %w", pid, err)
	}

	return procInfo{pid: pid, ppid: ppid, pgrp: pgrp, start: start, zombie: fields[0] == "Z"}, nil
}

// readProcInfo reads one process from the proc tree. A process that has ended reports an error.
func readProcInfo(procRoot string, pid int) (procInfo, error) {
	data, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat")) //nolint:gosec // G304: the path is a process entry of the proc tree for a pid the kernel reported.
	if err != nil {
		return procInfo{}, fmt.Errorf("read process %d: %w", pid, err)
	}

	return parseProcInfo(pid, string(data))
}

// settleZombie clears the zombie mark from a leader whose main thread exited while other threads still run.
func settleZombie(procRoot string, info procInfo) procInfo {
	if info.zombie && threadAlive(procRoot, info.pid) {
		info.zombie = false
	}

	return info
}

// threadAlive reports whether a process whose leader reads as a zombie still has a thread that has not exited. When the
// main thread exits first, the leader's record stays a zombie while the process runs its other threads.
func threadAlive(procRoot string, pid int) bool {
	tasks, err := os.ReadDir(filepath.Join(procRoot, strconv.Itoa(pid), "task"))
	if err != nil {
		return false
	}
	for _, task := range tasks {
		data, readError := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "task", task.Name(), "stat")) //nolint:gosec // G304: a thread entry of the proc tree for a pid the kernel reported.
		if readError != nil {
			continue // The thread exited during the sweep.
		}
		if info, parseError := parseProcInfo(pid, string(data)); parseError == nil && !info.zombie {
			return true
		}
	}

	return false
}

// sweepDescendants lists every process that descends from the launcher, zombies included. A process that ends during
// the sweep is skipped. The launcher is a subreaper, so orphans of the payload appear under it.
func sweepDescendants(sup launcherSupervision) ([]procInfo, error) {
	entries, err := os.ReadDir(sup.procRoot)
	if err != nil {
		return nil, fmt.Errorf("read process table: %w", err)
	}
	children := map[int][]procInfo{}
	for _, entry := range entries {
		pid, convertError := strconv.Atoi(entry.Name())
		if convertError != nil || pid <= 0 {
			continue
		}
		data, readError := os.ReadFile(filepath.Join(sup.procRoot, entry.Name(), "stat"))
		if readError != nil {
			continue // The process ended during the sweep.
		}
		info, parseError := parseProcInfo(pid, string(data))
		if parseError != nil {
			continue // The record is unreadable; a live process is seen again by the next sweep.
		}
		info = settleZombie(sup.procRoot, info)
		children[info.ppid] = append(children[info.ppid], info)
	}
	var found []procInfo
	queue := []int{sup.self}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, child := range children[parent] {
			found = append(found, child)
			queue = append(queue, child.pid)
		}
	}

	return found, nil
}

// deliverToDescendant sends sig to target if, at the moment of delivery, the same process still descends from the
// launcher. Its parent must be the launcher or a member of the current sweep.
// It reports whether the signal was delivered; a process that was verified away or has ended is not marked as signalled.
func deliverToDescendant(sup launcherSupervision, target procInfo, members []procInfo, sig syscall.Signal) (bool, error) {
	holds := func() bool {
		fresh, err := readProcInfo(sup.procRoot, target.pid)
		if err != nil || fresh.start != target.start {
			return false
		}
		if fresh.ppid == sup.self {
			return true
		}
		parent, err := readProcInfo(sup.procRoot, fresh.ppid)
		if err != nil {
			return false
		}

		// A parent is the same process only if its start time matches the one the sweep recorded, not merely its pid.
		return slices.ContainsFunc(members, func(member procInfo) bool {
			return member.pid == parent.pid && member.start == parent.start
		})
	}

	return sup.pin(target.pid, holds, sig)
}

// outlivedWarning is the single line a clean exit writes when detached descendants keep running.
func outlivedWarning(count int) string {
	if count == 1 {
		return "1 process descending from the command outlived it and was left running"
	}

	return fmt.Sprintf("%d processes descending from the command outlived it and were left running", count)
}

// launcherGrace reads the termination grace the guard passed to its launcher. A missing value means the policy
// default, which is how a launcher started directly behaves; a malformed one is a programming error.
func launcherGrace(environment []string) (time.Duration, error) {
	value := environmentValue(environment, lifetimeGraceEnvironment)
	if value == "" {
		return policy.DefaultPolicy().TerminationGrace, nil
	}
	nanoseconds, err := strconv.ParseInt(value, 10, 64)
	if err != nil || nanoseconds < 0 {
		return 0, fmt.Errorf("%w: %s: %q is not a non-negative duration in nanoseconds", errInvalidGrace, lifetimeGraceEnvironment, value)
	}

	return time.Duration(nanoseconds), nil
}
