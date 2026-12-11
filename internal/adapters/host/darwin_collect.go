package host

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/wahidyankf/hippo/internal/policy"
)

// darwinCalls holds the macOS platform calls the collector makes. The darwin file binds them to the operating
// system, and a test binds them to canned probes.
type darwinCalls struct {
	Physical func(name string, args ...int) (uint64, error)
	Command  CommandRunner
}

func parseSysctlInt(output []byte, err error) *int64 {
	if err != nil {
		return nil
	}

	value, parseError := strconv.ParseInt(strings.TrimSpace(string(output)), 10, 64)
	if parseError != nil {
		return nil
	}

	return &value
}

func levelPointer(value *int64) *int {
	if value == nil {
		return nil
	}

	converted := int(*value)

	return &converted
}

func boolPointer(value *int64) *bool {
	if value == nil || *value != 0 && *value != 1 {
		return nil
	}

	converted := *value == 1

	return &converted
}

func int64FromUint64(value uint64) (int64, bool) {
	if value > math.MaxInt64 {
		return 0, false
	}

	return int64(value), true
}

func applyDarwinSwap(sample *policy.Sample, output []byte, err error) {
	if err != nil {
		return
	}

	parsed := ParseSwapUsage(strings.TrimSpace(string(output)))
	if parsed == nil {
		return
	}

	sample.SwapTotalBytes, sample.SwapUsedBytes, sample.SwapFreeBytes = &parsed.Total, &parsed.Used, &parsed.Free

	switch {
	case parsed.Total == 0:
		sample.SwapState = "unavailable"
	case parsed.Used > 0:
		sample.SwapState = "active"
	default:
		sample.SwapState = "idle"
	}
}

// darwinPhysicalMemory reads the physical memory size, which must fit the signed byte counts a sample records.
func darwinPhysicalMemory(calls darwinCalls) (int64, error) {
	physical, err := calls.Physical("hw.memsize")
	if err != nil {
		return 0, fmt.Errorf("read physical memory: %w", err)
	}

	physicalBytes, valid := int64FromUint64(physical)
	if !valid {
		return 0, errPhysicalMemoryExceedsSupportedRange
	}

	return physicalBytes, nil
}

// darwinAvailableEstimate is the available memory memory_pressure reports, or nil when it could not be read.
func darwinAvailableEstimate(pressureOutput []byte, pressureError error, physicalBytes int64) *int64 {
	if pressureError != nil {
		return nil
	}

	return ParseAvailableEstimate(string(pressureOutput), physicalBytes)
}

// applyDarwinVMStat records the page size, compressor pages, and swap traffic vm_stat reports, when it could be
// read and parsed.
func applyDarwinVMStat(sample *policy.Sample, vmOutput []byte, vmError error) {
	if vmError != nil {
		return
	}
	if parsed := ParseVMStat(string(vmOutput)); parsed != nil {
		sample.PageSizeBytes = &parsed.PageSizeBytes
		sample.CompressorStoredPages = &parsed.CompressorStoredPages
		sample.CompressorOccupiedPages = &parsed.CompressorOccupiedPages
		sample.SwapIns = &parsed.SwapIns
		sample.SwapOuts = &parsed.SwapOuts
	}
}

// darwinRunner is the command runner a macOS reading uses: the collector's own, else the platform's.
func (collector SystemCollector) darwinRunner(calls darwinCalls) CommandRunner {
	if collector.Run == nil {
		return calls.Command
	}

	return collector.Run
}

// clock is the collector's clock, else the wall clock.
func (collector SystemCollector) clock() func() time.Time {
	if collector.Now == nil {
		return time.Now
	}

	return collector.Now
}

// darwinMemoryStatus reads the kernel memory pressure level, whether the compressor is available, and its payload,
// each nil when it could not be read.
func darwinMemoryStatus(ctx context.Context, run CommandRunner) (*int64, *int64, *int64) {
	pressureLevelOutput, pressureLevelError := run(ctx, "sysctl", "-n", "kern.memorystatus_vm_pressure_level")
	compressorAvailableOutput, compressorAvailableError := run(ctx, "sysctl", "-n", "vm.compressor_available")
	compressorPayloadOutput, compressorPayloadError := run(ctx, "sysctl", "-n", "vm.compressor_bytes_used")

	return parseSysctlInt(pressureLevelOutput, pressureLevelError),
		parseSysctlInt(compressorAvailableOutput, compressorAvailableError),
		parseSysctlInt(compressorPayloadOutput, compressorPayloadError)
}

// collectDarwin gathers one macOS reading while treating compressor and swap as capabilities.
func (collector SystemCollector) collectDarwin(
	ctx context.Context, previous CPUState, diskPath string, calls darwinCalls,
) (Reading, error) {
	if err := ctx.Err(); err != nil {
		return Reading{}, fmt.Errorf("%w", err)
	}

	run, now := collector.darwinRunner(calls), collector.clock()
	physicalBytes, err := darwinPhysicalMemory(calls)
	if err != nil {
		return Reading{}, err
	}

	parallelism := collector.cpuCount()

	cpuOutput, cpuError := run(ctx, "ps", "-A", "-o", "%cpu=")
	pressureOutput, pressureError := run(ctx, "memory_pressure", "-Q")
	vmOutput, vmError := run(ctx, "vm_stat")
	swapOutput, swapError := run(ctx, "sysctl", "-n", "vm.swapusage")
	pressureLevel, compressorAvailable, compressorPayload := darwinMemoryStatus(ctx, run)

	diskFree, diskTotal, diskError := diskCapacity(diskPath)
	if diskError != nil {
		return Reading{}, fmt.Errorf("read disk capacity: %w", diskError)
	}

	estimate := darwinAvailableEstimate(pressureOutput, pressureError, physicalBytes)
	if estimate == nil {
		return Reading{}, errAvailableMemoryEstimateIsUnavailable
	}

	sample := policy.Sample{
		SchemaVersion:                       3,
		MeasuredAt:                          now().UTC().Format(time.RFC3339Nano),
		Platform:                            "darwin",
		Capabilities:                        []string{"compressor", "memory-pressure", "swap"},
		EffectiveMemoryLimitBytes:           physicalBytes,
		AvailableMemoryBytes:                estimate,
		AvailableNonCompressedEstimateBytes: estimate,
		MemoryPressureLevel:                 levelPointer(pressureLevel),
		CompressorAvailable:                 boolPointer(compressorAvailable),
		CompressorPayloadBytes:              compressorPayload,
		PhysicalMemoryBytes:                 physicalBytes,
		AvailableParallelism:                parallelism,
		DiskFreeBytes:                       diskFree,
		DiskTotalBytes:                      diskTotal,
		SwapState:                           "unknown",
	}

	if cpuError == nil {
		sample.CPUUtilizationPercent = ParseProcessCPU(string(cpuOutput), parallelism)
	}
	applyDarwinVMStat(&sample, vmOutput, vmError)
	applyDarwinSwap(&sample, swapOutput, swapError)

	return Reading{CPUState: previous, Sample: sample}, nil
}
