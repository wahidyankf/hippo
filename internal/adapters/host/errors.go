package host

import "errors"

// The static errors this package returns. Each keeps the exact text that its callers print and match.
var (
	errAggregateCPUCountersAreInvalid       = errors.New("aggregate CPU counters are invalid")
	errAggregateCPUCountersAreUnavailable   = errors.New("aggregate CPU counters are unavailable")
	errAvailableMemoryEstimateIsUnavailable = errors.New("available memory estimate is unavailable")
	errDiskBlockSizeIsInvalid               = errors.New("disk block size is invalid")
	errDiskCapacityExceedsSupportedRange    = errors.New("disk capacity exceeds supported range")
	errInvalidMeminfoField                  = errors.New("invalid meminfo field")
	errMemtotalOrMemavailableIsUnavailable  = errors.New("MemTotal or MemAvailable is unavailable")
	errPhysicalMemoryExceedsSupportedRange  = errors.New("physical memory exceeds supported range")
	errPsiAvg10IsInvalid                    = errors.New("PSI avg10 is invalid")
	errPsiAvg10IsUnavailable                = errors.New("PSI avg10 is unavailable")
	errPsiSomeEvidenceIsUnavailable         = errors.New("PSI some evidence is unavailable")
)
