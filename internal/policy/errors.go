package policy

import "errors"

// The static errors this package returns. Each keeps the exact text that its callers print and match.
var (
	errAdmissionWindowIsNotA             = errors.New("admission window is not a snapshot or a sampling window")
	errIsNotAnIntegerHippo               = errors.New("is not an integer hippo carries for a reason")
	errIsNotOneHippoCarries              = errors.New("is not one hippo carries")
	errMibValueExceedsRepresentableBytes = errors.New("MiB value exceeds representable bytes")
	errProfileFallbackCycleAt            = errors.New("profile fallback cycle at")
	errResourceProfile                   = errors.New("resource profile")
	errResourceProfileHasNoUsable        = errors.New("resource profile has no usable fallback")
	errUnknownResourceProfile            = errors.New("unknown resource profile")
	errUnknownTaskClass                  = errors.New("unknown task class")
)
