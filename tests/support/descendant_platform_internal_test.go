package support

import (
	"os"
	"testing"
)

// TestAssessDetachedExitJudgesEachPlatform: on Linux a stop or a failed run ends the detached descendant and a clean exit
// names it once; elsewhere the descendant keeps running and no warning names it.
func TestAssessDetachedExitJudgesEachPlatform(t *testing.T) {
	t.Parallel()

	const absent = 1 << 30
	alive := os.Getpid()
	outlived := "hippo: warning: 1 process descending from the command outlived it and was left running\n"
	for _, test := range []struct {
		name, goos, mode string
		descendant       int
		run              v04GuardResult
		stderr           string
		wantError        bool
	}{
		{
			name: "linux stop ends the descendant", goos: "linux", mode: detachedStop, descendant: absent,
		},
		{
			name: "linux clean names the live descendant once", goos: "linux", mode: detachedClean, descendant: alive,
			stderr: outlived,
		},
		{
			name: "linux clean without its warning fails", goos: "linux", mode: detachedClean, descendant: alive,
			wantError: true,
		},
		{
			name: "linux failed run exits with its code", goos: "linux", mode: detachedFail, descendant: absent,
			run: v04GuardResult{code: 3},
		},
		{
			name: "linux failed run with the wrong code fails", goos: "linux", mode: detachedFail, descendant: absent,
			run: v04GuardResult{code: 2}, wantError: true,
		},
		{
			name: "darwin stop keeps the descendant running", goos: "darwin", mode: detachedStop, descendant: alive,
		},
		{
			name: "darwin stop that ends the descendant fails", goos: "darwin", mode: detachedStop, descendant: absent,
			wantError: true,
		},
		{
			name: "darwin clean stays silent", goos: "darwin", mode: detachedClean, descendant: alive,
		},
		{
			name: "darwin clean that warns fails", goos: "darwin", mode: detachedClean, descendant: alive,
			stderr: outlived, wantError: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			wantCode := 0
			if test.mode == detachedFail {
				wantCode = 3
			}
			err := assessDetachedExit(test.goos, test.mode, test.descendant, test.run, wantCode, test.stderr)
			if (err != nil) != test.wantError {
				t.Fatalf("assessDetachedExit(%s, %s) = %v, want error %t", test.goos, test.mode, err, test.wantError)
			}
		})
	}
}
