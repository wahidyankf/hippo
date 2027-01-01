package support

// The end-to-end handlers of the host scenarios. A Given step describes the host, and a When step hands that description
// to the built binary as kernel evidence or probe answers and asks it through `run` and `status --json`.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
	"github.com/wahidyankf/hippo/tests/contract"
)

// fullVolumes names, per system, a mounted volume that reports no free space to any caller.
var fullVolumes = map[string]string{linuxPlatform: "/proc", darwinPlatform: "/dev"} //nolint:gochecknoglobals // A fixed table that the steps only read.

const (
	warningPressureLevel   = 2
	childConcurrencySuffix = ".concurrency"
	recordedChildScript    = childStartedScript + `; printf %s "$HIPPO_CONCURRENCY" > "$CHILD_MARKER` + childConcurrencySuffix + `"`
)

// compiledView is the part of `status --json` the scenarios read.
type compiledView struct {
	policy.Sample

	Resource policy.Assessment `json:"resource"`
	Profile  struct {
		ResolvedProfile policy.ProfileName `json:"resolvedProfile"`
		Concurrency     int                `json:"concurrency"`
	} `json:"profile"`
}

// atBoundary binds compiled for the end-to-end adapter, which drives only the built binary, and inProcess otherwise.
// The choice is made when the step is bound, so no step branches while it runs.
func (driver *Driver) atBoundary(inProcess, compiled any) any {
	if driver.mode == contract.E2E {
		return compiled
	}

	return inProcess
}

// describedConfiguration is the configuration the scenario's settings name, or none when it sets none.
func (driver *Driver) describedConfiguration() (string, error) {
	if driver.configDocument != "" {
		return driver.configDocument, nil
	}
	settings := map[string]any{}
	if driver.countSwapOn {
		settings["countSwap"] = true
	}
	if memory := memoryPolicyKeys(driver.thresholds.memory); len(memory) != 0 {
		settings["memoryPolicy"] = memory
	}
	if multiple := driver.thresholds.swapMultiple; multiple != 0 {
		settings["swapUsedMaxMultiple"] = multiple
	}
	if level := driver.keys.swapUsedWarningMiB; level != 0 {
		settings["swapUsedWarningMiB"] = level
	}
	if len(settings) == 0 {
		return "", nil
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}

	return insertBeforeTiers(tierDocument(""), strings.TrimSuffix(strings.TrimPrefix(string(encoded), "{"), "}")+","), nil
}

// memoryPolicyKeys are the coordination.memoryPolicy keys that state memory's settings.
func memoryPolicyKeys(memory policy.MemoryPolicy) map[string]any {
	keys := map[string]any{}
	if memory.WarningPercent != 0 {
		keys["warningPercent"] = memory.WarningPercent
	}
	if memory.CriticalPercent != 0 {
		keys["criticalPercent"] = memory.CriticalPercent
	}
	if memory.WarningFloorBytes != 0 {
		keys["warningFloorMiB"] = memory.WarningFloorBytes / policy.MiB
	}

	return keys
}

// hostArguments are the configuration and disk path options of one command against the described host.
func (driver *Driver) hostArguments() ([]string, error) {
	var arguments []string
	if driver.diskPath != "" {
		arguments = append(arguments, diskPathFlag, driver.diskPath)
	}
	config, err := driver.describedConfiguration()
	if err != nil || config == "" {
		return arguments, err
	}
	directory, err := driver.temporaryRoot()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(directory, "hippo.local.json")
	if err = os.WriteFile(path, []byte(config), 0o600); err != nil {
		return nil, err
	}

	return append(arguments, configFlag, path), nil
}

// requireDescribedReadings holds a sample to what the description states outright, so a verdict of normal, or of an
// absent value, cannot come from a host that never presented the scenario's evidence.
func requireDescribedReadings(described describedHost, view compiledView) error {
	return errors.Join(
		requireDescribedLevels(described, view),
		requireDescribedSwapReadings(described.swap, view),
		requireDescribedGrowth(described, view),
	)
}

// requireDescribedLevels holds the sample to the stated memory size and pressure level.
func requireDescribedLevels(described describedHost, view compiledView) error {
	switch {
	case described.totalBytes != 0 && view.PhysicalMemoryBytes != described.totalBytes:
		return fmt.Errorf("read %d bytes of memory, described %d", view.PhysicalMemoryBytes, described.totalBytes)
	case described.pressureLevel != 0 &&
		(view.MemoryPressureLevel == nil || *view.MemoryPressureLevel != described.pressureLevel):
		return fmt.Errorf("did not read the described pressure level %d", described.pressureLevel)
	}

	return nil
}

// requireDescribedSwapReadings holds the sample to the stated swap, when the description states readable swap.
func requireDescribedSwapReadings(swap *describedSwap, view compiledView) error {
	matches := func(reading *int64, want int64) bool { return reading != nil && *reading == want }
	if swap == nil || swap.unreadable || matches(view.SwapTotalBytes, swap.totalBytes) && matches(view.SwapUsedBytes, swap.usedBytes) {
		return nil
	}

	return fmt.Errorf("did not read the described swap %+v: %+v", *swap, view.Sample)
}

// requireDescribedGrowth requires that a counter the description says is growing was seen to grow.
func requireDescribedGrowth(described describedHost, view compiledView) error {
	switch {
	case described.swapOutGrowthBytes != 0 && view.Resource.SwapOutWindowBytes <= 0:
		return fmt.Errorf("the described swap-out growth was not observed: %+v", view.Resource)
	case described.compressorGrowthPercent != 0 && view.Resource.CompressorGrowthWindowBytes <= 0:
		return fmt.Errorf("the described compressor growth was not observed: %+v", view.Resource)
	}

	return nil
}

// observeDescribedHost asks the built binary for its status on the described host.
func (driver *Driver) observeDescribedHost() error {
	root, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	options, err := driver.hostArguments()
	if err != nil {
		return err
	}
	result, err := driver.runCompiled(root, nil, append([]string{statusCommandName, jsonFlag, diskPathFlag, "."}, options...)...)
	if err != nil {
		return err
	}
	if result.exitCode != 0 {
		return fmt.Errorf("status exit=%d stderr=%q", result.exitCode, result.stderr)
	}
	var view compiledView
	if err = json.Unmarshal([]byte(result.stdout), &view); err != nil {
		return err
	}
	if err = requireDescribedReadings(driver.host, view); err != nil {
		return err
	}
	driver.samples = []policy.Sample{view.Sample}
	driver.assessment = view.Resource
	driver.resolution.ResolvedProfile = view.Profile.ResolvedProfile
	driver.resolution.Concurrency = view.Profile.Concurrency
	driver.effectiveMemory = view.EffectiveMemoryLimitBytes
	if view.AvailableMemoryBytes != nil {
		driver.availableMemory = *view.AvailableMemoryBytes
	}

	return nil
}

// admitDescribedWork asks the built binary to run a child on the described host, and then for the status it resolves.
// A refusal to plan has no status to report, since status resolves the same profile.
func (driver *Driver) admitDescribedWork() error {
	root, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	marker := filepath.Join(root, "child-started")
	options, err := driver.hostArguments()
	if err != nil {
		return err
	}
	class := driver.taskClass
	if class == "" {
		class = taskClassEphemeral
	}
	arguments, err := driver.runArguments("", recordedChildScript, append(options, taskClassFlag, string(class))...)
	if err != nil {
		return err
	}
	result, err := driver.runCompiled(filepath.Join(root, "shared"), []string{"CHILD_MARKER=" + marker}, arguments...)
	if err != nil {
		return err
	}
	driver.exitCode, driver.errorOutput = result.exitCode, result.stderr
	if err = driver.recordChild(marker); err != nil {
		return err
	}
	if result.exitCode == status.GuardFailed {
		return nil
	}

	return driver.observeDescribedHost()
}

// recordChild records whether the child of the last run started and was admitted, and the concurrency it was given.
func (driver *Driver) recordChild(marker string) error {
	_, statError := os.Stat(marker)
	driver.childStarted = statError == nil
	driver.admitted = driver.exitCode == 0 && driver.childStarted
	if !driver.admitted {
		return nil
	}
	recorded, err := os.ReadFile(marker + childConcurrencySuffix)
	if err != nil {
		return err
	}
	driver.childConcurrency, err = strconv.Atoi(string(recorded))

	return err
}

// requireStoppedBeforeLaunch holds the run to one status and reason with no child.
func (driver *Driver) requireStoppedBeforeLaunch(exit int, reason status.Code) error {
	outcome := boundaryOutcome{exitCode: driver.exitCode, stderr: driver.errorOutput, childStarted: driver.childStarted}

	return outcome.requireReason(exit, reason)
}

func (driver *Driver) healthyHost() { driver.host = describedHost{} }

func (driver *Driver) describedStableWarning() {
	driver.taskClass = taskClassEphemeral
	driver.host = describedHost{kernel: darwinPlatform, pressureLevel: warningPressureLevel}
}

// describedGrowingWarning grows the compressor while its payload stays below the level that is itself a warning.
func (driver *Driver) describedGrowingWarning() {
	driver.describedStableWarning()
	driver.host.compressorPercent, driver.host.compressorGrowthPercent = 20, 12
}

func (driver *Driver) describedStrictWarning() {
	driver.describedStableWarning()
	driver.taskClass = policy.TaskTransactional
}

func (driver *Driver) describedSwapGrowth(mebibytes string) error {
	growth, err := strconv.ParseInt(mebibytes, 10, 64)
	driver.host.swapOutGrowthBytes = growth * policy.MiB

	return err
}

func (driver *Driver) describedCompressorGrowth(payload, growth string) error {
	payloadPercent, payloadError := strconv.ParseInt(payload, 10, 64)
	growthPercent, growthError := strconv.ParseInt(growth, 10, 64)
	driver.host = describedHost{kernel: darwinPlatform, compressorPercent: payloadPercent, compressorGrowthPercent: growthPercent}

	return errors.Join(payloadError, growthError)
}

// describedLinuxCapacity is a Linux host of the stated size with no swap.
func describedLinuxCapacity(total, available int64) describedHost {
	return describedHost{kernel: linuxPlatform, totalBytes: total, availableBytes: available, swap: &describedSwap{}}
}

func (driver *Driver) describedSmallRunner() {
	driver.host = describedLinuxCapacity(5*policy.GiB, 800*policy.MiB)
}

func (driver *Driver) describedTinyMachine(configuration string) error {
	driver.host = describedLinuxCapacity(policy.GiB, 200*policy.MiB)

	return driver.tinyMachineConfiguration(configuration)
}

func (driver *Driver) describedFullDisk() error {
	volume, known := fullVolumes[runtime.GOOS]
	if !known {
		return fmt.Errorf("%w: no known full volume on %s", errCannotExpress, runtime.GOOS)
	}
	driver.diskPath = volume

	return nil
}

func (driver *Driver) describedStrictTransaction() {
	driver.taskClass = policy.TaskTransactional
	driver.host = describedHost{availablePercent: 1}
}

// collectDescribedLinuxEvidence presents the scenario's memory and cgroup files to the built binary.
func (driver *Driver) collectDescribedLinuxEvidence() error {
	driver.host = describedHost{
		kernel: linuxPlatform, memInfo: driver.linuxMemInfo, cgroupMax: driver.linuxCgroupLimit,
		cgroupCurrent: driver.linuxCgroupCurrent, cgroupStat: driver.linuxMemoryStat,
	}

	return driver.observeDescribedHost()
}

func (driver *Driver) describedLinuxWithoutSwap() {
	driver.host = describedLinuxCapacity(4*policy.GiB, 3*policy.GiB)
}

func (driver *Driver) describedLinuxPSI() {
	driver.describedLinuxWithoutSwap()
	driver.host.psiSome = 10
}

func (driver *Driver) describedLinuxSwapHost(memory, available string) error {
	memoryBytes, memoryError := parseSwapBytes(memory)
	availableBytes, availableError := parseSwapBytes(available)
	driver.host = describedLinuxCapacity(memoryBytes, availableBytes)

	return errors.Join(memoryError, availableError)
}

func (driver *Driver) describedDarwinHost() { driver.host = describedHost{kernel: darwinPlatform} }

func (driver *Driver) describedSwapTotal(total string) error {
	return driver.describedSwapInUse(total, "0 bytes")
}

func (driver *Driver) describedSwapInUse(total, used string) error {
	totalBytes, totalError := parseSwapBytes(total)
	usedBytes, usedError := parseSwapBytes(used)
	driver.host.swap = &describedSwap{totalBytes: totalBytes, usedBytes: usedBytes}

	return errors.Join(totalError, usedError)
}

func (driver *Driver) describedNoSwap() { driver.host.swap = &describedSwap{} }

func (driver *Driver) describedUnreadableSwap() { driver.host.swap = &describedSwap{unreadable: true} }

func (driver *Driver) describedHostSwapOutGrowth() { driver.host.swapOutGrowthBytes = 128 * policy.MiB }

func (driver *Driver) describedPSI(percent string) error {
	value, err := strconv.Atoi(percent)
	driver.host.psiSome = value

	return err
}

func (driver *Driver) describedCountSwap() { driver.countSwapOn = true }

// admitUnderExclusiveConfiguration runs the child under the scenario's profiles with exclusive coordination, as the
// in-process guard run does: degraded admission fixes the child's concurrency at one there, while under reservations
// the child keeps its allocation. The schema 1 file states the same profiles and selects that coordination.
func (driver *Driver) admitUnderExclusiveConfiguration() error {
	exclusive := strings.Replace(driver.configDocument, `{"schemaVersion":2,`, `{"schemaVersion":1,`, 1)
	if exclusive == driver.configDocument {
		return fmt.Errorf("the configuration is not a schema 2 document: %s", driver.configDocument)
	}
	driver.configDocument = exclusive

	return driver.admitDescribedWork()
}

// requireLaunchedDegraded requires the guard's own degraded admission: the child ran at concurrency one and HIPPO said
// why.
func (driver *Driver) requireLaunchedDegraded() error {
	if !driver.admitted || driver.childConcurrency != 1 || !strings.Contains(driver.errorOutput, degradedAdmissionLine) {
		return fmt.Errorf("profile %q child concurrency %d: exit=%d stderr=%q",
			driver.resolution.ResolvedProfile, driver.childConcurrency, driver.exitCode, driver.errorOutput)
	}

	return nil
}

// requireLaunchDeferred requires a capacity deferral of a host that is under warning pressure, with no degraded
// admission.
func (driver *Driver) requireLaunchDeferred() error {
	if driver.assessment.State != policy.StateWarning || strings.Contains(driver.errorOutput, degradedAdmissionLine) {
		return fmt.Errorf("assessment %+v stderr=%q", driver.assessment, driver.errorOutput)
	}

	return driver.requireStoppedBeforeLaunch(status.LimitShed, status.CodeLimitCapacityDeferred)
}

// requireConfiguredProfile requires that the configured profile, not a built-in one, decided the run.
func (driver *Driver) requireConfiguredProfile(outcome func() error) func() error {
	return func() error {
		if !strings.HasPrefix(string(driver.resolution.ResolvedProfile), "local-") {
			return fmt.Errorf("the configured profile did not decide: resolved %q", driver.resolution.ResolvedProfile)
		}

		return outcome()
	}
}

func (driver *Driver) requireRunWithoutFallback() error {
	if !strings.Contains(driver.errorOutput, "no usable fallback") {
		return fmt.Errorf("exit=%d stderr=%q", driver.exitCode, driver.errorOutput)
	}

	return driver.requireStoppedBeforeLaunch(status.GuardFailed, status.CodePolicyReplanRequired)
}

func (driver *Driver) requireRunReplan() error {
	return driver.requireStoppedBeforeLaunch(status.GuardFailed, status.CodePolicyReplanRequired)
}

func (driver *Driver) requireRunStorageBlocked() error {
	if !driver.assessment.StorageBlocked {
		return fmt.Errorf("status does not report blocked storage: %+v", driver.assessment)
	}

	return driver.requireStoppedBeforeLaunch(status.LimitShed, status.CodeLimitStorageBlocked)
}

func (driver *Driver) requireAssessedSwapHeadroom(text string) error {
	want, err := parseSwapBytes(text)
	if err != nil {
		return err
	}
	if headroom := driver.assessment.SwapHeadroomBytes; headroom == nil || *headroom != want {
		return fmt.Errorf("got swap headroom %v, want %d", headroom, want)
	}

	return nil
}
