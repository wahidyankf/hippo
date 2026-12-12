package coordination_test

import (
	"testing"

	"github.com/wahidyankf/hippo/internal/domain/coordination"
	"github.com/wahidyankf/hippo/internal/policy"
)

// registerFIFOWaiters enqueues two waiters and checks they keep their arrival order.
func registerFIFOWaiters(t *testing.T, ledger *coordination.Ledger) {
	t.Helper()
	for _, id := range []string{"first", "second"} {
		if err := coordination.Enqueue(ledger, coordination.Waiter{Token: id, Class: policy.TaskEphemeral, MaxOwners: 2}); err != nil {
			t.Fatal(err)
		}
	}
	if len(ledger.Waiters) != 2 || ledger.Waiters[0].Sequence != 1 || ledger.Waiters[1].Sequence != 2 {
		t.Fatalf("FIFO was not registered: %+v", *ledger)
	}
}

func TestFIFOAndVictimTransitions(t *testing.T) {
	t.Parallel()

	ledger := coordination.Ledger{Capacity: coordination.ReservationVector{CPU: 4, MemoryBytes: 4 * policy.GiB}}
	registerFIFOWaiters(t, &ledger)
	minimum := coordination.ReservationVector{CPU: 1, MemoryBytes: policy.GiB}
	maximum := coordination.ReservationVector{CPU: 2, MemoryBytes: 2 * policy.GiB}
	if _, admitted, err := coordination.AdmitHead(&ledger, "second", minimum, maximum, 2); admitted || err != nil {
		t.Fatalf("later waiter bypassed head: %t %v", admitted, err)
	}
	allocation, admitted, err := coordination.AdmitHead(&ledger, "first", minimum, maximum, 2)
	if fifoAndVictimTransitionsMismatch1(maximum, allocation, admitted, err) || fifoAndVictimTransitionsMismatch2(ledger) {
		t.Fatalf("head allocation=%+v admitted=%t err=%v ledger=%+v", allocation, admitted, err, ledger)
	}
	ledger.Owners[0].ProcessGroup = 42
	victim, selected, err := coordination.ElectVictim(&ledger, coordination.ShedCausePressure, false)
	if fifoAndVictimTransitionsMismatch3(err, selected) || fifoAndVictimTransitionsMismatch4(ledger, victim) {
		t.Fatalf("victim=%+v selected=%t err=%v", victim, selected, err)
	}
	if _, selected, err = coordination.ElectVictim(&ledger, coordination.ShedCausePressure, false); selected || err != nil {
		t.Fatalf("second victim elected: %t %v", selected, err)
	}
}

// fifoAndVictimTransitionsMismatch1 reports whether one part of a TestFIFOAndVictimTransitions check fails.
func fifoAndVictimTransitionsMismatch1(maximum, allocation coordination.ReservationVector, admitted bool, err error) bool {
	return !admitted ||
		err != nil ||
		allocation != maximum
}

// fifoAndVictimTransitionsMismatch2 reports whether one part of a TestFIFOAndVictimTransitions check fails.
func fifoAndVictimTransitionsMismatch2(ledger coordination.Ledger) bool {
	return len(ledger.Owners) != 1 ||
		len(ledger.Waiters) != 1
}

// fifoAndVictimTransitionsMismatch3 reports whether one part of a TestFIFOAndVictimTransitions check fails.
func fifoAndVictimTransitionsMismatch3(err error, selected bool) bool {
	return !selected ||
		err != nil
}

// fifoAndVictimTransitionsMismatch4 reports whether one part of a TestFIFOAndVictimTransitions check fails.
func fifoAndVictimTransitionsMismatch4(ledger coordination.Ledger, victim coordination.ReservationOwner) bool {
	return victim.Token != "first" ||
		!ledger.Owners[0].Shedding
}
