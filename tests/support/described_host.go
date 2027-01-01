package support

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wahidyankf/hippo/internal/policy"
)

// The files a described macOS host serves its growing counters through, beside its probes.
const (
	darwinVMStatStream     = "vm_stat.stream"
	darwinCompressorStream = "compressor.stream"
)

const (
	// darwinVMPageBytes is the page size the vm_stat probe declares.
	darwinVMPageBytes = int64(16_384)
	// quietDarwinFreePercent is the free memory the quiet macOS host reports.
	quietDarwinFreePercent = int64(80)
	// quietSwapTotalBytes is the idle swap both quiet hosts report.
	quietSwapTotalBytes  = policy.GiB
	darwinNormalPressure = 1
	wholePercent         = int64(100)
)

// describedHost is the one description of a scenario's host. The zero value is the quiet host. A field is rendered as
// kernel evidence on Linux or as probe answers on macOS, and a renderer refuses a field its kernel has no input for,
// so a scenario never runs against an approximation of its host.
type describedHost struct {
	// kernel is the only system that can present the host, or "" when either can.
	kernel string
	// totalBytes and availableBytes are Linux only: a caller cannot set a Mac's physical memory.
	totalBytes, availableBytes int64
	// availablePercent is the available memory as a share of the host's own.
	availablePercent int64
	swap             *describedSwap
	// swapOutGrowthBytes is what swaps out in each trend window.
	swapOutGrowthBytes int64
	// pressureLevel, compressorPercent, and compressorGrowthPercent are macOS only. The compressor values are shares of
	// physical memory, the payload at the start and its growth in each trend window.
	pressureLevel                              int
	compressorPercent, compressorGrowthPercent int64
	// psiSome, memInfo, and the cgroup values are Linux only.
	psiSome                   int
	memInfo                   string
	cgroupMax                 int64
	cgroupCurrent, cgroupStat string
}

// describedSwap is a host's swap; unreadable is a Linux meminfo with no swap lines.
type describedSwap struct {
	totalBytes, usedBytes int64
	unreadable            bool
}

// hostFiles is a description rendered for one kernel: files with fixed content, and files whose content depends on the
// time since their first read, each keyed by its path below the evidence root or the probe directory.
type hostFiles struct {
	files   map[string]string
	streams map[string]func(time.Duration) string
}

var errCannotExpress = errors.New("this kernel has no input for the described host")

// grown is how much a counter that gains perWindow in each trend window has gained after elapsed.
func grown(perWindow int64, elapsed time.Duration) int64 {
	return int64(float64(perWindow) * elapsed.Seconds() / policy.DefaultPolicy().TrendWindow.Seconds())
}

// render turns the description into the inputs of one kernel. page is the Linux page size, and physical reads the
// macOS physical memory, which only a compressor description needs.
func (described describedHost) render(kernel string, page int64, physical func() (int64, error)) (hostFiles, error) {
	switch {
	case kernel != linuxPlatform && kernel != darwinPlatform:
		return hostFiles{}, fmt.Errorf("%w: unknown kernel %q", errCannotExpress, kernel)
	case described.kernel != "" && described.kernel != kernel:
		return hostFiles{}, fmt.Errorf("%w: a %s host on %s", errCannotExpress, described.kernel, kernel)
	case described.availablePercent < 0 || described.availablePercent > wholePercent:
		return hostFiles{}, fmt.Errorf("%w: %d%% of memory", errCannotExpress, described.availablePercent)
	case kernel == linuxPlatform:
		return described.renderLinux(page)
	default:
		return described.renderDarwin(physical)
	}
}

// requireLinuxExpressible refuses what the Linux collector has no evidence file for, and statements that conflict.
func (described describedHost) requireLinuxExpressible(page int64) error {
	switch {
	case described.pressureLevel != 0 || described.compressorPercent != 0 || described.compressorGrowthPercent != 0:
		return fmt.Errorf("%w: Linux reports no pressure level of its own and no compressor", errCannotExpress)
	case described.swapOutGrowthBytes%page != 0:
		return fmt.Errorf("%w: swap-outs of part of a %d byte page", errCannotExpress, page)
	}

	return errors.Join(described.requireOneStatement(), described.requireWholeKiB())
}

// requireOneStatement refuses two statements of the same memory.
func (described describedHost) requireOneStatement() error {
	memoryStated := described.totalBytes != 0 || described.availableBytes != 0 || described.availablePercent != 0 || described.swap != nil
	switch {
	case described.memInfo != "" && memoryStated:
		return fmt.Errorf("%w: stated meminfo beside a stated size", errCannotExpress)
	case described.availableBytes != 0 && described.availablePercent != 0:
		return fmt.Errorf("%w: two statements of available memory", errCannotExpress)
	}

	return nil
}

// requireWholeKiB refuses a size /proc/meminfo, which counts in KiB, cannot state.
func (described describedHost) requireWholeKiB() error {
	sizes := []int64{described.totalBytes, described.availableBytes}
	if described.swap != nil {
		sizes = append(sizes, described.swap.totalBytes, described.swap.usedBytes)
	}
	for _, size := range sizes {
		if size%1024 != 0 {
			return fmt.Errorf("%w: meminfo counts whole KiB, not %d bytes", errCannotExpress, size)
		}
	}
	return nil
}

// linuxMemInfo is the stated memory and swap as /proc/meminfo, with the quiet host's value for each unstated one.
func (described describedHost) linuxMemInfo() string {
	if described.memInfo != "" {
		return described.memInfo
	}
	total, available := quietLinuxTotalBytes, quietLinuxAvailableBytes
	if described.totalBytes != 0 {
		total = described.totalBytes
	}
	if described.availableBytes != 0 {
		available = described.availableBytes
	}
	if described.availablePercent != 0 {
		available = total * described.availablePercent / wholePercent
	}
	lines := fmt.Sprintf("MemTotal: %d kB\nMemAvailable: %d kB\n", total/1024, available/1024)
	swap := describedSwap{totalBytes: quietSwapTotalBytes}
	if described.swap != nil {
		swap = *described.swap
	}
	if swap.unreadable {
		return lines
	}
	return lines + fmt.Sprintf("SwapTotal: %d kB\nSwapFree: %d kB\n", swap.totalBytes/1024, (swap.totalBytes-swap.usedBytes)/1024)
}

func (described describedHost) renderLinux(page int64) (hostFiles, error) {
	if err := described.requireLinuxExpressible(page); err != nil {
		return hostFiles{}, err
	}
	result := hostFiles{files: maps.Clone(quietLinuxEvidence), streams: map[string]func(time.Duration) string{}}
	result.files["proc/meminfo"] = described.linuxMemInfo()
	if described.psiSome != 0 {
		result.files["proc/pressure/memory"] = fmt.Sprintf(
			"some avg10=%d.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n", described.psiSome)
	}
	if described.cgroupMax != 0 {
		result.files["sys/fs/cgroup/memory.max"] = strconv.FormatInt(described.cgroupMax, 10) + "\n"
	}
	for name, body := range map[string]string{"memory.current": described.cgroupCurrent, "memory.stat": described.cgroupStat} {
		if body != "" {
			result.files["sys/fs/cgroup/"+name] = body
		}
	}
	if growth := described.swapOutGrowthBytes; growth != 0 {
		delete(result.files, "proc/vmstat")
		result.streams["proc/vmstat"] = func(elapsed time.Duration) string {
			return fmt.Sprintf("pswpin 0\npswpout %d\n", grown(growth, elapsed)/page)
		}
	}
	return result, nil
}

// requireDarwinExpressible refuses what no macOS probe can state: the physical memory and CPU count are read by system
// call, and the collector reads no PSI or cgroup evidence.
func (described describedHost) requireDarwinExpressible() error {
	switch {
	case described.totalBytes != 0 || described.availableBytes != 0:
		return fmt.Errorf("%w: a probe states only a share of the Mac's own physical memory", errCannotExpress)
	case described.psiSome != 0 || described.memInfo != "" || described.cgroupMax != 0 ||
		described.cgroupCurrent != "" || described.cgroupStat != "":
		return fmt.Errorf("%w: PSI, meminfo, and cgroups are Linux evidence", errCannotExpress)
	}

	return described.swap.requireSwapUsage()
}

// requireSwapUsage refuses swap that vm.swapusage, which states whole MiB, cannot state. No statement is no refusal.
func (swap *describedSwap) requireSwapUsage() error {
	if swap != nil && (swap.unreadable || swap.totalBytes%policy.MiB != 0 || swap.usedBytes%policy.MiB != 0) {
		return fmt.Errorf("%w: vm.swapusage states whole MiB that can be read", errCannotExpress)
	}

	return nil
}

func memoryPressureProbe(freePercent int64) string {
	return fmt.Sprintf(`if [ "$*" = "-Q" ]; then echo "System-wide memory free percentage: %d%%"; exit 0; fi
exec /usr/bin/memory_pressure "$@"`, freePercent)
}

// sysctlProbe answers the collector's sysctl queries; payload is the command that prints the compressor's bytes.
func sysctlProbe(swap describedSwap, level int, payload string) string {
	mib := func(bytes int64) int64 { return bytes / policy.MiB }
	return fmt.Sprintf(`if [ "$1" = "-n" ] && [ "$#" -eq 2 ]; then
	case "$2" in
	vm.swapusage) echo "total = %d.00M  used = %d.00M  free = %d.00M  (encrypted)"; exit 0 ;;
	kern.memorystatus_vm_pressure_level) echo %d; exit 0 ;;
	vm.compressor_available) echo 1; exit 0 ;;
	vm.compressor_bytes_used) %s; exit 0 ;;
	esac
fi
exec /usr/sbin/sysctl "$@"`, mib(swap.totalBytes), mib(swap.usedBytes), mib(swap.totalBytes-swap.usedBytes), level, payload)
}

func vmStatReport(swapOutPages int64) string {
	return fmt.Sprintf("Mach Virtual Memory Statistics: (page size of %d bytes)\n"+
		"Pages stored in compressor: 0.\nPages occupied by compressor: 0.\nSwapins: 0.\nSwapouts: %d.\n",
		darwinVMPageBytes, swapOutPages)
}

// printFixed is the probe body that prints a report which does not change.
func printFixed(report string) string {
	quoted := []string{}
	for line := range strings.Lines(report) {
		quoted = append(quoted, strconv.Quote(strings.TrimSuffix(line, "\n")))
	}
	return "printf '%s\\n' " + strings.Join(quoted, " ")
}

// printStream is the probe command that prints what the stream beside the probe holds now.
func printStream(name string) string { return `/bin/cat "$(dirname "$0")/` + name + `"` }

// quietProbes are the macOS probes of the quiet host.
func quietProbes() map[string]string {
	return map[string]string{
		"ps": `if [ "$*" = "-A -o %cpu=" ]; then echo 0.0; exit 0; fi
exec /bin/ps "$@"`,
		darwinMemoryPressureTool: memoryPressureProbe(quietDarwinFreePercent),
		darwinVMStatTool:         printFixed(vmStatReport(0)),
		darwinSysctlTool:         sysctlProbe(describedSwap{totalBytes: quietSwapTotalBytes}, darwinNormalPressure, "echo 0"),
	}
}

func (described describedHost) renderDarwin(physical func() (int64, error)) (hostFiles, error) {
	if err := described.requireDarwinExpressible(); err != nil {
		return hostFiles{}, err
	}
	result := hostFiles{files: quietProbes(), streams: map[string]func(time.Duration) string{}}
	if described.availablePercent != 0 {
		result.files[darwinMemoryPressureTool] = memoryPressureProbe(described.availablePercent)
	}
	swap, level, payload := describedSwap{totalBytes: quietSwapTotalBytes}, darwinNormalPressure, "echo 0"
	if described.swap != nil {
		swap = *described.swap
	}
	if described.pressureLevel != 0 {
		level = described.pressureLevel
	}
	if described.compressorPercent != 0 || described.compressorGrowthPercent != 0 {
		memory, err := physical()
		if err != nil {
			return hostFiles{}, fmt.Errorf("read physical memory: %w", err)
		}
		start, growth := memory*described.compressorPercent/wholePercent, memory*described.compressorGrowthPercent/wholePercent
		result.streams[darwinCompressorStream] = func(elapsed time.Duration) string {
			return strconv.FormatInt(start+grown(growth, elapsed), 10) + "\n"
		}
		payload = printStream(darwinCompressorStream)
	}
	result.files[darwinSysctlTool] = sysctlProbe(swap, level, payload)
	if growth := described.swapOutGrowthBytes; growth != 0 {
		result.streams[darwinVMStatStream] = func(elapsed time.Duration) string {
			return vmStatReport(grown(growth, elapsed) / darwinVMPageBytes)
		}
		result.files[darwinVMStatTool] = printStream(darwinVMStatStream)
	}
	return result, nil
}

// darwinPhysicalBytes reads this Mac's physical memory, as the collector does.
func darwinPhysicalBytes() (int64, error) {
	output, err := exec.CommandContext(context.Background(), "/usr/sbin/sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(output)), 10, 64)
}

// describedEnvironment publishes the described host for this kernel and returns environment naming it for a compiled
// run. The files live, and the streams are served, until the scenario is cleaned up. A system other than Linux and
// macOS keeps the environment unchanged for the quiet host and refuses any other.
func (driver *Driver) describedEnvironment(described describedHost, environment []string) ([]string, error) {
	if runtime.GOOS != linuxPlatform && runtime.GOOS != darwinPlatform && described == (describedHost{}) {
		return environment, nil
	}
	rendered, err := described.render(runtime.GOOS, int64(os.Getpagesize()), darwinPhysicalBytes)
	if err != nil {
		return nil, err
	}
	directory, err := driver.temporaryRoot()
	if err != nil {
		return nil, err
	}
	if err = driver.publishHostFiles(directory, rendered); err != nil {
		return nil, err
	}
	if runtime.GOOS == darwinPlatform {
		return withProbesOnPath(directory, environment), nil
	}
	// /proc/stat is a stream of its own: an idle CPU is a delta between two reads, not a function of time.
	stop, err := serveIdleCPU(filepath.Join(directory, "proc", "stat"))
	if err != nil {
		return nil, err
	}
	driver.stops = append(driver.stops, stop)

	return append(environment, linuxEvidenceRootEnvironment+"="+directory), nil
}

// publishHostFiles writes the rendered files below directory and serves the streams. A macOS file is a probe to run.
func (driver *Driver) publishHostFiles(directory string, rendered hostFiles) error {
	mode, header, footer := os.FileMode(0o600), "", ""
	if runtime.GOOS == darwinPlatform {
		mode, header, footer = 0o700, "#!/bin/sh\n", "\n"
	}
	for name, body := range rendered.files {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(header+body+footer), mode); err != nil {
			return err
		}
	}
	for name, content := range rendered.streams {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		var first time.Time
		stop, err := serveFIFO(path, func() string {
			if first.IsZero() {
				first = time.Now()
			}
			return content(time.Since(first))
		})
		if err != nil {
			return err
		}
		driver.stops = append(driver.stops, stop)
	}
	return nil
}

// withProbesOnPath returns environment with directory first on PATH.
func withProbesOnPath(directory string, environment []string) []string {
	path := os.Getenv("PATH")
	result := make([]string, 0, len(environment)+1)
	for _, entry := range environment {
		if value, found := strings.CutPrefix(entry, "PATH="); found {
			path = value

			continue
		}
		result = append(result, entry)
	}

	return append(result, "PATH="+directory+string(os.PathListSeparator)+path)
}

// serveFIFO publishes path as a FIFO that answers each read with what next returns then. It is synchronised on the
// reads themselves, and it puts a fresh FIFO at path before it writes an answer, so a reader that has not yet seen the
// end of one answer can never receive a second one. The returned stop ends the server; the reader must be gone by then.
func serveFIFO(path string, next func() string) (func(), error) {
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		return nil, err
	}
	stopping := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for serving := true; serving; {
			serving = answerOneRead(path, stopping, next)
		}
	}()

	return func() {
		close(stopping)
		releaseServer(path, finished)
	}, nil
}

// answerOneRead blocks until a reader opens path, then answers it from next. It reports whether to keep serving.
func answerOneRead(path string, stopping <-chan struct{}, next func() string) bool {
	// Opening the write side blocks until a reader opens the FIFO.
	writer, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	defer func() {
		_ = writer.Close() //nolint:errcheck // The fake closes its own pipe ends; a close failure does not change what the test observes.
	}()
	select {
	case <-stopping:
		return false
	default:
	}
	if errors.Join(syscall.Mkfifo(path+".next", 0o600), os.Rename(path+".next", path)) != nil {
		return false
	}
	_, _ = writer.WriteString(next()) //nolint:errcheck // A reader that went away just ends this round.

	return true
}

// releaseServer opens the read side, without blocking, until the server has ended. A server blocked opening the write
// side waits for a reader, and it may wait on a FIFO newer than the one last opened, so one open may not reach it.
func releaseServer(path string, finished <-chan struct{}) {
	for {
		release, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return
		}
		select {
		case <-finished:
			_ = release.Close() //nolint:errcheck // The test is done with this descriptor; closing it cannot change what was already checked.

			return
		case <-time.After(time.Millisecond):
			_ = release.Close() //nolint:errcheck // The test is done with this descriptor; closing it cannot change what was already checked.
		}
	}
}
