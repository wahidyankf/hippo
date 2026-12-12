package policy

import (
	"fmt"
	"math"
	"slices"
)

// Thresholds derived from the host's memory: a percentage of it, clamped between a floor and a ceiling.
const (
	balancedOwnerShares    = 4
	constrainedOwnerShares = 2

	warningAdmissionMemoryPercent = 25
	warningAdmissionMemoryFloor   = 4 * GiB
	warningAdmissionMemoryCeiling = 8 * GiB
	// criticalMemoryFloor and criticalMemoryReserveDivisor make the critical threshold at least 64 MiB and at least
	// half the memory reserve.
	criticalMemoryFloor          = 64 * MiB
	criticalMemoryReserveDivisor = 2

	swapOutWarningPercent  = .4
	swapOutWarningFloor    = 64 * MiB
	swapOutWarningCeiling  = 128 * MiB
	swapOutCriticalPercent = 1.6
	swapOutCriticalFloor   = 256 * MiB
	swapOutCriticalCeiling = 512 * MiB

	compressorWarningPayloadPercent  = 37.5
	compressorWarningGrowthPercent   = 3.125
	compressorCriticalPayloadPercent = 50
	compressorCriticalGrowthPercent  = 6.25
)

const (
	// HardDiskFloorBytes is the immutable cleanup boundary.
	HardDiskFloorBytes = 256 * MiB
	swapUnavailable    = "unavailable"
)

// ProfileName names one resource profile: a built-in one, or a configured one
// that extends another. The set is open, since configuration adds names, so it
// is a defined string; what a profile may do is decided by its Lineage, never
// by comparing its name. Its JSON is the plain string.
type ProfileName string

const (
	profileBalanced    ProfileName = "balanced"
	profileConstrained ProfileName = "constrained"
	profileMinimal     ProfileName = "minimal"
)

// Lineage is the built-in profile a profile derives from, which decides every
// rule that once keyed on a profile's name: whether it may use degraded
// admission, whether the last-resort floor applies, and how many owners share
// capacity when nothing configures it. A built-in profile carries its own
// lineage, and a configured profile inherits its parent's through any depth of
// extends; no configuration key can set one. The zero value, LineageUnset, is
// the lineage of nothing, and Resolve refuses a profile that carries it.
type Lineage uint8

const (
	// LineageUnset is the zero value: no lineage.
	LineageUnset Lineage = iota
	// LineageBalanced is the lineage of the built-in balanced profile.
	LineageBalanced
	// LineageConstrained is the lineage of the built-in constrained profile.
	LineageConstrained
	// LineageMinimal is the lineage of the built-in minimal profile.
	LineageMinimal
)

// DegradedAdmission reports whether ephemeral work of the lineage may start at
// concurrency one under a stable macOS warning, and is spared while that
// warning stays stable. Only the balanced lineage may.
func (lineage Lineage) DegradedAdmission() bool {
	switch lineage {
	case LineageBalanced:
		return true
	case LineageConstrained, LineageMinimal, LineageUnset:
		return false
	}

	return false
}

// LastResortFloor reports whether a profile of the lineage that ends its
// fallback chain, with no fallback behind it, is still admitted when it does not
// fit, at relaxed memory and disk thresholds, unless the work is strict. A
// profile that names a fallback falls back to it instead. Only the minimal
// lineage has the floor.
func (lineage Lineage) LastResortFloor() bool {
	switch lineage {
	case LineageMinimal:
		return true
	case LineageBalanced, LineageConstrained, LineageUnset:
		return false
	}

	return false
}

// DefaultOwnerShares is how many owners share the host's capacity for one
// automatic reservation of a profile of the lineage when no configuration says.
func (lineage Lineage) DefaultOwnerShares() int {
	switch lineage {
	case LineageBalanced:
		return balancedOwnerShares
	case LineageConstrained:
		return constrainedOwnerShares
	case LineageMinimal:
		return 1
	case LineageUnset:
		// No lineage, no rule: the share v0.8.4 gave a profile it had no name for.
	}

	return 1
}

// TaskClass identifies the guarded workload category used for admission.
type TaskClass string

const (
	// TaskEphemeral identifies restartable bounded development work.
	TaskEphemeral TaskClass = "ephemeral"
	// TaskService identifies long-lived development services.
	TaskService TaskClass = "service"
	// TaskTransactional identifies non-restartable development work.
	TaskTransactional TaskClass = "transactional"
	// TaskRelease identifies strict release work.
	TaskRelease TaskClass = "release"
)

// TaskClasses returns every task class, in the order the history filter lists
// them. It is the one list the accepted text derives from: decoding and the
// history filter both read it, so a class added to the constants above is added
// here once. The reservation ledger's check does not read it: it names each
// member in a switch the exhaustive linter holds complete, so a new class is
// decided there instead of admitted for being listed here.
func TaskClasses() []TaskClass {
	return []TaskClass{TaskEphemeral, TaskService, TaskTransactional, TaskRelease}
}

// ParseTaskClass reads the text of one task class, and refuses any text that is
// no member of TaskClasses, the empty one included, naming it. It is the one
// place text becomes a class: the strict decoder and the tolerant reader both
// ask it, so they cannot disagree about what a member is.
func ParseTaskClass(text string) (TaskClass, error) {
	class := TaskClass(text)
	if !slices.Contains(TaskClasses(), class) {
		return "", fmt.Errorf("%w %q", errUnknownTaskClass, text)
	}

	return class, nil
}

// UnmarshalText decodes strictly: only a member of TaskClasses is accepted, and
// any other text is refused. It is for input that decides something, such as a
// reservation ledger, never for evidence a run recorded, which may carry a class
// this version has no member for; that is read as RecordedTaskClass.
func (class *TaskClass) UnmarshalText(text []byte) error {
	parsed, err := ParseTaskClass(string(text))
	if err != nil {
		return err
	}
	*class = parsed

	return nil
}

// RecordedTaskClass is a task class as evidence recorded it: the member this
// version knows it as, if any, and the text that was recorded. A class this
// version has no member for reads with no member and its text kept, so a reader
// lists what a newer or older version wrote instead of failing or guessing, and
// a decision that needs a member can tell that it has none.
type RecordedTaskClass struct {
	class TaskClass
	text  string
}

// RecordedClass returns the recording of class: its text, and the member it
// names when it is one. A value that is no member is kept as the text it is.
func RecordedClass(class TaskClass) RecordedTaskClass {
	member, err := ParseTaskClass(string(class))
	if err != nil {
		return RecordedTaskClass{class: "", text: string(class)}
	}

	return RecordedTaskClass{class: member, text: string(class)}
}

// TaskClass is the member the recorded text names. It reports false for text
// this version has no member for, and for nothing recorded.
func (recorded RecordedTaskClass) TaskClass() (TaskClass, bool) {
	return recorded.class, recorded.class != ""
}

// String is the text that was recorded.
func (recorded RecordedTaskClass) String() string {
	return recorded.text
}

// IsZero reports that nothing was recorded, so an omitzero tag leaves the field
// out as omitempty left out an empty string.
func (recorded RecordedTaskClass) IsZero() bool {
	return recorded.text == ""
}

// MarshalText writes back the text that was recorded.
func (recorded RecordedTaskClass) MarshalText() ([]byte, error) {
	return []byte(recorded.text), nil
}

// UnmarshalText never fails: a class this version has a member for reads as that
// member, any other text, the empty one included, reads with no member, and
// either keeps the text.
func (recorded *RecordedTaskClass) UnmarshalText(text []byte) error {
	*recorded = RecordedClass(TaskClass(text))

	return nil
}

// Decision is the action selected by profile resolution.
type Decision string

const (
	// DecisionRun admits work using the resolved profile.
	DecisionRun Decision = "run"
	// DecisionWait defers work until transient pressure clears.
	DecisionWait Decision = "wait"
	// DecisionCleanup requires storage cleanup before retrying.
	DecisionCleanup Decision = "cleanup"
	// DecisionReplan requires a different requested capacity envelope.
	DecisionReplan Decision = "replan"
)

// Profile defines one adaptive admission envelope.
type Profile struct {
	Name                        ProfileName `json:"name"`
	Fallback                    ProfileName `json:"fallback,omitempty"`
	Strict                      bool        `json:"strict"`
	MemoryReservePercent        float64     `json:"memoryReservePercent"`
	MemoryReserveMinBytes       int64       `json:"memoryReserveMinBytes"`
	MemoryReserveMaxBytes       int64       `json:"memoryReserveMaxBytes"`
	NoSwapMemoryReservePercent  float64     `json:"noSwapMemoryReservePercent"`
	NoSwapMemoryReserveMinBytes int64       `json:"noSwapMemoryReserveMinBytes"`
	NoSwapMemoryReserveMaxBytes int64       `json:"noSwapMemoryReserveMaxBytes"`
	DiskReservePercent          float64     `json:"diskReservePercent"`
	DiskReserveMinBytes         int64       `json:"diskReserveMinBytes"`
	DiskReserveMaxBytes         int64       `json:"diskReserveMaxBytes"`
	MaxConcurrency              int         `json:"maxConcurrency"`
	MaxCPUUtilizationPercent    float64     `json:"maxCpuUtilizationPercent"`
	// Lineage is the built-in profile this one derives from, which decides its
	// degraded admission, its floor, and its default owner shares. Only a
	// built-in profile sets it; a configured profile inherits it through
	// extends and can never set it, since it has no configuration key.
	Lineage Lineage `json:"-"`
}

// Catalog owns the named profile graph.
type Catalog struct {
	DefaultProfile ProfileName
	Profiles       map[ProfileName]Profile
}

// Resolution is the selected profile and its concrete host thresholds.
type Resolution struct {
	RequestedProfile ProfileName   `json:"requestedProfile"`
	ResolvedProfile  ProfileName   `json:"resolvedProfile"`
	FallbackChain    []ProfileName `json:"fallbackChain"`
	Strict           bool          `json:"strict"`
	Concurrency      int           `json:"concurrency"`
	MemoryReserve    int64         `json:"memoryReserveBytes"`
	DiskReserve      int64         `json:"diskReserveBytes"`
	Decision         Decision      `json:"decision"`
	// Reason is why the resolution stops work, and ReasonNone when it does not.
	// Status JSON publishes it as exitCode, the integer v0.8.4 published for it.
	Reason    Reason `json:"exitCode"`
	Retryable bool   `json:"retryable"`
	// DegradedAdmission is the lineage's answer to whether the resolved profile
	// may use degraded admission under a stable macOS warning, as status
	// publishes it. Nothing decides from it: the guard asks Lineage.
	DegradedAdmission bool `json:"degradedAdmission"`
	// Lineage is the resolved profile's lineage, so the rules that key on it
	// need not look the profile up again.
	Lineage Lineage `json:"-"`
	Policy  Policy  `json:"-"`
}

// BuiltinCatalog returns deterministic capacity-relative defaults.
func BuiltinCatalog() Catalog {
	return Catalog{DefaultProfile: profileBalanced, Profiles: map[ProfileName]Profile{
		profileBalanced: {
			Name:                        profileBalanced,
			Fallback:                    profileConstrained,
			MemoryReservePercent:        15,
			MemoryReserveMinBytes:       GiB,
			MemoryReserveMaxBytes:       4 * GiB,
			NoSwapMemoryReservePercent:  20,
			NoSwapMemoryReserveMinBytes: GiB,
			NoSwapMemoryReserveMaxBytes: 4 * GiB,
			DiskReservePercent:          10,
			DiskReserveMinBytes:         2 * GiB,
			DiskReserveMaxBytes:         20 * GiB,
			MaxCPUUtilizationPercent:    85,
			Lineage:                     LineageBalanced,
		},
		profileConstrained: {
			Name:                        profileConstrained,
			Fallback:                    profileMinimal,
			MemoryReservePercent:        10,
			MemoryReserveMinBytes:       512 * MiB,
			MemoryReserveMaxBytes:       2 * GiB,
			NoSwapMemoryReservePercent:  15,
			NoSwapMemoryReserveMinBytes: 512 * MiB,
			NoSwapMemoryReserveMaxBytes: 2 * GiB,
			DiskReservePercent:          5,
			DiskReserveMinBytes:         GiB,
			DiskReserveMaxBytes:         8 * GiB,
			MaxConcurrency:              2,
			MaxCPUUtilizationPercent:    92,
			Lineage:                     LineageConstrained,
		},
		profileMinimal: {
			Name:                        profileMinimal,
			MemoryReservePercent:        5,
			MemoryReserveMinBytes:       128 * MiB,
			MemoryReserveMaxBytes:       512 * MiB,
			NoSwapMemoryReservePercent:  10,
			NoSwapMemoryReserveMinBytes: 256 * MiB,
			NoSwapMemoryReserveMaxBytes: 768 * MiB,
			DiskReservePercent:          2,
			DiskReserveMinBytes:         HardDiskFloorBytes,
			DiskReserveMaxBytes:         GiB,
			MaxConcurrency:              1,
			MaxCPUUtilizationPercent:    98,
			Lineage:                     LineageMinimal,
		},
	}}
}

func clampPercent(capacity int64, percentage float64, minimum, maximum int64) int64 {
	value := int64(math.Ceil(float64(capacity) * percentage / percentScale))
	return min(maximum, max(minimum, value))
}

func sampleMemoryLimit(sample Sample) int64 {
	if sample.EffectiveMemoryLimitBytes > 0 {
		return sample.EffectiveMemoryLimitBytes
	}

	return sample.PhysicalMemoryBytes
}

func profilePolicy(profile Profile, sample Sample) (Policy, int64, int64, int) {
	memoryCapacity := sampleMemoryLimit(sample)
	memoryReserve := clampPercent(memoryCapacity, profile.MemoryReservePercent, profile.MemoryReserveMinBytes, profile.MemoryReserveMaxBytes)
	if sample.SwapState == swapUnavailable {
		memoryReserve = clampPercent(
			memoryCapacity,
			profile.NoSwapMemoryReservePercent,
			profile.NoSwapMemoryReserveMinBytes,
			profile.NoSwapMemoryReserveMaxBytes,
		)
	}

	diskCapacity := int64(0)
	if sample.DiskTotalBytes != nil {
		diskCapacity = *sample.DiskTotalBytes
	} else if sample.DiskFreeBytes != nil {
		diskCapacity = *sample.DiskFreeBytes
	}

	diskReserve := clampPercent(diskCapacity, profile.DiskReservePercent, profile.DiskReserveMinBytes, profile.DiskReserveMaxBytes)
	concurrency := max(1, sample.AvailableParallelism)
	if profile.MaxConcurrency > 0 {
		concurrency = min(concurrency, profile.MaxConcurrency)
	}

	policy := DefaultPolicy()
	policy.AdmissionMemoryBytes = memoryReserve
	policy.WarningAdmissionMemoryBytes = clampPercent(
		memoryCapacity, warningAdmissionMemoryPercent, warningAdmissionMemoryFloor, warningAdmissionMemoryCeiling,
	)
	policy.CriticalMemoryBytes = max(criticalMemoryFloor, memoryReserve/criticalMemoryReserveDivisor)

	policy.DiskWarningBytes = diskReserve
	policy.DiskCriticalBytes = HardDiskFloorBytes

	policy.MaxCPUUtilizationPercent = profile.MaxCPUUtilizationPercent

	policy.SwapOutWarningBytes = clampPercent(memoryCapacity, swapOutWarningPercent, swapOutWarningFloor, swapOutWarningCeiling)
	policy.SwapOutCriticalBytes = clampPercent(memoryCapacity, swapOutCriticalPercent, swapOutCriticalFloor, swapOutCriticalCeiling)

	policy.CompressorWarningPayloadBytes = clampPercent(memoryCapacity, compressorWarningPayloadPercent, 0, math.MaxInt64)
	policy.CompressorWarningGrowthBytes = clampPercent(memoryCapacity, compressorWarningGrowthPercent, 0, math.MaxInt64)
	policy.CompressorCriticalPayloadBytes = clampPercent(memoryCapacity, compressorCriticalPayloadPercent, 0, math.MaxInt64)
	policy.CompressorCriticalGrowthBytes = clampPercent(memoryCapacity, compressorCriticalGrowthPercent, 0, math.MaxInt64)

	return policy, memoryReserve, diskReserve, concurrency
}

func profileFits(sample Sample, policy Policy) bool {
	available := availableMemory(sample)
	cpuFits := sample.CPUUtilizationPercent == nil || CPUAdmissionReady(sample, policy)

	return available != nil &&
		*available >= policy.AdmissionMemoryBytes &&
		sample.DiskFreeBytes != nil &&
		*sample.DiskFreeBytes >= policy.DiskWarningBytes &&
		cpuFits
}

// Resolve chooses a concrete profile for one sample and task class.
func (catalog Catalog) Resolve(requested ProfileName, taskClass TaskClass, sample Sample) (Resolution, error) {
	if requested == "" {
		requested = catalog.DefaultProfile
	}
	if requested == "" {
		requested = profileBalanced
	}

	strictClass := taskClass == TaskTransactional || taskClass == TaskRelease
	seen := make(map[ProfileName]bool)
	chain := []ProfileName{}
	current := requested

	for current != "" {
		profile, err := catalog.chainProfile(current, seen)
		if err != nil {
			return Resolution{}, err
		}

		chain = append(chain, current)
		resolution := profileResolution(profile, requested, current, chain, strictClass, sample)
		if settled, decided := settleResolution(resolution, profile, sample); decided {
			return settled, nil
		}

		current = profile.Fallback
	}

	return Resolution{}, errResourceProfileHasNoUsable
}

// chainProfile looks up the next profile of a fallback chain, refusing a cycle, an unknown profile, and one with no
// lineage.
func (catalog Catalog) chainProfile(current ProfileName, seen map[ProfileName]bool) (Profile, error) {
	if seen[current] {
		return Profile{}, fmt.Errorf("%w %q", errProfileFallbackCycleAt, current)
	}

	seen[current] = true
	profile, exists := catalog.Profiles[current]
	if !exists {
		return Profile{}, fmt.Errorf("%w %q", errUnknownResourceProfile, current)
	}

	if profile.Lineage == LineageUnset {
		return Profile{}, fmt.Errorf("%w %q has no lineage", errResourceProfile, current)
	}

	return profile, nil
}

// profileResolution is the run resolution one profile of the chain gives for the sample.
func profileResolution(
	profile Profile, requested, current ProfileName, chain []ProfileName, strictClass bool, sample Sample,
) Resolution {
	policy, memoryReserve, diskReserve, concurrency := profilePolicy(profile, sample)

	return Resolution{
		RequestedProfile:  requested,
		ResolvedProfile:   current,
		FallbackChain:     append([]ProfileName(nil), chain...),
		Strict:            strictClass || profile.Strict,
		Concurrency:       concurrency,
		MemoryReserve:     memoryReserve,
		DiskReserve:       diskReserve,
		Decision:          DecisionRun,
		DegradedAdmission: profile.Lineage.DegradedAdmission(),
		Lineage:           profile.Lineage,
		Policy:            policy,
	}
}

// settleResolution decides whether the chain ends at this profile: below the hard disk floor is cleanup, a fit
// or a non-strict last resort runs, and a strict misfit replans. Otherwise the chain falls back.
func settleResolution(resolution Resolution, profile Profile, sample Sample) (Resolution, bool) {
	if sample.DiskFreeBytes == nil || *sample.DiskFreeBytes < HardDiskFloorBytes {
		resolution.Decision, resolution.Reason = DecisionCleanup, ReasonStorageBlocked

		return resolution, true
	}

	fits := profileFits(sample, resolution.Policy)
	if fits || profile.Lineage.LastResortFloor() && profile.Fallback == "" && !resolution.Strict {
		if !fits {
			resolution.Policy.AdmissionMemoryBytes = resolution.Policy.CriticalMemoryBytes
			resolution.Policy.DiskWarningBytes = HardDiskFloorBytes
		}

		return resolution, true
	}

	if resolution.Strict {
		resolution.Decision, resolution.Reason = DecisionReplan, ReasonReplanRequired

		return resolution, true
	}

	return resolution, false
}
