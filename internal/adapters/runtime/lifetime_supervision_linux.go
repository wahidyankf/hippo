//go:build linux

package runtime

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// launcherSupervisesDescendants is true where the launcher adopts orphans and retires them.
const launcherSupervisesDescendants = true

// productionSupervision is the Linux launcher: a child subreaper, the proc tree, and pinned signals.
func productionSupervision() launcherSupervision {
	return launcherSupervision{
		subreaper:    setChildSubreaper,
		oomScorePath: "/proc/self/oom_score_adj",
		tree:         true,
		procRoot:     "/proc",
		self:         os.Getpid(),
		pin:          pinnedSignal,
		now:          time.Now,
		sleep:        time.Sleep,
		warn:         os.Stderr,
	}
}

// setChildSubreaper makes orphaned descendants reparent to this process (prctl(2), PR_SET_CHILD_SUBREAPER).
func setChildSubreaper() error {
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("become a child subreaper: %w", err)
	}

	return nil
}

// pinnedSignal delivers sig to pid only while verify holds. The pidfd names one process for the whole call, so a pid
// the kernel reuses between verify and the signal cannot receive it. A kernel without pidfd fails the stop closed.
func pinnedSignal(pid int, verify func() bool, sig syscall.Signal) error {
	pidfd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		if errors.Is(err, unix.ESRCH) {
			return nil
		}

		return fmt.Errorf("open pidfd for process %d: %w", pid, err)
	}
	defer func() { _ = unix.Close(pidfd) }() //nolint:errcheck // Closing the pidfd only releases the descriptor.
	if !verify() {
		return nil
	}
	if err = unix.PidfdSendSignal(pidfd, sig, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return fmt.Errorf("signal process %d: %w", pid, err)
	}

	return nil
}
