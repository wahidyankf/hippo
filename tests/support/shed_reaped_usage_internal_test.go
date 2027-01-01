package support

import "testing"

// TestShedRowReapedUsageDependsOnTheReaper: only Linux reaps an orphan that the payload left, so only Linux records its CPU
// in a shed run. The lower bound is small enough to hold on a loaded host, and a recorded orphan on any platform is refused.
func TestShedRowReapedUsageDependsOnTheReaper(t *testing.T) {
	t.Parallel()

	cpu := func(seconds float64) *float64 { return &seconds }
	for _, test := range []struct {
		name, goos, outcome string
		cpu                 *float64
		wantError           bool
	}{
		{name: "linux records the reaped orphan", goos: "linux", outcome: "pressure-shed", cpu: cpu(0.5)},
		{name: "linux records a small share on a loaded host", goos: "linux", outcome: "pressure-shed", cpu: cpu(0.12)},
		{name: "linux loses the orphan", goos: "linux", outcome: "pressure-shed", cpu: cpu(0), wantError: true},
		{name: "linux reports no cpu", goos: "linux", outcome: "pressure-shed", cpu: nil, wantError: true},
		{name: "linux outcome is not a shed", goos: "linux", outcome: "task-failed", cpu: cpu(0.5), wantError: true},
		{name: "darwin leaves the orphan unrecorded", goos: "darwin", outcome: "pressure-shed", cpu: cpu(0.01)},
		{name: "darwin records the orphan it cannot reap", goos: "darwin", outcome: "pressure-shed", cpu: cpu(0.5), wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := shedRowReapedUsageError(test.outcome, test.cpu, test.goos)
			if (err != nil) != test.wantError {
				t.Fatalf("shedRowReapedUsageError(%q, %v, %q) = %v, want error %t", test.outcome, test.cpu, test.goos, err, test.wantError)
			}
		})
	}
}
