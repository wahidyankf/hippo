package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/application"
	coordination "github.com/wahidyankf/hippo/internal/domain/coordination"

	"github.com/wahidyankf/hippo/internal/policy"
)

// minimumEmergencyMemoryMiB is the smallest emergency memory floor a schema 3 configuration may set.
const minimumEmergencyMemoryMiB = 256

const (
	schemaVersionExclusive   = 1
	schemaVersionReservation = 2
	schemaVersionAdaptive    = 3
	defaultMaxActiveOwners   = 20
)

// Promotion is a pure owner-promotion configuration.
type Promotion = coordination.Promotion

// Coordination is the validated coordination-domain configuration.
type Coordination = coordination.Configuration

// Result is the application's normalized configuration value.
type Result = application.Configuration

// coordinationMode is the mode a document names for its coordination. The type
// is closed: a schema-2 or schema-3 document may name no mode, an empty one, or
// reservation, so a document naming anything else is refused where it is
// decoded, as an unreadable configuration, rather than carried as text until
// some later comparison.
type coordinationMode uint8

const (
	// coordinationModeDefault is no mode named: the key omitted, or the empty
	// string. Either way the document gets reservation coordination.
	coordinationModeDefault coordinationMode = iota
	// coordinationModeReservation names reservation coordination.
	coordinationModeReservation
)

// reservationModeName is the one mode a document may name, and the mode its
// coordination reports.
const reservationModeName = "reservation"

// UnmarshalText accepts exactly the texts a document has always been able to
// carry here, the empty string and reservation, and refuses every other.
func (mode *coordinationMode) UnmarshalText(text []byte) error {
	switch string(text) {
	case "":
		*mode = coordinationModeDefault
	case reservationModeName:
		*mode = coordinationModeReservation
	default:
		return fmt.Errorf("%w %q", errUnsupportedCoordinationMode, text)
	}

	return nil
}

type coordinationFile struct {
	Mode                 coordinationMode           `json:"mode,omitempty"`
	MaxCPU               int                        `json:"maxCpu,omitempty"`
	MaxMemoryMiB         int64                      `json:"maxMemoryMiB,omitempty"`
	MaxActiveOwners      int                        `json:"maxActiveOwners,omitempty"`
	BaseActiveOwners     int                        `json:"baseActiveOwners,omitempty"`
	AutomaticOwnerShares map[policy.ProfileName]int `json:"automaticOwnerShares,omitempty"`
	Promotion            *promotionFile             `json:"promotion,omitempty"`
	EmergencyMemoryMiB   int64                      `json:"emergencyAvailableMemoryMiB,omitempty"`
	Tiers                map[string]tierFile        `json:"tiers,omitempty"`
	CountSwap            *bool                      `json:"countSwap,omitempty"`
	MemoryPolicy         *memoryPolicyFile          `json:"memoryPolicy,omitempty"`
	SwapUsedMaxMultiple  *float64                   `json:"swapUsedMaxMultiple,omitempty"`
	SwapUsedWarningMiB   *int64                     `json:"swapUsedWarningMiB,omitempty"`
}

type memoryPolicyFile struct {
	WarningPercent   *float64 `json:"warningPercent,omitempty"`
	CriticalPercent  *float64 `json:"criticalPercent,omitempty"`
	WarningFloorMiB  *int64   `json:"warningFloorMiB,omitempty"`
	CriticalFloorMiB *int64   `json:"criticalFloorMiB,omitempty"`
}

type promotionFile struct {
	CompletedRuns             int     `json:"completedRuns"`
	MinimumSources            int     `json:"minimumSources"`
	MinimumAvailableMemoryMiB int64   `json:"minimumAvailableMemoryMiB"`
	MaximumCPUP95Percent      float64 `json:"maximumCpuP95Percent"`
}

type tierFile struct {
	MinimumCPU       int    `json:"minimumCpu"`
	MaximumCPU       int    `json:"maximumCpu"`
	MinimumMemoryMiB int64  `json:"minimumMemoryMiB"`
	MaximumMemoryMiB int64  `json:"maximumMemoryMiB"`
	QueueDeadline    string `json:"queueDeadline"`
}

type profileOverride struct {
	Extends                    policy.ProfileName  `json:"extends,omitempty"`
	Fallback                   *policy.ProfileName `json:"fallback,omitempty"`
	Strict                     *bool               `json:"strict,omitempty"`
	MemoryReservePercent       *float64            `json:"memoryReservePercent,omitempty"`
	MemoryReserveMinMiB        *int64              `json:"memoryReserveMinMiB,omitempty"`
	MemoryReserveMaxMiB        *int64              `json:"memoryReserveMaxMiB,omitempty"`
	NoSwapMemoryReservePercent *float64            `json:"noSwapMemoryReservePercent,omitempty"`
	NoSwapMemoryReserveMinMiB  *int64              `json:"noSwapMemoryReserveMinMiB,omitempty"`
	NoSwapMemoryReserveMaxMiB  *int64              `json:"noSwapMemoryReserveMaxMiB,omitempty"`
	DiskReservePercent         *float64            `json:"diskReservePercent,omitempty"`
	DiskReserveMinMiB          *int64              `json:"diskReserveMinMiB,omitempty"`
	DiskReserveMaxMiB          *int64              `json:"diskReserveMaxMiB,omitempty"`
	MaxConcurrency             *int                `json:"maxConcurrency,omitempty"`
	MaxCPUUtilizationPercent   *float64            `json:"maxCpuUtilizationPercent,omitempty"`
}

type file struct {
	SchemaVersion  int                                    `json:"schemaVersion"`
	DefaultProfile policy.ProfileName                     `json:"defaultProfile,omitempty"`
	Profiles       map[policy.ProfileName]profileOverride `json:"profiles,omitempty"`
	Coordination   *coordinationFile                      `json:"coordination,omitempty"`
}

func exclusiveCoordination() Coordination {
	return Coordination{SchemaVersion: schemaVersionExclusive, Mode: "exclusive"}
}

// reservationCoordination is the coordination a schema-2 file starts from. Its
// owner shares are each built-in profile's lineage default, so the table of 4, 2,
// and 1 lives once, with the lineage that decides it.
func reservationCoordination() Coordination {
	shares := map[policy.ProfileName]int{}
	for name, profile := range policy.BuiltinCatalog().Profiles {
		shares[name] = profile.Lineage.DefaultOwnerShares()
	}

	return Coordination{
		SchemaVersion:   schemaVersionReservation,
		Mode:            reservationModeName,
		MaxActiveOwners: defaultMaxActiveOwners,
		OwnerShares:     shares,
	}
}

// applyAdaptiveThresholds sets the memory policy, swap multiple, and swap warning the coordination block names.
func applyAdaptiveThresholds(configured *coordinationFile, result *Coordination) error {
	memory, multiple, thresholdError := adaptiveThresholdSettings(configured)
	if thresholdError != nil {
		return thresholdError
	}
	result.MemoryPolicy, result.SwapUsedMaxMultiple = memory, multiple
	warningMiB, warningError := swapWarningSetting(configured)
	if warningError != nil {
		return warningError
	}
	result.SwapUsedWarningMiB = warningMiB

	return nil
}

// validateAdaptivePool refuses a schema 3 pool that is not positive, or whose base owners exceed its maximum.
func validateAdaptivePool(configured *coordinationFile) error {
	if configured.MaxCPU <= 0 || configured.MaxMemoryMiB <= 0 || configured.BaseActiveOwners <= 0 ||
		configured.MaxActiveOwners <= 0 {
		return errSchema3RequiresPositivePool
	}
	if configured.BaseActiveOwners > configured.MaxActiveOwners {
		return errBaseactiveownersCannotExceedMaxactiveowners
	}

	return nil
}

// promotionSetting converts the required schema 3 promotion gate.
func promotionSetting(promotion *promotionFile) (Promotion, error) {
	if promotion == nil {
		return Promotion{}, errSchema3RequiresAPromotion
	}
	if promotion.CompletedRuns < 1 || promotion.MinimumSources < 1 ||
		promotion.MinimumSources > promotion.CompletedRuns || promotion.MinimumAvailableMemoryMiB < 256 ||
		promotion.MaximumCPUP95Percent <= 0 || promotion.MaximumCPUP95Percent > 98 {
		return Promotion{}, errSchema3PromotionGateIs
	}
	minimumAvailable, err := policy.MiBToBytes(promotion.MinimumAvailableMemoryMiB)
	if err != nil {
		return Promotion{}, err
	}

	return Promotion{
		CompletedRuns: promotion.CompletedRuns, MinimumSources: promotion.MinimumSources,
		MinimumAvailableMemoryBytes: minimumAvailable,
		MaximumCPUP95Percent:        promotion.MaximumCPUP95Percent,
	}, nil
}

// emergencyMemorySetting converts the emergency memory floor, which may not weaken the built-in minimum.
func emergencyMemorySetting(configured *coordinationFile) (int64, error) {
	if configured.EmergencyMemoryMiB < minimumEmergencyMemoryMiB {
		return 0, errSchema3EmergencyMemoryFloor
	}

	return policy.MiBToBytes(configured.EmergencyMemoryMiB)
}

// buildRequiredTiers compiles every tier schema 3 requires against the pool in result.
func buildRequiredTiers(configured *coordinationFile, result *Coordination) error {
	result.Tiers = make(map[string]coordination.ResourceTierPolicy, len(coordination.KnownResourceTiers()))
	for _, name := range coordination.RequiredResourceTiers() {
		configuredTier, exists := configured.Tiers[name.String()]
		if !exists {
			return fmt.Errorf("%w %s resource tier", errSchema3Requires, name)
		}
		tier, tierError := buildTier(name, configuredTier, *result)
		if tierError != nil {
			return tierError
		}
		result.Tiers[name.String()] = tier
	}

	return nil
}

func adaptiveCoordination(decoded file, result Coordination, configured *coordinationFile) (Coordination, error) {
	if decoded.SchemaVersion != schemaVersionAdaptive {
		return nonAdaptiveCoordination(configured, result)
	}
	if decoded.Coordination == nil {
		return Coordination{}, errSchema3RequiresAdaptiveCoordination
	}
	result.SchemaVersion = schemaVersionAdaptive
	result.CountSwap = countSwapSetting(configured)
	if err := applyAdaptiveThresholds(configured, &result); err != nil {
		return Coordination{}, err
	}
	if err := validateAdaptivePool(configured); err != nil {
		return Coordination{}, err
	}
	result.BaseActiveOwners = configured.BaseActiveOwners
	promotion, err := promotionSetting(configured.Promotion)
	if err != nil {
		return Coordination{}, err
	}
	result.Promotion = promotion
	result.EmergencyAvailableMemoryBytes, err = emergencyMemorySetting(configured)
	if err != nil {
		return Coordination{}, err
	}
	if err := buildRequiredTiers(configured, &result); err != nil {
		return Coordination{}, err
	}
	if err := buildOptionalTiers(configured, &result); err != nil {
		return Coordination{}, err
	}
	// A key that no known tier names, such as a typo, is refused here.
	if len(configured.Tiers) != len(result.Tiers) {
		return Coordination{}, errSchema3ContainsAnUnknown
	}

	return result, nil
}

// countSwapSetting reads coordination.countSwap. An absent key is off.
func countSwapSetting(configured *coordinationFile) bool {
	return configured.CountSwap != nil && *configured.CountSwap
}

// swapWarningSetting reads coordination.swapUsedWarningMiB. An absent key is off,
// and a named level must be at least one MiB. It must also convert to bytes, so
// the swap rule's comparison cannot overflow.
func swapWarningSetting(configured *coordinationFile) (int64, error) {
	if configured.SwapUsedWarningMiB == nil {
		return 0, nil
	}
	if *configured.SwapUsedWarningMiB < 1 {
		return 0, errSchema3SwapUsedWarning
	}
	if _, err := policy.MiBToBytes(*configured.SwapUsedWarningMiB); err != nil {
		return 0, err
	}

	return *configured.SwapUsedWarningMiB, nil
}

// nonAdaptiveCoordination is the coordination a file below schema 3 carries:
// reservation defaults, with every schema-3 policy key refused where it is
// decoded, as an unreadable configuration, rather than loading and silently
// changing nothing.
func nonAdaptiveCoordination(configured *coordinationFile, result Coordination) (Coordination, error) {
	if configured.CountSwap != nil {
		return Coordination{}, errCountswapRequiresSchema3
	}
	if configured.MemoryPolicy != nil {
		return Coordination{}, errMemorypolicyRequiresSchema3
	}
	if configured.SwapUsedMaxMultiple != nil {
		return Coordination{}, errSwapusedmaxmultipleRequiresSchema3
	}
	if configured.SwapUsedWarningMiB != nil {
		return Coordination{}, errSwapusedwarningmibRequiresSchema3
	}

	return result, nil
}

// adaptiveThresholdSettings converts the schema-3 threshold keys: the
// RAM-proportional memory policy and the per-machine swap gate.
func adaptiveThresholdSettings(configured *coordinationFile) (policy.MemoryPolicy, float64, error) {
	memory, err := memoryPolicySetting(configured)
	if err != nil {
		return policy.MemoryPolicy{}, 0, err
	}
	multiple, err := swapMultipleSetting(configured)
	if err != nil {
		return policy.MemoryPolicy{}, 0, err
	}

	return memory, multiple, nil
}

// memoryPolicySetting converts coordination.memoryPolicy. An absent block is
// the zero policy, which keeps the legacy fixed thresholds. A named percent
// must read as a share of memory, and a named floor must convert to bytes.
func memoryPolicySetting(configured *coordinationFile) (policy.MemoryPolicy, error) {
	setting := policy.MemoryPolicy{}
	if configured.MemoryPolicy == nil {
		return setting, nil
	}
	block := configured.MemoryPolicy
	var err error
	if setting.WarningPercent, err = memoryPercentSetting(block.WarningPercent, errSchema3WarningMemoryPercent); err != nil {
		return policy.MemoryPolicy{}, err
	}
	if setting.CriticalPercent, err = memoryPercentSetting(block.CriticalPercent, errSchema3CriticalMemoryPercent); err != nil {
		return policy.MemoryPolicy{}, err
	}
	if setting.WarningFloorBytes, err = memoryFloorSetting(block.WarningFloorMiB); err != nil {
		return policy.MemoryPolicy{}, err
	}
	if setting.CriticalFloorBytes, err = memoryFloorSetting(block.CriticalFloorMiB); err != nil {
		return policy.MemoryPolicy{}, err
	}

	return setting, nil
}

// memoryPercentSetting is a named memory percent, which must read as a share of memory, or 0 when it is absent.
func memoryPercentSetting(percent *float64, refusal error) (float64, error) {
	if percent == nil {
		return 0, nil
	}
	if *percent <= 0 || *percent > 100 {
		return 0, refusal
	}

	return *percent, nil
}

// memoryFloorSetting is a named memory floor in bytes, or 0 when it is absent.
func memoryFloorSetting(floorMiB *int64) (int64, error) {
	if floorMiB == nil {
		return 0, nil
	}

	return policy.MiBToBytes(*floorMiB)
}

// swapMultipleSetting reads coordination.swapUsedMaxMultiple. An absent key is
// off, and a named multiple must be positive.
func swapMultipleSetting(configured *coordinationFile) (float64, error) {
	if configured.SwapUsedMaxMultiple == nil {
		return 0, nil
	}
	if *configured.SwapUsedMaxMultiple <= 0 {
		return 0, errSchema3SwapUsedMultiple
	}

	return *configured.SwapUsedMaxMultiple, nil
}

// buildOptionalTiers validates each optional tier only when the file declares it,
// so a file without it loads exactly as it did before the tier existed.
func buildOptionalTiers(configured *coordinationFile, result *Coordination) error {
	for _, name := range coordination.OptionalResourceTiers() {
		configuredTier, declared := configured.Tiers[name.String()]
		if !declared {
			continue
		}
		tier, tierError := buildTier(name, configuredTier, *result)
		if tierError != nil {
			return tierError
		}
		result.Tiers[name.String()] = tier
	}

	return nil
}

// buildTier compiles one declared tier against the pool it must fit. The bounds
// are checked before the queue deadline, so a declaration with no bounds at all,
// such as null or {}, is refused as outside the pool.
// tierFitsPool reports whether a tier's bounds are ordered, at least the reservation minimum, and within the pool.
func tierFitsPool(tier coordination.ResourceTierPolicy, pool Coordination) bool {
	return tier.Minimum.CPU >= coordination.MinimumReservationCPU &&
		tier.Minimum.MemoryBytes >= coordination.MinimumReservationMemoryBytes &&
		tier.Maximum.CPU >= tier.Minimum.CPU && tier.Maximum.MemoryBytes >= tier.Minimum.MemoryBytes &&
		tier.Maximum.CPU <= pool.MaxCPU && tier.Maximum.MemoryBytes <= pool.MaxMemoryBytes
}

func buildTier(name coordination.ResourceTier, configured tierFile, pool Coordination) (coordination.ResourceTierPolicy, error) {
	minimumMemory, conversionError := policy.MiBToBytes(configured.MinimumMemoryMiB)
	if conversionError != nil {
		return coordination.ResourceTierPolicy{}, conversionError
	}
	maximumMemory, conversionError := policy.MiBToBytes(configured.MaximumMemoryMiB)
	if conversionError != nil {
		return coordination.ResourceTierPolicy{}, conversionError
	}
	tier := coordination.ResourceTierPolicy{
		Minimum: coordination.ReservationVector{CPU: configured.MinimumCPU, MemoryBytes: minimumMemory},
		Maximum: coordination.ReservationVector{CPU: configured.MaximumCPU, MemoryBytes: maximumMemory},
	}
	if !tierFitsPool(tier, pool) {
		return coordination.ResourceTierPolicy{}, fmt.Errorf("schema 3 %s %w", name, errResourceTierIsOutsideThe)
	}
	deadline, durationError := time.ParseDuration(configured.QueueDeadline)
	if durationError != nil || deadline <= 0 {
		return coordination.ResourceTierPolicy{}, fmt.Errorf("schema 3 %s %w", name, errQueueDeadlineIsInvalid)
	}
	tier.QueueDeadline = deadline

	return tier, nil
}

func buildCoordination(decoded file, catalog policy.Catalog) (Coordination, error) {
	if decoded.SchemaVersion == schemaVersionExclusive {
		if decoded.Coordination != nil {
			return Coordination{}, errSchema1DoesNotSupport
		}

		return exclusiveCoordination(), nil
	}
	if decoded.SchemaVersion != schemaVersionReservation && decoded.SchemaVersion != schemaVersionAdaptive {
		return Coordination{}, fmt.Errorf("%w %d", errUnsupportedConfigurationSchema, decoded.SchemaVersion)
	}

	result := reservationCoordination()
	configured := decoded.Coordination
	if configured == nil {
		configured = &coordinationFile{}
	}
	if err := applyReservationLimits(configured, &result); err != nil {
		return Coordination{}, err
	}
	if err := applyExplicitOwnerShares(configured, catalog, &result); err != nil {
		return Coordination{}, err
	}
	shares := ownerShareInheritance{decoded: decoded, shares: result.OwnerShares, visiting: map[policy.ProfileName]bool{}}
	for name := range catalog.Profiles {
		if _, err := shares.inherit(name); err != nil {
			return Coordination{}, err
		}
	}

	return adaptiveCoordination(decoded, result, configured)
}

// applyReservationLimits validates the pool limits a reservation configuration names and applies the positive ones.
func applyReservationLimits(configured *coordinationFile, result *Coordination) error {
	if err := validateReservationLimits(configured); err != nil {
		return err
	}

	if configured.MaxCPU > 0 {
		result.MaxCPU = configured.MaxCPU
	}
	if configured.MaxMemoryMiB > 0 {
		converted, conversionError := policy.MiBToBytes(configured.MaxMemoryMiB)
		if conversionError != nil {
			return conversionError
		}
		result.MaxMemoryBytes = converted
	}
	if configured.MaxActiveOwners > 0 {
		result.MaxActiveOwners = configured.MaxActiveOwners
	}

	return nil
}

// validateReservationLimits refuses negative pool limits, a memory maximum below the immutable floor, and more
// active owners than the protocol allows.
func validateReservationLimits(configured *coordinationFile) error {
	if configured.MaxCPU < 0 || configured.MaxMemoryMiB < 0 || configured.MaxActiveOwners < 0 {
		return errReservationLimitsMustBeNonnegative
	}
	if configured.MaxMemoryMiB > 0 && configured.MaxMemoryMiB < 256 {
		return errMaximumMemoryWeakensTheImmutable
	}
	if configured.MaxActiveOwners > defaultMaxActiveOwners {
		return fmt.Errorf("%w %d", errMaxactiveownersCannotExceed, defaultMaxActiveOwners)
	}

	return nil
}

// applyExplicitOwnerShares applies the owner shares the configuration names, each for a known profile.
func applyExplicitOwnerShares(configured *coordinationFile, catalog policy.Catalog, result *Coordination) error {
	for name, shares := range configured.AutomaticOwnerShares {
		if _, exists := catalog.Profiles[name]; !exists {
			return fmt.Errorf("%w %q", errAutomaticOwnerSharesNameUnknown, name)
		}
		if shares < 1 || shares > defaultMaxActiveOwners {
			return fmt.Errorf("%w %q must be between 1 and %d", errAutomaticOwnerSharesFor, name, defaultMaxActiveOwners)
		}
		result.OwnerShares[name] = shares
	}

	return nil
}

// ownerShareInheritance gives a profile with no owner share of its own the share of the profile it extends.
type ownerShareInheritance struct {
	decoded  file
	shares   map[policy.ProfileName]int
	visiting map[policy.ProfileName]bool
}

// inherit resolves name's owner share through its extends chain, recording each share it resolves.
func (inheritance ownerShareInheritance) inherit(name policy.ProfileName) (int, error) {
	if shares := inheritance.shares[name]; shares > 0 {
		return shares, nil
	}
	if inheritance.visiting[name] {
		return 0, fmt.Errorf("%w %q", errAutomaticOwnerSharesInheritanceCycle, name)
	}
	inheritance.visiting[name] = true
	override := inheritance.decoded.Profiles[name]
	if override.Extends == "" {
		return 0, fmt.Errorf("%w %q", errAutomaticOwnerSharesUnavailableFor, name)
	}
	shares, err := inheritance.inherit(override.Extends)
	delete(inheritance.visiting, name)
	if err == nil {
		inheritance.shares[name] = shares
	}

	return shares, err
}

// consumeJSONObject consumes the members of an object whose opening brace was read, refusing a duplicate key.
func consumeJSONObject(decoder *json.Decoder) error {
	seen := map[string]bool{}
	for decoder.More() {
		keyToken, keyError := decoder.Token()
		if keyError != nil {
			return fmt.Errorf("%w", keyError)
		}

		key, ok := keyToken.(string)
		if !ok {
			return errJSONObjectKeyIsNot
		}
		if seen[key] {
			return fmt.Errorf("%w %q", errDuplicateJSONField, key)
		}

		seen[key] = true
		if valueError := consumeJSON(decoder); valueError != nil {
			return valueError
		}
	}

	return nil
}

func consumeJSON(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("%w", err)
	}

	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return nil
	}

	switch delimiter {
	case '{':
		if objectError := consumeJSONObject(decoder); objectError != nil {
			return objectError
		}
	case '[':
		for decoder.More() {
			if itemError := consumeJSON(decoder); itemError != nil {
				return itemError
			}
		}
	}

	_, err = decoder.Token()
	return errors.Join(err)
}

func decode(data []byte) (file, error) {
	duplicateDecoder := json.NewDecoder(bytes.NewReader(data))
	if err := consumeJSON(duplicateDecoder); err != nil {
		return file{}, err
	}

	if _, err := duplicateDecoder.Token(); !errors.Is(err, io.EOF) {
		return file{}, errConfigurationMustContainOneJSON
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var decoded file
	if err := decoder.Decode(&decoded); err != nil {
		return file{}, fmt.Errorf("%w", err)
	}

	return decoded, nil
}

func setFloat(target, override *float64) {
	if override != nil {
		*target = *override
	}
}

func setBytes(target, override *int64) error {
	if override != nil {
		converted, err := policy.MiBToBytes(*override)
		if err != nil {
			return err
		}
		*target = converted
	}

	return nil
}

func apply(name policy.ProfileName, base policy.Profile, override profileOverride) (policy.Profile, error) {
	base.Name = name
	if override.Fallback != nil {
		base.Fallback = *override.Fallback
	}
	if override.Strict != nil {
		base.Strict = *override.Strict
	}

	setFloat(&base.MemoryReservePercent, override.MemoryReservePercent)
	if err := setBytes(&base.MemoryReserveMinBytes, override.MemoryReserveMinMiB); err != nil {
		return policy.Profile{}, err
	}
	if err := setBytes(&base.MemoryReserveMaxBytes, override.MemoryReserveMaxMiB); err != nil {
		return policy.Profile{}, err
	}
	setFloat(&base.NoSwapMemoryReservePercent, override.NoSwapMemoryReservePercent)
	if err := setBytes(&base.NoSwapMemoryReserveMinBytes, override.NoSwapMemoryReserveMinMiB); err != nil {
		return policy.Profile{}, err
	}
	if err := setBytes(&base.NoSwapMemoryReserveMaxBytes, override.NoSwapMemoryReserveMaxMiB); err != nil {
		return policy.Profile{}, err
	}
	setFloat(&base.DiskReservePercent, override.DiskReservePercent)
	if err := setBytes(&base.DiskReserveMinBytes, override.DiskReserveMinMiB); err != nil {
		return policy.Profile{}, err
	}
	if err := setBytes(&base.DiskReserveMaxBytes, override.DiskReserveMaxMiB); err != nil {
		return policy.Profile{}, err
	}

	if override.MaxConcurrency != nil {
		base.MaxConcurrency = *override.MaxConcurrency
	}

	setFloat(&base.MaxCPUUtilizationPercent, override.MaxCPUUtilizationPercent)

	return base, nil
}

func validateProfile(profile policy.Profile) error {
	if err := validateProfileFloors(profile); err != nil {
		return err
	}

	return validateProfileLimits(profile)
}

// validateProfileFloors refuses reserves that are not positive or that weaken the immutable safety floors.
func validateProfileFloors(profile policy.Profile) error {
	if profile.MemoryReservePercent <= 0 || profile.NoSwapMemoryReservePercent <= 0 || profile.DiskReservePercent <= 0 {
		return errReservePercentagesMustBePositive
	}

	if profile.MemoryReserveMinBytes < 128*policy.MiB ||
		profile.NoSwapMemoryReserveMinBytes < 256*policy.MiB ||
		profile.DiskReserveMinBytes < policy.HardDiskFloorBytes {
		return errProfileWeakensImmutableSafetyFloors
	}

	return nil
}

// validateProfileLimits refuses reserve maximums below their minimums and CPU limits outside their range.
func validateProfileLimits(profile policy.Profile) error {
	if profile.MemoryReserveMaxBytes < profile.MemoryReserveMinBytes ||
		profile.NoSwapMemoryReserveMaxBytes < profile.NoSwapMemoryReserveMinBytes ||
		profile.DiskReserveMaxBytes < profile.DiskReserveMinBytes {
		return errProfileReserveMaximumIsBelow
	}

	if profile.MaxConcurrency < 0 || profile.MaxCPUUtilizationPercent <= 0 || profile.MaxCPUUtilizationPercent > 98 {
		return errProfileCPULimitsAreInvalid
	}

	return nil
}

func buildCatalog(decoded file) (policy.Catalog, error) {
	if !supportedSchema(decoded.SchemaVersion) {
		return policy.Catalog{}, fmt.Errorf("%w %d", errUnsupportedConfigurationSchema, decoded.SchemaVersion)
	}

	catalog := policy.BuiltinCatalog()
	resolver := profileResolver{
		decoded:  decoded,
		profiles: catalog.Profiles,
		resolved: map[policy.ProfileName]bool{},
		visiting: map[policy.ProfileName]bool{},
	}

	names := make([]policy.ProfileName, 0, len(decoded.Profiles))
	for name := range decoded.Profiles {
		names = append(names, name)
	}

	slices.Sort(names)

	for _, name := range names {
		if _, err := resolver.resolve(name); err != nil {
			return policy.Catalog{}, err
		}
	}

	if err := validateFallbacks(catalog.Profiles); err != nil {
		return policy.Catalog{}, err
	}

	defaultProfile := decoded.DefaultProfile
	if defaultProfile == "" {
		defaultProfile = catalog.DefaultProfile
	}

	if _, exists := catalog.Profiles[defaultProfile]; !exists {
		return policy.Catalog{}, fmt.Errorf("%w %q", errUnknownDefaultProfile, defaultProfile)
	}

	catalog.DefaultProfile = defaultProfile

	return catalog, nil
}

// supportedSchema reports whether version is a configuration schema this build reads.
func supportedSchema(version int) bool {
	return version == schemaVersionExclusive || version == schemaVersionReservation || version == schemaVersionAdaptive
}

// profileResolver resolves configured profiles through their extends chains into the catalog's profiles.
type profileResolver struct {
	decoded  file
	profiles map[policy.ProfileName]policy.Profile
	resolved map[policy.ProfileName]bool
	visiting map[policy.ProfileName]bool
}

// resolve returns name's profile with every override along its extends chain applied, and records it.
func (resolver profileResolver) resolve(name policy.ProfileName) (policy.Profile, error) {
	if resolver.resolved[name] {
		return resolver.profiles[name], nil
	}
	if resolver.visiting[name] {
		return policy.Profile{}, fmt.Errorf("%w %q", errProfileInheritanceCycleAt, name)
	}

	override, configured := resolver.decoded.Profiles[name]
	base, builtin := resolver.profiles[name]
	if !configured {
		if !builtin {
			return policy.Profile{}, fmt.Errorf("%w %q", errUnknownProfile, name)
		}
		resolver.resolved[name] = true

		return base, nil
	}

	resolver.visiting[name] = true
	if override.Extends != "" {
		parent, err := resolver.resolve(override.Extends)
		if err != nil {
			return policy.Profile{}, err
		}
		base = parent
	} else if !builtin {
		return policy.Profile{}, fmt.Errorf("custom profile %q %w", name, errRequiresExtends)
	}

	base, err := apply(name, base, override)
	if err != nil {
		return policy.Profile{}, fmt.Errorf("profile %q: %w", name, err)
	}
	if err := validateProfile(base); err != nil {
		return policy.Profile{}, fmt.Errorf("profile %q: %w", name, err)
	}

	delete(resolver.visiting, name)
	resolver.resolved[name] = true
	resolver.profiles[name] = base

	return base, nil
}

// validateFallbacks refuses a fallback that names no profile, and a fallback chain that returns to itself.
func validateFallbacks(profiles map[policy.ProfileName]policy.Profile) error {
	for name, profile := range profiles {
		if profile.Fallback != "" {
			if _, exists := profiles[profile.Fallback]; !exists {
				return fmt.Errorf("profile %q %w %q", name, errHasUnknownFallback, profile.Fallback)
			}
		}
	}

	for name := range profiles {
		seen := map[policy.ProfileName]bool{}
		current := name
		for current != "" {
			if seen[current] {
				return fmt.Errorf("%w %q", errProfileFallbackCycleAt, current)
			}
			seen[current] = true
			current = profiles[current].Fallback
		}
	}

	return nil
}

// Load reads an explicit or optional local configuration from the host's file system.
func Load(path string, explicit bool) (Result, error) {
	return load(system.Production, path, explicit)
}

// load reads an explicit or optional local configuration through the host's file port.
func load(host system.System, path string, explicit bool) (Result, error) {
	if path == "" {
		return Result{Catalog: policy.BuiltinCatalog(), Coordination: exclusiveCoordination()}, nil
	}

	data, err := host.Files.ReadFile(filepath.Clean(path))
	if errors.Is(err, os.ErrNotExist) && !explicit {
		return Result{Catalog: policy.BuiltinCatalog(), Coordination: exclusiveCoordination()}, nil
	}
	if err != nil {
		return Result{}, err
	}

	decoded, err := decode(data)
	if err != nil {
		return Result{}, err
	}

	catalog, err := buildCatalog(decoded)
	if err != nil {
		return Result{}, err
	}
	coordination, err := buildCoordination(decoded, catalog)
	if err != nil {
		return Result{}, err
	}

	hash := sha256.Sum256(data)

	return Result{
		Catalog:      catalog,
		Coordination: coordination,
		Hash:         hex.EncodeToString(hash[:]),
		Source:       "local",
	}, nil
}

// Path resolves CLI, environment, and repository-local configuration precedence.
func Path(cliPath string, environment map[string]string) (string, bool) {
	if cliPath != "" {
		return cliPath, true
	}

	if path := environment["HIPPO_CONFIG"]; path != "" {
		return path, true
	}

	if path := environment["HIPPO_DEFAULT_CONFIG"]; path != "" {
		return path, false
	}

	return "hippo.local.json", false
}
