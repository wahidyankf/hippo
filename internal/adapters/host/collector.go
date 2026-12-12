package host

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
)

const (
	// oneCapture is a regexp match of the whole text and one group.
	oneCapture = 2
	// swapCaptures is the swap usage match: the whole text and the total, used and free groups.
	swapCaptures = 4
	swapValues   = swapCaptures - 1
	// percentScale converts a fraction to a percentage.
	percentScale = 100
	// idleCounterIndex is the position of the idle counter in a CPU state.
	idleCounterIndex = 3
)

type (
	// CPUState contains cumulative CPU counters used for utilization deltas.
	CPUState = policy.CPUState
	// Reading combines one host sample with its CPU counters.
	Reading = policy.Reading
)

// CommandRunner executes one local host probe.
type CommandRunner func(context.Context, string, ...string) ([]byte, error)

// FileReader reads one local kernel evidence file.
type FileReader func(string) ([]byte, error)

// ContextFileReader reads one local kernel evidence file with caller cancellation.
type ContextFileReader func(context.Context, string) ([]byte, error)

// SystemCollector gathers platform metrics using system calls and local probes. PageSize and CPUCount are the
// disk port's page size and processor count; a nil field asks the operating system.
type SystemCollector struct {
	Run             CommandRunner
	ReadFile        FileReader
	ReadFileContext ContextFileReader
	Now             func() time.Time
	PageSize        func() int
	CPUCount        func() int
}

func (collector SystemCollector) cpuCount() int {
	if collector.CPUCount == nil {
		return runtime.NumCPU()
	}

	return collector.CPUCount()
}

// Collect gathers one reading of this host. Evidence the host will not give
// up -- an unreadable kernel file, a probe that fails, a measured path that
// cannot be statted -- names hippo.host.unreadable, because a guard with no
// reading has nothing to admit against. A collection the caller's
// cancellation cut short is that cancellation, not an unreadable host, so it
// comes back as the context's own error.
func (collector SystemCollector) Collect(ctx context.Context, previous CPUState, diskPath string) (Reading, error) {
	reading, err := collector.collect(ctx, previous, diskPath)
	if cancelled := ctx.Err(); cancelled != nil {
		// Preserve the existing context classification even if adapter cleanup
		// joined a close failure; concrete reader callers retain that detail.
		return Reading{}, fmt.Errorf("%w", cancelled)
	}
	if err == nil {
		return reading, nil
	}

	return Reading{}, status.Fail(status.CodeHostUnreadable, "collecting host evidence: %v", err)
}

// RootedFileReader reads each kernel evidence path beneath root instead of
// the live filesystem, so /proc/stat is read from root/proc/stat. A path is
// cleaned as absolute first, so it cannot climb out of root.
func RootedFileReader(root string) FileReader {
	return rootedFileReader(root, os.ReadFile)
}

// rootedFileReader reads through the file port's ReadFile, so a test can bind the reads to an in-memory tree.
func rootedFileReader(root string, readFile func(string) ([]byte, error)) FileReader {
	return func(path string) ([]byte, error) {
		return readFile(filepath.Join(root, filepath.Clean("/"+path)))
	}
}

var (
	percentagePattern = regexp.MustCompile(`free percentage:\s*(\d+)%`)
	pageSizePattern   = regexp.MustCompile(`page size of (\d+) bytes`)
	swapPattern       = regexp.MustCompile(`total = ([\d.]+)M\s+used = ([\d.]+)M\s+free = ([\d.]+)M`)
)

// ParseAvailableEstimate converts memory_pressure free percentage into bytes.
func ParseAvailableEstimate(output string, physicalBytes int64) *int64 {
	match := percentagePattern.FindStringSubmatch(output)
	if len(match) != oneCapture {
		return nil
	}

	percentage, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || percentage < 0 || percentage > 100 {
		return nil
	}

	value := physicalBytes * percentage / percentScale

	return &value
}

// VMStat contains the vm_stat counters needed by resource policy.
type VMStat struct {
	PageSizeBytes, CompressorStoredPages, CompressorOccupiedPages, SwapIns, SwapOuts int64
}

// ParseVMStat parses macOS compressor and swap page counters.
func ParseVMStat(output string) *VMStat {
	pageMatch := pageSizePattern.FindStringSubmatch(output)
	if len(pageMatch) != oneCapture {
		return nil
	}

	pageSize, err := strconv.ParseInt(pageMatch[1], 10, 64)
	if err != nil {
		return nil
	}

	value := func(label string) (int64, bool) {
		pattern := regexp.MustCompile(regexp.QuoteMeta(label) + `:\s+(\d+)\.`)
		match := pattern.FindStringSubmatch(output)
		if len(match) != oneCapture {
			return 0, false
		}

		parsed, parseError := strconv.ParseInt(match[1], 10, 64)

		return parsed, parseError == nil
	}

	stored, ok1 := value("Pages stored in compressor")
	occupied, ok2 := value("Pages occupied by compressor")
	ins, ok3 := value("Swapins")
	outs, ok4 := value("Swapouts")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return nil
	}

	return &VMStat{pageSize, stored, occupied, ins, outs}
}

// SwapUsage contains swap capacity values in bytes.
type SwapUsage struct{ Total, Used, Free int64 }

// ParseSwapUsage parses the macOS vm.swapusage response.
func ParseSwapUsage(output string) *SwapUsage {
	match := swapPattern.FindStringSubmatch(output)
	if len(match) != swapCaptures {
		return nil
	}

	values := make([]int64, swapValues)

	for index, text := range match[1:] {
		value, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil
		}
		values[index] = int64(value * float64(policy.MiB))
	}

	return &SwapUsage{values[0], values[1], values[2]}
}

// CPUUtilization calculates aggregate utilization from cumulative CPU counters.
func CPUUtilization(previous, current CPUState) *float64 {
	if len(previous) == 0 || len(previous) != len(current) || len(current) < 4 {
		return nil
	}

	var total, idle uint64

	for index, after := range current {
		if after < previous[index] {
			return nil
		}

		delta := after - previous[index]
		total += delta
		if index == idleCounterIndex {
			idle += delta
		}
	}

	if total == 0 {
		return nil
	}

	value := float64(total-idle) * percentScale / float64(total)

	return &value
}

// ParseProcessCPU normalizes summed process CPU use by available parallelism.
func ParseProcessCPU(output string, parallelism int) *float64 {
	if parallelism <= 0 {
		return nil
	}

	total := 0.0

	for field := range strings.FieldsSeq(output) {
		value, err := strconv.ParseFloat(strings.TrimSuffix(field, "%"), 64)
		if err != nil || value < 0 {
			return nil
		}
		total += value
	}

	value := min(percentScale, total/float64(parallelism))

	return &value
}
