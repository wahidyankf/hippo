// Package coordination owns pure reservation accounting and ledger transitions.
package coordination

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/wahidyankf/hippo/internal/policy"
)

// The v0.8.4 ledger codes for a shed cause: storage, and any other pressure.
const (
	ledgerCodeStorage  = 73
	ledgerCodePressure = 75
)

var tokenPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ErrCoordinationProtocolMismatch is valid state whose protocol cannot be joined.
var ErrCoordinationProtocolMismatch = errors.New("shared coordination protocol mismatch")

// ProtocolMismatch names a valid incompatible persisted epoch.
func ProtocolMismatch(reason string) error {
	return fmt.Errorf("%w: %s; drain or upgrade the incompatible client before retrying", ErrCoordinationProtocolMismatch, reason)
}

const (
	// MinimumReservationCPU is the immutable per-owner CPU floor.
	MinimumReservationCPU = 1
	// MinimumReservationMemoryBytes is the immutable per-owner memory floor.
	MinimumReservationMemoryBytes = 256 * policy.MiB
	// LedgerSchemaVersion is the strict persisted reservation protocol.
	LedgerSchemaVersion = 2
	// MaximumOwners is the immutable shared-root owner ceiling.
	MaximumOwners = 20
)

// ErrReservationReplan identifies a request that can never fit the configured safe budget.
var ErrReservationReplan = errors.New("reservation requires replanning")

// ErrReservationDeferred identifies bounded FIFO exhaustion. The guard returns
// it as the internal capacity-deferral status, which callers see as exit 124
// naming hippo.limit.capacity-deferred.
var ErrReservationDeferred = errors.New("reservation capacity remained exhausted")

// ReservationWaitStatus describes one bounded queue heartbeat.
type ReservationWaitStatus struct {
	RunID     string
	Position  int
	Remaining time.Duration
}

// ReservationPolicy configures shared vector admission without naming a consumer repository.
type ReservationPolicy struct {
	Enabled         bool
	MaxCPU          int
	MaxMemoryBytes  int64
	MaxActiveOwners int
	OwnerShares     map[policy.ProfileName]int
	Tiers           map[string]ResourceTierPolicy
}

// ReservationVector is an atomic CPU-and-memory allocation.
type ReservationVector struct {
	CPU         int   `json:"cpu"`
	MemoryBytes int64 `json:"memoryBytes"`
}

// ReservationPlan fixes one request and the safe shared capacity used to validate it.
type ReservationPlan struct {
	Capacity  ReservationVector `json:"capacity"`
	Requested ReservationVector `json:"requested"`
	Allocated ReservationVector `json:"allocated"`
	Minimum   ReservationVector `json:"minimum,omitzero"`
	Maximum   ReservationVector `json:"maximum,omitzero"`
	Tier      string            `json:"tier,omitempty"`
}

// ResourceTierPolicy bounds one launch-time allocation and its queue wait.
type ResourceTierPolicy struct {
	Minimum       ReservationVector
	Maximum       ReservationVector
	QueueDeadline time.Duration
}

// DefaultResourceTiers returns the schema-3 light, standard, and heavy contract.
func DefaultResourceTiers() map[string]ResourceTierPolicy {
	return map[string]ResourceTierPolicy{
		"light": {
			Minimum:       ReservationVector{CPU: 1, MemoryBytes: policy.GiB},
			Maximum:       ReservationVector{CPU: 2, MemoryBytes: 2 * policy.GiB},
			QueueDeadline: 30 * time.Minute,
		},
		"standard": {
			Minimum:       ReservationVector{CPU: 2, MemoryBytes: 3 * policy.GiB},
			Maximum:       ReservationVector{CPU: 4, MemoryBytes: 6 * policy.GiB},
			QueueDeadline: 90 * time.Minute,
		},
		"heavy": {
			Minimum:       ReservationVector{CPU: 4, MemoryBytes: 8 * policy.GiB},
			Maximum:       ReservationVector{CPU: 8, MemoryBytes: 16 * policy.GiB},
			QueueDeadline: 4 * time.Hour,
		},
	}
}

// ShedCause is why the reservation ledger marks an owner for shedding, which the
// owner's own guard reads to stop its child. The zero value is ShedCauseNone: the
// owner is not marked. The ledger is shared state that every HIPPO version reads,
// so a cause is the integer v0.8.4 wrote for it and nothing else decodes.
type ShedCause uint8

const (
	// ShedCauseNone is the zero value: no shed.
	ShedCauseNone ShedCause = iota
	// ShedCauseStorage is a shed because the disk floor was crossed.
	ShedCauseStorage
	// ShedCausePressure is a shed under host pressure other than storage.
	ShedCausePressure
)

// Reason is the reason the owner's guard stops with when it sheds for the cause:
// storage keeps its own, and any other pressure is a shed, never the capacity
// deferral whose integer the ledger shares. A value that is no member has none.
func (cause ShedCause) Reason() policy.Reason {
	switch cause {
	case ShedCauseStorage:
		return policy.ReasonStorageBlocked
	case ShedCausePressure:
		return policy.ReasonPressureShed
	case ShedCauseNone:
		// Nothing is shed, so there is nothing to stop for.
	}

	return policy.ReasonNone
}

// LedgerCode is the integer v0.8.4 wrote for the cause in the ledger's
// sheddingExitCode: 73 for storage, and 75 for any other pressure, the integer
// the capacity deferral also carried. This switch is the only table of them.
func (cause ShedCause) LedgerCode() (int, error) {
	switch cause {
	case ShedCauseNone:
		return 0, nil
	case ShedCauseStorage:
		return ledgerCodeStorage, nil
	case ShedCausePressure:
		return ledgerCodePressure, nil
	}

	return 0, fmt.Errorf("shed cause %d %w", uint8(cause), errIsNotOneTheLedger)
}

// MarshalJSON writes the integer the ledger records for the cause, and refuses
// a value that is no member.
func (cause ShedCause) MarshalJSON() ([]byte, error) {
	code, err := cause.LedgerCode()
	if err != nil {
		return nil, err
	}

	data, err := json.Marshal(code)
	return data, errors.Join(err)
}

// UnmarshalJSON reads 0, 73, or 75 and refuses every other value, so a ledger
// that records a cause this version does not know fails closed before anything
// is admitted or mutated. It asks every possible cause for its integer, so a
// member added to the constants is read back without a second table.
func (cause *ShedCause) UnmarshalJSON(data []byte) error {
	var code int
	if err := json.Unmarshal(data, &code); err != nil {
		return fmt.Errorf("a shedding code is an integer: %w", err)
	}
	for raw := uint8(0); ; raw++ {
		if recorded, err := ShedCause(raw).LedgerCode(); err == nil && recorded == code {
			*cause = ShedCause(raw)

			return nil
		}
		if raw == math.MaxUint8 {
			break
		}
	}

	return fmt.Errorf("sheddingExitCode %d %w", code, errIsNeither73Nor75)
}

// ReservationOwner is a privacy-safe shared owner record. PID is diagnostic only;
// ownership liveness is proven by an advisory identity lock rather than PID equality.
type ReservationOwner struct {
	Token          string             `json:"token"`
	PID            int                `json:"pid"`
	Class          policy.TaskClass   `json:"class"`
	Profile        policy.ProfileName `json:"profile"`
	Requested      ReservationVector  `json:"requested"`
	Allocated      ReservationVector  `json:"allocated"`
	Sequence       uint64             `json:"sequence"`
	ConfigHash     string             `json:"configHash,omitempty"`
	ProcessGroup   int                `json:"processGroup,omitempty"`
	Shedding       bool               `json:"shedding,omitempty"`
	SheddingCause  ShedCause          `json:"sheddingExitCode,omitempty"`
	MaxOwners      int                `json:"maxActiveOwners"`
	PeakOwners     int                `json:"peakOwnerCount,omitempty"`
	IdentityDevice uint64             `json:"identityDevice,omitempty"`
	IdentityInode  uint64             `json:"identityInode,omitempty"`
}

// Waiter is one strict FIFO identity and its allocation request.
type Waiter struct {
	Token          string             `json:"token"`
	PID            int                `json:"pid"`
	Class          policy.TaskClass   `json:"class"`
	Profile        policy.ProfileName `json:"profile"`
	Requested      ReservationVector  `json:"requested"`
	Sequence       uint64             `json:"sequence"`
	ConfigHash     string             `json:"configHash,omitempty"`
	MaxOwners      int                `json:"maxActiveOwners"`
	IdentityDevice uint64             `json:"identityDevice,omitempty"`
	IdentityInode  uint64             `json:"identityInode,omitempty"`
}

// Ledger is the portable serialized state of one coordination epoch.
type Ledger struct {
	SchemaVersion int                `json:"schemaVersion"`
	Capacity      ReservationVector  `json:"capacity"`
	NextSequence  uint64             `json:"nextSequence"`
	Owners        []ReservationOwner `json:"owners"`
	Waiters       []Waiter           `json:"waiters"`
}

// ReservationTotalsSchemaVersion is the schema of the reservation totals a status reader decodes.
const ReservationTotalsSchemaVersion = 5

// ReservationTotals is the schema-stable coordination view exposed by status.
type ReservationTotals struct {
	SchemaVersion int                `json:"schemaVersion"`
	Mode          string             `json:"mode"`
	Capacity      ReservationVector  `json:"capacity"`
	Allocated     ReservationVector  `json:"allocated"`
	Waiting       ReservationVector  `json:"waiting"`
	ActiveOwners  int                `json:"activeOwners"`
	WaitingOwners int                `json:"waitingOwners"`
	Ephemeral     int                `json:"ephemeral"`
	Service       int                `json:"service"`
	Transactional int                `json:"transactional"`
	Owners        []ReservationEntry `json:"owners,omitempty"`
	Waiters       []ReservationEntry `json:"waiters,omitempty"`
	LegacyEntries int                `json:"legacyEntries,omitempty"`
	// AbandonedProcessGroups names payloads still running under a guard that died.
	AbandonedProcessGroups []int `json:"abandonedProcessGroups,omitempty"`
}

// ReservationIdentityEvidence is one observed identity path as the adapter found
// it: whether the path could be statted, and the device and inode it names.
type ReservationIdentityEvidence struct {
	Present bool
	Device  uint64
	Inode   uint64
}

// ReservationIdentityJudgement is the pure coordination-domain decision for one
// token's identity evidence: which lock the adapter may probe, if any.
type ReservationIdentityJudgement int

const (
	// ReservationIdentityAbsent means neither identity path exists, so there is
	// nothing to judge. Only a caller with no ledger expectation reaches this,
	// and it reports not alive without an error.
	ReservationIdentityAbsent ReservationIdentityJudgement = iota
	// ReservationIdentityProbe means the evidence names one lock the adapter
	// may probe: an exact ledger match, or agreeing paths with no expectation.
	ReservationIdentityProbe
	// ReservationIdentityProbeAfterDeviceChange means both identity paths name
	// the ledger's inode on one device, and only the device number differs. The
	// advisory lock decides: it is the intact pair of links, not the recorded
	// number, that proves the file was not replaced behind a live owner.
	ReservationIdentityProbeAfterDeviceChange
	// ReservationIdentityIncomplete means the evidence cannot prove liveness
	// either way, so reconciliation stays closed.
	ReservationIdentityIncomplete
)

// IncompleteReservationIdentityCause names the missing proof when identity
// evidence cannot judge liveness. It carries no token, path, device number, or
// inode.
const IncompleteReservationIdentityCause = "reservation identity link pair is incomplete"

// JudgeReservationIdentity decides whether one token's observed identity
// evidence names a single lock the adapter may probe. An exact ledger match
// probes first and is unchanged by a device change; otherwise both paths must
// name the ledger's inode on one device for the lock to decide, and a single
// drifted path is never probed.
func JudgeReservationIdentity(
	expectedDevice, expectedInode uint64,
	lock, anchor ReservationIdentityEvidence,
) ReservationIdentityJudgement {
	if expectedDevice == 0 && expectedInode == 0 {
		return judgeUnexpectedIdentity(lock, anchor)
	}
	if lock.names(expectedDevice, expectedInode) || anchor.names(expectedDevice, expectedInode) {
		return ReservationIdentityProbe
	}
	if movedTogether(lock, anchor, expectedDevice, expectedInode) {
		return ReservationIdentityProbeAfterDeviceChange
	}

	return ReservationIdentityIncomplete
}

// movedTogether reports whether both files are present with the expected inode on one shared device other than
// the expected one, as after the volume holding them changed device numbers.
func movedTogether(lock, anchor ReservationIdentityEvidence, expectedDevice, expectedInode uint64) bool {
	return lock.Present && anchor.Present &&
		lock.Inode == expectedInode && anchor.Inode == expectedInode &&
		lock.Device == anchor.Device && lock.Device != expectedDevice
}

// judgeUnexpectedIdentity judges evidence the ledger holds no expectation for: no files are absent, two files
// naming different inodes are incomplete, and anything else may be probed.
func judgeUnexpectedIdentity(lock, anchor ReservationIdentityEvidence) ReservationIdentityJudgement {
	switch {
	case !lock.Present && !anchor.Present:
		return ReservationIdentityAbsent
	case lock.Present && anchor.Present &&
		(lock.Device != anchor.Device || lock.Inode != anchor.Inode):
		return ReservationIdentityIncomplete
	default:
		return ReservationIdentityProbe
	}
}

// names reports whether the evidence is a present file with exactly this device and inode.
func (evidence ReservationIdentityEvidence) names(device, inode uint64) bool {
	return evidence.Present && evidence.Device == device && evidence.Inode == inode
}

// CeilDivide computes positive allocation rounding without overflow.
func CeilDivide(value int64, divisor int) int64 {
	quotient, remainder := value/int64(divisor), value%int64(divisor)
	if remainder != 0 {
		quotient++
	}

	return quotient
}

// PlanReservation calculates an automatic fair share and applies explicit vector overrides.
func PlanReservation(
	sample policy.Sample,
	resolution policy.Resolution,
	settings ReservationPolicy,
	explicitCPU int,
	explicitMemoryBytes int64,
) (ReservationPlan, error) {
	if explicitCPU < 0 || explicitMemoryBytes < 0 {
		return ReservationPlan{}, fmt.Errorf("%w: explicit reservations must be nonnegative", ErrReservationReplan)
	}

	capacity, err := reservationCapacity(sample, resolution, settings)
	if err != nil {
		return ReservationPlan{}, err
	}

	shares := settings.OwnerShares[resolution.ResolvedProfile]
	if shares == 0 {
		shares = resolution.Lineage.DefaultOwnerShares()
	}
	automatic := ReservationVector{
		CPU:         max(MinimumReservationCPU, int(CeilDivide(int64(capacity.CPU), shares))),
		MemoryBytes: max(MinimumReservationMemoryBytes, CeilDivide(capacity.MemoryBytes, shares)),
	}
	requested := overrideVector(automatic, explicitCPU, explicitMemoryBytes)
	if requested.CPU < MinimumReservationCPU || requested.MemoryBytes < MinimumReservationMemoryBytes {
		return ReservationPlan{}, fmt.Errorf("%w: reservations require at least one CPU and 256 MiB", ErrReservationReplan)
	}

	if requested.CPU > capacity.CPU || requested.MemoryBytes > capacity.MemoryBytes {
		return ReservationPlan{}, fmt.Errorf("%w: requested vector exceeds safe host capacity", ErrReservationReplan)
	}

	return ReservationPlan{Capacity: capacity, Requested: requested, Allocated: requested}, nil
}

// reservationCapacity is the safe host capacity a reservation plans within: the available parallelism and the
// effective memory plus counted swap less the reserve, each capped by the configured maximum.
func reservationCapacity(
	sample policy.Sample, resolution policy.Resolution, settings ReservationPolicy,
) (ReservationVector, error) {
	cpuCapacity := max(MinimumReservationCPU, sample.AvailableParallelism)
	if settings.MaxCPU > 0 {
		cpuCapacity = min(cpuCapacity, settings.MaxCPU)
	}
	memoryLimit := sample.EffectiveMemoryLimitBytes
	if memoryLimit <= 0 {
		memoryLimit = sample.PhysicalMemoryBytes
	}
	// The swap allowance, zero unless the sample counts it, joins the pool beside
	// RAM; the reserve stays computed on RAM, and maxMemoryMiB still caps the pool.
	memoryCapacity := memoryLimit + policy.CountedSwapAllowance(sample) - resolution.MemoryReserve
	if settings.MaxMemoryBytes > 0 {
		memoryCapacity = min(memoryCapacity, settings.MaxMemoryBytes)
	}
	if memoryCapacity < MinimumReservationMemoryBytes {
		return ReservationVector{}, fmt.Errorf("%w: safe memory capacity is below 256 MiB", ErrReservationReplan)
	}

	return ReservationVector{CPU: cpuCapacity, MemoryBytes: memoryCapacity}, nil
}

// overrideVector replaces each dimension of automatic that has a nonzero explicit value.
func overrideVector(automatic ReservationVector, explicitCPU int, explicitMemoryBytes int64) ReservationVector {
	requested := automatic
	if explicitCPU != 0 {
		requested.CPU = explicitCPU
	}
	if explicitMemoryBytes != 0 {
		requested.MemoryBytes = explicitMemoryBytes
	}

	return requested
}

// PlanTierReservation prepares a minimum-safe request that may burst once, at
// admission, to the largest vector still available within the selected tier.
func PlanTierReservation(
	sample policy.Sample,
	resolution policy.Resolution,
	settings ReservationPolicy,
	tier string,
	explicitCPU int,
	explicitMemoryBytes int64,
) (ReservationPlan, time.Duration, error) {
	configured, exists := settings.Tiers[tier]
	if !exists {
		return ReservationPlan{}, 0, fmt.Errorf("%w: unknown resource tier %q", ErrReservationReplan, tier)
	}
	base, err := PlanReservation(sample, resolution, settings, 0, 0)
	if err != nil {
		return ReservationPlan{}, 0, err
	}
	minimum, maximum, err := pinExplicitTier(configured, tier, explicitCPU, explicitMemoryBytes)
	if err != nil {
		return ReservationPlan{}, 0, err
	}
	maximum.CPU = min(maximum.CPU, base.Capacity.CPU)
	maximum.MemoryBytes = min(maximum.MemoryBytes, base.Capacity.MemoryBytes)
	if !tierWithinCapacity(configured.QueueDeadline, minimum, maximum, base.Capacity) {
		return ReservationPlan{}, 0, fmt.Errorf("%w: %s tier exceeds safe host capacity", ErrReservationReplan, tier)
	}

	return ReservationPlan{
		Capacity: base.Capacity, Requested: minimum, Allocated: minimum,
		Minimum: minimum, Maximum: maximum, Tier: tier,
	}, configured.QueueDeadline, nil
}

// pinExplicitTier returns the tier's bounds with each explicit dimension pinned to its value, refusing a negative
// value or one outside the tier.
func pinExplicitTier(
	configured ResourceTierPolicy, tier string, explicitCPU int, explicitMemoryBytes int64,
) (ReservationVector, ReservationVector, error) {
	minimum, maximum := configured.Minimum, configured.Maximum
	if explicitCPU < 0 || explicitMemoryBytes < 0 {
		return minimum, maximum, fmt.Errorf("%w: explicit reservations must be nonnegative", ErrReservationReplan)
	}
	if explicitCPU != 0 {
		if explicitCPU < minimum.CPU || explicitCPU > maximum.CPU {
			return minimum, maximum, fmt.Errorf("%w: explicit CPU is outside the %s tier", ErrReservationReplan, tier)
		}
		minimum.CPU, maximum.CPU = explicitCPU, explicitCPU
	}
	if explicitMemoryBytes != 0 {
		if explicitMemoryBytes < minimum.MemoryBytes || explicitMemoryBytes > maximum.MemoryBytes {
			return minimum, maximum, fmt.Errorf("%w: explicit memory is outside the %s tier", ErrReservationReplan, tier)
		}
		minimum.MemoryBytes, maximum.MemoryBytes = explicitMemoryBytes, explicitMemoryBytes
	}

	return minimum, maximum, nil
}

// tierWithinCapacity reports whether a tier has a queue deadline and bounds that are ordered, at least the
// reservation minimum, and within the safe capacity.
func tierWithinCapacity(deadline time.Duration, minimum, maximum, capacity ReservationVector) bool {
	return deadline > 0 && minimum.CPU >= MinimumReservationCPU &&
		minimum.MemoryBytes >= MinimumReservationMemoryBytes && maximum.CPU >= minimum.CPU &&
		maximum.MemoryBytes >= minimum.MemoryBytes && maximum.CPU <= capacity.CPU &&
		maximum.MemoryBytes <= capacity.MemoryBytes
}

// ValidReservationClass admits only supported coordination owner classes.
func ValidReservationClass(class policy.TaskClass) bool {
	switch class {
	case policy.TaskEphemeral, policy.TaskService, policy.TaskTransactional:
		return true
	case policy.TaskRelease:
		return false
	default:
		return false
	}
}

// ValidateReservationVector checks a persisted vector against immutable bounds.
func ValidateReservationVector(name string, vector, capacity ReservationVector) error {
	if vector.CPU < MinimumReservationCPU || vector.MemoryBytes < MinimumReservationMemoryBytes {
		return fmt.Errorf("reservation ledger %s %w", name, errIsBelowImmutableFloors)
	}
	if vector.CPU > capacity.CPU || vector.MemoryBytes > capacity.MemoryBytes {
		return fmt.Errorf("%w %s exceeds capacity", errReservationLedger, name)
	}

	return nil
}

// ValidateLedger checks every strict persisted coordination invariant.
func ValidateLedger(ledger Ledger) error {
	if err := validateLedgerHeader(ledger); err != nil {
		return err
	}

	validation := ledgerValidation{ledger: ledger, tokens: map[string]bool{}, sequences: map[uint64]bool{}}
	for index, owner := range ledger.Owners {
		if err := validation.owner(index, owner); err != nil {
			return err
		}
	}

	validation.lastWaiterSequence = validation.lastOwnerSequence
	for _, waiter := range ledger.Waiters {
		if err := validation.waiter(waiter); err != nil {
			return err
		}
	}

	return nil
}

// validateLedgerHeader checks the ledger's schema and capacity before its records.
func validateLedgerHeader(ledger Ledger) error {
	if ledger.SchemaVersion != LedgerSchemaVersion {
		if ledger.SchemaVersion > 0 {
			return ProtocolMismatch(fmt.Sprintf("unsupported reservation ledger schema %d", ledger.SchemaVersion))
		}

		return errReservationLedgerSchemaMustBe
	}
	if ledger.Capacity.CPU < 0 || ledger.Capacity.MemoryBytes < 0 {
		return errReservationLedgerCapacityMustBe
	}
	if len(ledger.Owners)+len(ledger.Waiters) > 0 &&
		(ledger.Capacity.CPU < MinimumReservationCPU || ledger.Capacity.MemoryBytes < MinimumReservationMemoryBytes) {
		return errReservationLedgerActiveCapacityIs
	}

	return nil
}

// ledgerValidation carries what ValidateLedger has seen so far: tokens and sequences already used, the running
// allocation, and the last owner and waiter sequences.
type ledgerValidation struct {
	ledger             Ledger
	tokens             map[string]bool
	sequences          map[uint64]bool
	used               ReservationVector
	lastOwnerSequence  uint64
	lastWaiterSequence uint64
}

// owner checks one owner record and, when it is valid, records its token, sequence, and allocation.
func (validation *ledgerValidation) owner(index int, owner ReservationOwner) error {
	if err := validation.ownerFields(owner); err != nil {
		return err
	}
	if !validation.freshSequence(owner.Sequence) || index > 0 && owner.Sequence <= validation.lastOwnerSequence {
		return errReservationLedgerOwnerSequenceIs
	}
	if !validShedState(owner) {
		return errReservationLedgerOwnerProcessState
	}
	if err := validation.ownerAllocation(owner); err != nil {
		return err
	}
	validation.used.CPU += owner.Allocated.CPU
	validation.used.MemoryBytes += owner.Allocated.MemoryBytes
	validation.tokens[owner.Token], validation.sequences[owner.Sequence] = true, true
	validation.lastOwnerSequence = owner.Sequence

	return nil
}

// freshSequence reports whether sequence is issued, within the ledger's next sequence, and not used before.
func (validation *ledgerValidation) freshSequence(sequence uint64) bool {
	return sequence != 0 && sequence <= validation.ledger.NextSequence && !validation.sequences[sequence]
}

// validShedState reports whether an owner's process group and shedding state agree: a shedding owner names a
// process group and a cause, and an owner that is not shedding names no cause.
func validShedState(owner ReservationOwner) bool {
	if owner.ProcessGroup < 0 {
		return false
	}
	if owner.Shedding {
		return owner.ProcessGroup != 0 && owner.SheddingCause != ShedCauseNone
	}

	return owner.SheddingCause == ShedCauseNone
}

// ownerFields checks an owner's token, process, class, profile, maximum, identity, and peak.
func (validation *ledgerValidation) ownerFields(owner ReservationOwner) error {
	switch {
	case !validation.freshToken(owner.Token):
		return errReservationLedgerOwnerTokenIs
	case owner.PID <= 0:
		return errReservationLedgerOwnerPidIs
	case !ValidReservationClass(owner.Class):
		return errReservationLedgerOwnerClassIs
	case owner.Profile == "":
		return errReservationLedgerOwnerProfileIs
	case !validOwnerCount(owner.MaxOwners, 1):
		return errReservationLedgerOwnerMaximumIs
	case !pairedIdentity(owner.IdentityDevice, owner.IdentityInode):
		return errReservationLedgerOwnerIdentityMetadata
	case !validOwnerCount(owner.PeakOwners, 0):
		return errReservationLedgerOwnerPeakIs
	default:
		return nil
	}
}

// freshToken reports whether token is well formed and not used by an earlier record.
func (validation *ledgerValidation) freshToken(token string) bool {
	return tokenPattern.MatchString(token) && !validation.tokens[token]
}

// validOwnerCount reports whether count lies between minimum and the maximum owner count.
func validOwnerCount(count, minimum int) bool {
	return count >= minimum && count <= MaximumOwners
}

// pairedIdentity reports whether the identity device and inode are both recorded or both absent.
func pairedIdentity(device, inode uint64) bool {
	return (device == 0) == (inode == 0)
}

// ownerAllocation checks an owner's request and allocation against capacity, and the running total with it.
func (validation *ledgerValidation) ownerAllocation(owner ReservationOwner) error {
	capacity := validation.ledger.Capacity
	if err := ValidateReservationVector("owner request", owner.Requested, capacity); err != nil {
		return err
	}
	if err := ValidateReservationVector("owner allocation", owner.Allocated, capacity); err != nil {
		return err
	}
	if owner.Requested != owner.Allocated {
		return errReservationLedgerOwnerAllocationDiffers
	}
	if validation.used.CPU > capacity.CPU-owner.Allocated.CPU ||
		validation.used.MemoryBytes > capacity.MemoryBytes-owner.Allocated.MemoryBytes {
		return errReservationLedgerAllocatedTotalsExceed
	}

	return nil
}

// waiter checks one waiter record and, when it is valid, records its token and sequence.
func (validation *ledgerValidation) waiter(waiter Waiter) error {
	switch {
	case !validation.freshToken(waiter.Token):
		return errReservationLedgerWaiterTokenIs
	case waiter.PID <= 0:
		return errReservationLedgerWaiterPidIs
	case !ValidReservationClass(waiter.Class):
		return errReservationLedgerWaiterClassIs
	case waiter.Profile == "":
		return errReservationLedgerWaiterProfileIs
	case !validOwnerCount(waiter.MaxOwners, 1):
		return errReservationLedgerWaiterMaximumIs
	case !pairedIdentity(waiter.IdentityDevice, waiter.IdentityInode):
		return errReservationLedgerWaiterIdentityMetadata
	case !validation.freshSequence(waiter.Sequence) || waiter.Sequence <= validation.lastWaiterSequence:
		return errReservationLedgerWaiterSequenceIs
	}
	if err := ValidateReservationVector("waiter request", waiter.Requested, validation.ledger.Capacity); err != nil {
		return err
	}
	validation.tokens[waiter.Token], validation.sequences[waiter.Sequence] = true, true
	validation.lastWaiterSequence = waiter.Sequence

	return nil
}

// CheckedAddVector adds both dimensions after checking integer bounds.
func CheckedAddVector(total *ReservationVector, addition ReservationVector) error {
	if addition.CPU < 0 || addition.MemoryBytes < 0 || total.CPU > int(^uint(0)>>1)-addition.CPU ||
		total.MemoryBytes > int64(^uint64(0)>>1)-addition.MemoryBytes {
		return errReservationVectorAggregateExceedsRepresentable
	}
	total.CPU += addition.CPU
	total.MemoryBytes += addition.MemoryBytes

	return nil
}

// SumOwners totals all live allocations with checked arithmetic.
func SumOwners(owners []ReservationOwner) (ReservationVector, error) {
	var total ReservationVector
	for _, owner := range owners {
		if err := CheckedAddVector(&total, owner.Allocated); err != nil {
			return ReservationVector{}, err
		}
	}

	return total, nil
}

// VectorFits checks both dimensions without overflowing addition.
func VectorFits(used, requested, capacity ReservationVector) bool {
	if !nonnegativeVectors(used, requested, capacity) || used.CPU > capacity.CPU ||
		used.MemoryBytes > capacity.MemoryBytes || requested.CPU > capacity.CPU ||
		requested.MemoryBytes > capacity.MemoryBytes {
		return false
	}

	return used.CPU <= capacity.CPU-requested.CPU &&
		used.MemoryBytes <= capacity.MemoryBytes-requested.MemoryBytes
}

// nonnegativeVectors reports whether no dimension of any vector is negative.
func nonnegativeVectors(vectors ...ReservationVector) bool {
	for _, vector := range vectors {
		if vector.CPU < 0 || vector.MemoryBytes < 0 {
			return false
		}
	}

	return true
}

// PlanBounds resolves the fixed or tier-bounded request.
func PlanBounds(plan ReservationPlan) (ReservationVector, ReservationVector, error) {
	minimum, maximum := plan.Minimum, plan.Maximum
	if minimum == (ReservationVector{}) {
		minimum = plan.Requested
	}
	if maximum == (ReservationVector{}) {
		maximum = plan.Requested
	}
	if minimum.CPU < MinimumReservationCPU || minimum.MemoryBytes < MinimumReservationMemoryBytes ||
		maximum.CPU < minimum.CPU || maximum.MemoryBytes < minimum.MemoryBytes ||
		maximum.CPU > plan.Capacity.CPU || maximum.MemoryBytes > plan.Capacity.MemoryBytes {
		return ReservationVector{}, ReservationVector{}, ErrReservationReplan
	}

	return minimum, maximum, nil
}

// LargestAvailableAllocation chooses the greatest vector fitting the available pool.
func LargestAvailableAllocation(used, minimum, maximum, capacity ReservationVector) (ReservationVector, bool) {
	if !VectorFits(used, minimum, capacity) {
		return ReservationVector{}, false
	}
	available := ReservationVector{
		CPU:         capacity.CPU - used.CPU,
		MemoryBytes: capacity.MemoryBytes - used.MemoryBytes,
	}

	return ReservationVector{
		CPU:         min(maximum.CPU, available.CPU),
		MemoryBytes: min(maximum.MemoryBytes, available.MemoryBytes),
	}, true
}

// NormalizedOwnerLimit clamps an unspecified or oversized owner limit.
func NormalizedOwnerLimit(limit int) int {
	if limit <= 0 || limit > MaximumOwners {
		return MaximumOwners
	}

	return limit
}

// SharedOwnerLimit selects the conservative live owner and waiter minimum.
func SharedOwnerLimit(ledger Ledger, requested int) int {
	limit := NormalizedOwnerLimit(requested)
	for _, owner := range ledger.Owners {
		limit = min(limit, owner.MaxOwners)
	}
	for _, waiter := range ledger.Waiters {
		limit = min(limit, waiter.MaxOwners)
	}

	return limit
}

// UpdateCapacity changes the pool only when current owners still fit.
func UpdateCapacity(ledger *Ledger, capacity ReservationVector) bool {
	if ledger.Capacity.CPU == 0 || len(ledger.Owners) == 0 && len(ledger.Waiters) == 0 {
		ledger.Capacity = capacity

		return true
	}
	next := ReservationVector{
		CPU:         min(ledger.Capacity.CPU, capacity.CPU),
		MemoryBytes: min(ledger.Capacity.MemoryBytes, capacity.MemoryBytes),
	}
	used, err := SumOwners(ledger.Owners)
	if err != nil {
		return false
	}
	if used.CPU > next.CPU || used.MemoryBytes > next.MemoryBytes {
		return false
	}
	for _, waiter := range ledger.Waiters {
		if waiter.Requested.CPU > next.CPU || waiter.Requested.MemoryBytes > next.MemoryBytes {
			return false
		}
	}
	ledger.Capacity = next

	return true
}

// FitsLedgerCapacity reports whether one request fits the ledger's current pool by
// itself. Live owners can keep that pool smaller than a new client's own pool, so a
// request can be valid for its client and still never fit the shared ledger.
func FitsLedgerCapacity(ledger Ledger, request ReservationVector) bool {
	return VectorFits(ReservationVector{}, request, ledger.Capacity)
}

// ReservationMetadata is privacy-safe context supplied before queue registration.
type ReservationMetadata struct {
	Source string
	Tags   map[string]string
	Tier   string
}

// ReservationEntry is one privacy-safe live queue or owner row.
type ReservationEntry struct {
	RunID        string             `json:"runId"`
	State        string             `json:"state"`
	Position     int                `json:"position,omitempty"`
	Class        policy.TaskClass   `json:"class"`
	Profile      policy.ProfileName `json:"profile"`
	Source       string             `json:"source,omitempty"`
	Tags         map[string]string  `json:"tags,omitempty"`
	Tier         string             `json:"tier,omitempty"`
	Requested    ReservationVector  `json:"requested"`
	Allocated    ReservationVector  `json:"allocated,omitzero"`
	Minimum      ReservationVector  `json:"minimum,omitzero"`
	Maximum      ReservationVector  `json:"maximum,omitzero"`
	RegisteredAt string             `json:"registeredAt,omitempty"`
	Deadline     string             `json:"deadline,omitempty"`
	Legacy       bool               `json:"legacy,omitempty"`
}

// LeaseMetadata contains only the portable allocation and queue duration of an owner.
type LeaseMetadata struct {
	Requested, Allocation ReservationVector
	WaitDuration          time.Duration
}
