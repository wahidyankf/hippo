package application

import (
	"context"
	"time"

	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
)

// monitorWindowSamples is how many recent samples the release monitor keeps for its trend.
const monitorWindowSamples = 17

// MonitorRequest describes the observation interval and resource-policy selection.
type MonitorRequest struct {
	ConfigPath, DiskPath string
	RequestedProfile     policy.ProfileName
	Interval             time.Duration
}

// MonitorTransition is a portable schema-1 resource transition.
type MonitorTransition struct {
	SchemaVersion int                `json:"schemaVersion"`
	MeasuredAt    string             `json:"measuredAt"`
	State         policy.State       `json:"state"`
	Reason        string             `json:"reason"`
	Profile       policy.ProfileName `json:"profile"`
	SwapState     string             `json:"swapState"`
}

// Monitor samples continuously and emits only changed resource transitions.
func (services ObservationServices) Monitor(ctx context.Context, request MonitorRequest, emit func(MonitorTransition) error) (int, error) {
	if request.Interval <= 0 {
		return 0, status.Fail(status.CodeArgsInvalid, "interval must be positive")
	}

	configuration, configError := services.Configuration.Load(request.ConfigPath, services.Environment)
	if configError != nil {
		return 0, status.Fail(status.CodeConfigUnreadable, "resource configuration: %v", configError)
	}

	observer := &monitorObserver{
		collector:     WithSwapCounting(services.Collector, configuration.Coordination.CountSwap),
		configuration: configuration,
		request:       request,
		emit:          emit,
		previous:      nil,
		samples:       []policy.Sample{},
		prior:         "",
	}
	if err := observer.observe(ctx); err != nil {
		return stopOrFailure(ctx, err)
	}

	ticker := services.Clock.Ticker(request.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return 0, nil
		case <-ticker.Ticks:
			// Cancellation and a tick routinely become ready together, because the
			// interval is short and a loaded host leaves this loop unscheduled across
			// both. Go then selects uniformly, and servicing the tick collects through
			// an already-cancelled context, which turns a deliberate stop into a
			// monitoring failure. Stopping is what the caller asked for, so it wins.
			if contextDone(ctx) {
				return 0, nil
			}

			if err := observer.observe(ctx); err != nil {
				// A stop can also land while a probe is running, and a probe
				// its cancelled context killed reports its own error.
				return stopOrFailure(ctx, err)
			}
		}
	}
}

// contextDone reports, without waiting, whether ctx is already done.
func contextDone(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

// monitorObserver is the state a monitor carries from one sample to the next.
type monitorObserver struct {
	collector     policy.Collector
	configuration Configuration
	request       MonitorRequest
	emit          func(MonitorTransition) error

	previous policy.CPUState
	samples  []policy.Sample
	prior    string
}

// observe takes one sample and emits a transition when the resource state, its reason, or the resolved profile
// changed.
func (observer *monitorObserver) observe(ctx context.Context) error {
	reading, err := observer.collector.Collect(ctx, observer.previous, observer.request.DiskPath)
	if err != nil {
		return err
	}

	observer.previous = reading.CPUState
	observer.samples = append(observer.samples, reading.Sample)
	if len(observer.samples) > monitorWindowSamples {
		observer.samples = observer.samples[len(observer.samples)-monitorWindowSamples:]
	}

	coordinationConfig := observer.configuration.Coordination
	resolution, resolveError := observer.configuration.Catalog.Resolve(observer.request.RequestedProfile, policy.TaskEphemeral, reading.Sample)
	if resolveError != nil {
		return resolveError
	}
	resolution.Policy = policy.ApplyCoordinationThresholds(
		resolution.Policy, coordinationConfig.MemoryPolicy, coordinationConfig.SwapUsedMaxMultiple,
		coordinationConfig.SwapUsedWarningMiB,
	)

	assessment := policy.ResourceAssessment(observer.samples, resolution.Policy)
	state := string(assessment.State) + ":" + assessment.Reason + ":" + string(resolution.ResolvedProfile)
	if state == observer.prior {
		return nil
	}
	if err := observer.emit(MonitorTransition{SchemaVersion: 1, MeasuredAt: reading.Sample.MeasuredAt, State: assessment.State, Reason: assessment.Reason, Profile: resolution.ResolvedProfile, SwapState: reading.Sample.SwapState}); err != nil {
		return err
	}
	observer.prior = state

	return nil
}

// admissionWaitConflict refuses a wait that could only be ignored. The flag
// bounds the schema-2 FIFO queue. Schema 1 has no such queue — its exclusive
// lease waits as long as the resolved profile says — a tier carries its own
// queue deadline, and schema 3 always uses one, so a --wait-for-admission
// under any of them would silently wait for a deadline the caller did not ask
// for.
