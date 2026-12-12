package systemtest

import "errors"

// The static errors this package returns. Each keeps the exact text that its callers print and match.
var (
	errSystemtestNoHomeDirectoryConfigured = errors.New("systemtest: no home directory configured")
	errSystemtestNoRandomBytesConfigured   = errors.New("systemtest: no random bytes configured")
)
