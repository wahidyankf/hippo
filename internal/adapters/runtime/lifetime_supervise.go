package runtime

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
)

// lifetimeBackoffCeiling bounds how long an idle launcher sleeps between sweeps when no child exit or stop wakes it.
const lifetimeBackoffCeiling = 250 * time.Millisecond

// lifetimeBackoffFactor is how much an idle supervisor lengthens its sleep each time.
const lifetimeBackoffFactor = 2

// treeSupervisor drives one payload's process tree to the end of its run. It reaps every exited child, keeps the
// payload's wait status, and once the run is forced it signals the members of the tree until the kernel reports that
// no child is left. The terminal goes back to the launcher once the payload's group is quiet, or at once when the run is
// forced.
type treeSupervisor struct {
	sup           launcherSupervision
	group         int
	stop          *stopRecord
	restore       func() error
	restoreError  error
	restored      bool
	reaped        bool
	status        syscall.WaitStatus
	forced        bool
	forcedAt      time.Time
	termAt        map[procKey]time.Time
	killedAt      map[procKey]time.Time
	namedWarnings map[string]bool
}

func newTreeSupervisor(sup launcherSupervision, group int, stop *stopRecord, restore func() error) *treeSupervisor {
	return &treeSupervisor{
		sup: sup, group: group, stop: stop, restore: restore,
		termAt: map[procKey]time.Time{}, killedAt: map[procKey]time.Time{}, namedWarnings: map[string]bool{},
	}
}

// warnOncef writes a warning the first time its key occurs, so a process that stays in trouble is named once.
func (state *treeSupervisor) warnOncef(key, format string, arguments ...any) {
	if state.namedWarnings[key] {
		return
	}
	state.namedWarnings[key] = true
	warnf(state.sup.warn, format, arguments...)
}

// reapExited collects every exited child without blocking. It reports whether any child was collected, and whether
// the kernel still holds a child. The payload's status is kept; every other child's usage folds into the launcher's.
func (state *treeSupervisor) reapExited() (bool, bool) {
	progressed := false
	for {
		pid, status, err := state.sup.reap()
		switch {
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.ECHILD):
			return progressed, false
		case err != nil:
			state.warnOncef("reap", "could not collect exited processes: %v", err)

			return progressed, true
		case pid == 0:
			return progressed, true
		}
		progressed = true
		if pid == state.group && !state.reaped {
			state.reaped, state.status = true, status
		}
	}
}

// restoreTerminal gives the terminal back once, and only after the payload has been reaped.
func (state *treeSupervisor) restoreTerminal() {
	if !state.reaped || state.restored {
		return
	}
	state.restored = true
	state.restoreError = state.restore()
}

// force starts the forced path once. Its deadline is the first stop's instant, or the moment the run was forced.
func (state *treeSupervisor) force(now time.Time) {
	if state.forced {
		return
	}
	state.forced, state.forcedAt = true, now
	if state.stop.requested() {
		state.forcedAt = state.stop.instant(now)
	}
}

// memberSignal chooses the signal a member of the tree is due, if any. A member gets SIGTERM the first time it is seen
// before the deadline, and SIGKILL once its own grace from that SIGTERM has passed. A member first seen after the deadline
// gets SIGKILL at once. A member of the payload group that appears after a stop gets no SIGTERM, because the stop's
// signal reached only the members that existed when it was sent; it gets its own grace, or SIGKILL once the deadline passes.
func (state *treeSupervisor) memberSignal(process procInfo, now, deadline time.Time) (syscall.Signal, bool) {
	key := procKey{pid: process.pid, start: process.start}
	termAt, termed := state.termAt[key]
	switch {
	case termed:
		return syscall.SIGKILL, now.Sub(termAt) >= state.sup.grace
	case process.pgrp == state.group && state.stop.requested() && now.Before(deadline):
		state.termAt[key] = now

		return 0, false
	case now.Before(deadline):
		return syscall.SIGTERM, true
	default:
		return syscall.SIGKILL, true
	}
}

// signalMembers signals each member of the tree that is due, and reports whether any signal was delivered. Zombies are
// signalled too: a thread group whose leader exited still runs its other threads. A member is marked only when its signal
// was delivered. A failed delivery is named once, and a member that outlives its SIGKILL by its grace is named once as
// possibly in uninterruptible sleep; the launcher keeps waiting for both.
func (state *treeSupervisor) signalMembers(members []procInfo, now time.Time) bool {
	deadline := state.forcedAt.Add(state.sup.grace)
	sent := false
	for _, process := range members {
		key := procKey{pid: process.pid, start: process.start}
		if killedAt, killed := state.killedAt[key]; killed {
			if now.Sub(killedAt) >= state.sup.grace && !process.zombie {
				state.warnOncef(fmt.Sprintf("stuck:%d", process.pid), "process %d descending from the command is still running %v after SIGKILL and may be in uninterruptible sleep; the run keeps its reservation until it ends", process.pid, state.sup.grace)
			}

			continue
		}
		sig, due := state.memberSignal(process, now, deadline)
		if !due {
			continue
		}
		delivered, err := deliverToDescendant(state.sup, process, members, sig)
		if err != nil {
			state.warnOncef(fmt.Sprintf("signal:%d", process.pid), "process %d descending from the command could not be signalled (%v); the run keeps its reservation until it ends", process.pid, err)

			continue
		}
		if !delivered {
			continue
		}
		sent = true
		if sig == syscall.SIGTERM {
			state.termAt[key] = now
		} else {
			state.killedAt[key] = now
		}
	}

	return sent
}

// retire sweeps the tree and signals what it found. A failed sweep is named once; the loop tries again. Retirement that
// runs past the grace is named once, and the launcher keeps waiting.
// overrunSettle is how long past the termination grace a process may still be alive before retirement names it as an
// overrun. SIGKILL ends a process within moments, so only a process that outlives the kill by this margin is counted.
const overrunSettle = time.Second

func (state *treeSupervisor) retire(now time.Time) bool {
	members, err := sweepDescendants(state.sup)
	if err != nil {
		state.warnOncef("sweep", "could not read the process table: %v", err)

		return false
	}
	signalled := state.signalMembers(members, now)
	if now.After(state.forcedAt.Add(state.sup.grace + overrunSettle)) {
		if live := liveCount(members); live > 0 {
			state.warnOncef("overrun", "retirement has run past the termination grace of %v with %d processes still descending from the command; the run keeps waiting for them, and a tree that starts new processes faster than they are signalled keeps it waiting", state.sup.grace, live)
		}
	}

	return signalled
}

// liveCount counts the tree's processes that are not zombies.
func liveCount(members []procInfo) int {
	count := 0
	for _, process := range members {
		if !process.zombie {
			count++
		}
	}

	return count
}

// groupHasMember reports whether any process of the tree still belongs to the payload's group. A zombie counts: a
// thread group whose leader exited still runs its threads, and an exited child is reaped before the sweep.
func groupHasMember(members []procInfo, group int) bool {
	for _, process := range members {
		if process.pgrp == group {
			return true
		}
	}

	return false
}

// nextPollInterval resets to the fastest interval after progress, and doubles toward the ceiling while idle.
func nextPollInterval(current time.Duration, progressed bool) time.Duration {
	if progressed {
		return lifetimeGroupPollInterval
	}

	return min(current*lifetimeBackoffFactor, lifetimeBackoffCeiling)
}

// forceIfNeeded starts the forced path for a payload that failed, and for a stop that arrives before the payload is reaped,
// so detached descendants are retired while it runs.
func (state *treeSupervisor) forceIfNeeded(now time.Time) {
	if state.reaped && statusCode(state.status) != 0 {
		state.force(now)
	}
	if !state.reaped && state.stop.requested() {
		state.force(now)
	}
}

// step does one pass of the supervision after the reap. It reports whether it signalled anything, and whether a clean
// exit is over. A forced run is never over in a step: only the kernel's ECHILD ends it, in superviseTree.
func (state *treeSupervisor) step(now time.Time) (bool, bool) {
	state.forceIfNeeded(now)
	if state.forced {
		state.restoreTerminal()

		return state.retire(now), false
	}
	if !state.reaped {
		return false, false
	}
	members, err := sweepDescendants(state.sup)
	switch {
	case err != nil:
		state.warnOncef("sweep", "could not read the process table: %v", err)

		return false, false
	case state.stop.requested():
		// A stop that arrived during the group wait makes the clean exit a forced one.
		state.force(now)

		return false, false
	case groupHasMember(members, state.group):
		// The terminal stays with the group while it runs, so a background member can still read it.
		return false, false
	}
	state.restoreTerminal()
	if detached := detachedCount(members, state.group); detached > 0 {
		warnf(state.sup.warn, "%s", outlivedWarning(detached))
	}

	return false, true
}

// finish ends the supervision: the terminal goes back if the payload was reaped, and the payload's status is returned.
func (state *treeSupervisor) finish() (syscall.WaitStatus, error) {
	state.restoreTerminal()

	return state.status, state.restoreError
}

// superviseTree runs the tree until the run may end. A forced run ends only when the kernel reports no child: that is the
// only sign that no descendant of the launcher is left, zombies and thread-only leaders included. A clean exit ends when
// the payload's group is quiet, and leaves detached descendants running. It returns the payload's wait status.
func superviseTree(sup launcherSupervision, group int, stop *stopRecord, restore func() error) (syscall.WaitStatus, error) {
	state := newTreeSupervisor(sup, group, stop, restore)
	interval := lifetimeGroupPollInterval
	for {
		reaped, children := state.reapExited()
		if !children {
			return state.finish()
		}
		signalled, done := state.step(sup.now())
		if done {
			return state.finish()
		}
		interval = nextPollInterval(interval, reaped || signalled)
		sup.sleep(interval)
	}
}

// detachedCount counts the live tree members outside the payload's group. A zombie is not left running: it has ended and
// waits for its parent to reap it.
func detachedCount(members []procInfo, group int) int {
	count := 0
	for _, process := range members {
		if process.pgrp != group && !process.zombie {
			count++
		}
	}

	return count
}

// superviseLifetime waits for the payload and everything it started. It returns the exit code the run reports, and an
// error when supervision or the terminal restore failed.
func superviseLifetime(sup launcherSupervision, command *exec.Cmd, processGroup int, stop *stopRecord, terminal *terminalForeground) (int, error) {
	restore := func() error { return terminal.restore(system.Production) }
	if !sup.tree {
		waitError := command.Wait()
		retireError := waitForProcessGroupRetirement(processGroup)
		restoreError := restore()
		if retireError != nil || restoreError != nil {
			return 1, errors.Join(retireError, restoreError)
		}

		return waitStatusCode(waitError), nil
	}
	status, err := superviseTree(sup, processGroup, stop, restore)

	return statusCode(status), err
}

// startPayloadShielded starts the payload while the launcher holds no negative oom_score_adj. A payload copies its
// launcher's score when it forks, so the launcher raises its own negative score to zero for the start and restores the
// original once start returns, whatever start reports. Raising needs no privilege, and restoring the original value is
// allowed because the kernel refuses only a value below the minimum a privileged process set.
func startPayloadShielded(sup launcherSupervision, start func() error) error {
	if sup.oomScoreRoot == "" {
		return start()
	}
	path := filepath.Join(sup.oomScoreRoot, strconv.Itoa(sup.self), "oom_score_adj")
	data, err := os.ReadFile(path) //nolint:gosec // G304: the path names this launcher's own oom_score_adj file, not caller input.
	if err != nil {
		warnf(sup.warn, "could not read oom_score_adj: %v", err)

		return start()
	}
	original, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		warnf(sup.warn, "could not parse oom_score_adj: %v", err)

		return start()
	}
	if original >= 0 {
		return start()
	}
	if err = os.WriteFile(path, []byte("0"), 0); err != nil {
		warnf(sup.warn, "could not raise oom_score_adj: %v", err)

		return start()
	}
	defer func() {
		if restoreError := os.WriteFile(path, []byte(strconv.Itoa(original)), 0); restoreError != nil {
			warnf(sup.warn, "could not restore the launcher's oom_score_adj: %v", restoreError)
		}
	}()

	return start()
}

// pauseOrWake sleeps for the duration, or returns early when a child exits or a stop arrives.
func pauseOrWake(wake <-chan struct{}, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-wake:
	case <-timer.C:
	}
}

// wakeSupervisor tells a sleeping supervisor that something changed. The send never blocks, and a nil channel is ignored.
func wakeSupervisor(wake chan struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}

// notifyChildExits wakes the supervisor on every SIGCHLD. It returns the function that ends the watch.
func notifyChildExits(wake chan struct{}) func() {
	if wake == nil {
		return func() {}
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGCHLD)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-signals:
				wakeSupervisor(wake)
			case <-done:
				return
			}
		}
	}()

	return func() {
		signal.Stop(signals)
		close(done)
	}
}
