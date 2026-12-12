package unit_test

import (
	"math"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/evidence"
	"github.com/wahidyankf/hippo/internal/policy"
)

func policySample(at time.Time) policy.Sample {
	return policy.Sample{
		SchemaVersion:                       2,
		MeasuredAt:                          at.UTC().Format(time.RFC3339Nano),
		AvailableNonCompressedEstimateBytes: new(12 * policy.GiB),
		MemoryPressureLevel:                 new(1),
		CompressorAvailable:                 new(true),
		CompressorPayloadBytes:              new(7 * policy.GiB),
		AvailableParallelism:                12,
		CPUUtilizationPercent:               new(20.0),
		DiskFreeBytes:                       new(40 * policy.GiB),
		PageSizeBytes:                       new(int64(16_384)),
		SwapOuts:                            new(int64(0)),
	}
}

func TestEssentialReadingsAndMemoryStates(t *testing.T) {
	t.Parallel()

	healthy := policySample(time.Unix(0, 0))
	if !policy.EssentialReadingsValid(healthy) || policy.MemoryState(healthy, policy.DefaultPolicy()) != "normal" {
		t.Fatal("healthy sample rejected")
	}

	invalid := healthy
	invalid.AvailableNonCompressedEstimateBytes = nil
	if policy.EssentialReadingsValid(invalid) || policy.MemoryState(invalid, policy.DefaultPolicy()) != "critical" {
		t.Fatal("invalid sample accepted")
	}

	critical := healthy
	critical.MemoryPressureLevel = new(4)
	if policy.MemoryState(critical, policy.DefaultPolicy()) != "critical" {
		t.Fatal("critical pressure ignored")
	}

	compressor := healthy
	compressor.Platform = "darwin"
	compressor.Capabilities = []string{"compressor"}
	compressor.CompressorAvailable = new(false)
	if policy.MemoryState(compressor, policy.DefaultPolicy()) != "critical" {
		t.Fatal("compressor failure ignored")
	}

	low := healthy
	low.AvailableNonCompressedEstimateBytes = new(3 * policy.GiB)
	if policy.MemoryState(low, policy.DefaultPolicy()) != "critical" {
		t.Fatal("critical memory ignored")
	}

	warning := healthy
	warning.MemoryPressureLevel = new(2)
	if policy.MemoryState(warning, policy.DefaultPolicy()) != "warning" {
		t.Fatal("warning pressure ignored")
	}

	warning = healthy
	warning.AvailableNonCompressedEstimateBytes = new(8 * policy.GiB)
	if policy.MemoryState(warning, policy.DefaultPolicy()) != "warning" {
		t.Fatal("warning memory ignored")
	}
}

func TestCPUAdmissionBoundaries(t *testing.T) {
	t.Parallel()

	sample := policySample(time.Unix(0, 0))
	sample.CPUUtilizationPercent = new(100 * (1 - 2.0/12))
	if !policy.CPUAdmissionReady(sample, policy.DefaultPolicy()) {
		t.Fatal("ceiling should be inclusive")
	}

	for _, value := range []*float64{nil, new(-1.0), new(101.0), new(math.NaN()), new(math.Inf(1))} {
		sample.CPUUtilizationPercent = value
		if policy.CPUAdmissionReady(sample, policy.DefaultPolicy()) {
			t.Fatal("invalid CPU accepted")
		}
	}

	sample.CPUUtilizationPercent = new(0.0)
	sample.AvailableParallelism = 0
	if policy.CPUAdmissionReady(sample, policy.DefaultPolicy()) {
		t.Fatal("zero parallelism accepted")
	}
	sample.AvailableParallelism = 1
	if !policy.CPUAdmissionReady(sample, policy.DefaultPolicy()) {
		t.Fatal("reserved CPU clamp failed")
	}

	legacy := policy.DefaultPolicy()
	legacy.MaxCPUUtilizationPercent = 0
	sample.AvailableParallelism = 12
	sample.CPUUtilizationPercent = new(80.0)
	if !policy.CPUAdmissionReady(sample, legacy) {
		t.Fatal("reserved CPU fallback rejected safe utilization")
	}
}

func TestResourceAssessmentBranches(t *testing.T) {
	t.Parallel()

	resourcePolicy := policy.DefaultPolicy()
	base := time.Unix(0, 0)
	if got := policy.ResourceAssessment(nil, resourcePolicy); got.Reason != "missing-sample" || got.State != "critical" {
		t.Fatalf("unexpected empty assessment %+v", got)
	}

	missingDisk := policySample(base)
	missingDisk.DiskFreeBytes = nil
	if got := policy.ResourceAssessment([]policy.Sample{missingDisk}, resourcePolicy); !got.StorageBlocked || got.Reason != "disk-unavailable" {
		t.Fatalf("unexpected missing disk %+v", got)
	}

	diskCritical := policySample(base)
	diskCritical.DiskFreeBytes = new(19 * policy.GiB)
	diskCritical.MemoryPressureLevel = new(2)
	if got := policy.ResourceAssessment([]policy.Sample{diskCritical}, resourcePolicy); got.Reason != "disk-critical" || got.State != "critical" {
		t.Fatalf("unexpected critical disk %+v", got)
	}

	diskWarning := policySample(base)
	diskWarning.DiskFreeBytes = new(29 * policy.GiB)
	if got := policy.ResourceAssessment([]policy.Sample{diskWarning}, resourcePolicy); got.Reason != "disk-warning" || got.State != "warning" {
		t.Fatalf("unexpected warning disk %+v", got)
	}
	resourceAssessmentBranchesStep1(t, base, resourcePolicy)
}

// resourceAssessmentBranchesStep1 is one step of TestResourceAssessmentBranches.
func resourceAssessmentBranchesStep1(t *testing.T, base time.Time, resourcePolicy policy.Policy) {
	t.Helper()

	memoryWarning := policySample(base)
	memoryWarning.MemoryPressureLevel = new(2)
	if got := policy.ResourceAssessment([]policy.Sample{memoryWarning}, resourcePolicy); got.Reason != "memory-warning" {
		t.Fatalf("unexpected memory warning %+v", got)
	}

	first, second := policySample(base), policySample(base.Add(15*time.Second))
	second.SwapOuts = new(512 * policy.MiB / 16_384)
	if got := policy.ResourceAssessment([]policy.Sample{first, second}, resourcePolicy); got.Reason != "swap-critical" {
		t.Fatalf("unexpected swap critical %+v", got)
	}

	first, second = policySample(base), policySample(base.Add(15*time.Second))
	first.CompressorPayloadBytes = new(14 * policy.GiB)
	second.CompressorPayloadBytes = new(16 * policy.GiB)
	if got := policy.ResourceAssessment([]policy.Sample{first, second}, resourcePolicy); got.Reason != "compressor-critical" {
		t.Fatalf("unexpected compressor critical %+v", got)
	}

	invalidCurrent := policySample(base)
	invalidCurrent.MeasuredAt = "invalid"
	_ = policy.ResourceAssessment([]policy.Sample{invalidCurrent}, resourcePolicy)
	missingValue := policySample(base)
	missingValue.SwapOuts = nil
	_ = policy.ResourceAssessment([]policy.Sample{missingValue}, resourcePolicy)

	current := policySample(base.Add(2 * time.Second))
	invalidStart := policySample(base)
	invalidStart.MeasuredAt = "invalid"
	nilStart := policySample(base)
	nilStart.SwapOuts = nil
	future := policySample(base.Add(3 * time.Second))
	old := policySample(base.Add(-20 * time.Second))
	_ = policy.ResourceAssessment([]policy.Sample{invalidStart, nilStart, future, old, current}, resourcePolicy)

	decreasing := policySample(base.Add(time.Second))
	decreasing.SwapOuts = new(int64(0))
	increasedStart := policySample(base)
	increasedStart.SwapOuts = new(int64(10))
	_ = policy.ResourceAssessment([]policy.Sample{increasedStart, decreasing}, resourcePolicy)
}

func TestAdmissionPercentileAndReleasePolicies(t *testing.T) {
	t.Parallel()

	base := time.Unix(0, 0)
	samples := []policy.Sample{policySample(base), policySample(base.Add(time.Second)), policySample(base.Add(2 * time.Second))}
	if !policy.AdmissionReady(samples, policy.DefaultPolicy()) {
		t.Fatal("healthy tail rejected")
	}

	samples[2].CPUUtilizationPercent = new(100.0)
	if policy.AdmissionReady(samples, policy.DefaultPolicy()) {
		t.Fatal("busy tail accepted")
	}
	admissionPercentileAndReleasePoliciesStep2(t)

	healthy := policy.ReleaseSummary{
		SchemaVersion:                          2,
		SampleCount:                            3,
		AvailableParallelism:                   12,
		AvailableNonCompressedEstimateMinBytes: 13 * policy.GiB,
		MemoryPressureLevelMax:                 1,
		CompressorAvailableAll:                 true,
		CPUUtilizationP95Percent:               50,
	}

	if !policy.ReleaseHeadroomAvailable(healthy) {
		t.Fatal("healthy release rejected")
	}
	healthyRouted := healthy
	healthyRouted.SchemaVersion = 4
	healthyRouted.RoutedJourneyLatencyP95Ms = policy.ReleaseRoutedLatencyP95BudgetMs
	healthyRouted.RoutedJourneyLatencyMaxMs = policy.ReleaseRoutedLatencyMaxBudgetMs
	if !policy.ReleaseHeadroomAvailable(healthyRouted) {
		t.Fatal("healthy routed release rejected")
	}

	slowRouted := healthyRouted
	admissionPercentileAndReleasePoliciesStep1(t, slowRouted, healthyRouted, healthy, base)
}

// admissionPercentileAndReleasePoliciesStep1 is one step of TestAdmissionPercentileAndReleasePolicies.
func admissionPercentileAndReleasePoliciesStep1(t *testing.T, slowRouted, healthyRouted, healthy policy.ReleaseSummary, base time.Time) {
	t.Helper()

	slowRouted.RoutedJourneyLatencyP95Ms++
	if policy.ReleaseHeadroomAvailable(slowRouted) {
		t.Fatal("slow routed p95 accepted")
	}

	spikyRouted := healthyRouted
	spikyRouted.RoutedJourneyLatencyMaxMs++
	if policy.ReleaseHeadroomAvailable(spikyRouted) {
		t.Fatal("slow routed maximum accepted")
	}

	failedRouted := healthyRouted
	failedRouted.RoutedJourneyFailures = 1
	if policy.ReleaseHeadroomAvailable(failedRouted) {
		t.Fatal("failed routed request accepted")
	}

	invalidParallelism := healthy
	invalidParallelism.AvailableParallelism = 0
	if policy.ReleaseHeadroomAvailable(invalidParallelism) {
		t.Fatal("zero parallelism accepted")
	}

	swapPressure := healthy
	swapPressure.AvailableNonCompressedEstimateMinBytes = 3 * policy.GiB
	swapPressure.SwapOutsDelta = 1024
	if policy.ReleaseHeadroomAvailable(swapPressure) {
		t.Fatal("swap pressure accepted")
	}

	bad := []policy.ReleaseSummary{healthy, healthy, healthy, healthy, healthy, healthy}
	bad[0].SampleCount = 0
	bad[1].AvailableNonCompressedEstimateMinBytes = policy.GiB
	bad[2].MemoryPressureLevelMax = 2
	bad[3].CompressorAvailableAll = false
	bad[4].CPUUtilizationP95Percent = 100
	bad[5].HealthFailures = 1
	for _, summary := range bad {
		if policy.ReleaseHeadroomAvailable(summary) {
			t.Fatalf("unhealthy release accepted %+v", summary)
		}
	}

	memory := policySample(base)
	if !policy.ReleaseMemoryAvailable(memory) {
		t.Fatal("healthy release memory rejected")
	}
	memory.AvailableNonCompressedEstimateBytes = nil
	if policy.ReleaseMemoryAvailable(memory) {
		t.Fatal("missing release memory accepted")
	}
}

// admissionPercentileAndReleasePoliciesStep2 is one step of TestAdmissionPercentileAndReleasePolicies.
func admissionPercentileAndReleasePoliciesStep2(t *testing.T) {
	t.Helper()

	histogram := evidence.NewHistogram(100, 1)
	if evidence.NewHistogram(math.NaN(), 1).Add(1) {
		t.Fatal("histogram with invalid bounds accepted a value")
	}
	if histogram.Add(math.NaN()) || histogram.Add(math.Inf(1)) {
		t.Fatal("invalid histogram values were accepted")
	}
	if histogram.Add(101) {
		t.Fatal("out-of-range histogram value was accepted")
	}
	if _, ok := histogram.Quantile(0); ok {
		t.Fatal("invalid histogram quantile was accepted")
	}
	for _, value := range []float64{3, 1, 2} {
		if !histogram.Add(value) {
			t.Fatalf("valid histogram value %v was rejected", value)
		}
	}
	if got, ok := histogram.Quantile(.5); !ok || got != 2 {
		t.Fatalf("unexpected percentile %v, valid=%t", got, ok)
	}
}

// TestReleaseCPUCeilingForSmallHosts pins where the release CPU ceiling applies. Above two CPUs it always does. A host
// with at most two CPUs cannot reserve two whole CPUs, so only healthy schema 4 or later routed evidence replaces it.
func TestReleaseCPUCeilingForSmallHosts(t *testing.T) {
	t.Parallel()

	busyTwoCPU := policy.ReleaseSummary{
		SchemaVersion:                          4,
		SampleCount:                            3,
		AvailableParallelism:                   2,
		AvailableNonCompressedEstimateMinBytes: 13 * policy.GiB,
		MemoryPressureLevelMax:                 1,
		CompressorAvailableAll:                 true,
		CPUUtilizationP95Percent:               100,
		RoutedJourneyLatencyP95Ms:              policy.ReleaseRoutedLatencyP95BudgetMs,
		RoutedJourneyLatencyMaxMs:              policy.ReleaseRoutedLatencyMaxBudgetMs,
	}
	variant := func(mutate func(*policy.ReleaseSummary)) policy.ReleaseSummary {
		summary := busyTwoCPU
		mutate(&summary)

		return summary
	}
	cpu := func(parallelism int, percent float64) policy.ReleaseSummary {
		return variant(func(summary *policy.ReleaseSummary) {
			summary.AvailableParallelism = parallelism
			summary.CPUUtilizationP95Percent = percent
		})
	}

	for _, test := range []struct {
		name     string
		summary  policy.ReleaseSummary
		accepted bool
	}{
		{"two-CPU host with busy CPU and healthy routed journeys", busyTwoCPU, true},
		{"one-CPU host with busy CPU and healthy routed journeys", cpu(1, 100), true},
		{"routed p95 one millisecond over budget", variant(func(summary *policy.ReleaseSummary) {
			summary.RoutedJourneyLatencyP95Ms++
		}), false},
		{"routed maximum one millisecond over budget", variant(func(summary *policy.ReleaseSummary) {
			summary.RoutedJourneyLatencyMaxMs++
		}), false},
		{"failed routed request", variant(func(summary *policy.ReleaseSummary) {
			summary.RoutedJourneyFailures = 1
		}), false},
		// The routed numbers stay healthy here, so only the schema gate can reject this summary.
		{"schema 3 with healthy routed numbers", variant(func(summary *policy.ReleaseSummary) {
			summary.SchemaVersion = 3
		}), false},
		{"failed health probe", variant(func(summary *policy.ReleaseSummary) {
			summary.HealthFailures = 1
		}), false},
		{"zero CPUs", cpu(0, 100), false},
		{"three-CPU host at its ceiling", cpu(3, 33), true},
		{"three-CPU host above its ceiling", cpu(3, 34), false},
		{"four-CPU host at its ceiling", cpu(4, 50), true},
		{"four-CPU host above its ceiling", cpu(4, 51), false},
	} {
		if got := policy.ReleaseHeadroomAvailable(test.summary); got != test.accepted {
			t.Fatalf("%s: accepted = %t, want %t", test.name, got, test.accepted)
		}
	}
}

// TestReleaseSwapPressureCountsSwapOutsOnly pins the swap clause on every host: swap-outs reject a release only when they
// reach 1024 pages and available memory is under 4 GiB. Fewer swap-outs are incidental. A swap-in reads back a page
// already evicted, so it does not show the release forcing memory out.
func TestReleaseSwapPressureCountsSwapOutsOnly(t *testing.T) {
	t.Parallel()

	summary := func(parallelism int, percent float64, swapIns, swapOuts, available int64) policy.ReleaseSummary {
		return policy.ReleaseSummary{
			SchemaVersion:                          5,
			SampleCount:                            3,
			AvailableParallelism:                   parallelism,
			AvailableNonCompressedEstimateMinBytes: available,
			MemoryPressureLevelMax:                 1,
			CompressorAvailableAll:                 true,
			CPUUtilizationP95Percent:               percent,
			SwapInsDelta:                           swapIns,
			SwapOutsDelta:                          swapOuts,
			RoutedJourneyLatencyP95Ms:              50,
			RoutedJourneyLatencyMaxMs:              100,
		}
	}

	for _, test := range []struct {
		name     string
		summary  policy.ReleaseSummary
		accepted bool
	}{
		{"swap-ins with 3 GiB available", summary(12, 50, 100, 0, 3*policy.GiB), true},
		{"31 swap-outs with 3 GiB available", summary(12, 50, 0, 31, 3*policy.GiB), true},
		{"1023 swap-outs with 3 GiB available", summary(12, 50, 0, 1023, 3*policy.GiB), true},
		{"1024 swap-outs with 3 GiB available", summary(12, 50, 0, 1024, 3*policy.GiB), false},
		{"1024 swap-outs with 4 GiB available", summary(12, 50, 0, 1024, 4*policy.GiB), true},
		{"1024 swap-outs one byte under 4 GiB available", summary(12, 50, 0, 1024, 4*policy.GiB-1), false},
		{"swap-ins and 1024 swap-outs with 3 GiB available", summary(12, 50, 100, 1024, 3*policy.GiB), false},
		{"swap-ins with 1 GiB available is still under the floor", summary(12, 50, 100, 0, policy.GiB), false},
		{"two-CPU busy host with swap-ins and 3 GiB available", summary(2, 100, 100, 0, 3*policy.GiB), true},
		{"two-CPU busy host with 1024 swap-outs and 3 GiB available", summary(2, 100, 0, 1024, 3*policy.GiB), false},
		{"two-CPU busy host with 31 swap-outs and 3 GiB available", summary(2, 100, 0, 31, 3*policy.GiB), true},
	} {
		if got := policy.ReleaseHeadroomAvailable(test.summary); got != test.accepted {
			t.Fatalf("%s: accepted = %t, want %t", test.name, got, test.accepted)
		}
	}
}

// TestReleaseSwapThresholdScalesWithPhysicalMemory pins the swap-out threshold: 4 GiB capped, otherwise 40% of physical
// memory, and exactly 4 GiB when physical memory is absent or not positive. Boundaries are tested one byte either side.
func TestReleaseSwapThresholdScalesWithPhysicalMemory(t *testing.T) {
	t.Parallel()

	host := func(physical, available, swapIns, swapOuts int64) policy.ReleaseSummary {
		return policy.ReleaseSummary{
			SchemaVersion:                          5,
			SampleCount:                            3,
			AvailableParallelism:                   12,
			AvailableNonCompressedEstimateMinBytes: available,
			MemoryPressureLevelMax:                 1,
			CompressorAvailableAll:                 true,
			CPUUtilizationP95Percent:               50,
			PhysicalMemoryBytes:                    physical,
			SwapInsDelta:                           swapIns,
			SwapOutsDelta:                          swapOuts,
			RoutedJourneyLatencyP95Ms:              50,
			RoutedJourneyLatencyMaxMs:              100,
		}
	}
	eightGiBThreshold := 8 * policy.GiB * 2 / 5
	remainderPhysical := 8*policy.GiB + 2
	remainderThreshold := remainderPhysical * 2 / 5

	for _, test := range []struct {
		name     string
		summary  policy.ReleaseSummary
		accepted bool
	}{
		{"8 GiB host at its exact threshold", host(8*policy.GiB, eightGiBThreshold, 0, 1024), true},
		{"8 GiB host one byte under its threshold", host(8*policy.GiB, eightGiBThreshold-1, 0, 1024), false},
		{"8 GiB host with 3.5 GiB available", host(8*policy.GiB, 7*policy.GiB/2, 0, 1024), true},
		{"8 GiB host with 2.5 GiB available", host(8*policy.GiB, 5*policy.GiB/2, 0, 1024), false},
		{"8 GiB host with 31 swap-outs and 2.5 GiB available", host(8*policy.GiB, 5*policy.GiB/2, 0, 31), true},
		{"8 GiB host with 1023 swap-outs and 2.5 GiB available", host(8*policy.GiB, 5*policy.GiB/2, 0, 1023), true},
		{"8 GiB host swap-ins only with 2.5 GiB available", host(8*policy.GiB, 5*policy.GiB/2, 100, 0), true},
		{"8 GiB host swap-ins only below the 2 GiB floor", host(8*policy.GiB, 3*policy.GiB/2, 100, 0), false},
		{"8 GiB host swap-ins and swap-outs with 2.5 GiB available", host(8*policy.GiB, 5*policy.GiB/2, 100, 1024), false},
		{"remainder host at its exact threshold", host(remainderPhysical, remainderThreshold, 0, 1024), true},
		{"remainder host one byte under its threshold", host(remainderPhysical, remainderThreshold-1, 0, 1024), false},
		{"10 GiB host at the 4 GiB cap", host(10*policy.GiB, 4*policy.GiB, 0, 1024), true},
		{"10 GiB host one byte under the 4 GiB cap", host(10*policy.GiB, 4*policy.GiB-1, 0, 1024), false},
		{"12 GiB host one byte under the 4 GiB cap", host(12*policy.GiB, 4*policy.GiB-1, 0, 1024), false},
		{"16 GiB host at the 4 GiB cap", host(16*policy.GiB, 4*policy.GiB, 0, 1024), true},
		{"16 GiB host one byte under the 4 GiB cap", host(16*policy.GiB, 4*policy.GiB-1, 0, 1024), false},
		{"16 GiB host with 5 GiB available is not held to 40%", host(16*policy.GiB, 5*policy.GiB, 0, 1024), true},
		{"16 GiB host with 3.5 GiB available", host(16*policy.GiB, 7*policy.GiB/2, 0, 1024), false},
		{"absent physical memory falls back to 4 GiB", host(0, 7*policy.GiB/2, 0, 1024), false},
		{"absent physical memory at the 4 GiB threshold", host(0, 4*policy.GiB, 0, 1024), true},
		{"absent physical memory one byte under 4 GiB", host(0, 4*policy.GiB-1, 0, 1024), false},
		{"negative physical memory falls back to 4 GiB", host(-1, 7*policy.GiB/2, 0, 1024), false},
		{"maximum physical memory cannot overflow the threshold", host(math.MaxInt64, 4*policy.GiB-1, 0, 1024), false},
		{"maximum physical memory keeps the 4 GiB cap", host(math.MaxInt64, 4*policy.GiB, 0, 1024), true},
	} {
		if got := policy.ReleaseHeadroomAvailable(test.summary); got != test.accepted {
			t.Fatalf("%s: accepted = %t, want %t", test.name, got, test.accepted)
		}
	}
}

func warningAdmissionSamples() []policy.Sample {
	samples := make([]policy.Sample, 16)

	for index := range samples {
		sample := policySample(time.Unix(int64(index), 0))
		level, available, oom := 2, 8*policy.GiB, int64(0)
		sample.Platform = "darwin"
		sample.EffectiveMemoryLimitBytes = 32 * policy.GiB
		sample.AvailableMemoryBytes = &available
		sample.AvailableNonCompressedEstimateBytes = &available
		sample.OOMEvents = &oom
		sample.OOMKillEvents = &oom
		sample.MemoryPressureLevel = &level
		samples[index] = sample
	}

	return samples
}

func TestWarningAdmissionRequiresStableDarwinHeadroom(t *testing.T) {
	t.Parallel()

	resourcePolicy := policy.DefaultPolicy()
	baseline := warningAdmissionSamples()
	if !policy.WarningAdmissionReady(baseline, resourcePolicy) {
		t.Fatal("stable Darwin warning was not admitted")
	}

	short := append([]policy.Sample(nil), baseline[:len(baseline)-1]...)
	if policy.WarningAdmissionReady(short, resourcePolicy) {
		t.Fatal("short warning window was admitted")
	}

	zeroFloor := resourcePolicy
	zeroFloor.WarningAdmissionMemoryBytes = 0
	if policy.WarningAdmissionReady(baseline, zeroFloor) {
		t.Fatal("missing warning floor was admitted")
	}

	cases := map[string]func([]policy.Sample){
		"low memory":              func(samples []policy.Sample) { samples[4].AvailableMemoryBytes = new(7 * policy.GiB) },
		"critical pressure":       func(samples []policy.Sample) { samples[4].MemoryPressureLevel = new(4) },
		"mixed platform":          func(samples []policy.Sample) { samples[4].Platform = "linux" },
		"compressor unavailable":  func(samples []policy.Sample) { samples[4].CompressorAvailable = new(false) },
		"disk below reserve":      func(samples []policy.Sample) { samples[4].DiskFreeBytes = new(29 * policy.GiB) },
		"busy CPU":                func(samples []policy.Sample) { samples[len(samples)-1].CPUUtilizationPercent = new(100.0) },
		"OOM event":               func(samples []policy.Sample) { samples[4].OOMEvents = new(int64(1)) },
		"OOM kill":                func(samples []policy.Sample) { samples[4].OOMKillEvents = new(int64(1)) },
		"swap growth":             func(samples []policy.Sample) { samples[len(samples)-1].SwapOuts = new(128 * policy.MiB / 16_384) },
		"compressor growth":       func(samples []policy.Sample) { samples[len(samples)-1].CompressorPayloadBytes = new(8 * policy.GiB) },
		"normal current pressure": func(samples []policy.Sample) { samples[len(samples)-1].MemoryPressureLevel = new(1) },
	}

	for name, mutate := range cases {
		samples := append([]policy.Sample(nil), baseline...)
		mutate(samples)
		if policy.WarningAdmissionReady(samples, resourcePolicy) {
			t.Errorf("%s was admitted", name)
		}
	}
}

// lineageAnswers is what each lineage says to the three questions profile rules
// ask of it: whether ephemeral work may be admitted degraded under a stable
// warning, whether the last-resort floor applies, and how many owners share
// capacity when nothing configures it. Balanced, constrained, and minimal carry
// v0.8.4's answers; an unset lineage grants no privilege and keeps the share a
// profile of an unknown name was given.
var lineageAnswers = []struct { //nolint:gochecknoglobals // A fixed table that the tests only read.
	lineage  policy.Lineage
	degraded bool
	floor    bool
	shares   int
}{
	{policy.LineageBalanced, true, false, 4},
	{policy.LineageConstrained, false, false, 2},
	{policy.LineageMinimal, false, true, 1},
	{policy.LineageUnset, false, false, 1},
	// A value that is no member gets the same answers as no lineage at all.
	{policy.Lineage(200), false, false, 1},
}

func TestEachLineageAnswersItsThreeQuestions(t *testing.T) {
	t.Parallel()

	for _, row := range lineageAnswers {
		if got := row.lineage.DegradedAdmission(); got != row.degraded {
			t.Errorf("lineage %d DegradedAdmission() = %v, want %v", row.lineage, got, row.degraded)
		}
		if got := row.lineage.LastResortFloor(); got != row.floor {
			t.Errorf("lineage %d LastResortFloor() = %v, want %v", row.lineage, got, row.floor)
		}
		if got := row.lineage.DefaultOwnerShares(); got != row.shares {
			t.Errorf("lineage %d DefaultOwnerShares() = %d, want %d", row.lineage, got, row.shares)
		}
	}
}

func TestBuiltinProfilesCarryTheirLineage(t *testing.T) {
	t.Parallel()

	catalog := policy.BuiltinCatalog()
	for name, want := range map[policy.ProfileName]policy.Lineage{
		"balanced":    policy.LineageBalanced,
		"constrained": policy.LineageConstrained,
		"minimal":     policy.LineageMinimal,
	} {
		if got := catalog.Profiles[name].Lineage; got != want {
			t.Errorf("built-in profile %q has lineage %d, want %d", name, got, want)
		}
	}
	if len(catalog.Profiles) != 3 {
		t.Errorf("the built-in catalog holds %d profiles, want the three that carry a lineage", len(catalog.Profiles))
	}
}

// deriveProfile adds a profile that starts from its parent as configuration
// loading does: a copy of the parent under a new name, which copies the lineage
// along with the thresholds.
func deriveProfile(catalog policy.Catalog, name, parent policy.ProfileName) policy.Profile {
	profile := catalog.Profiles[parent]
	profile.Name = name
	catalog.Profiles[name] = profile

	return profile
}

func TestTheLastResortFloorFollowsTheMinimalLineage(t *testing.T) {
	t.Parallel()

	catalog := policy.BuiltinCatalog()
	deriveProfile(catalog, "local-minimal", "minimal")
	deriveProfile(catalog, "local-minimal-child", "local-minimal")
	alone := deriveProfile(catalog, "local-constrained-alone", "constrained")
	alone.Fallback = ""
	catalog.Profiles["local-constrained-alone"] = alone

	tiny := adaptiveSample(policy.GiB, 200*policy.MiB, 20*policy.GiB, 40*policy.GiB, "unavailable")
	for _, name := range []policy.ProfileName{"minimal", "local-minimal", "local-minimal-child"} {
		resolution, err := catalog.Resolve(name, "ephemeral", tiny)
		if err != nil || resolution.ResolvedProfile != name || resolution.Decision != policy.DecisionRun ||
			resolution.Reason != policy.ReasonNone || resolution.Concurrency != 1 {
			t.Fatalf("profile %q on a tiny machine resolved to %+v error=%v, want itself at concurrency one", name, resolution, err)
		}
		if resolution.Lineage != policy.LineageMinimal {
			t.Errorf("profile %q resolved with lineage %d, want minimal", name, resolution.Lineage)
		}
		// The floor relaxes admission to the critical memory line and the hard disk floor.
		if resolution.Policy.AdmissionMemoryBytes != resolution.Policy.CriticalMemoryBytes ||
			resolution.Policy.DiskWarningBytes != policy.HardDiskFloorBytes {
			t.Errorf("profile %q was admitted at %d bytes of memory and %d of disk, want the relaxed floor",
				name, resolution.Policy.AdmissionMemoryBytes, resolution.Policy.DiskWarningBytes)
		}
	}
	theLastResortFloorFollowsTheMinimalLineageStep1(t, catalog, tiny)
}

// theLastResortFloorFollowsTheMinimalLineageStep1 is one step of TestTheLastResortFloorFollowsTheMinimalLineage.
func theLastResortFloorFollowsTheMinimalLineageStep1(t *testing.T, catalog policy.Catalog, tiny policy.Sample) {
	t.Helper()

	// Strict work never takes the floor, whatever its lineage.
	strict, err := catalog.Resolve("local-minimal", "transactional", tiny)
	if err != nil || strict.Reason != policy.ReasonReplanRequired || strict.Decision != policy.DecisionReplan {
		t.Errorf("strict work on a minimal-lineage profile resolved to %+v error=%v, want replan", strict, err)
	}

	// A profile outside the lineage, with nothing behind it, still has no usable fallback.
	if resolution, resolveError := catalog.Resolve("local-constrained-alone", "ephemeral", tiny); resolveError == nil {
		t.Errorf("a constrained-lineage profile with no fallback resolved to %+v, want no usable fallback", resolution)
	}

	// A request that falls back all the way still ends on the built-in minimal profile.
	fallback, err := catalog.Resolve("balanced", "ephemeral", tiny)
	if err != nil || fallback.ResolvedProfile != "minimal" {
		t.Errorf("a balanced request on a tiny machine resolved to %+v error=%v, want minimal", fallback, err)
	}
}

func TestResolveRefusesAProfileWithNoLineage(t *testing.T) {
	t.Parallel()

	catalog := policy.BuiltinCatalog()
	odd := deriveProfile(catalog, "odd", "balanced")
	odd.Lineage = policy.LineageUnset
	catalog.Profiles["odd"] = odd

	roomy := adaptiveSample(32*policy.GiB, 20*policy.GiB, 100*policy.GiB, 512*policy.GiB, "active")
	if resolution, err := catalog.Resolve("odd", "ephemeral", roomy); err == nil {
		t.Errorf("a profile with no lineage resolved to %+v", resolution)
	}
}
