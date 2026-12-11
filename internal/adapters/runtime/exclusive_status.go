package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wahidyankf/hippo/internal/domain/coordination"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/policy"
)

// ExclusiveStatus reads live schema-one compatibility ownership without
// pruning ownership, while retiring only proven-stale advisory display data.
func ExclusiveStatus(ctx context.Context, root string) (ReservationTotals, error) {
	totals := ReservationTotals{SchemaVersion: coordination.ReservationTotalsSchemaVersion, Mode: coordinationModeExclusive}
	present, err := exclusiveMarkerPresent(root)
	if err != nil || !present {
		return totals, err
	}
	lock, err := acquireCoordinationLock(system.Production, ctx, root, coordinationObservationWait)
	if err != nil {
		return ReservationTotals{}, err
	}
	defer releaseCoordinationLock(system.Production, lock) //nolint:errcheck // Read-only status already has its result.

	return exclusiveTotalsLocked(root, totals)
}

// exclusiveTotalsLocked counts live compatibility owners while the coordination lock is held.
func exclusiveTotalsLocked(root string, totals ReservationTotals) (ReservationTotals, error) {
	present, err := exclusiveMarkerPresent(root)
	if err != nil || !present {
		return totals, err
	}
	housekeepDisplayLocked(system.Production, root, time.Now())

	owners, err := liveExclusiveSessionOwners(system.Production, root)
	if err != nil {
		return ReservationTotals{}, err
	}
	seen := make(map[string]leaseOwner, len(owners))
	for _, owner := range owners {
		seen[owner.Token] = owner
		appendExclusiveOwner(&totals, owner.Token, owner)
	}

	return appendLiveHeavyOwner(root, totals, seen)
}

// appendLiveHeavyOwner adds a live heavy owner that no session already counted, refusing one whose session
// record disagrees with it.
func appendLiveHeavyOwner(root string, totals ReservationTotals, seen map[string]leaseOwner) (ReservationTotals, error) {
	heavy, live, err := liveExclusiveHeavyOwner(system.Production, root)
	if err != nil {
		return ReservationTotals{}, err
	}
	if !live {
		return totals, nil
	}
	existing, duplicate := seen[heavy.Token]
	if duplicate && (existing.PID != heavy.PID || existing.Class != heavy.Class) {
		return ReservationTotals{}, compatibilityStateError("exclusive compatibility heavy and session ownership disagree")
	}
	if duplicate {
		return totals, nil
	}
	runID := heavy.Token
	if !sessionTokenPattern.MatchString(runID) {
		runID = "legacy-heavy"
	}
	appendExclusiveOwner(&totals, runID, *heavy) //nolint:nilaway // liveExclusiveHeavyOwner returns a nil owner only with live false or an error, and both return above; NilAway does not correlate the three results.

	return totals, nil
}

func exclusiveMarkerPresent(root string) (bool, error) {
	marker, present, err := readCoordinationMarker(root)
	if err != nil || !present {
		return present, err
	}
	if marker.Mode != coordinationModeExclusive {
		return false, errCoordinationModeChangedWhileReading
	}

	return true, nil
}

func liveExclusiveSessionOwners(port system.System, root string) ([]leaseOwner, error) {
	owners := []leaseOwner{}
	entries, err := port.Files.ReadDir(filepath.Join(root, "sessions"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, compatibilityStateError("exclusive compatibility session inventory cannot be enumerated")
	}
	for _, entry := range entries {
		recordToken := strings.TrimSuffix(entry.Name(), ".json")
		owner, alive, readError := liveExclusiveSessionOwner(port, root, recordToken)
		if readError != nil {
			return nil, readError
		}
		if alive {
			owners = append(owners, *owner)
		}
	}

	return owners, nil
}

func liveExclusiveSessionOwner(port system.System, root, token string) (*leaseOwner, bool, error) {
	owner, err := readSessionRecord(root, token)
	if err != nil {
		return nil, false, compatibilityStateError("exclusive compatibility session record cannot be decoded")
	}
	if owner.SchemaVersion != 1 {
		if owner.SchemaVersion > 0 {
			return nil, false, coordinationProtocolMismatch(
				fmt.Sprintf("unsupported compatibility session schema %d", owner.SchemaVersion),
			)
		}

		return nil, false, compatibilityStateError("exclusive compatibility session schema is missing")
	}
	if !validSessionRecord(owner, token) {
		return nil, false, compatibilityStateError("exclusive compatibility session record is invalid")
	}
	alive, err := compatibilityOwnerAlive(port, root, owner)
	if err != nil {
		return nil, false, compatibilityStateError("exclusive compatibility session identity is unverifiable")
	}

	return owner, alive, nil
}

func liveExclusiveHeavyOwner(port system.System, root string) (*leaseOwner, bool, error) {
	heavyPath := filepath.Join(root, "heavy.lock")
	if _, err := port.Files.Stat(heavyPath); errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, compatibilityStateError("exclusive compatibility heavy ownership cannot be inspected")
	}
	owner, err := readLeaseOwner(heavyPath)
	if err != nil {
		return nil, false, compatibilityStateError("exclusive compatibility heavy owner cannot be decoded")
	}
	if owner.SchemaVersion != 1 {
		if owner.SchemaVersion > 0 {
			return nil, false, coordinationProtocolMismatch(
				fmt.Sprintf("unsupported compatibility heavy-owner schema %d", owner.SchemaVersion),
			)
		}

		return nil, false, compatibilityStateError("exclusive compatibility heavy owner schema is missing")
	}
	alive, err := compatibilityOwnerAlive(port, root, owner)
	if err != nil {
		return nil, false, compatibilityStateError("exclusive compatibility heavy owner identity is unverifiable")
	}

	return owner, alive, nil
}

func appendExclusiveOwner(totals *ReservationTotals, runID string, owner leaseOwner) {
	// A legacy owner is published as recorded, even when its class is one this
	// version has no member for: the count below skips it, as it always has.
	class := policy.TaskClass(owner.Class.String())
	totals.ActiveOwners++
	totals.LegacyEntries++
	switch class {
	case policy.TaskEphemeral:
		totals.Ephemeral++
	case policy.TaskService:
		totals.Service++
	case policy.TaskTransactional:
		totals.Transactional++
	case policy.TaskRelease:
		// Release workloads use the separate strict release guard.
	}
	totals.Owners = append(totals.Owners, ReservationEntry{
		RunID: runID, State: "active", Class: class, Legacy: true,
	})
}
