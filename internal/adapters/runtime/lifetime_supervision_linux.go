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

// productionSupervision is the Linux launcher: a child subreaper, the proc tree, pinned signals, and a pidfd probe.
func productionSupervision() launcherSupervision {
	wake := make(chan struct{}, 1)

	return launcherSupervision{
		subreaper:    setChildSubreaper,
		probe:        probePidfd,
		oomScoreRoot: "/proc",
		tree:         true,
		procRoot:     "/proc",
		self:         os.Getpid(),
		pin:          pinnedSignal,
		reap:         reapChild,
		wake:         wake,
		now:          time.Now,
		sleep:        func(duration time.Duration) { pauseOrWake(wake, duration) },
		warn:         os.Stderr,
	}
}

// reapChild collects one exited child without blocking (wait4(2) with WNOHANG).
func reapChild() (int, syscall.WaitStatus, error) {
	var status syscall.WaitStatus
	pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil)

	return pid, status, err //nolint:wrapcheck // The caller matches the errno itself (ECHILD, EINTR).
}

// probePidfd checks that this kernel opens a pidfd and signals through one, before the payload starts.
func probePidfd() error {
	return probePidfdOf(os.Getpid())
}

// probePidfdOf runs the probe against a named process, so a test can name one the kernel refuses.
func probePidfdOf(pid int) error {
	pidfd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return fmt.Errorf("open a pidfd: %w", err)
	}
	defer func() { _ = unix.Close(pidfd) }() //nolint:errcheck // Closing the probe's pidfd only releases the descriptor.
	if err = unix.PidfdSendSignal(pidfd, 0, nil, 0); err != nil {
		return fmt.Errorf("signal through a pidfd: %w", err)
	}

	return nil
}

// setChildSubreaper makes orphaned descendants reparent to this process (prctl(2), PR_SET_CHILD_SUBREAPER).
func setChildSubreaper() error {
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("become a child subreaper: %w", err)
	}

	return nil
}

// pinnedSignal delivers sig to pid only while verify holds, and reports whether it did. The pidfd names one process for
// the whole call, so a pid the kernel reuses between verify and the signal cannot receive it. A process that has ended, or
// that verify refuses, is not signalled and is reported as not delivered. A kernel without pidfd fails the stop closed.
func pinnedSignal(pid int, verify func() bool, sig syscall.Signal) (bool, error) {
	pidfd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		if errors.Is(err, unix.ESRCH) {
			return false, nil
		}

		return false, fmt.Errorf("open pidfd for process %d: %w", pid, err)
	}
	defer func() { _ = unix.Close(pidfd) }() //nolint:errcheck // Closing the pidfd only releases the descriptor.
	if !verify() {
		return false, nil
	}
	if err = unix.PidfdSendSignal(pidfd, sig, nil, 0); err != nil {
		if errors.Is(err, unix.ESRCH) {
			return false, nil
		}

		return false, fmt.Errorf("signal process %d: %w", pid, err)
	}

	return true, nil
}
