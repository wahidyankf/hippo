package system_test

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"
	"testing"

	"github.com/wahidyankf/hippo/internal/adapters/system"
)

func TestWriteRefusedNamesOnlyTheRootRefusals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		err     error
		refused bool
	}{
		{"permission", &fs.PathError{Op: "open", Path: "/root", Err: fs.ErrPermission}, true},
		{"read-only file system", fmt.Errorf("write: %w", syscall.EROFS), true},
		{"no space", syscall.ENOSPC, true},
		{"quota", syscall.EDQUOT, true},
		{"missing file", fs.ErrNotExist, false},
		{"other failure", errors.New("decode failed"), false},
		{"no error", nil, false},
	}
	for _, row := range cases {
		if got := system.WriteRefused(row.err); got != row.refused {
			t.Errorf("WriteRefused(%s) = %t, want %t", row.name, got, row.refused)
		}
	}
}
