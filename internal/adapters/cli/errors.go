package cli

import "errors"

// The static errors this package returns. Each keeps the exact text that its callers print and match.
var (
	errRunRequiresFollowedByA = errors.New("run requires -- followed by a command")
	errUnknownRunArguments    = errors.New("unknown run arguments")
)
