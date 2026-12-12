package runtime //nolint:testpackage // Floor leg adds the missing unit branches, as run_test.go does.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec" //nolint:depguard // Lifetime supervision, descriptor inheritance and process groups only show with real processes.
	"strings"
	"testing"
	"time"
)

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestFloorStartSupervisedLifetimeReportsSecondPipeFailure(t *testing.T) {
	_, port := floorDoublesSystem()
	calls := 0
	port.Files.Pipe = func() (*os.File, *os.File, error) {
		calls++
		if calls > 1 {
			return nil, nil, errors.New("floor: second pipe refused")
		}
		return os.Pipe()
	}
	_, err := startSupervisedLifetimeWithLauncher(
		port, context.Background(), RunConfig{}, "exe", nil, "launcher", time.Second,
	)
	if err == nil {
		t.Fatal("startSupervisedLifetimeWithLauncher with a failing second pipe = nil, want error")
	}
}

// floorLaunchChild re-executes the test binary as the private lifetime
// launcher. The descriptor layout a launcher needs cannot be built inside a
// live Go process without clobbering its own netpoller, so the child owns
// descriptors 3 and 4 through ExtraFiles while the parent observes the report
// pipe and the exit status.
// readReport is nil when the child owns no readable report end.
const floorLauncherCapability = "0123456789abcdef0123456789abcdef"

func floorLaunchChild(
	t *testing.T, reportChild, capabilityChild, readReport *os.File, executable string,
) (string, int) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return floorLaunchChildStep1(t, self, executable, reportChild, capabilityChild, readReport)
}

// floorLaunchChildStep1 is one step of floorLaunchChild.
func floorLaunchChildStep1(t *testing.T, self, executable string, reportChild, capabilityChild, readReport *os.File) (string, int) {
	t.Helper()

	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = devNull.Close() }() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
	command := exec.CommandContext(t.Context(), self, lifetimeLauncherArgument, t.TempDir(), executable)
	command.Env = append(
		os.Environ(), lifetimeLauncherEnvironment+"=1", lifetimeCapabilityEnvironment+"="+floorLauncherCapability,
	)
	command.ExtraFiles = []*os.File{reportChild, capabilityChild}
	command.Stdin, command.Stdout, command.Stderr = devNull, devNull, devNull
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	if err := reportChild.Close(); err != nil {
		t.Fatalf("reportChild.Close: %v", err)
	}
	if err := capabilityChild.Close(); err != nil {
		t.Fatalf("capabilityChild.Close: %v", err)
	}
	report := ""
	if readReport != nil {
		data, err := io.ReadAll(readReport)
		if err != nil {
			t.Fatal(err)
		}
		if err := readReport.Close(); err != nil {
			t.Fatalf("readReport.Close: %v", err)
		}
		report = string(data)
	}
	waitErr := command.Wait()
	code := 0
	if exitError, ok := errors.AsType[*exec.ExitError](waitErr); ok {
		code = exitError.ExitCode()
	} else if waitErr != nil {
		t.Fatalf("launcher wait: %v", waitErr)
	}

	return report, code
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestFloorRunLifetimeLauncherMatrix(t *testing.T) {
	truePath, err := exec.LookPath("true")
	if err != nil {
		t.Skipf("true executable unavailable: %v", err)
	}
	//nolint:paralleltest // Each case replaces package-level state that a parallel test would observe.
	t.Run("success", func(t *testing.T) {
		reportReader, reportWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		capabilityReader, capabilityWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := capabilityWriter.WriteString(floorLauncherCapability); err != nil {
			t.Fatal(err)
		}
		if err := capabilityWriter.Close(); err != nil {
			t.Fatalf("capabilityWriter.Close: %v", err)
		}
		report, code := floorLaunchChild(t, reportWriter, capabilityReader, reportReader, truePath)
		if code != 0 {
			t.Fatalf("launcher(true) = %d, want 0 (report %q)", code, report)
		}
		var handshake lifetimeHandshake
		if err := json.Unmarshal([]byte(report), &handshake); err != nil {
			t.Fatalf("launcher report %q: %v", report, err)
		}
		if handshake.ProcessGroup <= 0 {
			t.Fatalf("launcher handshake = %+v, want a payload process group", handshake)
		}
	})
	floorRunLifetimeLauncherMatrixStep3(t, truePath)
	floorRunLifetimeLauncherMatrixStep2(t)
	floorRunLifetimeLauncherMatrixStep1(t, truePath)
}

// floorRunLifetimeLauncherMatrixStep1 is one step of TestFloorRunLifetimeLauncherMatrix.
func floorRunLifetimeLauncherMatrixStep1(t *testing.T, truePath string) {
	t.Helper()

	// The cases run in turn: each case replaces package-level state that a parallel test would observe.
	t.Run("report write failure", func(t *testing.T) {
		reportReader, reportWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		capabilityReader, capabilityWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := capabilityWriter.WriteString(floorLauncherCapability); err != nil {
			t.Fatal(err)
		}
		if err := capabilityWriter.Close(); err != nil {
			t.Fatalf("capabilityWriter.Close: %v", err)
		}
		if err := reportWriter.Close(); err != nil {
			t.Fatalf("reportWriter.Close: %v", err)
		}
		report, code := floorLaunchChild(t, reportReader, capabilityReader, nil, truePath)
		if code != 1 {
			t.Fatalf("launcher with an unwritable report = %d, want 1 (report %q)", code, report)
		}
	})
}

// floorRunLifetimeLauncherMatrixStep2 is one step of TestFloorRunLifetimeLauncherMatrix.
func floorRunLifetimeLauncherMatrixStep2(t *testing.T) {
	t.Helper()

	// The cases run in turn: each case replaces package-level state that a parallel test would observe.
	t.Run("payload start failure", func(t *testing.T) {
		reportReader, reportWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		capabilityReader, capabilityWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := capabilityWriter.WriteString(floorLauncherCapability); err != nil {
			t.Fatal(err)
		}
		if err := capabilityWriter.Close(); err != nil {
			t.Fatalf("capabilityWriter.Close: %v", err)
		}
		report, code := floorLaunchChild(
			t, reportWriter, capabilityReader, reportReader, "nonexistent-floor-binary",
		)
		if code != 1 {
			t.Fatalf("launcher with a missing payload = %d, want 1 (report %q)", code, report)
		}
	})
}

// floorRunLifetimeLauncherMatrixStep3 is one step of TestFloorRunLifetimeLauncherMatrix.
func floorRunLifetimeLauncherMatrixStep3(t *testing.T, truePath string) {
	t.Helper()

	// The cases run in turn: each case replaces package-level state that a parallel test would observe.
	t.Run("capability mismatch", func(t *testing.T) {
		reportReader, reportWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		capabilityReader, capabilityWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := capabilityWriter.WriteString("ffffffffffffffffffffffffffffffff"); err != nil {
			t.Fatal(err)
		}
		if err := capabilityWriter.Close(); err != nil {
			t.Fatalf("capabilityWriter.Close: %v", err)
		}
		report, code := floorLaunchChild(t, reportWriter, capabilityReader, reportReader, truePath)
		if code != 1 {
			t.Fatalf("launcher with a wrong capability = %d, want 1 (report %q)", code, report)
		}
		if !strings.Contains(report, "launcher capability failed") {
			t.Fatalf("launcher report %q, want the capability failure", report)
		}
	})
}

// floorLauncherFiles runs the launcher body in-process: the descriptor
// binding is covered by the re-exec matrix above, while the files variant
// exercises the supervision logic under the unit profile.
func floorLauncherFiles(
	t *testing.T, report, capability *os.File, executable string,
) int {
	t.Helper()
	t.Setenv(lifetimeCapabilityEnvironment, floorLauncherCapability)
	oldStdin := os.Stdin
	devNull, err := os.OpenFile(os.DevNull, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = devNull
	defer func() {
		os.Stdin = oldStdin
		_ = devNull.Close() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
	}()
	return runLifetimeLauncherFiles(report, capability, t.TempDir(), executable, nil)
}

func floorLauncherReport(t *testing.T, reader *os.File) string {
	t.Helper()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("reader.Close: %v", err)
	}
	return string(data)
}

//nolint:paralleltest // The test installs or sends process-wide signals that a parallel test would receive.
func TestFloorRunLifetimeLauncherFilesRefusesNil(t *testing.T) {
	if code := runLifetimeLauncherFiles(nil, nil, t.TempDir(), "true", nil); code != 1 {
		t.Fatalf("launcher files(nil, nil) = %d, want 1", code)
	}
	reportReader, reportWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = reportReader.Close() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
		_ = reportWriter.Close() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
	}()
	if code := runLifetimeLauncherFiles(reportWriter, nil, t.TempDir(), "true", nil); code != 1 {
		t.Fatalf("launcher files(report, nil) = %d, want 1", code)
	}
	capabilityReader, capabilityWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = capabilityReader.Close() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
		_ = capabilityWriter.Close() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
	}()
	if code := runLifetimeLauncherFiles(nil, capabilityReader, t.TempDir(), "true", nil); code != 1 {
		t.Fatalf("launcher files(nil, capability) = %d, want 1", code)
	}
}

//nolint:paralleltest // The test sets a process environment variable, which a parallel test may not do.
func TestFloorRunLifetimeLauncherFilesMatrix(t *testing.T) {
	truePath, err := exec.LookPath("true")
	if err != nil {
		t.Skipf("true executable unavailable: %v", err)
	}
	//nolint:paralleltest // Each case sets a process environment variable, which a parallel test may not do.
	t.Run("success", func(t *testing.T) {
		reportReader, reportWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		capabilityReader, capabilityWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := capabilityWriter.WriteString(floorLauncherCapability); err != nil {
			t.Fatal(err)
		}
		if err := capabilityWriter.Close(); err != nil {
			t.Fatalf("capabilityWriter.Close: %v", err)
		}
		code := floorLauncherFiles(t, reportWriter, capabilityReader, truePath)
		report := floorLauncherReport(t, reportReader)
		if code != 0 {
			t.Fatalf("launcher files(true) = %d, want 0 (report %q)", code, report)
		}
		var handshake lifetimeHandshake
		if err := json.Unmarshal([]byte(report), &handshake); err != nil {
			t.Fatalf("launcher report %q: %v", report, err)
		}
		if handshake.ProcessGroup <= 0 {
			t.Fatalf("launcher handshake = %+v, want a payload process group", handshake)
		}
	})
	floorRunLifetimeLauncherFilesMatrixStep3(t, truePath)
	floorRunLifetimeLauncherFilesMatrixStep2(t)
	floorRunLifetimeLauncherFilesMatrixStep1(t, truePath)
}

// floorRunLifetimeLauncherFilesMatrixStep1 is one step of TestFloorRunLifetimeLauncherFilesMatrix.
func floorRunLifetimeLauncherFilesMatrixStep1(t *testing.T, truePath string) {
	t.Helper()

	// The cases run in turn: each case sets a process environment variable, which a parallel test may not do.
	t.Run("report write failure", func(t *testing.T) {
		reportReader, reportWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if closeError := reportWriter.Close(); closeError != nil {
			t.Fatalf("reportWriter.Close: %v", closeError)
		}
		capabilityReader, capabilityWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := capabilityWriter.WriteString(floorLauncherCapability); err != nil {
			t.Fatal(err)
		}
		if err := capabilityWriter.Close(); err != nil {
			t.Fatalf("capabilityWriter.Close: %v", err)
		}
		code := floorLauncherFiles(t, reportReader, capabilityReader, truePath)
		_ = reportReader.Close() //nolint:errcheck // The launcher under test usually closes this end itself; this covers a path where it did not.
		if code != 1 {
			t.Fatalf("launcher files with an unwritable report = %d, want 1", code)
		}
	})
}

// floorRunLifetimeLauncherFilesMatrixStep2 is one step of TestFloorRunLifetimeLauncherFilesMatrix.
func floorRunLifetimeLauncherFilesMatrixStep2(t *testing.T) {
	t.Helper()

	// The cases run in turn: each case sets a process environment variable, which a parallel test may not do.
	t.Run("payload start failure", func(t *testing.T) {
		reportReader, reportWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		capabilityReader, capabilityWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := capabilityWriter.WriteString(floorLauncherCapability); err != nil {
			t.Fatal(err)
		}
		if err := capabilityWriter.Close(); err != nil {
			t.Fatalf("capabilityWriter.Close: %v", err)
		}
		code := floorLauncherFiles(t, reportWriter, capabilityReader, "nonexistent-floor-binary")
		report := floorLauncherReport(t, reportReader)
		if code != 1 {
			t.Fatalf("launcher files with a missing payload = %d, want 1 (report %q)", code, report)
		}
	})
}

// floorRunLifetimeLauncherFilesMatrixStep3 is one step of TestFloorRunLifetimeLauncherFilesMatrix.
func floorRunLifetimeLauncherFilesMatrixStep3(t *testing.T, truePath string) {
	t.Helper()

	// The cases run in turn: each case sets a process environment variable, which a parallel test may not do.
	t.Run("capability mismatch", func(t *testing.T) {
		reportReader, reportWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		capabilityReader, capabilityWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := capabilityWriter.WriteString("ffffffffffffffffffffffffffffffff"); err != nil {
			t.Fatal(err)
		}
		if err := capabilityWriter.Close(); err != nil {
			t.Fatalf("capabilityWriter.Close: %v", err)
		}
		code := floorLauncherFiles(t, reportWriter, capabilityReader, truePath)
		report := floorLauncherReport(t, reportReader)
		if code != 1 {
			t.Fatalf("launcher files with a wrong capability = %d, want 1 (report %q)", code, report)
		}
		if !strings.Contains(report, "launcher capability failed") {
			t.Fatalf("launcher report %q, want the capability failure", report)
		}
	})
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestFloorStartSupervisedLifetimeReportsExecutableFailure(t *testing.T) {
	host, port := floorDoublesSystem()
	host.Runner.ExecutableErr = errors.New("floor: executable refused")
	if _, err := startSupervisedLifetime(
		port, context.Background(), RunConfig{}, "exe", nil,
	); err == nil {
		t.Fatal("startSupervisedLifetime with a refused executable = nil, want error")
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestFloorStartSupervisedLifetimeReportsCapabilityWriteFailure(t *testing.T) {
	host, port := floorDoublesSystem()
	host.Random.Bytes = []byte("0123456789abcdef")
	calls := 0
	port.Files.Pipe = func() (*os.File, *os.File, error) {
		calls++
		reader, writer, err := os.Pipe()
		if err != nil {
			return nil, nil, err
		}
		if calls > 1 {
			_ = writer.Close() //nolint:errcheck // The test is done with this descriptor; closing it cannot change what was already checked.
		}
		return reader, writer, nil
	}
	_, err := startSupervisedLifetimeWithLauncher(
		port, context.Background(), RunConfig{}, "exe", nil, "launcher", time.Second,
	)
	if err == nil {
		t.Fatal("startSupervisedLifetimeWithLauncher with a closed capability pipe = nil, want error")
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestFloorStartSupervisedLifetimeReportsLauncherFailure(t *testing.T) {
	host, port := floorDoublesSystem()
	host.Random.Bytes = []byte("0123456789abcdef")
	host.Runner.Started = func(command *exec.Cmd) error {
		report := command.ExtraFiles[0]
		data, err := json.Marshal(lifetimeHandshake{Failure: "floor: launcher refused"})
		if err != nil {
			return err
		}
		if _, err := report.Write(data); err != nil {
			return err
		}
		return report.Close()
	}
	_, err := startSupervisedLifetimeWithLauncher(
		port, context.Background(), RunConfig{}, "exe", nil, "launcher", 10*time.Second,
	)
	if err == nil {
		t.Fatal("startSupervisedLifetimeWithLauncher with a failing launcher = nil, want error")
	}
}
