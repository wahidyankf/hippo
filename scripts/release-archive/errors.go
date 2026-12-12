package main

import "errors"

// The static errors this package returns. Each keeps the exact text that its callers print and match.
var (
	errUsageReleaseArchiveBinaryPath = errors.New("usage: release-archive -binary <path> -mtime <unix-seconds> -output <path>")
)
