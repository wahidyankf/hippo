package evidence

import "errors"

// The static errors this package returns. Each keeps the exact text that its callers print and match.
var (
	errIsNotOneARun                     = errors.New("is not one a run records")
	errResourceEvidenceSummaryIsInvalid = errors.New("resource evidence summary is invalid")
	errUnknownBudgetOutcome             = errors.New("unknown budget outcome")
	errUnknownOutcome                   = errors.New("unknown outcome")
)
