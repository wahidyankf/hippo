package evidence

import (
	"os"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/application"
	"github.com/wahidyankf/hippo/internal/domain/coordination"
	"github.com/wahidyankf/hippo/internal/policy"
)

// RunRepository is the guarded-run evidence store: it opens one bounded writer per run, applies retention, and names
// the write refusals a caller fixes on the evidence root. Coordination receipts belong to the runtime adapter.
type RunRepository struct{}

// Cleanup applies the private evidence retention policy below root.
func (RunRepository) Cleanup(root string, now time.Time) error { return Cleanup(root, now) }

// Open opens one bounded writer; the application owns its lifecycle and finalization.
func (RunRepository) Open(config application.RunConfig) (application.RunSink, error) {
	identifier := Identifier("development-"+string(config.TaskClass), config.Now(), os.Getpid())
	writer, err := NewRunWriter(config.EvidenceRoot, identifier, config.EvidenceLimits)
	if err != nil {
		return application.RunSink{}, err
	}
	lease := leaseWriter{writer}

	return application.RunSink{
		RunID: writer.RunID(), SetIdentity: writer.SetIdentity, SetContext: writer.SetContext,
		SetChildUsage: writer.SetChildUsage, SetReservationContext: lease.SetReservationContext,
		ObserveReservationOwners: writer.ObserveReservationOwners, Append: writer.Append,
		Finalize: func(class policy.TaskClass, outcome Outcome, health int) error {
			_, finalizeError := writer.Finalize(class, outcome, health)

			return finalizeError
		},
	}, nil
}

// WriteRefused identifies refused evidence writes at the adapter boundary.
func (RunRepository) WriteRefused(err error) bool { return system.WriteRefused(err) }

// leaseWriter records a lease's reservation context without the run sink seeing coordination identity.
type leaseWriter struct{ *RunWriter }

// SetReservationContext passes allocation values from an admitted lease; a missing writer or lease records nothing.
func (writer leaseWriter) SetReservationContext(lease *application.Lease, peak int, outcome BudgetOutcome) {
	if writer.RunWriter == nil || lease == nil {
		return
	}
	writer.RunWriter.SetReservationContext(&coordination.LeaseMetadata{
		Requested: lease.Requested, Allocation: lease.Allocation, WaitDuration: lease.WaitDuration,
	}, peak, outcome)
}

var _ application.RunEvidence = RunRepository{}
