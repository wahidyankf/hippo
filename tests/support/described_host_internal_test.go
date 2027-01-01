package support

import (
	"context"
	"maps"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/host"
	"github.com/wahidyankf/hippo/internal/policy"
)

const fixturePageBytes = int64(4096)

func fixturePhysical() (int64, error) { return 32 * policy.GiB, nil }

func rendered(t *testing.T, described describedHost, kernel string) hostFiles {
	t.Helper()
	files, err := described.render(kernel, fixturePageBytes, fixturePhysical)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestAnUndescribedHostRendersAsTheQuietHost(t *testing.T) {
	t.Parallel()

	for kernel, want := range map[string]map[string]string{linuxPlatform: quietLinuxEvidence, darwinPlatform: quietHostProbes} {
		got := rendered(t, describedHost{}, kernel)
		if !maps.Equal(got.files, want) || len(got.streams) != 0 {
			t.Fatalf("%s: rendered %q with %d streams, want the quiet host", kernel, got.files, len(got.streams))
		}
	}
}

func TestADescribedLinuxHostRendersAsKernelEvidence(t *testing.T) {
	t.Parallel()

	files := rendered(t, describedHost{
		kernel: linuxPlatform, totalBytes: 4 * policy.GiB, availableBytes: 64 * policy.MiB,
		swap: &describedSwap{totalBytes: 8 * policy.GiB, usedBytes: policy.GiB}, psiSome: 25,
	}, linuxPlatform)
	memory, err := host.ParseMemInfo(files.files["proc/meminfo"])
	if err != nil || memory != (host.LinuxMemory{Total: 4 * policy.GiB, Available: 64 * policy.MiB, SwapTotal: 8 * policy.GiB, SwapFree: 7 * policy.GiB}) {
		t.Fatalf("meminfo=%+v err=%v", memory, err)
	}
	psi, err := host.ParsePSI(files.files["proc/pressure/memory"])
	if err != nil || psi.SomeAvg10 != 25 || psi.FullAvg10 != 0 {
		t.Fatalf("psi=%+v err=%v", psi, err)
	}
}

// counterAt is the value a growing counter must show after some time.
type counterAt struct {
	elapsed time.Duration
	want    int64
}

func TestADescribedLinuxHostRendersItsCgroupAndGrowingCounters(t *testing.T) {
	t.Parallel()

	files := rendered(t, describedHost{
		cgroupMax: 2 * policy.GiB, cgroupCurrent: "10\n", cgroupStat: "inactive_file 1\n",
		swapOutGrowthBytes: 128 * policy.MiB,
	}, linuxPlatform)
	if files.files["sys/fs/cgroup/memory.max"] != "2147483648\n" || files.files["sys/fs/cgroup/memory.current"] != "10\n" ||
		files.files["sys/fs/cgroup/memory.stat"] != "inactive_file 1\n" {
		t.Fatalf("cgroup files=%q", files.files)
	}
	stream := files.streams["proc/vmstat"]
	window := 128 * policy.MiB / fixturePageBytes
	for _, row := range []counterAt{{0, 0}, {15 * time.Second, window}, {30 * time.Second, 2 * window}} {
		if _, outs := host.ParseLinuxVMStat(stream(row.elapsed)); outs != row.want {
			t.Fatalf("swap-outs after %s = %d pages, want %d", row.elapsed, outs, row.want)
		}
	}
}

func TestALinuxHostWithoutOrWithUnreadableSwapAndAShareOfMemory(t *testing.T) {
	t.Parallel()

	none := rendered(t, describedHost{swap: &describedSwap{}, availablePercent: 1}, linuxPlatform)
	memory, err := host.ParseMemInfo(none.files["proc/meminfo"])
	if err != nil || memory.SwapTotal != 0 || memory.Available != quietLinuxTotalBytes/100/1024*1024 {
		t.Fatalf("meminfo=%+v err=%v", memory, err)
	}
	unreadable := rendered(t, describedHost{swap: &describedSwap{unreadable: true}}, linuxPlatform)
	if strings.Contains(unreadable.files["proc/meminfo"], "Swap") {
		t.Fatalf("unreadable swap still has swap lines: %q", unreadable.files["proc/meminfo"])
	}
	raw := "MemTotal: 8 kB\nMemAvailable: 4 kB\n"
	if got := rendered(t, describedHost{memInfo: raw}, linuxPlatform).files["proc/meminfo"]; got != raw {
		t.Fatalf("meminfo=%q, want the stated evidence", got)
	}
}

func TestADescribedDarwinHostRendersAsProbes(t *testing.T) {
	t.Parallel()

	files := rendered(t, describedHost{
		pressureLevel: 2, availablePercent: 1, compressorPercent: 40, compressorGrowthPercent: 4,
		swap: &describedSwap{totalBytes: 8 * policy.GiB, usedBytes: policy.GiB}, swapOutGrowthBytes: 160 * policy.MiB,
	}, darwinPlatform)
	for probe, want := range map[string]string{
		darwinSysctlTool:         "kern.memorystatus_vm_pressure_level) echo 2;",
		darwinMemoryPressureTool: "free percentage: 1%",
	} {
		if !strings.Contains(files.files[probe], want) {
			t.Fatalf("%s=%q, want %q", probe, files.files[probe], want)
		}
	}
	usage := host.ParseSwapUsage(files.files[darwinSysctlTool])
	if usage == nil || *usage != (host.SwapUsage{Total: 8 * policy.GiB, Used: policy.GiB, Free: 7 * policy.GiB}) {
		t.Fatalf("swap usage=%+v", usage)
	}
	physical := 32 * policy.GiB
	payload := files.streams[darwinCompressorStream]
	for _, row := range []counterAt{{0, physical * 40 / 100}, {15 * time.Second, physical*40/100 + physical*4/100}} {
		if got := strings.TrimSpace(payload(row.elapsed)); got != strconv.FormatInt(row.want, 10) {
			t.Fatalf("payload after %s = %s, want %d", row.elapsed, got, row.want)
		}
	}
	parsed := host.ParseVMStat(files.streams[darwinVMStatStream](15 * time.Second))
	if parsed == nil || parsed.SwapOuts != 160*policy.MiB/parsed.PageSizeBytes {
		t.Fatalf("vm_stat=%+v", parsed)
	}
}

func TestARendererRefusesWhatItsKernelCannotExpress(t *testing.T) {
	t.Parallel()

	rows := []struct {
		name, kernel string
		described    describedHost
	}{
		{"darwin total memory", darwinPlatform, describedHost{totalBytes: policy.GiB}},
		{"darwin available bytes", darwinPlatform, describedHost{availableBytes: policy.GiB}},
		{"darwin PSI", darwinPlatform, describedHost{psiSome: 10}},
		{"darwin cgroup", darwinPlatform, describedHost{cgroupMax: policy.GiB}},
		{"darwin cgroup usage", darwinPlatform, describedHost{cgroupCurrent: "1\n"}},
		{"darwin meminfo", darwinPlatform, describedHost{memInfo: "MemTotal: 1 kB\n"}},
		{"darwin unreadable swap", darwinPlatform, describedHost{swap: &describedSwap{unreadable: true}}},
		{"darwin part of a MiB of swap", darwinPlatform, describedHost{swap: &describedSwap{totalBytes: 1}}},
		{"darwin a Linux host", darwinPlatform, describedHost{kernel: linuxPlatform}},
		{"linux pressure level", linuxPlatform, describedHost{pressureLevel: 2}},
		{"linux compressor", linuxPlatform, describedHost{compressorPercent: 40}},
		{"linux compressor growth", linuxPlatform, describedHost{compressorGrowthPercent: 4}},
		{"linux a macOS host", linuxPlatform, describedHost{kernel: darwinPlatform}},
		{"linux part of a KiB", linuxPlatform, describedHost{totalBytes: policy.GiB + 1}},
		{"linux part of a page", linuxPlatform, describedHost{swapOutGrowthBytes: 1}},
		{"two memory statements", linuxPlatform, describedHost{availablePercent: 1, availableBytes: policy.GiB}},
		{"meminfo beside a size", linuxPlatform, describedHost{memInfo: "x", totalBytes: policy.GiB}},
		{"share above the whole", linuxPlatform, describedHost{availablePercent: 101}},
		{"unknown kernel", "windows", describedHost{psiSome: 1}},
	}
	for _, row := range rows {
		if files, err := row.described.render(row.kernel, fixturePageBytes, fixturePhysical); err == nil {
			t.Errorf("%s was rendered as %q", row.name, files.files)
		}
	}
}

// The published host must reach the collector of the running kernel, with counters that advance between readings.
//
//nolint:paralleltest // The test sets a process environment variable and runs fixture executables it wrote.
func TestAPublishedHostDecidesCollectedEvidence(t *testing.T) {
	described := describedHost{swapOutGrowthBytes: 160 * policy.MiB}
	driver := &Driver{}
	t.Cleanup(driver.cleanup)
	environment, err := driver.describedEnvironment(described, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	first, second := collectTwice(t, environment)
	if first.SwapOuts == nil || second.SwapOuts == nil || *second.SwapOuts <= *first.SwapOuts {
		t.Fatalf("swap-outs did not advance: first=%v second=%v", first.SwapOuts, second.SwapOuts)
	}
}

// collectTwice samples the host that environment publishes, as the built binary would find it.
func collectTwice(t *testing.T, environment []string) (policy.Sample, policy.Sample) {
	t.Helper()
	collector := host.SystemCollector{}
	for _, entry := range environment {
		if path, found := strings.CutPrefix(entry, "PATH="); found && runtime.GOOS == darwinPlatform {
			t.Setenv("PATH", path)
		}
		if root, found := strings.CutPrefix(entry, linuxEvidenceRootEnvironment+"="); found {
			collector.ReadFile = host.RootedFileReader(root)
		}
	}
	first, err := collector.Collect(context.Background(), policy.CPUState{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	second, err := collector.Collect(context.Background(), first.CPUState, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	return first.Sample, second.Sample
}
