package system

import (
	"io/fs"
	"syscall"
	"testing"
)

// TestFloorFileModeBlockDevice proves a block-device mode maps to a block device with no device node, so the case runs
// on every host and not only where a loop device exists.
func TestFloorFileModeBlockDevice(t *testing.T) {
	t.Parallel()

	mode := fileMode(uint32(syscall.S_IFBLK | 0o640))
	if mode.Type() != fs.ModeDevice {
		t.Fatalf("block device type = %v, want %v", mode.Type(), fs.ModeDevice)
	}
	if mode.Perm() != 0o640 {
		t.Fatalf("block device permissions = %v, want 0640", mode.Perm())
	}
}

// TestFileModeMapsEveryKindAtEitherWidth proves each file kind maps the same way whether the platform's raw mode is
// uint16, as on darwin, or uint32, as on linux.
func TestFileModeMapsEveryKindAtEitherWidth(t *testing.T) {
	t.Parallel()

	// Every kind's type bits fit in 16 bits, so one table serves both widths; the uint32 call widens it.
	kinds := map[string]struct {
		raw  uint16
		want fs.FileMode
	}{
		"regular":   {syscall.S_IFREG, 0},
		"directory": {syscall.S_IFDIR, fs.ModeDir},
		"link":      {syscall.S_IFLNK, fs.ModeSymlink},
		"pipe":      {syscall.S_IFIFO, fs.ModeNamedPipe},
		"socket":    {syscall.S_IFSOCK, fs.ModeSocket},
		"character": {syscall.S_IFCHR, fs.ModeDevice | fs.ModeCharDevice},
		"block":     {syscall.S_IFBLK, fs.ModeDevice},
	}
	for name, kind := range kinds {
		want := kind.want | 0o640
		if got := fileMode(uint32(kind.raw | 0o640)); got != want {
			t.Errorf("%s as uint32 = %v, want %v", name, got, want)
		}
		if got := fileMode(kind.raw | 0o640); got != want {
			t.Errorf("%s as uint16 = %v, want %v", name, got, want)
		}
	}
}
