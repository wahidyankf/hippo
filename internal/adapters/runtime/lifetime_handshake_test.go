package runtime //nolint:testpackage // The handshake tests drive the unexported launcher seams, as run_test.go does.

// These tests are platform-neutral: a shell script stands in for the launcher, so every host runs them.

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/policy"
)

// TestHandshakeFailureReachesTheParent: a launcher that reports why it refused surfaces that reason to the caller.
//
//nolint:paralleltest // The test runs a real launcher process and reads its report pipe.
func TestHandshakeFailureReachesTheParent(t *testing.T) {
	launcher := filepath.Join(t.TempDir(), "refusing-launcher")
	script := "#!/bin/sh\nprintf '%s\\n' '{\"failure\":\"launcher needs pidfd support\"}' >&3\nexit 1\n"
	if err := os.WriteFile(launcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	config := RunConfig{
		WorkingDirectory: t.TempDir(), Arguments: []string{"-c", "true"},
		ChildStdin: strings.NewReader(""), ChildStdout: io.Discard, ChildStderr: io.Discard,
	}
	config.Policy = policy.DefaultPolicy()
	_, err := startSupervisedLifetimeWithLauncher(
		system.Production, t.Context(), config, "/bin/sh", os.Environ(), launcher, 10*time.Second,
	)
	if !errors.Is(err, errLifetimeLauncherCouldNotActivate) || !strings.Contains(err.Error(), "pidfd") {
		t.Fatalf("start error = %v, want the activation failure carrying the launcher's reason", err)
	}
}

// TestHandshakeWithoutAGroupIsRefused: a launcher that reports neither a group nor a failure is refused, not trusted.
//
//nolint:paralleltest // The test runs a real launcher process and reads its report pipe.
func TestHandshakeWithoutAGroupIsRefused(t *testing.T) {
	launcher := filepath.Join(t.TempDir(), "silent-launcher")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nprintf '%s\\n' '{}' >&3\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := RunConfig{
		WorkingDirectory: t.TempDir(), Arguments: []string{"-c", "true"},
		ChildStdin: strings.NewReader(""), ChildStdout: io.Discard, ChildStderr: io.Discard,
	}
	config.Policy = policy.DefaultPolicy()
	_, err := startSupervisedLifetimeWithLauncher(system.Production, t.Context(), config, "/bin/sh", os.Environ(), launcher, 10*time.Second)
	if !errors.Is(err, errLifetimeLauncherCouldNotActivate) {
		t.Fatalf("start error = %v, want the activation refusal", err)
	}
}

// TestLauncherRefusesAnInvalidGraceBeforeAnythingStarts: a malformed grace from the guard is a refusal with status 1.
func TestLauncherRefusesAnInvalidGraceBeforeAnythingStarts(t *testing.T) {
	t.Setenv(lifetimeGraceEnvironment, "-5")
	if code := runLifetimeLauncher(t.TempDir(), "true", nil); code != 1 {
		t.Fatalf("launcher exit = %d, want 1 for a negative grace", code)
	}
}

// TestHandshakeThatIsNotJSONIsNotConfirmed: a launcher whose report cannot be read is not confirmed, so the run fails.
//
//nolint:paralleltest // The test runs a real launcher process and reads its report pipe.
func TestHandshakeThatIsNotJSONIsNotConfirmed(t *testing.T) {
	launcher := filepath.Join(t.TempDir(), "garbled-launcher")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nprintf 'not a report\\n' >&3\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := RunConfig{
		WorkingDirectory: t.TempDir(), Arguments: []string{"-c", "true"},
		ChildStdin: strings.NewReader(""), ChildStdout: io.Discard, ChildStderr: io.Discard,
	}
	config.Policy = policy.DefaultPolicy()
	_, err := startSupervisedLifetimeWithLauncher(system.Production, t.Context(), config, "/bin/sh", os.Environ(), launcher, 10*time.Second)
	if !errors.Is(err, errLifetimeLauncherDidNotConfirm) {
		t.Fatalf("start error = %v, want the unconfirmed activation", err)
	}
}
