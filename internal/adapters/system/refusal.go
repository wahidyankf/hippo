package system

import (
	"errors"
	"io/fs"
	"syscall"
)

// WriteRefused reports whether err is the host refusing a write: permission denied, a read-only file system, or no
// space or quota left. Those are fixed on the target directory, not by retrying, and are distinct from data that was
// written earlier and can no longer be read. Every adapter that writes below a caller-chosen root shares this one
// classification, so the evidence store and the coordination store name the same refusals.
func WriteRefused(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) ||
		errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
