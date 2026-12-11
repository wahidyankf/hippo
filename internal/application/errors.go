package application

import "errors"

// The static errors this package returns. Each keeps the exact text that its callers print and match.
var (
	errAdmissionPathIsUnset                   = errors.New("admission path is unset")
	errBeforeCapacityCouldFreeSo              = errors.New("before capacity could free, so it never waited on HIPPO admission")
	errCheckoutChangedDuringConformance       = errors.New("checkout changed during conformance")
	errClassMustBeEphemeralService            = errors.New("class must be ephemeral, service, or transactional")
	errCouldNotBeLeased                       = errors.New("could not be leased")
	errGuardedCommandIsEmpty                  = errors.New("guarded command is empty")
	errHostCollectorIsRequired                = errors.New("host collector is required")
	errMustBeAPositiveInteger                 = errors.New("must be a positive integer")
	errReleaseClockIsRequired                 = errors.New("release clock is required")
	errReleaseEvidenceRepositoryIsRequired    = errors.New("release evidence repository is required")
	errReleaseHealthProbeIsRequired           = errors.New("release health probe is required")
	errReleaseMonitorIntervalMustBe           = errors.New("release monitor interval must be nonnegative")
	errReservationAllocationIsBelowThe        = errors.New("reservation allocation is below the immutable floor")
	errResourceEvidenceRootIsUnavailable      = errors.New("resource evidence root is unavailable")
	errResourcePolicyDurationsAreInvalid      = errors.New("resource policy durations are invalid")
	errSchema3ActivationRequiresLegacy        = errors.New("schema 3 activation requires legacy owners and waiters to drain (remaining")
	errSelectedReservationVictimRemainedOwned = errors.New("selected reservation victim remained owned after bounded observation")
	errServicePortMustBeBetween               = errors.New("service port must be between 1 and 65535")
)
