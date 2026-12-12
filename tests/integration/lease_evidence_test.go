package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/tests/support/runtimewiring"

	"github.com/wahidyankf/hippo/internal/adapters/evidence"
	guard "github.com/wahidyankf/hippo/internal/adapters/runtime"
	"github.com/wahidyankf/hippo/internal/policy"
)

func marshalJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}

	return data
}

// readOwnerDocument decodes an owner document into a map the test can edit, and fails the test on a document that is
// unreadable or decodes to null, which would leave the map nil.
func readOwnerDocument(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var owner map[string]any
	if err = json.Unmarshal(data, &owner); err != nil {
		t.Fatal(err)
	}
	if owner == nil {
		t.Fatalf("owner document %s decodes to null", path)
	}

	return owner
}

func TestHeavyLeaseLifecycleAndInheritance(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	session, err := runtimewiring.AcquireSession(context.Background(), root, "", "ephemeral", time.Second)
	if err != nil || session == nil || session.Inherited {
		t.Fatalf("acquire failed: session=%+v error=%v", session, err)
	}

	if !guard.InheritedSession(root, session.Token) || guard.InheritedSession(root, "") || guard.InheritedSession(root, "wrong") {
		t.Fatal("inheritance validation failed")
	}
	heavyLeaseLifecycleAndInheritanceStep1(t, root, session)
}

// heavyLeaseLifecycleAndInheritanceStep1 is one step of TestHeavyLeaseLifecycleAndInheritance.
func heavyLeaseLifecycleAndInheritanceStep1(t *testing.T, root string, session *guard.Session) {
	t.Helper()

	inherited, err := runtimewiring.AcquireSession(context.Background(), root, session.Token, "ephemeral", 0)
	if err != nil || inherited == nil || !inherited.Inherited {
		t.Fatalf("inherit failed: %+v %v", inherited, err)
	}

	deferred, err := runtimewiring.AcquireSession(context.Background(), root, "wrong", "ephemeral", 0)
	if err != nil || deferred != nil {
		t.Fatalf("second owner was not deferred: %+v %v", deferred, err)
	}

	if err := guard.ReleaseSession(root, inherited); err != nil {
		t.Fatal(err)
	}
	if err := guard.ReleaseSession(root, session); err != nil {
		t.Fatal(err)
	}
	if err := guard.ReleaseSession(root, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCoordinationModeLifecycleAcrossConcurrentServices(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	const owners = 12

	sessions := make(chan *guard.Session, owners)
	errorsFound := make(chan error, owners)
	var wait sync.WaitGroup
	for range owners {
		wait.Go(func() {
			coordinationModeLifecycleAcrossConcurrentServicesStep2(root, errorsFound, sessions)
		})
	}
	wait.Wait()
	close(sessions)
	close(errorsFound)

	for err := range errorsFound {
		t.Error(err)
	}
	if t.Failed() {
		return
	}

	markerPath := filepath.Join(root, "coordination-mode.json")
	marker := map[string]any{}
	data, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &marker); err != nil {
		t.Fatal(err)
	}
	if marker["schemaVersion"] != float64(1) || marker["mode"] != "exclusive" {
		t.Fatalf("unexpected marker: %s", data)
	}

	owned := make([]*guard.Session, 0, owners)
	for session := range sessions {
		owned = append(owned, session)
	}
	if len(owned) != owners {
		t.Fatalf("acquired %d service sessions, want %d", len(owned), owners)
	}
	coordinationModeLifecycleAcrossConcurrentServicesStep1(t, owned, root, markerPath)
}

// coordinationModeLifecycleAcrossConcurrentServicesStep1 is one step of TestCoordinationModeLifecycleAcrossConcurrentServices.
func coordinationModeLifecycleAcrossConcurrentServicesStep1(t *testing.T, owned []*guard.Session, root, markerPath string) {
	t.Helper()

	var err error

	for _, session := range owned[:len(owned)-1] {
		if err = guard.ReleaseSession(root, session); err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(markerPath); err != nil {
			t.Fatalf("active coordination marker disappeared: %v", err)
		}
	}
	if err = guard.ReleaseSession(root, owned[len(owned)-1]); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(markerPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("idle coordination marker remained: %v", err)
	}
}

// coordinationModeLifecycleAcrossConcurrentServicesStep2 is one step of TestCoordinationModeLifecycleAcrossConcurrentServices.
func coordinationModeLifecycleAcrossConcurrentServicesStep2(root string, errorsFound chan error, sessions chan *guard.Session) {
	session, err := runtimewiring.AcquireSession(context.Background(), root, "", policy.TaskService, time.Second)
	if err != nil {
		errorsFound <- err

		return
	}
	if session == nil {
		errorsFound <- errors.New("service admission was deferred")

		return
	}

	sessions <- session
}

func TestCoordinationMarkerRejectsIncompatibleOrMalformedState(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		marker           string
		protocolMismatch bool
	}{
		{name: "future schema", marker: `{"schemaVersion":2,"mode":"exclusive"}`, protocolMismatch: true},
		{name: "unknown mode", marker: `{"schemaVersion":1,"mode":"unknown"}`, protocolMismatch: true},
		{name: "unknown field", marker: `{"schemaVersion":1,"mode":"exclusive","extra":true}`},
		{name: "duplicate mode", marker: `{"schemaVersion":1,"mode":"reservation","mode":"exclusive"}`},
		{name: "multiple values", marker: `{"schemaVersion":1,"mode":"exclusive"} {}`},
		{name: "invalid JSON", marker: `{`},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			markerPath := filepath.Join(root, "coordination-mode.json")
			if err := os.WriteFile(markerPath, []byte(testCase.marker), 0o600); err != nil {
				t.Fatal(err)
			}

			session, err := runtimewiring.AcquireSession(context.Background(), root, "", policy.TaskEphemeral, 0)
			if err == nil || session != nil {
				t.Fatalf("incompatible marker was accepted: session=%+v error=%v", session, err)
			}
			if guard.IsCoordinationProtocolMismatch(err) != testCase.protocolMismatch {
				t.Fatalf("protocol mismatch classification=%t, want %t: %v", guard.IsCoordinationProtocolMismatch(err), testCase.protocolMismatch, err)
			}

			data, readError := os.ReadFile(markerPath)
			if readError != nil {
				t.Fatal(readError)
			}
			if string(data) != testCase.marker {
				t.Fatalf("marker changed from %q to %q", testCase.marker, data)
			}
		})
	}
}

func TestReservationCoordinationRejectsEveryCompatibilityClassAsProtocolMismatch(t *testing.T) { //nolint:tparallel // The class cases share one coordination root, so they run in turn rather than contend for its lock.
	t.Parallel()

	root := t.TempDir()
	marker := []byte("{\"schemaVersion\":1,\"mode\":\"reservation\"}\n")
	markerPath := filepath.Join(root, "coordination-mode.json")
	if err := os.WriteFile(markerPath, marker, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, class := range []policy.TaskClass{policy.TaskEphemeral, policy.TaskTransactional, policy.TaskService} { //nolint:paralleltest // The class cases share one coordination root, so they run in turn rather than contend for its lock.
		t.Run(string(class), func(t *testing.T) {
			session, err := runtimewiring.AcquireSession(context.Background(), root, "", class, 0)
			if err == nil || session != nil {
				t.Fatalf("reservation coordination admitted %s: session=%+v error=%v", class, session, err)
			}
			if !guard.IsCoordinationProtocolMismatch(err) {
				t.Fatalf("%s returned a non-protocol error: %v", class, err)
			}
			if !strings.Contains(err.Error(), "reservation mode is active") {
				t.Fatalf("%s deferral was not actionable: %v", class, err)
			}
		})
	}

	data, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(marker) {
		t.Fatalf("reservation marker changed from %q to %q", marker, data)
	}
}

func TestMalformedHeavyLeaseRemainsFailClosed(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		owner            string
		protocolMismatch bool
	}{
		{name: "invalid JSON", owner: `{`},
		{name: "unsupported schema", owner: `{"schemaVersion":2,"pid":2147483647}`, protocolMismatch: true},
	}

	for _, testCase := range testCases {
		malformedHeavyLeaseRemainsFailClosedStep1(t, testCase)
	}
}

// malformedHeavyLeaseRemainsFailClosedStep1 is one step of TestMalformedHeavyLeaseRemainsFailClosed.
func malformedHeavyLeaseRemainsFailClosedStep1(t *testing.T, testCase struct {
	name             string
	owner            string
	protocolMismatch bool
},
) {
	t.Helper()

	t.Run(testCase.name, func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		heavyPath := filepath.Join(root, "heavy.lock")
		if err := os.Mkdir(heavyPath, 0o700); err != nil {
			t.Fatal(err)
		}
		ownerPath := filepath.Join(heavyPath, "owner.json")
		if err := os.WriteFile(ownerPath, []byte(testCase.owner), 0o600); err != nil {
			t.Fatal(err)
		}

		session, err := runtimewiring.AcquireSession(context.Background(), root, "", policy.TaskEphemeral, 0)
		if err == nil || session != nil {
			t.Fatalf("unverifiable heavy lease did not fail closed: session=%+v error=%v", session, err)
		}
		if guard.IsCoordinationProtocolMismatch(err) != testCase.protocolMismatch {
			t.Fatalf("protocol mismatch classification=%t, want %t: %v", guard.IsCoordinationProtocolMismatch(err), testCase.protocolMismatch, err)
		}
		if description := guard.DescribeHeavyLease(root); !strings.Contains(description, "cannot be verified") {
			t.Fatalf("unverifiable owner diagnostic was not actionable: %q", description)
		}

		data, readError := os.ReadFile(ownerPath)
		if readError != nil {
			t.Fatal(readError)
		}
		if string(data) != testCase.owner {
			t.Fatalf("unverifiable heavy owner changed from %q to %q", testCase.owner, data)
		}
		if _, readError := os.Stat(filepath.Join(root, "coordination-mode.json")); !errors.Is(readError, os.ErrNotExist) {
			t.Fatalf("failed acquisition mutated the coordination marker: %v", readError)
		}
	})
}

func TestHeavyLeaseRejectsInvalidReleaseAndReclaimsStaleOwner(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	lock := filepath.Join(root, "heavy.lock")
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}

	marker := map[string]any{"schemaVersion": 1, "pid": 2_147_483_647, "token": "stale"}
	data := marshalJSON(t, marker)
	if err := os.WriteFile(filepath.Join(lock, "owner.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	session, err := runtimewiring.AcquireSession(context.Background(), root, "", "ephemeral", time.Second)
	if err != nil || session == nil {
		t.Fatalf("stale reclaim failed: %+v %v", session, err)
	}

	invalid := *session
	invalid.Path = filepath.Join(root, "other")
	if guard.ReleaseSession(root, &invalid) == nil {
		t.Fatal("invalid path release accepted")
	}

	ownerPath := filepath.Join(lock, "owner.json")
	owner := readOwnerDocument(t, ownerPath)
	owner["token"] = "other"
	ownerData := marshalJSON(t, owner)
	if err := os.WriteFile(ownerPath, ownerData, 0o600); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}
	if guard.ReleaseSession(root, session) == nil {
		t.Fatal("foreign owner release accepted")
	}

	owner["token"] = session.Token
	ownerData = marshalJSON(t, owner)
	if err := os.WriteFile(ownerPath, ownerData, 0o600); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}
	if err := guard.ReleaseSession(root, session); err != nil {
		t.Fatal(err)
	}
}

func TestPortLeaseLifecycleValidationAndStaleRecovery(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if _, err := runtimewiring.AcquirePortLease(root, 10, "owner", 20, 30); err == nil {
		t.Fatal("out-of-range port accepted")
	}

	if _, err := runtimewiring.AcquirePortLease(root, 25, "INVALID", 20, 30); err == nil {
		t.Fatal("invalid owner accepted")
	}

	lease, err := runtimewiring.AcquirePortLease(root, 25, "first-owner", 20, 30)
	if err != nil {
		t.Fatal(err)
	}

	if _, acquirePortLeaseError := runtimewiring.AcquirePortLease(root, 25, "second-owner", 20, 30); acquirePortLeaseError == nil {
		t.Fatal("live collision accepted")
	}
	invalid := *lease
	invalid.Path = filepath.Join(root, "invalid")
	if guard.ReleasePortLease(root, &invalid) == nil {
		t.Fatal("invalid release accepted")
	}
	portLeaseLifecycleValidationAndStaleRecoveryStep1(t, lease, root)
}

// portLeaseLifecycleValidationAndStaleRecoveryStep1 is one step of TestPortLeaseLifecycleValidationAndStaleRecovery.
func portLeaseLifecycleValidationAndStaleRecoveryStep1(t *testing.T, lease *guard.PortLease, root string) {
	t.Helper()

	ownerPath := filepath.Join(lease.Path, "owner.json")
	owner := readOwnerDocument(t, ownerPath)
	owner["owner"] = "other"
	data := marshalJSON(t, owner)
	if writeFileError := os.WriteFile(ownerPath, data, 0o600); writeFileError != nil {
		t.Fatalf("os.WriteFile: %v", writeFileError)
	}
	if guard.ReleasePortLease(root, lease) == nil {
		t.Fatal("foreign port release accepted")
	}

	owner["owner"] = lease.Owner
	data = marshalJSON(t, owner)
	if writeFileError := os.WriteFile(ownerPath, data, 0o600); writeFileError != nil {
		t.Fatalf("os.WriteFile: %v", writeFileError)
	}
	if releasePortLeaseError := guard.ReleasePortLease(root, lease); releasePortLeaseError != nil {
		t.Fatal(releasePortLeaseError)
	}
	if releasePortLeaseError := guard.ReleasePortLease(root, nil); releasePortLeaseError != nil {
		t.Fatal(releasePortLeaseError)
	}

	stalePath := filepath.Join(root, "26.lock")
	if mkdirError := os.Mkdir(stalePath, 0o700); mkdirError != nil {
		t.Fatalf("os.Mkdir: %v", mkdirError)
	}
	stale := marshalJSON(t, map[string]any{"schemaVersion": 1, "pid": 2_147_483_647, "port": 26, "owner": "stale"})
	if writeFileError := os.WriteFile(filepath.Join(stalePath, "owner.json"), stale, 0o600); writeFileError != nil {
		t.Fatalf("os.WriteFile: %v", writeFileError)
	}

	replacement, err := runtimewiring.AcquirePortLease(root, 26, "replacement", 20, 30)
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.ReleasePortLease(root, replacement); err != nil {
		t.Fatal(err)
	}
}

func TestEvidenceLifecycleSummaryAndCleanup(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Unix(2_000_000, 0)
	if err := evidence.Cleanup(root, now); err != nil {
		t.Fatal(err)
	}
	evidenceLifecycleSummaryAndCleanupStep3(t, root, now)

	writer, err := evidence.NewRunWriter(root, evidence.Identifier("integration/test", now, os.Getpid()), evidence.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	evidenceLifecycleSummaryAndCleanupStep2(t, writer)
	evidenceLifecycleSummaryAndCleanupStep1(t, writer)

	if _, err := writer.Finalize("ephemeral", evidence.OutcomePassed, 0); err == nil {
		t.Fatal("second finalize accepted")
	}
}

// evidenceLifecycleSummaryAndCleanupStep1 is one step of TestEvidenceLifecycleSummaryAndCleanup.
func evidenceLifecycleSummaryAndCleanupStep1(t *testing.T, writer *evidence.RunWriter) {
	t.Helper()

	summary, err := writer.Finalize("ephemeral", evidence.OutcomePassed, 1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.SchemaVersion != 5 ||
		summary.SampleCount != 2 ||
		summary.CompressorAvailableAll ||
		summary.SwapInsDelta != 1 ||
		summary.SwapOutsDelta != 1 ||
		summary.HealthFailures != 1 ||
		summary.ResolvedProfile != "minimal" ||
		summary.ConfigHash != "config-hash" {
		t.Fatalf("unexpected summary %+v", summary)
	}
}

// evidenceLifecycleSummaryAndCleanupStep2 is one step of TestEvidenceLifecycleSummaryAndCleanup.
func evidenceLifecycleSummaryAndCleanupStep2(t *testing.T, writer *evidence.RunWriter) {
	t.Helper()

	writer.SetContext(policy.Resolution{
		RequestedProfile: "balanced",
		ResolvedProfile:  "minimal",
		FallbackChain:    []policy.ProfileName{"balanced", "minimal"},
		Concurrency:      1,
	}, "config-hash")

	one := int64(1)
	two := int64(2)
	levelOne := 1
	levelTwo := 2
	yes := true
	compressorUnavailable := false
	cpuOne, cpuTwo := 10.0, 20.0

	first := policy.Sample{
		AvailableParallelism:                8,
		AvailableNonCompressedEstimateBytes: &two,
		MemoryPressureLevel:                 &levelOne,
		CompressorAvailable:                 &yes,
		CompressorPayloadBytes:              &one,
		CPUUtilizationPercent:               &cpuOne,
		DiskFreeBytes:                       &two,
		SwapIns:                             &one,
		SwapOuts:                            &one,
		SwapFreeBytes:                       &two,
	}
	second := policy.Sample{
		AvailableParallelism:                8,
		AvailableNonCompressedEstimateBytes: &one,
		MemoryPressureLevel:                 &levelTwo,
		CompressorAvailable:                 &compressorUnavailable,
		CompressorPayloadBytes:              &two,
		CPUUtilizationPercent:               &cpuTwo,
		DiskFreeBytes:                       &one,
		SwapIns:                             &two,
		SwapOuts:                            &two,
		SwapFreeBytes:                       &one,
	}

	if appendError := writer.Append(first); appendError != nil {
		t.Fatal(appendError)
	}
	if appendError := writer.Append(second); appendError != nil {
		t.Fatal(appendError)
	}
}

// evidenceLifecycleSummaryAndCleanupStep3 is one step of TestEvidenceLifecycleSummaryAndCleanup.
func evidenceLifecycleSummaryAndCleanupStep3(t *testing.T, root string, now time.Time) {
	t.Helper()

	old := filepath.Join(root, "old.jsonl")
	summaryOld := filepath.Join(root, "old.summary.json")
	preserve := filepath.Join(root, "preserve.jsonl")
	for _, path := range []string{old, summaryOld, preserve} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		stale := now.Add(-31 * 24 * time.Hour)
		if err := os.Chtimes(path, stale, stale); err != nil {
			t.Fatalf("os.Chtimes: %v", err)
		}
	}

	if err := evidence.Cleanup(root, now, preserve); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("expired evidence retained")
	}
	if _, err := os.Stat(summaryOld); !os.IsNotExist(err) {
		t.Fatal("expired summary retained")
	}
	if _, err := os.Stat(preserve); err != nil {
		t.Fatal("preserved evidence removed")
	}
}

func TestEvidenceCleanupPreservesCoordinationProtocolFiles(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Unix(2_000_000, 0)
	coordinationLock := filepath.Join(root, "coordination.lock")
	coordinationMarker := filepath.Join(root, "coordination-mode.json")
	expiredEvidence := filepath.Join(root, "expired.jsonl")
	for path, content := range map[string]string{
		coordinationLock:   "",
		coordinationMarker: `{"schemaVersion":1,"mode":"exclusive"}`,
		expiredEvidence:    "{}\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		stale := now.Add(-31 * 24 * time.Hour)
		if err := os.Chtimes(path, stale, stale); err != nil {
			t.Fatal(err)
		}
	}

	if err := evidence.Cleanup(root, now); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{coordinationLock, coordinationMarker} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("coordination protocol file %q was removed: %v", filepath.Base(path), err)
		}
	}
	if _, err := os.Stat(expiredEvidence); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired evidence remained: %v", err)
	}
}

func TestEvidenceCleanupBoundsAtomicTemporaryRetentionWithoutApplyingTheInactiveCap(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Unix(2_000_000, 0)
	fresh := filepath.Join(root, ".coordination-mode-fresh.tmp")
	future := filepath.Join(root, ".reservations-future.tmp")
	boundary := filepath.Join(root, ".coordination-mode-boundary.tmp")
	largeFresh := filepath.Join(root, ".reservations-large.tmp")
	for _, path := range []string{fresh, future, boundary, largeFresh} {
		if err := os.WriteFile(path, []byte("temporary\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(largeFresh, 51*1024*1024); err != nil {
		t.Fatal(err)
	}
	for path, modified := range map[string]time.Time{
		fresh:      now.Add(-time.Hour + time.Nanosecond),
		future:     now.Add(time.Minute),
		boundary:   now.Add(-time.Hour),
		largeFresh: now,
	} {
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}

	if err := evidence.Cleanup(root, now); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{fresh, future, largeFresh} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("fresh atomic temporary %q was removed: %v", filepath.Base(path), err)
		}
	}
	if _, err := os.Stat(boundary); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("atomic temporary at the retention boundary remained: %v", err)
	}
}

func TestServiceSessionsDoNotHoldTheHeavyLease(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	service, err := runtimewiring.AcquireSession(context.Background(), root, "", "service", time.Second)
	if err != nil || service == nil {
		t.Fatalf("service acquire failed: session=%+v error=%v", service, err)
	}

	if _, statError := os.Stat(filepath.Join(root, "heavy.lock")); !os.IsNotExist(statError) {
		t.Fatal("a service session took the heavy-work lease")
	}
	heavy, err := runtimewiring.AcquireSession(context.Background(), root, "", "ephemeral", time.Second)
	if err != nil || heavy == nil {
		t.Fatalf("heavy work was deferred by a live service: session=%+v error=%v", heavy, err)
	}
	serviceSessionsDoNotHoldTheHeavyLeaseStep1(t, root, service, heavy)
}

// serviceSessionsDoNotHoldTheHeavyLeaseStep1 is one step of TestServiceSessionsDoNotHoldTheHeavyLease.
func serviceSessionsDoNotHoldTheHeavyLeaseStep1(t *testing.T, root string, service, heavy *guard.Session) {
	t.Helper()

	if !guard.InheritedSession(root, service.Token) {
		t.Fatal("a service child could not inherit its own session")
	}
	if !guard.InheritedSession(root, heavy.Token) {
		t.Fatal("a heavy child could not inherit its own session")
	}

	second, err := runtimewiring.AcquireSession(context.Background(), root, "", "service", time.Second)
	if err != nil || second == nil {
		t.Fatalf("a concurrent service was deferred: session=%+v error=%v", second, err)
	}
	if second.Token == service.Token {
		t.Fatal("concurrent services shared one session token")
	}

	for _, owned := range []*guard.Session{service, second, heavy} {
		if releaseError := guard.ReleaseSession(root, owned); releaseError != nil {
			t.Fatal(releaseError)
		}
	}

	if guard.InheritedSession(root, service.Token) {
		t.Fatal("a released service session stayed inheritable")
	}
}

func TestHeavyLeaseDeferralDescribesItsHolder(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	holder, err := runtimewiring.AcquireSession(context.Background(), root, "", "ephemeral", time.Second)
	if err != nil || holder == nil {
		t.Fatalf("acquire failed: session=%+v error=%v", holder, err)
	}

	deferred, err := runtimewiring.AcquireSession(context.Background(), root, "", "ephemeral", 200*time.Millisecond)
	if err != nil || deferred != nil {
		t.Fatalf("second heavy owner was not deferred: %+v %v", deferred, err)
	}

	description := guard.DescribeHeavyLease(root)
	if !strings.Contains(description, "heavy-work lease") ||
		!strings.Contains(description, strconv.Itoa(os.Getpid())) ||
		!strings.Contains(description, "ephemeral") {
		t.Fatalf("deferral description did not name the holder: %q", description)
	}
	if err := guard.ReleaseSession(root, holder); err != nil {
		t.Fatal(err)
	}

	if empty := guard.DescribeHeavyLease(root); !strings.Contains(empty, "no live") {
		t.Fatalf("released lease was still described as held: %q", empty)
	}
}

func TestDescribeHeavyLeaseReportsNullOwnerDocumentAsUnverifiable(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	owner := filepath.Join(root, "heavy.lock", "owner.json")
	if err := os.MkdirAll(filepath.Dir(owner), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(owner, []byte("null\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	description := guard.DescribeHeavyLease(root)
	if !strings.Contains(description, "cannot be verified") {
		t.Fatalf("a null owner document was described as %q", description)
	}
}

func TestDescribeHeavyLeaseReportsEmptyOwnerDocumentAsUnverifiable(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	owner := filepath.Join(root, "heavy.lock", "owner.json")
	if err := os.MkdirAll(filepath.Dir(owner), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(owner, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	description := guard.DescribeHeavyLease(root)
	if !strings.Contains(description, "cannot be verified") {
		t.Fatalf("an empty owner document was described as %q", description)
	}
}

// A lease record whose class this version has no member for is read, not refused, so that a record a later version
// wrote can still be described; whether the record is acceptable is decided afterwards and stays decided.
func TestExclusiveStatusKeepsRefusingASessionRecordWhoseClassHasNoMember(t *testing.T) {
	t.Parallel()

	for name, class := range map[string]any{"batch": "batch", "empty": "", "absent": nil} {
		exclusiveStatusKeepsRefusingASessionRecordWhoseClassHasNoMemberStep1(t, name, class)
	}
}

// exclusiveStatusKeepsRefusingASessionRecordWhoseClassHasNoMemberStep1 is one step of TestExclusiveStatusKeepsRefusingASessionRecordWhoseClassHasNoMember.
func exclusiveStatusKeepsRefusingASessionRecordWhoseClassHasNoMemberStep1(t *testing.T, name string, class any) {
	t.Helper()

	t.Run(name, func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		session, err := runtimewiring.AcquireSession(context.Background(), root, "", policy.TaskService, time.Second)
		if err != nil || session == nil {
			t.Fatalf("acquire service session: session=%v error=%v", session != nil, err)
		}
		defer func() { _ = guard.ReleaseSession(root, session) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
		record := readOwnerDocument(t, session.RecordPath)
		if class == nil {
			delete(record, "class")
		} else {
			record["class"] = class
		}
		forged := append(marshalJSON(t, record), '\n')
		if err = os.WriteFile(session.RecordPath, forged, 0o600); err != nil {
			t.Fatal(err)
		}

		_, statusError := guard.ExclusiveStatus(context.Background(), root)
		if statusError == nil || guard.IsCoordinationProtocolMismatch(statusError) ||
			!strings.Contains(statusError.Error(), "session record is invalid") {
			t.Fatalf("a session record of class %q was not refused as invalid: %v", name, statusError)
		}
		after, readError := os.ReadFile(session.RecordPath)
		if readError != nil || !bytes.Equal(after, forged) {
			t.Fatalf("status changed the refused record: %q error=%v", after, readError)
		}
	})
}

func TestHeavyLeaseDescriptionKeepsTheClassTheOwnerRecorded(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		class any
		want  string
	}{
		"a class with no member": {"batch", "(class batch)"},
		"a class that is absent": {nil, "(class unknown)"},
		"a class that is empty":  {"", "(class unknown)"},
		"a member":               {"service", "(class service)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			owner := map[string]any{"schemaVersion": 1, "pid": os.Getpid()}
			if test.class != nil {
				owner["class"] = test.class
			}
			path := filepath.Join(root, "heavy.lock", "owner.json")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(marshalJSON(t, owner), '\n'), 0o600); err != nil {
				t.Fatal(err)
			}

			if description := guard.DescribeHeavyLease(root); !strings.Contains(description, test.want) {
				t.Fatalf("the lease was described as %q, want it to say %s", description, test.want)
			}
		})
	}
}
