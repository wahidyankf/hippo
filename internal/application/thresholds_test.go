package application_test

import (
	"context"
	"testing"

	"github.com/wahidyankf/hippo/internal/application"
	"github.com/wahidyankf/hippo/internal/policy"
)

// TestObservationAppliesCoordinationThresholds proves the status path resolves
// the profile and then applies the coordination knobs: a floor above the
// available memory warns where the legacy bound stays normal, and the resolved
// policy carries both knobs.
func TestObservationAppliesCoordinationThresholds(t *testing.T) {
	t.Parallel()

	fixture := newObservationFixture()
	fixture.memory = policy.MemoryPolicy{WarningPercent: 50, WarningFloorBytes: 25 * policy.GiB}
	fixture.swapMultiple = 2
	view, code, err := observationServices(fixture).Observe(context.Background(), application.StatusRequest{DiskPath: "disk", Source: "hippo"})
	if err != nil || code != 0 {
		t.Fatalf("code=%d error=%v", code, err)
	}
	if view.Resource.State != policy.StateWarning || view.Resource.Reason != "memory-warning" {
		t.Fatalf("state %q reason %q, want warning memory-warning", view.Resource.State, view.Resource.Reason)
	}
	if view.Profile.Policy.WarningMemoryPercent != 50 ||
		view.Profile.Policy.WarningMemoryFloorBytes != 25*policy.GiB ||
		view.Profile.Policy.SwapUsedMaxMultiple != 2 {
		t.Fatalf("resolved policy lost the coordination knobs: %+v", view.Profile.Policy)
	}
}

// TestObservationKeepsLegacyThresholdsWithoutKnobs proves a coordination
// without knobs observes the legacy bounds on the same sample.
func TestObservationKeepsLegacyThresholdsWithoutKnobs(t *testing.T) {
	t.Parallel()

	fixture := newObservationFixture()
	view, code, err := observationServices(fixture).Observe(context.Background(), application.StatusRequest{DiskPath: "disk", Source: "hippo"})
	if err != nil || code != 0 {
		t.Fatalf("code=%d error=%v", code, err)
	}
	if view.Resource.State != policy.StateNormal || view.Resource.Reason != "normal" {
		t.Fatalf("state %q reason %q, want a normal admission", view.Resource.State, view.Resource.Reason)
	}
}

// swapWarningSample is the observation fixture's sample on a 7618 MiB Linux host
// with 6 GiB available and 18431 MiB of swap, holding the given swap in use.
func swapWarningSample(used int64) policy.Sample {
	sample := newObservationFixture().sample
	available, total, free := 6*policy.GiB, 18431*policy.MiB, 18431*policy.MiB-used
	sample.Platform = "linux"
	sample.Capabilities = []string{"cgroup-v2", "memory-psi"}
	sample.PhysicalMemoryBytes = 7618 * policy.MiB
	sample.EffectiveMemoryLimitBytes = 7618 * policy.MiB
	sample.AvailableMemoryBytes = &available
	sample.SwapTotalBytes = &total
	sample.SwapUsedBytes = &used
	sample.SwapFreeBytes = &free
	sample.SwapState = "idle"

	return sample
}

// TestObservationAppliesSwapWarningFromCoordination proves the status path
// applies coordination.swapUsedWarningMiB: swap in use one MiB above the declared
// value warns with memory-swap, and the resolved policy carries the level.
func TestObservationAppliesSwapWarningFromCoordination(t *testing.T) {
	t.Parallel()

	fixture := newObservationFixture()
	fixture.sample = swapWarningSample(12289 * policy.MiB)
	fixture.swapWarningMiB = 12288
	view, code, err := observationServices(fixture).Observe(context.Background(), application.StatusRequest{DiskPath: "disk", Source: "hippo"})
	if err != nil || code != 0 {
		t.Fatalf("code=%d error=%v", code, err)
	}
	if view.Resource.State != policy.StateWarning || view.Resource.Reason != "memory-swap" {
		t.Fatalf("state %q reason %q, want warning memory-swap", view.Resource.State, view.Resource.Reason)
	}
	if view.Profile.Policy.SwapUsedWarningMiB != 12288 {
		t.Fatalf("resolved policy lost the swap warning level: %+v", view.Profile.Policy)
	}
}

// TestObservationKeepsSwapStateNormalWithoutWarningKey proves deep swap in use
// is not a state on the status path when coordination.swapUsedWarningMiB is absent.
func TestObservationKeepsSwapStateNormalWithoutWarningKey(t *testing.T) {
	t.Parallel()

	fixture := newObservationFixture()
	fixture.sample = swapWarningSample(18000 * policy.MiB)
	view, code, err := observationServices(fixture).Observe(context.Background(), application.StatusRequest{DiskPath: "disk", Source: "hippo"})
	if err != nil || code != 0 {
		t.Fatalf("code=%d error=%v", code, err)
	}
	if view.Resource.State != policy.StateNormal || view.Resource.Reason != "normal" {
		t.Fatalf("state %q reason %q, want a normal admission without the key", view.Resource.State, view.Resource.Reason)
	}
}
