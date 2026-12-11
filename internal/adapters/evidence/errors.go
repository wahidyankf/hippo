package evidence

import "errors"

// The static errors this package returns. Each keeps the exact text that its callers print and match.
var (
	errEvidenceRootIsEmpty             = errors.New("evidence root is empty")
	errEvidenceRotationLimitsMustBe    = errors.New("evidence rotation limits must be positive")
	errEvidenceWriterIsClosed          = errors.New("evidence writer is closed")
	errLiveEvidenceSessionLimitReached = errors.New("live evidence session limit reached")
	errOneEvidenceSampleExceedsThe     = errors.New("one evidence sample exceeds the chunk limit")
	errRawGzipExpandsBeyondThe         = errors.New("raw gzip expands beyond the shared evidence cap")
	errReleaseMonitorHasNoSamples      = errors.New("release monitor has no samples")
)
