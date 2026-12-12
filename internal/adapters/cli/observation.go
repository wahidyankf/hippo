package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	app "github.com/wahidyankf/hippo/internal/application"
	"github.com/wahidyankf/hippo/internal/policy"
)

func statusRequest(options statusOptions) app.StatusRequest {
	return app.StatusRequest{ConfigPath: options.configPath, DiskPath: options.diskPath, RequestedProfile: options.requestedProfile(), Source: options.source, Tags: options.tags}
}

func (application Application) status(ctx context.Context, options statusOptions) (int, error) {
	view, code, err := application.Observer.Observe(ctx, statusRequest(options))
	if err != nil || code != 0 {
		return code, err
	}
	return renderStatus(application.Stdout, options.jsonOutput, view)
}

// swapAllowanceToken names the swap allowance in the text status only while
// coordination.countSwap is on, so a counting-off status line is unchanged.
func swapAllowanceToken(allowance *int64) string {
	if allowance == nil {
		return ""
	}

	return fmt.Sprintf(" swapAllowanceGiB=%.2f", float64(*allowance)/float64(policy.GiB))
}

// statusMeasurements renders available memory and free disk in GiB, and CPU use as a percentage, each as
// unavailable when the view has no reading for it.
func statusMeasurements(view app.StatusView) (string, string, string) {
	available, disk, cpu := unavailableValue, unavailableValue, unavailableValue
	availableBytes := view.AvailableMemoryBytes
	if availableBytes == nil {
		availableBytes = view.AvailableNonCompressedEstimateBytes
	}

	if availableBytes != nil {
		available = fmt.Sprintf("%.2f", float64(*availableBytes)/float64(policy.GiB))
	}
	if view.DiskFreeBytes != nil {
		disk = fmt.Sprintf("%.2f", float64(*view.DiskFreeBytes)/float64(policy.GiB))
	}
	if view.CPUUtilizationPercent != nil {
		cpu = fmt.Sprintf("%.1f%%", *view.CPUUtilizationPercent)
	}

	return available, disk, cpu
}

func renderStatus(destination io.Writer, jsonOutput bool, view app.StatusView) (int, error) {
	if jsonOutput {
		encoded, err := json.Marshal(view)
		if err != nil {
			return 1, fmt.Errorf("encode status JSON: %w", err)
		}
		_, err = fmt.Fprintln(destination, string(encoded))
		return 0, errors.Join(err)
	}
	available, disk, cpu := statusMeasurements(view)
	totals := view.Coordination
	var err error

	_, err = fmt.Fprintf(
		destination,
		"state=%s reason=%s profile=%s concurrency=%d swap=%s availableGiB=%s diskFreeGiB=%s cpu=%s owners=%d waiters=%d ownerLimit=%d promotion=%s%s\n",
		view.Resource.State,
		view.Resource.Reason,
		view.Profile.ResolvedProfile,
		view.Profile.Concurrency,
		view.SwapState,
		available,
		disk,
		cpu,
		totals.ActiveOwners,
		totals.WaitingOwners,
		view.Promotion.EffectiveOwners,
		view.Promotion.Reason,
		swapAllowanceToken(view.SwapAllowanceBytes),
	)
	if err != nil {
		return 1, fmt.Errorf("%w", err)
	}
	for _, entry := range append(totals.Owners, totals.Waiters...) {
		if _, err = fmt.Fprintf(
			destination,
			"%s run=%s position=%d source=%s class=%s tier=%s cpu=%d memoryMiB=%d deadline=%s\n",
			entry.State, entry.RunID, entry.Position, entry.Source, entry.Class, entry.Tier,
			max(entry.Allocated.CPU, entry.Requested.CPU),
			max(entry.Allocated.MemoryBytes, entry.Requested.MemoryBytes)/policy.MiB,
			entry.Deadline,
		); err != nil {
			return 1, fmt.Errorf("%w", err)
		}
	}

	return 0, nil
}

func (application Application) monitor(ctx context.Context, options monitorOptions) (int, error) {
	return application.Observer.Monitor(ctx, app.MonitorRequest{ConfigPath: options.configPath, DiskPath: options.diskPath, RequestedProfile: options.requestedProfile(), Interval: options.interval}, func(value app.MonitorTransition) error {
		return writeMonitorTransition(application.Stdout, options.jsonOutput, value)
	})
}

func writeMonitorTransition(destination io.Writer, jsonOutput bool, value app.MonitorTransition) error {
	if !jsonOutput {
		_, err := fmt.Fprintf(destination, "%s state=%s reason=%s profile=%s swap=%s\n", value.MeasuredAt, value.State, value.Reason, value.Profile, value.SwapState)
		return errors.Join(err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode monitor transition JSON: %w", err)
	}
	_, err = fmt.Fprintln(destination, string(encoded))
	return errors.Join(err)
}
