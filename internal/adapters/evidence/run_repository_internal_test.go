package evidence

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/application"
)

func TestFloorEngineOpenRefusesUnwritableRoot(t *testing.T) {
	t.Parallel()
	marker, err := os.CreateTemp(t.TempDir(), "root-*")
	if err != nil {
		t.Fatal(err)
	}
	if err = marker.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := (RunRepository{}).Open(application.RunConfig{
		EvidenceRoot: filepath.Join(marker.Name(), "evidence"),
		Now:          time.Now,
	}); err == nil {
		t.Fatal("Open under a file = nil, want error")
	}
}

func TestFloorNewEvidenceWriterRefusesUnwritableRoot(t *testing.T) {
	t.Parallel()
	marker, err := os.CreateTemp(t.TempDir(), "root-*")
	if err != nil {
		t.Fatal(err)
	}
	if err = marker.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRunWriter(marker.Name()+"/evidence", "floor", Limits{}); err == nil {
		t.Fatal("NewRunWriter under a file = nil, want error")
	}
}

func TestFloorSetReservationContextOnNilIsANoOp(t *testing.T) {
	t.Parallel()
	writer, err := NewRunWriter(t.TempDir(), "floor", DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	(leaseWriter{writer}).SetReservationContext(nil, 0, BudgetOutcome(0))
	(leaseWriter{}).SetReservationContext(&application.Lease{}, 0, BudgetOutcome(0))
	summary, err := writer.Finalize("ephemeral", OutcomePassed, 0)
	if err != nil {
		t.Fatal(err)
	}
	if summary.PeakOwnerCount != 0 {
		t.Fatalf("nil lease recorded reservation context: %+v", summary)
	}
}
