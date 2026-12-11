package system

import "errors"

// The static errors this package returns. Each keeps the exact text that its callers print and match.
var (
	errSystemOnlyAnOperatingSystem = errors.New("system: only an operating-system file can be locked")
)
