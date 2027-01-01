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
	// oomScorePath names the oom_score_adj file raised before the payload starts. Empty skips it.
	oomScorePath string
	// tree turns on descendant supervision: the sweep, forced-stop retirement, and the detached count.
	tree     bool
	procRoot string
	self     int
	// pin delivers sig to pid only while verify holds, with the process pinned so that a reused pid cannot receive it.
	pin   func(pid int, verify func() bool, sig syscall.Signal) error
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
}

func (record *stopRecord) mark(at time.Time) {
	record.mutex.Lock()
	defer record.mutex.Unlock()
	if !record.marked {
		record.marked, record.at = true, at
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

// raiseNegativeOOMScore raises a negative oom_score_adj to zero, so the kernel and earlyoom may select the payload.
// Zero and positive values are left alone. Raising needs no privilege; a failure warns and never fails the run.
func raiseNegativeOOMScore(path string, warn io.Writer) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the path names this launcher's own oom_score_adj file, not caller input.
	if err != nil {
		warnf(warn, "could not read oom_score_adj: %v", err)

		return
	}
	score, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		warnf(warn, "could not parse oom_score_adj: %v", err)

		return
	}
	if score >= 0 {
		return
	}
	if err = os.WriteFile(path, []byte("0"), 0); err != nil {
		warnf(warn, "could not raise oom_score_adj: %v", err)
	}
}

// RaiseNegativeOOMScore is the exported seam the behaviour corpus uses to exercise the raise.
func RaiseNegativeOOMScore(path string, warn io.Writer) { raiseNegativeOOMScore(path, warn) }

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
			return nil, parseError
		}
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
func deliverToDescendant(sup launcherSupervision, target procInfo, members []procInfo, sig syscall.Signal) error {
	holds := func() bool {
		fresh, err := readProcInfo(sup.procRoot, target.pid)
		if err != nil || fresh.start != target.start {
			return false
		}
		if fresh.ppid == sup.self {
			return true
		}

		return slices.ContainsFunc(members, func(member procInfo) bool { return member.pid == fresh.ppid })
	}

	return sup.pin(target.pid, holds, sig)
}

// retireDescendants ends every process that descends from the launcher, group members and detached ones alike. Each
// survivor gets SIGTERM first, then SIGKILL once the grace measured from the stop instant has passed. It returns when no
// descendant is left, and it reaps the exited children as it goes.
func retireDescendants(sup launcherSupervision, from time.Time) error {
	deadline := from.Add(sup.grace)
	terminated := map[procKey]bool{}
	for {
		found, err := sweepDescendants(sup)
		if err != nil {
			return err
		}
		live := 0
		for _, process := range found {
			if process.zombie {
				continue
			}
			live++
			key := procKey{pid: process.pid, start: process.start}
			signal := syscall.SIGTERM
			if terminated[key] {
				if sup.now().Before(deadline) {
					continue
				}
				signal = syscall.SIGKILL
			}
			if err = deliverToDescendant(sup, process, found, signal); err != nil {
				return err
			}
			terminated[key] = true
		}
		if live == 0 {
			return nil
		}
		sup.sleep(lifetimeGroupPollInterval)
	}
}

// detachedDescendants lists the live descendants that are outside the payload's process group.
func detachedDescendants(sup launcherSupervision, group int) ([]procInfo, error) {
	found, err := sweepDescendants(sup)
	if err != nil {
		return nil, err
	}
	var detached []procInfo
	for _, process := range found {
		if !process.zombie && process.pgrp != group {
			detached = append(detached, process)
		}
	}

	return detached, nil
}

// waitForGroupQuiet waits until no live member of the payload group remains. It sends no signal: a clean exit leaves
// its group members to finish. Exited members are left for init to reap, so the launcher's own child usage is unchanged.
func waitForGroupQuiet(sup launcherSupervision, group int) error {
	for {
		found, err := sweepDescendants(sup)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(found, func(process procInfo) bool { return !process.zombie && process.pgrp == group }) {
			return nil
		}
		sup.sleep(lifetimeGroupPollInterval)
	}
}

// outlivedWarning is the single line a clean exit writes when detached descendants keep running.
func outlivedWarning(count int) string {
	if count == 1 {
		return "1 process descending from the command outlived it and was left running"
	}

	return fmt.Sprintf("%d processes descending from the command outlived it and were left running", count)
}

// retireAfterPayload decides what the launcher does once its payload has been reaped. A forced stop, or a payload
// that failed, retires every descendant. A clean exit leaves detached descendants running and warns once about them.
func retireAfterPayload(sup launcherSupervision, group int, stop *stopRecord, waitError error) error {
	if !sup.tree {
		return waitForProcessGroupRetirement(group)
	}
	if stop.requested() || waitStatusCode(waitError) != 0 {
		return retireDescendants(sup, stop.instant(sup.now()))
	}
	if err := waitForGroupQuiet(sup, group); err != nil {
		return err
	}
	detached, err := detachedDescendants(sup, group)
	if err != nil {
		return err
	}
	if len(detached) > 0 {
		warnf(sup.warn, "%s", outlivedWarning(len(detached)))
	}

	return nil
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
