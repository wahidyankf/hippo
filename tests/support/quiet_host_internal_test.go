package support

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/wahidyankf/hippo/internal/adapters/host"
	"github.com/wahidyankf/hippo/internal/policy"
)

// The e2e fixtures rely on the collector resolving its probes through PATH. If
// it stopped doing so, those scenarios would silently sample the live runner
// again, so this pins the evidence the collector reads through the probes.
//
//nolint:paralleltest // The test sets a process environment variable, which a parallel test may not do.
func TestQuietHostProbesDecideCollectedEvidence(t *testing.T) {
	reading := quietHostProbesDecideCollectedEvidenceStep2(t)
	sample := reading.Sample
	if quietHostProbesDecideCollectedEvidenceMismatch1(sample) || quietHostProbesDecideCollectedEvidenceMismatch2(sample) {
		t.Fatalf("collector did not read the quiet host probes: %+v", sample)
	}
}

// quietHostProbesDecideCollectedEvidenceMismatch1 reports whether one part of a TestQuietHostProbesDecideCollectedEvidence check fails.
func quietHostProbesDecideCollectedEvidenceMismatch1(sample policy.Sample) bool {
	return sample.CPUUtilizationPercent == nil ||
		*sample.CPUUtilizationPercent != 0 ||
		sample.MemoryPressureLevel == nil ||
		*sample.MemoryPressureLevel != 1 ||
		sample.AvailableMemoryBytes == nil ||
		*sample.AvailableMemoryBytes != sample.PhysicalMemoryBytes*80/100
}

// quietHostProbesDecideCollectedEvidenceMismatch2 reports whether one part of a TestQuietHostProbesDecideCollectedEvidence check fails.
func quietHostProbesDecideCollectedEvidenceMismatch2(sample policy.Sample) bool {
	return sample.CompressorPayloadBytes == nil ||
		*sample.CompressorPayloadBytes != 0 ||
		sample.SwapOuts == nil ||
		*sample.SwapOuts != 0 ||
		sample.SwapState != "idle"
}

// quietHostProbesDecideCollectedEvidenceStep2 is one step of TestQuietHostProbesDecideCollectedEvidence.
func quietHostProbesDecideCollectedEvidenceStep2(t *testing.T) host.Reading {
	t.Helper()

	if runtime.GOOS != darwinPlatform {
		t.Skip("only the darwin collector resolves its host probes through PATH")
	}
	driver := &Driver{}
	t.Cleanup(driver.cleanup)
	environment, err := driver.quietHostEnvironment(os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	quietHostProbesDecideCollectedEvidenceStep1(t, environment)

	reading, err := host.SystemCollector{}.Collect(context.Background(), policy.CPUState{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	return reading
}

// quietHostProbesDecideCollectedEvidenceStep1 is one step of TestQuietHostProbesDecideCollectedEvidence.
func quietHostProbesDecideCollectedEvidenceStep1(t *testing.T, environment []string) {
	t.Helper()

	for _, entry := range environment {
		if path, found := strings.CutPrefix(entry, "PATH="); found {
			t.Setenv("PATH", path)
		}
	}
}

// The Linux end-to-end fixtures rely on a test build reading its kernel
// evidence beneath the root the fixture publishes. This pins what the
// collector reads there: an idle CPU on every sample, ample memory, no memory
// pressure, and idle swap.
//
//nolint:paralleltest // The test writes and then runs a fixture executable; a parallel fork could hold it open (ETXTBSY).
func TestQuietLinuxHostDecidesCollectedEvidence(t *testing.T) {
	if runtime.GOOS != linuxPlatform {
		t.Skip("only the Linux collector reads the fixed evidence root")
	}
	driver := &Driver{}
	t.Cleanup(driver.cleanup)
	environment, err := driver.quietHostEnvironment(os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	root := ""
	for _, entry := range environment {
		if value, found := strings.CutPrefix(entry, linuxEvidenceRootEnvironment+"="); found {
			root = value
		}
	}
	if root == "" {
		t.Fatalf("the quiet Linux environment does not name an evidence root")
	}

	collector := host.SystemCollector{ReadFile: host.RootedFileReader(root)}
	reading := policy.Reading{}
	for sample := range 3 {
		reading, err = collector.Collect(context.Background(), reading.CPUState, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if sample == 0 {
			continue
		}
		quietLinuxHostDecidesCollectedEvidenceStep2(t, reading, sample)
	}
	quietLinuxHostDecidesCollectedEvidenceStep1(t, reading)
}

// quietLinuxHostDecidesCollectedEvidenceStep1 is one step of TestQuietLinuxHostDecidesCollectedEvidence.
func quietLinuxHostDecidesCollectedEvidenceStep1(t *testing.T, reading policy.Reading) {
	t.Helper()

	sample := reading.Sample
	if sample.AvailableMemoryBytes == nil || *sample.AvailableMemoryBytes != quietLinuxAvailableBytes ||
		sample.PhysicalMemoryBytes != quietLinuxTotalBytes ||
		sample.MemoryPressureLevel == nil || *sample.MemoryPressureLevel != 1 ||
		sample.SwapState != "idle" {
		t.Fatalf("collector did not read the quiet Linux evidence: %+v", sample)
	}
}

// quietLinuxHostDecidesCollectedEvidenceStep2 is one step of TestQuietLinuxHostDecidesCollectedEvidence.
func quietLinuxHostDecidesCollectedEvidenceStep2(t *testing.T, reading policy.Reading, sample int) {
	t.Helper()

	cpu := reading.Sample.CPUUtilizationPercent
	if cpu == nil || *cpu != 0 {
		t.Fatalf("sample %d CPU=%v, want an idle 0%%", sample, cpu)
	}
}
