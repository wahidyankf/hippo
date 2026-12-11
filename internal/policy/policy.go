package policy

import (
	"context"
	"math"
	"slices"
	"sort"
	"time"
)

const (
	// percentScale converts a fraction to a percentage.
	percentScale = 100
	// The memory pressure levels the kernel reports: 2 is a warning and 4 is critical.
	memoryPressureWarning  = 2
	memoryPressureCritical = 4
	// releaseSwapCeiling caps the available memory below which swap-outs reject a release.
	releaseSwapCeiling = 4 * GiB
	// releaseSwapNumerator and releaseSwapDenominator are the 2/5 (40%) of physical memory that can lower that cap.
	releaseSwapNumerator   = 2
	releaseSwapDenominator = 5
	// releaseReservedCPUUnits are kept free when the release check sets its CPU ceiling.
	releaseReservedCPUUnits = 2
	// routedJourneySchemaVersion is the first release summary schema that records the routed journey.
	routedJourneySchemaVersion = 4
)

const (
	// GiB is one binary gibibyte.
	GiB = int64(1024 * 1024 * 1024)
	// MiB is one binary mebibyte.
	MiB                  = int64(1024 * 1024)
	swapUnavailableState = "unavailable"
	platformDarwin       = "darwin"
	// ReleaseRoutedLatencyP95BudgetMs is the hard routed-user-surface p95 ceiling during release overlap.
	ReleaseRoutedLatencyP95BudgetMs = 500.0
	// ReleaseRoutedLatencyMaxBudgetMs is the hard single routed-user-surface sample ceiling during release overlap.
	ReleaseRoutedLatencyMaxBudgetMs = 2_000.0
	// ReleaseSwapOutMinimumPages is the swapped-out page count a release window must reach before its swap-outs count as
	// pressure: 1024 pages, which is 4 MiB at 4 KiB pages. Fewer swap-outs are incidental, a few pages the kernel evicted
	// while the release ran, not sustained eviction.
	ReleaseSwapOutMinimumPages = 1024
)

// State is a resource-pressure classification emitted in evidence JSON.
type State string

// StateNormal indicates safe resource headroom.
const StateNormal State = "normal"

// StateWarning indicates pressure that may recover within a grace period.
const StateWarning State = "warning"

// StateCritical indicates pressure that requires immediate refusal or shedding.
const StateCritical State = "critical"

// Sample is one timestamped host resource observation.
type Sample struct {
	SchemaVersion                       int      `json:"schemaVersion"`
	MeasuredAt                          string   `json:"measuredAt"`
	Platform                            string   `json:"platform,omitempty"`
	Capabilities                        []string `json:"capabilities,omitempty"`
	EffectiveMemoryLimitBytes           int64    `json:"effectiveMemoryLimitBytes,omitempty"`
	AvailableMemoryBytes                *int64   `json:"availableMemoryBytes,omitempty"`
	AvailableNonCompressedEstimateBytes *int64   `json:"availableNonCompressedEstimateBytes"`
	MemoryPressureLevel                 *int     `json:"memoryPressureLevel"`
	CompressorAvailable                 *bool    `json:"compressorAvailable"`
	CompressorPayloadBytes              *int64   `json:"compressorPayloadBytes"`
	PhysicalMemoryBytes                 int64    `json:"physicalMemoryBytes"`
	AvailableParallelism                int      `json:"availableParallelism"`
	CPUUtilizationPercent               *float64 `json:"cpuUtilizationPercent"`
	DiskFreeBytes                       *int64   `json:"diskFreeBytes"`
	DiskTotalBytes                      *int64   `json:"diskTotalBytes,omitempty"`
	PageSizeBytes                       *int64   `json:"pageSizeBytes"`
	CompressorStoredPages               *int64   `json:"compressorStoredPages"`
	CompressorOccupiedPages             *int64   `json:"compressorOccupiedPages"`
	SwapIns                             *int64   `json:"swapIns"`
	SwapOuts                            *int64   `json:"swapOuts"`
	SwapTotalBytes                      *int64   `json:"swapTotalBytes"`
	SwapUsedBytes                       *int64   `json:"swapUsedBytes"`
	SwapFreeBytes                       *int64   `json:"swapFreeBytes"`
	SwapAllowanceBytes                  *int64   `json:"swapAllowanceBytes,omitempty"`
	SwapState                           string   `json:"swapState,omitempty"`
	MemoryPSISomeAvg10                  *float64 `json:"memoryPsiSomeAvg10,omitempty"`
	MemoryPSIFullAvg10                  *float64 `json:"memoryPsiFullAvg10,omitempty"`
	OOMEvents                           *int64   `json:"oomEvents,omitempty"`
	OOMKillEvents                       *int64   `json:"oomKillEvents,omitempty"`
}

// CPUState contains cumulative CPU counters used to calculate utilization.
type CPUState []uint64

// Reading combines one sample with the counters needed by the next collection.
type Reading struct {
	CPUState CPUState
	Sample   Sample
}

// Collector produces host readings for admission and monitoring.
type Collector interface {
	Collect(ctx context.Context, previous CPUState, diskPath string) (Reading, error)
}

// Policy defines thresholds, timing, and resource reservations.
type Policy struct {
	AdmissionMemoryBytes        int64
	WarningAdmissionMemoryBytes int64
	CriticalMemoryBytes         int64
	// WarningMemoryPercent is the optional RAM-proportional warning threshold,
	// in percent of the effective memory limit with physical memory standing in
	// for an unset limit. Zero or negative keeps the legacy fixed admission
	// thresholds, so a policy that never names it behaves as before.
	WarningMemoryPercent float64
	// CriticalMemoryPercent is the optional RAM-proportional critical threshold,
	// shaped like the warning one. Zero or negative keeps the legacy fixed
	// critical threshold.
	CriticalMemoryPercent float64
	// WarningMemoryFloorBytes floors the proportional warning threshold.
	// CriticalMemoryFloorBytes floors the proportional critical threshold.
	// Either is read only while its percent is positive.
	WarningMemoryFloorBytes  int64
	CriticalMemoryFloorBytes int64
	// SwapUsedMaxMultiple is the optional per-machine swap gate: while readable
	// swap in use fits within this multiple of physical memory, the byte-based
	// swap reasons are waived. Zero or negative keeps the legacy swap rules.
	SwapUsedMaxMultiple float64
	// SwapUsedWarningMiB is the optional swap-in-use level, in MiB, above which
	// the host is a warning. Zero means the setting was absent.
	SwapUsedWarningMiB             int64
	DiskWarningBytes               int64
	DiskCriticalBytes              int64
	TrendWindow                    time.Duration
	SwapOutWarningBytes            int64
	SwapOutCriticalBytes           int64
	CompressorWarningPayloadBytes  int64
	CompressorWarningGrowthBytes   int64
	CompressorCriticalPayloadBytes int64
	CompressorCriticalGrowthBytes  int64
	ReservedCPUUnits               int
	MaxCPUUtilizationPercent       float64
	ConsecutiveCPUSamples          int
	AdmissionWindow                time.Duration
	EphemeralWarningGrace          time.Duration
	ServiceWarningGrace            time.Duration
	TerminationGrace               time.Duration
	LeaseWait                      time.Duration
	SampleInterval                 time.Duration
}

// DefaultPolicy returns an independent guarded-development policy value.
func DefaultPolicy() Policy {
	return Policy{
		AdmissionMemoryBytes:        9 * GiB,
		WarningAdmissionMemoryBytes: 8 * GiB,
		CriticalMemoryBytes:         4 * GiB,

		DiskWarningBytes:  30 * GiB,
		DiskCriticalBytes: 20 * GiB,

		TrendWindow:          15 * time.Second,
		SwapOutWarningBytes:  128 * MiB,
		SwapOutCriticalBytes: 512 * MiB,

		CompressorWarningPayloadBytes:  12 * GiB,
		CompressorWarningGrowthBytes:   1 * GiB,
		CompressorCriticalPayloadBytes: 16 * GiB,
		CompressorCriticalGrowthBytes:  2 * GiB,

		ReservedCPUUnits:         2,
		MaxCPUUtilizationPercent: 85,
		ConsecutiveCPUSamples:    3,

		AdmissionWindow:       16 * time.Second,
		EphemeralWarningGrace: 10 * time.Second,
		ServiceWarningGrace:   30 * time.Second,
		TerminationGrace:      10 * time.Second,

		LeaseWait:      5 * time.Minute,
		SampleInterval: time.Second,
	}
}

// MemoryPolicy is the optional RAM-proportional admission override a
// coordination file may carry. Every field is zero when the file names no
// block, which keeps the legacy fixed thresholds.
type MemoryPolicy struct {
	WarningPercent     float64
	CriticalPercent    float64
	WarningFloorBytes  int64
	CriticalFloorBytes int64
}

// ApplyCoordinationThresholds returns base with the coordination admission
// knobs applied: the RAM-proportional memory thresholds, the per-machine swap
// gate, and the swap-in-use warning level. Zero values leave the legacy behaviour
// in force, so a coordination without either knob resolves the policy it always did.
func ApplyCoordinationThresholds(base Policy, memory MemoryPolicy, swapUsedMaxMultiple float64, swapUsedWarningMiB int64) Policy {
	base.WarningMemoryPercent = memory.WarningPercent
	base.CriticalMemoryPercent = memory.CriticalPercent
	base.WarningMemoryFloorBytes = memory.WarningFloorBytes
	base.CriticalMemoryFloorBytes = memory.CriticalFloorBytes
	base.SwapUsedMaxMultiple = swapUsedMaxMultiple
	base.SwapUsedWarningMiB = swapUsedWarningMiB

	return base
}

// proportionalThreshold is percent of a memory limit in whole bytes, rounding
// up, saturating where the rounded value would overflow. It is zero without a
// positive limit and percent.
func proportionalThreshold(limit int64, percent float64) int64 {
	if limit <= 0 || percent <= 0 {
		return 0
	}
	scaled := float64(limit) * percent / percentScale
	if scaled >= float64(math.MaxInt64) {
		return math.MaxInt64
	}

	return int64(math.Ceil(scaled))
}

// memoryThresholds resolves the available-memory floors a sample is decided
// against: the RAM-proportional thresholds where the policy names a percent,
// the legacy fixed thresholds otherwise. The caller names the legacy warning
// floor it already reads, since the normal boundary and the stable-warning
// degraded boundary keep their own.
func memoryThresholds(sample Sample, policy Policy, legacyWarning int64) (int64, int64) {
	warning, critical := legacyWarning, policy.CriticalMemoryBytes
	if policy.WarningMemoryPercent > 0 {
		warning = max(
			proportionalThreshold(sampleMemoryLimit(sample), policy.WarningMemoryPercent),
			policy.WarningMemoryFloorBytes,
		)
	}
	if policy.CriticalMemoryPercent > 0 {
		critical = max(
			proportionalThreshold(sampleMemoryLimit(sample), policy.CriticalMemoryPercent),
			policy.CriticalMemoryFloorBytes,
		)
	}

	return warning, critical
}

// Assessment classifies current and trend-based resource evidence.
type Assessment struct {
	CompressorGrowthWindowBytes float64 `json:"compressorGrowthWindowBytes"`
	SwapOutWindowBytes          float64 `json:"swapOutWindowBytes"`
	Reason                      string  `json:"reason"`
	State                       State   `json:"state"`
	StorageBlocked              bool    `json:"storageBlocked"`
	SwapState                   string  `json:"swapState,omitempty"`
	// SwapHeadroomBytes and CountedAvailableMemoryBytes are present only while
	// swap counting is on. Advisories never change State.
	SwapHeadroomBytes           *int64   `json:"swapHeadroomBytes,omitempty"`
	CountedAvailableMemoryBytes *int64   `json:"countedAvailableMemoryBytes,omitempty"`
	Advisories                  []string `json:"advisories,omitempty"`
}

func ptrFinite[T ~int | ~int64](value *T) bool {
	return value != nil
}

// EssentialReadingsValid reports whether required admission evidence is usable.
func EssentialReadingsValid(sample Sample) bool {
	_, timeError := time.Parse(time.RFC3339Nano, sample.MeasuredAt)
	return ptrFinite(availableMemory(sample)) && timeError == nil && sample.DiskFreeBytes != nil && sample.AvailableParallelism > 0
}

// availableMemory is the memory every threshold reads: the raw reading plus the
// swap headroom a counting sample adds. Without counting it is the raw reading.
func availableMemory(sample Sample) *int64 {
	available := rawAvailableMemory(sample)
	headroom := SwapHeadroomBytes(sample)
	if available == nil || headroom == nil {
		return available
	}
	counted := saturatingAdd(*available, *headroom)

	return &counted
}

// psiCriticalBand is the memory pressure that is critical whatever the swap.
func psiCriticalBand(sample Sample) bool {
	return sample.MemoryPSISomeAvg10 != nil && *sample.MemoryPSISomeAvg10 >= 25 ||
		sample.MemoryPSIFullAvg10 != nil && *sample.MemoryPSIFullAvg10 >= 5
}

// psiWarningBand is the some-average warning band. Within the swap allowance
// swapping is expected, so the band does not count there.
func psiWarningBand(sample Sample) bool {
	return sample.MemoryPSISomeAvg10 != nil && *sample.MemoryPSISomeAvg10 >= 10 && !swapWithinAllowance(sample)
}

// recordSwapCounting fills the counted-memory fields when the sample carries an
// allowance, and reports swap use beyond it as an advisory.
func recordSwapCounting(result *Assessment, sample Sample) {
	if sample.SwapAllowanceBytes != nil {
		result.SwapHeadroomBytes = SwapHeadroomBytes(sample)
		result.CountedAvailableMemoryBytes = availableMemory(sample)
	}
	if swapOverAllowance(sample) {
		result.Advisories = []string{SwapOverAllowanceAdvisory}
	}
}

// memoryReason names the evidence behind a memory state: PSI when a PSI band
// applies, otherwise the state itself.
func memoryReason(sample Sample, state State) string {
	if psiCriticalBand(sample) {
		return "memory-psi"
	}
	if psiWarningBand(sample) {
		return "memory-psi"
	}
	return "memory-" + string(state)
}

func hasCapability(sample Sample, expected string) bool {
	return slices.Contains(sample.Capabilities, expected)
}

// MemoryState classifies memory evidence as normal, warning, or critical.
func MemoryState(sample Sample, policy Policy) State {
	if !EssentialReadingsValid(sample) {
		return StateCritical
	}

	available := availableMemory(sample)
	warning, critical := memoryThresholds(sample, policy, policy.AdmissionMemoryBytes)
	if pressureAt(sample, memoryPressureCritical) || compressorFailed(sample) || psiCriticalBand(sample) ||
		*available < critical {
		return StateCritical
	}

	if pressureAt(sample, memoryPressureWarning) || psiWarningBand(sample) || *available < warning {
		return StateWarning
	}

	return StateNormal
}

// pressureAt reports whether the sample reads exactly this memory pressure level.
func pressureAt(sample Sample, level int) bool {
	return sample.MemoryPressureLevel != nil && *sample.MemoryPressureLevel == level
}

// compressorFailed reports whether the sample reads the compressor unavailable on a host that has one.
func compressorFailed(sample Sample) bool {
	return sample.CompressorAvailable != nil &&
		!*sample.CompressorAvailable &&
		(sample.Platform == "" || hasCapability(sample, "compressor"))
}

// CPUAdmissionReady reports whether utilization preserves reserved execution units.
func CPUAdmissionReady(sample Sample, policy Policy) bool {
	if sample.CPUUtilizationPercent == nil ||
		math.IsNaN(*sample.CPUUtilizationPercent) ||
		math.IsInf(*sample.CPUUtilizationPercent, 0) ||
		*sample.CPUUtilizationPercent < 0 ||
		*sample.CPUUtilizationPercent > 100 ||
		sample.AvailableParallelism <= 0 {
		return false
	}

	ceiling := policy.MaxCPUUtilizationPercent
	if ceiling <= 0 {
		reserved := min(policy.ReservedCPUUnits, sample.AvailableParallelism)
		ceiling = percentScale * (1 - float64(reserved)/float64(sample.AvailableParallelism))
	}

	return *sample.CPUUtilizationPercent <= ceiling
}

func scaledWindowDelta(samples []Sample, value func(Sample) *int64, multiplier int64, policy Policy) float64 {
	current := samples[len(samples)-1]
	currentValue := value(current)
	currentTime, err := time.Parse(time.RFC3339Nano, current.MeasuredAt)
	if err != nil || currentValue == nil {
		return 0
	}

	for _, candidate := range samples[:len(samples)-1] {
		candidateTime, parseError := time.Parse(time.RFC3339Nano, candidate.MeasuredAt)
		candidateValue := value(candidate)
		deltaTime := currentTime.Sub(candidateTime)

		if parseError != nil || candidateValue == nil || deltaTime <= 0 || deltaTime > policy.TrendWindow {
			continue
		}

		delta := *currentValue - *candidateValue
		if delta <= 0 {
			return 0
		}

		return float64(delta*multiplier) * float64(policy.TrendWindow) / float64(deltaTime)
	}

	return 0
}

// ResourceAssessment classifies the newest sample and bounded pressure trends.
func ResourceAssessment(samples []Sample, policy Policy) Assessment {
	if len(samples) == 0 {
		return Assessment{Reason: "missing-sample", State: StateCritical}
	}

	current := samples[len(samples)-1]
	pageSize := int64(0)
	if current.PageSizeBytes != nil {
		pageSize = *current.PageSizeBytes
	}

	result := Assessment{
		CompressorGrowthWindowBytes: scaledWindowDelta(samples, func(s Sample) *int64 { return s.CompressorPayloadBytes }, 1, policy),
		SwapOutWindowBytes:          scaledWindowDelta(samples, func(s Sample) *int64 { return s.SwapOuts }, pageSize, policy),
		Reason:                      string(StateNormal), State: StateNormal, SwapState: current.SwapState,
	}

	recordSwapCounting(&result, current)

	if current.DiskFreeBytes == nil {
		result.Reason, result.State, result.StorageBlocked = "disk-unavailable", StateCritical, true

		return result
	}

	result.StorageBlocked = *current.DiskFreeBytes < policy.DiskWarningBytes
	candidates := oomCandidates(samples)
	candidates = append(candidates, diskCandidates(current, policy, result.StorageBlocked)...)
	if state := MemoryState(current, policy); state != StateNormal {
		candidates = append(candidates, assessmentCandidate{reason: memoryReason(current, state), state: state})
	}
	candidates = append(candidates, swapRateCandidates(&result, current, policy)...)
	if swapAboveWarning(current, policy) {
		candidates = append(candidates, assessmentCandidate{reason: "memory-swap", state: StateWarning})
	}
	candidates = append(candidates, compressorCandidates(result, current, policy)...)

	if worst, found := worstCandidate(candidates); found {
		result.Reason, result.State = worst.reason, worst.state
	}

	return result
}

// assessmentCandidate is one resource signal's reason and state, of which the assessment reports the worst.
type assessmentCandidate struct {
	reason string
	state  State
}

// oomCandidates names a critical memory-oom signal when either OOM counter rose since the previous sample.
func oomCandidates(samples []Sample) []assessmentCandidate {
	if len(samples) <= 1 {
		return nil
	}
	current, previous := samples[len(samples)-1], samples[len(samples)-2]
	oomIncreased := current.OOMEvents != nil && previous.OOMEvents != nil && *current.OOMEvents > *previous.OOMEvents
	oomKillIncreased := current.OOMKillEvents != nil && previous.OOMKillEvents != nil && *current.OOMKillEvents > *previous.OOMKillEvents
	if oomIncreased || oomKillIncreased {
		return []assessmentCandidate{{reason: "memory-oom", state: StateCritical}}
	}

	return nil
}

// diskCandidates names a critical disk signal below the critical floor, or a warning one while storage is blocked.
func diskCandidates(current Sample, policy Policy, storageBlocked bool) []assessmentCandidate {
	if *current.DiskFreeBytes < policy.DiskCriticalBytes {
		return []assessmentCandidate{{reason: "disk-critical", state: StateCritical}}
	}
	if storageBlocked {
		return []assessmentCandidate{{reason: "disk-warning", state: StateWarning}}
	}

	return nil
}

// swapRateCandidates names a swap-rate signal and marks swap stressed when the assessed swap-out window reaches a
// threshold.
func swapRateCandidates(result *Assessment, current Sample, policy Policy) []assessmentCandidate {
	// While swap counts and PSI is readable, PSI is the memory signal, so the
	// swap-out rate is not assessed. The per-machine swap gate waives the same
	// byte-based swap reasons while readable swap in use fits within its
	// multiple of physical memory; every other signal stays in force.
	swapRateAssessed := (!countsAllowance(current) || !psiReadable(current)) && !swapRateWaived(current, policy)
	if !swapRateAssessed || current.SwapState == swapUnavailableState {
		return nil
	}
	if result.SwapOutWindowBytes >= float64(policy.SwapOutCriticalBytes) {
		result.SwapState = "stressed"

		return []assessmentCandidate{{reason: "swap-critical", state: StateCritical}}
	}
	if result.SwapOutWindowBytes >= float64(policy.SwapOutWarningBytes) {
		result.SwapState = "stressed"

		return []assessmentCandidate{{reason: "swap-warning", state: StateWarning}}
	}

	return nil
}

// compressorCandidates names a compressor signal when both its payload and its growth window reach a threshold.
func compressorCandidates(result Assessment, current Sample, policy Policy) []assessmentCandidate {
	if current.CompressorPayloadBytes == nil {
		return nil
	}
	payload := *current.CompressorPayloadBytes
	if payload >= policy.CompressorCriticalPayloadBytes &&
		result.CompressorGrowthWindowBytes >= float64(policy.CompressorCriticalGrowthBytes) {
		return []assessmentCandidate{{reason: "compressor-critical", state: StateCritical}}
	}
	if payload >= policy.CompressorWarningPayloadBytes &&
		result.CompressorGrowthWindowBytes >= float64(policy.CompressorWarningGrowthBytes) {
		return []assessmentCandidate{{reason: "compressor-warning", state: StateWarning}}
	}

	return nil
}

// worstCandidate returns the first candidate of the most severe state, keeping signal order among equals.
func worstCandidate(candidates []assessmentCandidate) (assessmentCandidate, bool) {
	const (
		severityNormal = iota
		severityWarning
		severityCritical
	)
	severity := map[State]int{StateNormal: severityNormal, StateWarning: severityWarning, StateCritical: severityCritical}
	sort.SliceStable(candidates, func(i, j int) bool { return severity[candidates[i].state] > severity[candidates[j].state] })

	if len(candidates) > 0 {
		return candidates[0], true
	}

	return assessmentCandidate{reason: "", state: StateNormal}, false
}

// AdmissionReady requires a normal assessment and consecutive safe CPU samples.
func AdmissionReady(samples []Sample, policy Policy) bool {
	if ResourceAssessment(samples, policy).State != StateNormal || len(samples) < policy.ConsecutiveCPUSamples {
		return false
	}

	for _, sample := range samples[len(samples)-policy.ConsecutiveCPUSamples:] {
		if !CPUAdmissionReady(sample, policy) {
			return false
		}
	}

	return true
}

func warningWindowReady(samples []Sample, policy Policy) bool {
	if len(samples) < policy.ConsecutiveCPUSamples || policy.TrendWindow <= 0 {
		return false
	}
	warning, _ := memoryThresholds(samples[len(samples)-1], policy, policy.WarningAdmissionMemoryBytes)
	if warning <= 0 {
		return false
	}

	firstTime, firstError := time.Parse(time.RFC3339Nano, samples[0].MeasuredAt)
	lastTime, lastError := time.Parse(time.RFC3339Nano, samples[len(samples)-1].MeasuredAt)

	return firstError == nil && lastError == nil && lastTime.Sub(firstTime) >= policy.TrendWindow
}

// WarningAdmissionReady permits only a full, stable Darwin warning window with conservative headroom.
func WarningAdmissionReady(samples []Sample, policy Policy) bool { //nolint:cyclop // Every independent safety signal remains visible.
	if !warningWindowReady(samples, policy) {
		return false
	}

	current := samples[len(samples)-1]
	if current.Platform != platformDarwin || current.MemoryPressureLevel == nil || *current.MemoryPressureLevel != 2 {
		return false
	}

	assessment := ResourceAssessment(samples, policy)
	if assessment.State == StateCritical || assessment.StorageBlocked ||
		assessment.SwapOutWindowBytes >= float64(policy.SwapOutWarningBytes) ||
		assessment.CompressorGrowthWindowBytes >= float64(policy.CompressorWarningGrowthBytes) {
		return false
	}

	for index, sample := range samples {
		available := availableMemory(sample)
		warning, _ := memoryThresholds(sample, policy, policy.WarningAdmissionMemoryBytes)
		if sample.Platform != platformDarwin || !EssentialReadingsValid(sample) || available == nil || *available < warning ||
			sample.MemoryPressureLevel == nil || *sample.MemoryPressureLevel == memoryPressureCritical ||
			sample.CompressorAvailable == nil || !*sample.CompressorAvailable ||
			sample.DiskFreeBytes == nil || *sample.DiskFreeBytes < policy.DiskWarningBytes {
			return false
		}

		if index > 0 {
			previous := samples[index-1]
			oomIncreased := sample.OOMEvents != nil && previous.OOMEvents != nil && *sample.OOMEvents > *previous.OOMEvents
			oomKillIncreased := sample.OOMKillEvents != nil && previous.OOMKillEvents != nil && *sample.OOMKillEvents > *previous.OOMKillEvents
			if oomIncreased || oomKillIncreased {
				return false
			}
		}
	}

	for _, sample := range samples[len(samples)-policy.ConsecutiveCPUSamples:] {
		if !CPUAdmissionReady(sample, policy) {
			return false
		}
	}

	return true
}

// ReleaseSummary contains aggregate release-monitor evidence.
type ReleaseSummary struct {
	SchemaVersion                          int      `json:"schemaVersion"`
	Platform                               string   `json:"platform,omitempty"`
	Capabilities                           []string `json:"capabilities,omitempty"`
	SampleCount                            int      `json:"sampleCount"`
	AvailableParallelism                   int      `json:"availableParallelism"`
	AvailableNonCompressedEstimateMinBytes int64    `json:"availableNonCompressedEstimateMinBytes"`
	MemoryPressureLevelMax                 int      `json:"memoryPressureLevelMax"`
	CompressorAvailableAll                 bool     `json:"compressorAvailableAll"`
	CompressorPayloadPeakBytes             int64    `json:"compressorPayloadPeakBytes"`
	PhysicalMemoryBytes                    int64    `json:"physicalMemoryBytes,omitempty"`
	CPUUtilizationP95Percent               float64  `json:"cpuUtilizationP95Percent"`
	ServiceRSSPeakBytes                    int64    `json:"serviceRssPeakBytes,omitempty"`
	DiskFreeMinBytes                       int64    `json:"diskFreeMinBytes"`
	SwapInsDelta                           int64    `json:"swapInsDelta"`
	SwapOutsDelta                          int64    `json:"swapOutsDelta"`
	SwapFreeMinBytes                       int64    `json:"swapFreeMinBytes"`
	HealthLatencyP95Ms                     float64  `json:"healthLatencyP95Ms,omitempty"`
	HealthFailures                         int      `json:"healthFailures"`
	RoutedJourneyLatencyP95Ms              float64  `json:"routedJourneyLatencyP95Ms,omitempty"`
	RoutedJourneyLatencyMaxMs              float64  `json:"routedJourneyLatencyMaxMs,omitempty"`
	RoutedJourneyFailures                  int      `json:"routedJourneyFailures,omitempty"`
}

// releaseSwapThreshold is the available non-compressed memory below which swap-outs reject a release: 4 GiB, or 40% of
// physical memory where that is smaller. It is exactly 4 GiB when physical memory is absent or not positive. The 40% is
// floor(2p/5), computed as 2*(p/5) + 2*(p%5)/5, which is exact and cannot overflow where p*2 could.
func releaseSwapThreshold(physical int64) int64 {
	if physical <= 0 {
		return releaseSwapCeiling
	}
	scaled := releaseSwapNumerator*(physical/releaseSwapDenominator) +
		releaseSwapNumerator*(physical%releaseSwapDenominator)/releaseSwapDenominator

	return min(releaseSwapCeiling, scaled)
}

// ReleaseHeadroomAvailable validates aggregate capacity for release overlap. The CPU-p95 ceiling keeps two whole CPUs
// free, so a host with at most two CPUs can never meet it. There the routed-journey budget, measured directly, guards
// responsiveness instead, and only healthy schema 4 or later routed evidence can stand in for the ceiling. Swap pressure
// counts swap-outs only, on every host: at least ReleaseSwapOutMinimumPages swap-outs under the release swap threshold
// show the release forcing memory out, while a swap-in only reads back a page already evicted. See releaseSwapThreshold
// for the threshold.
func ReleaseHeadroomAvailable(summary ReleaseSummary) bool {
	if summary.AvailableParallelism <= 0 {
		return false
	}

	swapPressure := releaseSwapPressure(summary)
	compressorHealthy := releaseCompressorHealthy(summary)
	routedWithinBudget := releaseRoutedWithinBudget(summary)
	routedHealthy := summary.SchemaVersion < routedJourneySchemaVersion || routedWithinBudget

	return summary.SampleCount > 0 &&
		summary.AvailableNonCompressedEstimateMinBytes >= 2*GiB &&
		summary.MemoryPressureLevelMax == 1 &&
		compressorHealthy &&
		!swapPressure &&
		releaseCPUHeadroom(summary, routedWithinBudget) &&
		summary.HealthFailures == 0 &&
		routedHealthy
}

// releaseSwapPressure reports whether at least the minimum swap-outs happened under the release swap threshold.
func releaseSwapPressure(summary ReleaseSummary) bool {
	return summary.SwapOutsDelta >= ReleaseSwapOutMinimumPages &&
		summary.AvailableNonCompressedEstimateMinBytes < releaseSwapThreshold(summary.PhysicalMemoryBytes)
}

// releaseCompressorHealthy reports whether the host has no compressor to fail, or the compressor stayed available
// in every sample.
func releaseCompressorHealthy(summary ReleaseSummary) bool {
	return summary.Platform != platformDarwin && summary.Platform != "" || summary.CompressorAvailableAll
}

// releaseRoutedWithinBudget reports whether every routed journey succeeded within the p95 and maximum latency
// budgets.
func releaseRoutedWithinBudget(summary ReleaseSummary) bool {
	return summary.RoutedJourneyFailures == 0 &&
		summary.RoutedJourneyLatencyP95Ms > 0 &&
		summary.RoutedJourneyLatencyP95Ms <= ReleaseRoutedLatencyP95BudgetMs &&
		summary.RoutedJourneyLatencyMaxMs > 0 &&
		summary.RoutedJourneyLatencyMaxMs <= ReleaseRoutedLatencyMaxBudgetMs
}

// releaseCPUHeadroom reports whether the CPU p95 keeps two whole CPUs free, or, on a host of at most two CPUs,
// whether schema 4 or later routed evidence stayed within budget instead. AvailableParallelism must be positive.
func releaseCPUHeadroom(summary ReleaseSummary, routedWithinBudget bool) bool {
	ceiling := percentScale * (1 - releaseReservedCPUUnits/float64(summary.AvailableParallelism))

	return summary.CPUUtilizationP95Percent <= ceiling ||
		summary.AvailableParallelism <= 2 && summary.SchemaVersion >= 4 && routedWithinBudget
}

// ReleaseMemoryAvailable reports whether one sample preserves release memory headroom.
func ReleaseMemoryAvailable(sample Sample) bool {
	available := availableMemory(sample)
	compressorHealthy := sample.Platform != platformDarwin || sample.CompressorAvailable != nil && *sample.CompressorAvailable

	return available != nil &&
		*available >= 9*GiB &&
		sample.MemoryPressureLevel != nil &&
		*sample.MemoryPressureLevel == 1 &&
		compressorHealthy
}
