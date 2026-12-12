package runtime_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/tests/support/runtimewiring"

	guard "github.com/wahidyankf/hippo/internal/adapters/runtime"
	"github.com/wahidyankf/hippo/internal/policy"
)

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestExclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwner(t *testing.T) {
	root, heavy := exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep5(t)
	defer func() { _ = guard.ReleaseSession(root, heavy) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	service := exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep4(t, root)
	defer func() { _ = guard.ReleaseSession(root, service) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	before := exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep3(t, root, heavy, service)

	totals, err := guard.ExclusiveStatus(context.Background(), root)
	if exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerMismatch1(totals, err) || exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerMismatch2(totals) {
		t.Fatalf("exclusive totals=%+v error=%v", totals, err)
	}
	exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep1(t, totals, before)
}

// exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerMismatch1 reports whether one part of a TestExclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwner check fails.
func exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerMismatch1(totals guard.ReservationTotals, err error) bool {
	return err != nil ||
		totals.SchemaVersion != 5 ||
		totals.Mode != "exclusive" ||
		totals.ActiveOwners != 2 ||
		totals.WaitingOwners != 0
}

// exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerMismatch2 reports whether one part of a TestExclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwner check fails.
func exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerMismatch2(totals guard.ReservationTotals) bool {
	return totals.Ephemeral != 1 ||
		totals.Service != 1 ||
		totals.Transactional != 0 ||
		totals.LegacyEntries != 2 ||
		len(totals.Owners) != 2
}

// exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep3 is one step of TestExclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwner.
func exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep3(t *testing.T, root string, heavy, service *guard.Session) map[string][]byte {
	t.Helper()

	paths := []string{
		filepath.Join(root, "coordination-mode.json"),
		filepath.Join(root, "heavy.lock", "owner.json"),
		heavy.RecordPath,
		service.RecordPath,
	}
	before := make(map[string][]byte, len(paths))
	exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep2(t, paths, before)

	return before
}

// exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep4 is one step of TestExclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwner.
func exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep4(t *testing.T, root string) *guard.Session {
	t.Helper()

	service, err := runtimewiring.AcquireSession(context.Background(), root, "", policy.TaskService, time.Second)
	if err != nil || service == nil {
		t.Fatalf("acquire service session: session=%v error=%v", service != nil, err)
	}

	return service
}

// exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep5 is one step of TestExclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwner.
func exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep5(t *testing.T) (string, *guard.Session) {
	t.Helper()

	root := t.TempDir()
	heavy, err := runtimewiring.AcquireSession(context.Background(), root, "", policy.TaskEphemeral, time.Second)
	if err != nil || heavy == nil {
		t.Fatalf("acquire heavy session: session=%v error=%v", heavy != nil, err)
	}

	return root, heavy
}

// exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep1 is one step of TestExclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwner.
func exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep1(t *testing.T, totals guard.ReservationTotals, before map[string][]byte) {
	t.Helper()

	for _, owner := range totals.Owners {
		if owner.State != "active" || !owner.Legacy || owner.RunID == "" {
			t.Fatalf("invalid exclusive owner row: %+v", owner)
		}
	}
	if totals.Owners[0].RunID > totals.Owners[1].RunID {
		t.Fatalf("exclusive owners are not deterministic: %+v", totals.Owners)
	}
	for path, original := range before {
		after, readError := os.ReadFile(path)
		if readError != nil || !bytes.Equal(original, after) {
			t.Fatalf("status changed %s: error=%v", filepath.Base(path), readError)
		}
	}
}

// exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep2 is one step of TestExclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwner.
func exclusiveStatusCountsLiveSessionsAndDeduplicatesHeavyOwnerStep2(t *testing.T, paths []string, before map[string][]byte) {
	t.Helper()

	var err error
	for _, path := range paths {
		before[path], err = os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestExclusiveStatusClassifiesSessionStateWithoutMutation(t *testing.T) {
	//nolint:paralleltest // Each case replaces package-level state that a parallel test would observe.
	for _, testCase := range []struct {
		name, contents string
		protocol       bool
	}{
		{name: "malformed", contents: `{"schemaVersion":1`, protocol: false},
		{name: "future", contents: `{"schemaVersion":2}`, protocol: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			session, err := runtimewiring.AcquireSession(context.Background(), root, "", policy.TaskService, time.Second)
			if err != nil || session == nil {
				t.Fatalf("acquire service session: session=%v error=%v", session != nil, err)
			}
			defer func() { _ = guard.ReleaseSession(root, session) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
			contents := []byte(testCase.contents + "\n")
			if err = os.WriteFile(session.RecordPath, contents, 0o600); err != nil {
				t.Fatal(err)
			}

			_, statusError := guard.ExclusiveStatus(context.Background(), root)
			if statusError == nil || guard.IsCoordinationProtocolMismatch(statusError) != testCase.protocol {
				t.Fatalf("status error=%v protocol=%t", statusError, testCase.protocol)
			}
			after, readError := os.ReadFile(session.RecordPath)
			if readError != nil || !bytes.Equal(contents, after) {
				t.Fatalf("status changed invalid state: %q error=%v", after, readError)
			}
		})
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestExclusiveStatusWithoutHeavyOwnerCountsSessionsOnly(t *testing.T) {
	root := t.TempDir()
	session, err := runtimewiring.AcquireSession(context.Background(), root, "", policy.TaskService, time.Second)
	if err != nil || session == nil {
		t.Fatalf("acquire service session: session=%v error=%v", session != nil, err)
	}
	defer func() { _ = guard.ReleaseSession(root, session) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	if _, statError := os.Stat(filepath.Join(root, "heavy.lock")); !os.IsNotExist(statError) {
		t.Fatalf("a service session must not hold the heavy lock: %v", statError)
	}

	totals, err := guard.ExclusiveStatus(context.Background(), root)
	if err != nil || totals.ActiveOwners != 1 || totals.Service != 1 || len(totals.Owners) != 1 {
		t.Fatalf("exclusive totals=%+v error=%v", totals, err)
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestExclusiveStatusRefusesNullHeavyOwnerDocument(t *testing.T) {
	root := t.TempDir()
	session, err := runtimewiring.AcquireSession(context.Background(), root, "", policy.TaskService, time.Second)
	if err != nil || session == nil {
		t.Fatalf("acquire service session: session=%v error=%v", session != nil, err)
	}
	defer func() { _ = guard.ReleaseSession(root, session) }() //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	heavyOwner := filepath.Join(root, "heavy.lock", "owner.json")
	if err = os.MkdirAll(filepath.Dir(heavyOwner), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(heavyOwner, []byte("null\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, statusError := guard.ExclusiveStatus(context.Background(), root)
	if statusError == nil || guard.IsCoordinationProtocolMismatch(statusError) {
		t.Fatalf("a null heavy owner document must be refused as unreadable state: %v", statusError)
	}
	after, readError := os.ReadFile(heavyOwner)
	if readError != nil || string(after) != "null\n" {
		t.Fatalf("status changed the heavy owner document: %q error=%v", after, readError)
	}
}
