package unit_test

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	resourceconfig "github.com/wahidyankf/hippo/internal/adapters/config"

	"github.com/wahidyankf/hippo/internal/adapters/host"
	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
)

func TestMacOSMetricParsers(t *testing.T) {
	t.Parallel()

	if value := host.ParseAvailableEstimate("System-wide memory free percentage: 65%", 32*policy.GiB); value == nil ||
		*value != 20*policy.GiB+policy.GiB*8/10 {
		t.Fatalf("unexpected estimate %v", value)
	}

	for _, text := range []string{"missing", "System-wide memory free percentage: 101%"} {
		if host.ParseAvailableEstimate(text, 32*policy.GiB) != nil {
			t.Fatalf("accepted %q", text)
		}
	}
	if host.ParseAvailableEstimate("System-wide memory free percentage: 999999999999999999999999999999999999%", 32*policy.GiB) != nil {
		t.Fatal("overflowing memory percentage accepted")
	}
	macOSMetricParsersStep2(t)
	macOSMetricParsersStep1(t)
}

// macOSMetricParsersStep1 is one step of TestMacOSMetricParsers.
func macOSMetricParsersStep1(t *testing.T) {
	t.Helper()

	if host.ParseVMStat("page size of 4096 bytes\nSwapouts: 1.\n") != nil {
		t.Fatal("VM stat with missing counters accepted")
	}

	invalidVM := "page size of 4096 bytes\nPages stored in compressor: 999999999999999999999999.\nPages occupied by compressor: 1.\nSwapins: 1.\nSwapouts: 1.\n"
	if host.ParseVMStat(invalidVM) != nil {
		t.Fatal("overflowing VM counter accepted")
	}

	swap := host.ParseSwapUsage("total = 4096.00M  used = 2562.38M  free = 1533.62M")
	if swap == nil || swap.Total != 4096*policy.MiB || math.Abs(float64(swap.Used)-2562.38*float64(policy.MiB)) > 1 {
		t.Fatalf("unexpected swap %+v", swap)
	}
	if host.ParseSwapUsage("missing") != nil || host.ParseSwapUsage("total = badM used = 1M free = 1M") != nil || host.ParseSwapUsage("total = 999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999M used = 1M free = 1M") != nil {
		t.Fatal("malformed swap accepted")
	}
}

// macOSMetricParsersStep2 is one step of TestMacOSMetricParsers.
func macOSMetricParsersStep2(t *testing.T) {
	t.Helper()

	vmStats := host.ParseVMStat("Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages stored in compressor: 10.\nPages occupied by compressor: 5.\nSwapins: 3.\nSwapouts: 4.\n")
	if vmStats == nil ||
		vmStats.PageSizeBytes != 16_384 ||
		vmStats.CompressorStoredPages != 10 ||
		vmStats.CompressorOccupiedPages != 5 ||
		vmStats.SwapIns != 3 ||
		vmStats.SwapOuts != 4 {
		t.Fatalf("unexpected vm stat %+v", vmStats)
	}
	if host.ParseVMStat("missing") != nil || host.ParseVMStat("page size of bad bytes") != nil || host.ParseVMStat("page size of 999999999999999999999999 bytes") != nil {
		t.Fatal("malformed VM stat accepted")
	}
}

func TestCPUParsersAndEvidenceRoot(t *testing.T) {
	t.Parallel()

	if value := host.CPUUtilization(policy.CPUState{10, 0, 10, 70, 10}, policy.CPUState{20, 0, 20, 140, 20}); value == nil || *value != 30 {
		t.Fatalf("unexpected CPU %v", value)
	}

	for _, pair := range [][2]policy.CPUState{{nil, {1, 2, 3, 4}}, {{2, 0, 0, 0}, {1, 0, 0, 0}}, {{1, 1, 1, 1}, {1, 1, 1, 1}}} {
		if host.CPUUtilization(pair[0], pair[1]) != nil {
			t.Fatal("invalid CPU counters accepted")
		}
	}
	cpuParsersAndEvidenceRootChecks(t)
}

// cpuParsersAndEvidenceRootChecks is the checks TestCPUParsersAndEvidenceRoot makes.
func cpuParsersAndEvidenceRootChecks(t *testing.T) {
	t.Helper()

	if value := host.ParseProcessCPU("120.0 60.0 0.0", 12); value == nil || *value != 15 {
		t.Fatalf("unexpected process CPU %v", value)
	}
	if host.ParseProcessCPU("bad", 12) != nil || host.ParseProcessCPU("1", 0) != nil || host.ParseProcessCPU("-1", 4) != nil {
		t.Fatal("invalid process CPU accepted")
	}
	if value := host.ParseProcessCPU("", 4); value == nil || *value != 0 {
		t.Fatalf("unexpected empty process CPU %v", value)
	}

	if root := resourceconfig.DefaultEvidenceRoot(map[string]string{"HIPPO_ROOT": "/generic/root"}); root != "/generic/root" {
		t.Fatalf("unexpected root %q", root)
	}
}

// refusedHostProbe is a host file or probe the operating system will not let
// hippo read, the way an unreadable /proc entry or a denied sysctl fails.
func refusedHostProbe(path string) error {
	return &fs.PathError{Op: "open", Path: path, Err: syscall.EACCES}
}

func TestUnreadableHostEvidenceNamesItsReason(t *testing.T) {
	t.Parallel()

	// A host hippo cannot read leaves it nothing to admit against. That is its
	// own published reason, not a supervision failure, and a caller's stop that
	// cut a probe short is not an unreadable host.
	collector := host.SystemCollector{
		ReadFile: func(path string) ([]byte, error) { return nil, refusedHostProbe(path) },
		Run: func(_ context.Context, name string, _ ...string) ([]byte, error) {
			return nil, refusedHostProbe(name)
		},
	}
	_, err := collector.Collect(context.Background(), nil, t.TempDir())
	failure, classified := errors.AsType[status.Failure](err)
	if !classified || failure.Code != status.CodeHostUnreadable || failure.Status() != status.GuardFailed {
		t.Fatalf("unreadable host evidence reported %v, want %s", err, status.CodeHostUnreadable)
	}
	if !strings.HasPrefix(failure.Message, "collecting host evidence: ") {
		t.Fatalf("the reason does not say what could not be read: %q", failure.Message)
	}

	ctx, cancel := context.WithCancel(context.Background())
	stopping := host.SystemCollector{
		ReadFile: func(path string) ([]byte, error) {
			cancel()

			return nil, refusedHostProbe(path)
		},
		Run: func(_ context.Context, name string, _ ...string) ([]byte, error) {
			cancel()

			return nil, refusedHostProbe(name)
		},
	}
	_, err = stopping.Collect(ctx, nil, t.TempDir())
	if _, classified = errors.AsType[status.Failure](err); classified || !errors.Is(err, context.Canceled) {
		t.Fatalf("a probe cut short by cancellation reported %v, want the cancellation", err)
	}
}

func TestRootedFileReaderReadsKernelPathsBeneathItsRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "proc"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "proc", "meminfo"), []byte("rooted"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := host.RootedFileReader(root)

	if data, err := read("/proc/meminfo"); err != nil || string(data) != "rooted" {
		t.Fatalf("rooted read returned %q error=%v", data, err)
	}
	if _, err := read("/proc/stat"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("evidence absent beneath the root must stay absent, got %v", err)
	}
	if data, err := read("/../proc/meminfo"); err != nil || string(data) != "rooted" {
		t.Fatalf("a path climbing above / escaped the root: %q error=%v", data, err)
	}
}

func TestCgroupAvailableMemoryExcludesInactiveFileCache(t *testing.T) {
	t.Parallel()

	// The kernel reclaims the inactive file list first, so it is not usage:
	// the cgroup's working set is memory.current less inactive_file, the
	// figure the kubelet's node-pressure eviction uses.
	const (
		hostAvailable = 22 * policy.GiB
		limit         = 6 * policy.GiB
	)
	pageCache := []byte("anon 122880\nfile 6438256640\nactive_file 0\ninactive_file 6438256640\n")

	for _, test := range []struct {
		name                string
		memAvailable, limit int64
		current, stat       []byte
		want                int64
	}{
		// The container reproduction: a cgroup full of cache it can drop.
		{"inactive file cache is available", hostAvailable, limit, []byte("6441140224\n"), pageCache, limit - 2883584},
		// The hosted-runner reading: no memory.max, so MemAvailable binds.
		{
			"host availability still caps the cgroup", 14 * policy.GiB, 16 * policy.GiB, []byte("13352443904\n"),
			[]byte("inactive_file 11884974080\n"), 14 * policy.GiB,
		},
		{"no memory.stat keeps the whole usage", hostAvailable, limit, []byte("1073741824\n"), nil, 5 * policy.GiB},
		{
			"a malformed inactive_file keeps the whole usage", hostAvailable, limit, []byte("1073741824\n"),
			[]byte("inactive_file lots\n"), 5 * policy.GiB,
		},
		{
			"cache above usage never exceeds the limit", hostAvailable, limit, []byte("1048576\n"),
			[]byte("inactive_file 2097152\n"), limit,
		},
		{
			"usage above the limit floors at zero", hostAvailable, limit, []byte("7516192768\n"),
			[]byte("inactive_file 0\n"), 0,
		},
		{"no memory.current leaves MemAvailable", hostAvailable, limit, nil, pageCache, hostAvailable},
		{"no effective limit leaves MemAvailable", hostAvailable, 0, []byte("1073741824\n"), pageCache, hostAvailable},
	} {
		if got := host.CgroupAvailableMemory(test.memAvailable, test.limit, test.current, test.stat); got != test.want {
			t.Errorf("%s: available %d, want %d", test.name, got, test.want)
		}
	}
}
