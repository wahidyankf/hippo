//go:build linux

package runtime //nolint:testpackage // The terminal test drives the real launcher and its foreground handoff, as the containment tests do.

import (
	"bytes"
	"context"
	"os"
	"os/exec" //nolint:depguard // The terminal test starts a real launcher as a session leader on a pseudo-terminal.
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/policy"
)

// openTerminalPair opens a pseudo-terminal and returns its master and slave ends. The test closes both.
func openTerminalPair(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	t.Cleanup(func() { _ = master.Close() }) //nolint:errcheck // Closing the test's master end only releases it.
	if err = unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatalf("unlock the pseudo-terminal: %v", err)
	}
	number, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatalf("number the pseudo-terminal: %v", err)
	}
	slave, err := os.OpenFile("/dev/pts/"+strconv.Itoa(number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open the pseudo-terminal slave: %v", err)
	}
	t.Cleanup(func() { _ = slave.Close() }) //nolint:errcheck // Closing the test's slave end only releases it.

	return master, slave
}

// sessionLauncher is the production port with the launcher started as a session leader whose controlling terminal is its
// standard input, as a guard started from a terminal is.
func sessionLauncher() system.System {
	port := system.Production
	start := port.Runner.Start
	port.Runner.Start = func(command *exec.Cmd) error {
		command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}

		return start(command)
	}

	return port
}

// startTerminalRun starts a launcher on the slave terminal, whose payload leaves a background reader, and ends it on cleanup.
func startTerminalRun(t *testing.T, slave *os.File) *supervisedLifetime {
	t.Helper()
	config := RunConfig{
		WorkingDirectory: t.TempDir(),
		Arguments:        []string{"-c", "(sleep 1; read line </dev/tty; echo got:$line) & echo ready; exit 0"},
		ChildStdin:       slave, ChildStdout: slave, ChildStderr: slave,
	}
	config.Policy = policy.DefaultPolicy()
	config.Policy.TerminationGrace = containmentGrace
	lifetime, err := startSupervisedLifetime(sessionLauncher(), context.Background(), config, "/bin/sh", os.Environ())
	if err != nil {
		t.Fatalf("start launcher: %v", err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-lifetime.processGroup, syscall.SIGKILL) //nolint:errcheck // A stopped or stuck run is ended so the test leaves nothing behind.
		_ = lifetime.command.Process.Kill()                       //nolint:errcheck // The launcher may already have exited.
	})

	return lifetime
}

// readTerminal drains the master end in the background, and returns the text read so far.
func readTerminal(master *os.File) func() string {
	var (
		mutex  sync.Mutex
		output bytes.Buffer
	)
	go func() {
		buffer := make([]byte, 4096)
		for {
			count, readError := master.Read(buffer)
			mutex.Lock()
			output.Write(buffer[:count])
			mutex.Unlock()
			if readError != nil {
				return
			}
		}
	}()

	return func() string {
		mutex.Lock()
		defer mutex.Unlock()

		return output.String()
	}
}

// awaitTerminalText reports whether the text appears within the bound.
func awaitTerminalText(text func() string, want string, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for !strings.Contains(text(), want) {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}

	return true
}

// TestBackgroundReaderOfThePayloadGroupFinishesTheRun: the payload's leader exits zero while a background member of its
// group, in the same session, is still to read the terminal. The member reads the line typed for it and exits, and the run
// finishes with status zero. The terminal is not given back while the group still runs, so the member is not stopped by
// SIGTTIN when it reads.
func TestBackgroundReaderOfThePayloadGroupFinishesTheRun(t *testing.T) {
	t.Parallel()

	master, slave := openTerminalPair(t)
	lifetime := startTerminalRun(t, slave)
	text := readTerminal(master)
	if !awaitTerminalText(text, "ready", 10*time.Second) {
		t.Fatalf("the payload never reported ready; output = %q", text())
	}
	if _, err := master.WriteString("hello\n"); err != nil {
		t.Fatalf("type into the terminal: %v", err)
	}
	select {
	case waitError := <-lifetime.exited:
		if waitError != nil {
			t.Fatalf("run exit = %v, want status zero", waitError)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("the run did not finish within 20s; output = %q", text())
	}
	if !awaitTerminalText(text, "got:hello", 5*time.Second) {
		t.Fatalf("the background member never read the terminal; output = %q", text())
	}
}
