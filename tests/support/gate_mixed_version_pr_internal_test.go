package support

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// mixedVersionVeryHeavySelector is the v0.10.0 leaf that pins the very-heavy tier.
const mixedVersionVeryHeavySelector = "^TestMixedVersionV0100VeryHeavyCompatibility$"

var mixedVersionLeafSelectors = []string{mixedVersionVeryHeavySelector} //nolint:gochecknoglobals // A fixed table that the steps only read.

// These recording-shell checks prove the pull-request gate's bounded share of
// the v0.10.0 compatibility leaf. The main workflow still runs the same
// selector through tests/e2e/run.sh after merge, so the pull request gate
// never replaces that run.
//
//nolint:paralleltest // The test writes and then runs a fixture executable; a parallel fork could hold it open (ETXTBSY).
func TestPullRequestVeryHeavyLeafRunsExactlyOnceWithCandidate(t *testing.T) {
	calls, code := recordBDDGate(t, "tests/e2e/mixed-version.sh", "")
	if code != 0 {
		t.Fatalf("recorded pull-request mixed-version script exited %d", code)
	}
	candidate := bddGateFlag(requireBDDGateCall(t, calls, "build", "./cmd/hippo"), "-o")
	count := 0
	for _, call := range calls {
		if bddGateFlag(call, "-run") != mixedVersionVeryHeavySelector {
			continue
		}
		count++
		pullRequestVeryHeavyLeafRunsExactlyOnceWithCandidateChecks(t, call, candidate)
	}
	pullRequestVeryHeavyLeafRunsExactlyOnceWithCandidateStep1(t, count, calls)
}

// pullRequestVeryHeavyLeafRunsExactlyOnceWithCandidateStep1 is one step of TestPullRequestVeryHeavyLeafRunsExactlyOnceWithCandidate.
func pullRequestVeryHeavyLeafRunsExactlyOnceWithCandidateStep1(t *testing.T, count int, calls []bddGateCall) {
	t.Helper()

	if count != 1 {
		t.Fatalf("pull-request very-heavy compatibility executions=%d, want one", count)
	}
	for _, call := range calls {
		if call.args[0] == "test" && !slices.Contains(call.args, "-c") && !slices.Contains(mixedVersionLeafSelectors, bddGateFlag(call, "-run")) {
			t.Fatalf("pull-request mixed-version script ran a broader test than its leaf: %+v", call)
		}
	}
}

// pullRequestVeryHeavyLeafRunsExactlyOnceWithCandidateChecks is the checks TestPullRequestVeryHeavyLeafRunsExactlyOnceWithCandidate makes.
func pullRequestVeryHeavyLeafRunsExactlyOnceWithCandidateChecks(t *testing.T, call bddGateCall, candidate string) {
	t.Helper()

	if call.args[0] != "test" || call.binary != candidate || bddGateFlag(call, "-tags") != "mixedversion" || bddGateFlag(call, "-count") != "1" || bddGateFlag(call, "-timeout") != "120s" || bddGateFlag(call, "-p") != "2" {
		t.Errorf("pull-request very-heavy leaf lost uncached bounded candidate routing: %+v", call)
	}
	if !slices.Contains(call.args, "./tests/integration") || len(bddGateFlagValues(call, "-run")) != 1 || len(bddGateFlagValues(call, "-skip")) != 0 {
		t.Errorf("pull-request very-heavy leaf became nonexecuting or lost its sole selector: %+v", call)
	}
}

//nolint:paralleltest // The test writes and then runs a fixture executable; a parallel fork could hold it open (ETXTBSY).
func TestPullRequestVeryHeavyLeafFailureStopsAndCleansCandidate(t *testing.T) {
	calls, code := recordBDDGate(t, "tests/e2e/mixed-version.sh", "test:"+mixedVersionVeryHeavySelector)
	if code != 73 || len(calls) == 0 || bddGateFlag(calls[len(calls)-1], "-run") != mixedVersionVeryHeavySelector {
		t.Fatalf("pull-request compatibility failure was not preserved: exit=%d calls=%+v", code, calls)
	}
	candidate := bddGateFlag(requireBDDGateCall(t, calls, "build", "./cmd/hippo"), "-o")
	if _, err := os.Stat(filepath.Dir(candidate)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed pull-request compatibility leaf leaked gate-owned candidate: %v", err)
	}
}

// The pull request gate runs no mixed-version job: the v0.10.0 compatibility leaf is an end-to-end layer (D20), and the
// pull-request workflow must not run it or the full suite per pull request.
func TestPullRequestGateRunsNoMixedVersionLeaf(t *testing.T) {
	t.Parallel()

	root, err := toolRoot()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "pr-quality-gate.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	if strings.Contains(workflow, "\n  mixed-version:") || strings.Contains(workflow, "./tests/e2e/mixed-version.sh") || strings.Contains(workflow, "./scripts/test.sh") {
		t.Fatal("pull-request gate runs the mixed-version leaf or the removed full suite")
	}
}
