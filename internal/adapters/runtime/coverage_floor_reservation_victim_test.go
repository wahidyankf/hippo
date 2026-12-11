package runtime //nolint:testpackage // Floor leg adds the missing unit branches, as run_test.go does.

import (
	"context"
	"os"
	"testing"

	"github.com/wahidyankf/hippo/internal/adapters/system"
)

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestFloorReservationVictimPresentReportsLockFailure(t *testing.T) {
	marker, err := os.CreateTemp(t.TempDir(), "root-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := marker.Close(); err != nil {
		t.Fatalf("marker.Close: %v", err)
	}
	_, port := floorDoublesSystem()
	if _, err := reservationVictimPresent(
		port, context.Background(), marker.Name(), ReservationOwner{Token: floorToken},
	); err == nil {
		t.Fatal("reservationVictimPresent under a file = nil, want error")
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestFloorReservationVictimPresentConfirmsLiveVictim(t *testing.T) {
	root := t.TempDir()
	identity, err := openReservationIdentity(system.Production, root, floorToken)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = identity.Close()                            //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.
		_ = removeReservationIdentity(root, floorToken) //nolint:errcheck // Teardown after the assertions; the code under test may already have released it.
	}()
	device, inode, err := reservationIdentityMetadata(identity)
	if err != nil {
		t.Fatal(err)
	}
	ledger := floorEmptyLedger()
	ledger.NextSequence = 2
	ledger.Owners = []ReservationOwner{{
		Token: floorToken, PID: os.Getpid(), Class: "ephemeral", Profile: "floor",
		Requested: ReservationVector{CPU: 1, MemoryBytes: 268435456},
		Allocated: ReservationVector{CPU: 1, MemoryBytes: 268435456},
		Sequence:  1, MaxOwners: 1, ProcessGroup: 12345,
		Shedding: true, SheddingCause: ShedCausePressure,
		IdentityDevice: device, IdentityInode: inode,
	}}
	floorWriteLedger(t, root, ledger)
	victim := ReservationOwner{
		Token: floorToken, ProcessGroup: 12345,
		Shedding: true, SheddingCause: ShedCausePressure,
	}
	present, err := reservationVictimPresent(system.Production, context.Background(), root, victim)
	if err != nil || !present {
		t.Fatalf("reservationVictimPresent for a matching live victim = %v, %v, want true, nil", present, err)
	}
}
