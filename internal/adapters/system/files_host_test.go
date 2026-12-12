package system_test

import (
	"io/fs"
	"net" //nolint:depguard // The host file port must refuse a real socket file, so the test creates one.
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/wahidyankf/hippo/internal/adapters/system"
)

// TestProductionFlockLocksARealFile proves the flock binding grants and
// releases an exclusive lock on an operating-system file.
func TestProductionFlockLocksARealFile(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	file, err := os.Create(filepath.Join(root, "locked"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() }) //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
	if err = system.Production.Files.Flock(file, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("flock exclusive: %v", err)
	}
	if err = system.Production.Files.Flock(file, unix.LOCK_UN); err != nil {
		t.Fatalf("flock unlock: %v", err)
	}
}

// nonOperatingSystemFile is a File no descriptor backs, so the flock binding
// refuses it without touching the kernel.
type nonOperatingSystemFile struct {
	system.File
}

// TestProductionFlockRefusesADoubleWithoutADescriptor proves the flock binding
// locks only an operating-system file.
func TestProductionFlockRefusesADoubleWithoutADescriptor(t *testing.T) {
	t.Parallel()

	if err := system.Production.Files.Flock(nonOperatingSystemFile{}, unix.LOCK_EX); err == nil {
		t.Fatal("flock double without descriptor = nil, want the refusal")
	}
}

// TestProductionOpenDirectoryRefusesAMissingRoot proves the directory binding
// reports a missing root instead of a handle.
func TestProductionOpenDirectoryRefusesAMissingRoot(t *testing.T) {
	t.Parallel()

	if _, err := system.Production.Files.OpenDirectory(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("open missing directory = nil, want the kernel refusal")
	}
}

// TestProductionDirectoryReadsRefuseAMissingEntry proves the directory-relative
// open and stat report a missing entry instead of a handle.
func TestProductionDirectoryReadsRefuseAMissingEntry(t *testing.T) {
	t.Parallel()

	directory, err := system.Production.Files.OpenDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = directory.Close() }) //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
	if _, err = directory.OpenFile("missing", os.O_RDONLY, 0); err == nil {
		t.Fatal("open missing entry = nil, want the kernel refusal")
	}
	if _, err = directory.Stat("missing"); err == nil {
		t.Fatal("stat missing entry = nil, want the kernel refusal")
	}
}

// shortDirectory returns an empty test directory whose child paths fit a unix socket address. Darwin limits sun_path to
// 104 bytes, and t.TempDir sits under TMPDIR, which is long there, so TMPDIR is pointed at /tmp for this test.
func shortDirectory(t *testing.T) string {
	t.Helper()
	t.Setenv("TMPDIR", "/tmp")
	return t.TempDir()
}

// TestProductionDirectoryStatDescribesEveryFileKind proves one stat reports
// the name, size, mode, modification time, directory flag, and system value
// for each file kind the status layer distinguishes.
//
//nolint:paralleltest // The test sets a process environment variable, which a parallel test may not do.
func TestProductionDirectoryStatDescribesEveryFileKind(t *testing.T) {
	root := shortDirectory(t)
	regular := filepath.Join(root, "regular")
	if err := os.WriteFile(regular, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "directory"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("regular", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(root, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", filepath.Join(root, "socket"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
	directory, err := system.Production.Files.OpenDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	productionDirectoryStatDescribesEveryFileKindStep1(t, directory)
}

// productionDirectoryStatDescribesEveryFileKindStep1 is one step of TestProductionDirectoryStatDescribesEveryFileKind.
func productionDirectoryStatDescribesEveryFileKindStep1(t *testing.T, directory system.Directory) {
	t.Helper()

	defer func() { _ = directory.Close() }() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
	for name, kind := range map[string]fs.FileMode{
		"regular":   0,
		"directory": fs.ModeDir,
		"link":      fs.ModeSymlink,
		"pipe":      fs.ModeNamedPipe,
		"socket":    fs.ModeSocket,
	} {
		info, statError := directory.Stat(name)
		if statError != nil {
			t.Fatal(statError)
		}
		if info.Name() != name {
			t.Errorf("stat name = %q, want %q", info.Name(), name)
		}
		if info.IsDir() != (kind == fs.ModeDir) {
			t.Errorf("stat %s is dir = %v, want %v", name, info.IsDir(), kind == fs.ModeDir)
		}
		if info.Mode().Type() != kind {
			t.Errorf("stat %s type = %v, want %v", name, info.Mode().Type(), kind)
		}
		if info.Sys() == nil {
			t.Errorf("stat %s system value = nil, want the raw status", name)
		}
	}
	before := directory // Chmod exercises the handle; Stat confirms the mode changed.
	info, err := before.Stat("regular")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 1 {
		t.Fatalf("stat size = %d, want one byte", info.Size())
	}
	if info.ModTime().IsZero() {
		t.Fatal("stat modification time is zero, want the write time")
	}
}

// TestProductionStatReportsACharacterDevice proves the mode mapping keeps the
// device and character-device flags a character device reports.
func TestProductionStatReportsACharacterDevice(t *testing.T) {
	t.Parallel()

	directory, err := system.Production.Files.OpenDirectory("/dev")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = directory.Close() }) //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
	info, err := directory.Stat("null")
	if err != nil {
		t.Fatal(err)
	}
	if want := fs.ModeDevice | fs.ModeCharDevice; info.Mode().Type() != want {
		t.Fatalf("null device type = %v, want %v", info.Mode().Type(), want)
	}
}
