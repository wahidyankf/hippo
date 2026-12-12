//go:build linux

package host

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/wahidyankf/hippo/internal/policy"
)

func (collector SystemCollector) pageSize() int64 {
	if collector.PageSize == nil {
		return int64(os.Getpagesize())
	}

	return int64(collector.PageSize())
}

func readOptionalFiles(ctx context.Context, read ContextFileReader, paths ...string) ([][]byte, error) {
	values := make([][]byte, len(paths))
	for index, path := range paths {
		value, err := read(ctx, path)
		if cancelled := ctx.Err(); cancelled != nil {
			return nil, fmt.Errorf("%w", cancelled)
		}
		if err == nil {
			values[index] = value
		}
	}
	return values, nil
}

func linuxMemoryPressure(ctx context.Context, read ContextFileReader, cgroup string) (*float64, *float64, int, error) {
	values, readError := readOptionalFiles(ctx, read, filepath.Join(cgroup, "memory.pressure"))
	if readError != nil {
		return nil, nil, 0, readError
	}
	if len(values[0]) == 0 {
		values, readError = readOptionalFiles(ctx, read, "/proc/pressure/memory")
		if readError != nil {
			return nil, nil, 0, readError
		}
	}

	some, full, pressureLevel := linuxMemoryPressureValues(values[0])
	return some, full, pressureLevel, nil
}

// The PSI avg10 bands that map Linux memory pressure onto the pressure levels a
// sample records: 1 normal, 2 warning, and 4 critical.
const (
	psiCriticalSomeAvg10 = 25
	psiCriticalFullAvg10 = 5
	psiWarningSomeAvg10  = 10
	pressureLevelNormal  = 1
	pressureLevelWarning = 2
	pressureLevelCrit    = 4
)

func linuxMemoryPressureValues(data []byte) (*float64, *float64, int) {
	pressureLevel := pressureLevelNormal
	psi, err := ParsePSI(string(data))
	if err != nil {
		return nil, nil, pressureLevel
	}

	some, full := &psi.SomeAvg10, &psi.FullAvg10
	if psi.SomeAvg10 >= psiCriticalSomeAvg10 || psi.FullAvg10 >= psiCriticalFullAvg10 {
		pressureLevel = pressureLevelCrit
	} else if psi.SomeAvg10 >= psiWarningSomeAvg10 {
		pressureLevel = pressureLevelWarning
	}

	return some, full, pressureLevel
}

// collect gathers one Linux reading from procfs, cgroup v2, PSI, and statfs.
func (collector SystemCollector) collect(ctx context.Context, previous CPUState, diskPath string) (Reading, error) {
	if err := ctx.Err(); err != nil {
		return Reading{}, fmt.Errorf("%w", err)
	}

	read := collector.contextFileReader()

	now := collector.Now
	if now == nil {
		now = time.Now
	}

	memory, currentCPU, err := readLinuxMemoryAndCPU(ctx, read)
	if err != nil {
		return Reading{}, err
	}

	cgroup, effective, available, parallelism, err := readLinuxCapacity(ctx, read, memory, collector.cpuCount())
	if err != nil {
		return Reading{}, err
	}

	some, full, pressureLevel, err := linuxMemoryPressure(ctx, read, cgroup)
	if err != nil {
		return Reading{}, err
	}

	oom, oomKill, swapState, err := readLinuxSwap(ctx, read, cgroup, memory)
	if err != nil {
		return Reading{}, err
	}

	if err = ctx.Err(); err != nil {
		return Reading{}, fmt.Errorf("%w", err)
	}
	diskFree, diskTotal, diskError := diskCapacity(diskPath)
	if diskError != nil {
		return Reading{}, fmt.Errorf("read disk capacity: %w", diskError)
	}

	vmstat, err := readOptionalFiles(ctx, read, "/proc/vmstat")
	if err != nil {
		return Reading{}, err
	}
	swapIns, swapOuts := ParseLinuxVMStat(string(vmstat[0]))

	reading := linuxReading{
		memory: memory, effective: effective, available: available, parallelism: parallelism,
		cpuUtilization: CPUUtilization(previous, currentCPU), diskFree: diskFree, diskTotal: diskTotal,
		pressureLevel: pressureLevel, pageSize: collector.pageSize(), swapIns: swapIns, swapOuts: swapOuts,
		swapState: swapState, some: some, full: full, oom: oom, oomKill: oomKill,
	}

	return Reading{CPUState: currentCPU, Sample: reading.sample(now())}, nil
}

// linuxReading holds the parts of one Linux reading that its sample records.
type linuxReading struct {
	memory               LinuxMemory
	effective, available int64
	parallelism          int
	cpuUtilization       *float64
	diskFree, diskTotal  *int64
	pressureLevel        int
	pageSize             int64
	swapIns, swapOuts    int64
	swapState            string
	some, full           *float64
	oom, oomKill         int64
}

// sample is the schema 3 Linux sample of the reading, measured at measuredAt.
func (reading linuxReading) sample(measuredAt time.Time) policy.Sample {
	swapUsed := max(int64(0), reading.memory.SwapTotal-reading.memory.SwapFree)

	return policy.Sample{
		SchemaVersion:             3,
		MeasuredAt:                measuredAt.UTC().Format(time.RFC3339Nano),
		Platform:                  "linux",
		Capabilities:              []string{"cgroup-v2", "memory-psi"},
		EffectiveMemoryLimitBytes: reading.effective,
		AvailableMemoryBytes:      &reading.available,
		PhysicalMemoryBytes:       reading.memory.Total,
		AvailableParallelism:      reading.parallelism,
		CPUUtilizationPercent:     reading.cpuUtilization,
		DiskFreeBytes:             reading.diskFree,
		DiskTotalBytes:            reading.diskTotal,
		MemoryPressureLevel:       &reading.pressureLevel,
		PageSizeBytes:             &reading.pageSize,
		SwapIns:                   &reading.swapIns,
		SwapOuts:                  &reading.swapOuts,
		SwapTotalBytes:            &reading.memory.SwapTotal,
		SwapUsedBytes:             &swapUsed,
		SwapFreeBytes:             &reading.memory.SwapFree,
		SwapState:                 reading.swapState,
		MemoryPSISomeAvg10:        reading.some,
		MemoryPSIFullAvg10:        reading.full,
		OOMEvents:                 &reading.oom,
		OOMKillEvents:             &reading.oomKill,
	}
}

// readLinuxMemoryAndCPU reads and parses /proc/meminfo and /proc/stat, both required.
func readLinuxMemoryAndCPU(ctx context.Context, read ContextFileReader) (LinuxMemory, CPUState, error) {
	memData, err := read(ctx, "/proc/meminfo")
	if err != nil {
		return LinuxMemory{}, nil, fmt.Errorf("read Linux memory: %w", err)
	}

	memory, err := ParseMemInfo(string(memData))
	if err != nil {
		return LinuxMemory{}, nil, err
	}

	statData, err := read(ctx, "/proc/stat")
	if err != nil {
		return LinuxMemory{}, nil, fmt.Errorf("read Linux CPU: %w", err)
	}

	currentCPU, err := ParseProcStat(string(statData))
	if err != nil {
		return LinuxMemory{}, nil, err
	}

	return memory, currentCPU, nil
}

// readLinuxCapacity finds the process's cgroup and reads its memory and CPU limits into the effective memory limit,
// the available memory, and the available parallelism.
func readLinuxCapacity(
	ctx context.Context, read ContextFileReader, memory LinuxMemory, cpuCount int,
) (string, int64, int64, int, error) {
	cgroupValues, err := readOptionalFiles(ctx, read, "/proc/self/cgroup")
	if err != nil {
		return "", 0, 0, 0, err
	}
	cgroup := CgroupRoot(string(cgroupValues[0]))
	capacity, err := readOptionalFiles(ctx, read,
		filepath.Join(cgroup, "memory.max"), filepath.Join(cgroup, "memory.high"),
		filepath.Join(cgroup, "memory.current"), filepath.Join(cgroup, "memory.stat"), filepath.Join(cgroup, "cpu.max"))
	if err != nil {
		return "", 0, 0, 0, err
	}
	effective, available, parallelism := linuxCgroupCapacity(memory, capacity, cpuCount)

	return cgroup, effective, available, parallelism, nil
}

// readLinuxSwap reads the cgroup's OOM counters and swap limits and classifies swap as unavailable, active, or idle.
func readLinuxSwap(
	ctx context.Context, read ContextFileReader, cgroup string, memory LinuxMemory,
) (int64, int64, string, error) {
	swap, err := readOptionalFiles(ctx, read, filepath.Join(cgroup, "memory.events"),
		filepath.Join(cgroup, "memory.swap.max"), filepath.Join(cgroup, "memory.swap.current"))
	if err != nil {
		return 0, 0, "", err
	}
	events := ParseMemoryEvents(string(swap[0]))

	return events["oom"], events["oom_kill"], linuxSwapState(memory, swap[1], swap[2]), nil
}

// linuxSwapState is unavailable with no swap or a zero cgroup swap limit, active when swap is in use, and idle
// otherwise.
func linuxSwapState(memory LinuxMemory, swapMaxData, swapCurrentData []byte) string {
	swapMax, swapMaxFinite := ParseCgroupLimit(swapMaxData)
	swapCurrent, swapCurrentFinite := ParseCgroupLimit(swapCurrentData)
	if memory.SwapTotal == 0 || swapMaxFinite && swapMax == 0 {
		return "unavailable"
	}
	if swapCurrentFinite && swapCurrent > 0 || memory.SwapFree < memory.SwapTotal {
		return "active"
	}

	return "idle"
}

func linuxCgroupCapacity(memory LinuxMemory, capacity [][]byte, parallelism int) (int64, int64, int) {
	maximum, maximumFinite := ParseCgroupLimit(capacity[0])
	high, highFinite := ParseCgroupLimit(capacity[1])
	if !maximumFinite {
		maximum = 0
	}
	if !highFinite {
		high = 0
	}

	effective := EffectiveMemoryLimit(memory.Total, maximum, high)
	available := CgroupAvailableMemory(
		memory.Available,
		effective,
		capacity[2], capacity[3],
	)

	if quota, finite := ParseCPUMax(string(capacity[4])); finite {
		parallelism = min(parallelism, quota)
	}
	parallelism = max(1, parallelism)

	return effective, available, parallelism
}
