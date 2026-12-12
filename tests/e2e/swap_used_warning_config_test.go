package e2e_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// schemaThreeSwapUsedWarningDocument is a valid schema-3 file whose only refused
// value is the swapUsedWarningMiB the caller names, so the refusal is about that key.
func schemaThreeSwapUsedWarningDocument(value string) string {
	return `{"schemaVersion":3,"coordination":{"maxCpu":2,"maxMemoryMiB":1024,"baseActiveOwners":2,"maxActiveOwners":3,` +
		`"swapUsedWarningMiB":` + value + `,` +
		`"promotion":{"completedRuns":1,"minimumSources":1,"minimumAvailableMemoryMiB":256,"maximumCpuP95Percent":98},` +
		`"emergencyAvailableMemoryMiB":256,"tiers":{` +
		`"light":{"minimumCpu":1,"maximumCpu":1,"minimumMemoryMiB":256,"maximumMemoryMiB":256,"queueDeadline":"30m"},` +
		`"standard":{"minimumCpu":1,"maximumCpu":1,"minimumMemoryMiB":256,"maximumMemoryMiB":256,"queueDeadline":"90m"},` +
		`"heavy":{"minimumCpu":1,"maximumCpu":2,"minimumMemoryMiB":256,"maximumMemoryMiB":512,"queueDeadline":"4h"}}}}`
}

// compiledBinary is the executable tests/e2e/run.sh names in HIPPO_BIN, resolved
// to a path that exists and is executable before any process is started.
func compiledBinary(t *testing.T) string {
	t.Helper()
	binary, err := exec.LookPath(os.Getenv("HIPPO_BIN"))
	if err != nil {
		t.Fatalf("HIPPO_BIN names no executable: %v", err)
	}

	return binary
}

// statusRefusedAtLoad runs the compiled status command on one configuration file
// in a root the test owns, and returns what the process printed and exited with.
func statusRefusedAtLoad(t *testing.T, document string) observed {
	t.Helper()
	root := t.TempDir()
	configuration := filepath.Join(root, "hippo.json")
	if err := os.WriteFile(configuration, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}

	return invokeWithEnvironment(t, compiledBinary(t), []string{"HIPPO_ROOT=" + root},
		"status", "--json", "--disk-path", ".", "--config", configuration)
}

// requireConfigRefusal holds a load refusal to its exit status, its code, and the
// detail naming the refused setting, so a refusal for another defect cannot pass.
func requireConfigRefusal(t *testing.T, result observed, detail string) {
	t.Helper()
	if result.status != 125 || !strings.Contains(result.stderr, "hippo: [hippo.config.unreadable]") ||
		!strings.Contains(result.stderr, detail) {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want 125 naming hippo.config.unreadable with %q",
			result.status, result.stdout, result.stderr, detail)
	}
}

// The scenario references below are binding lines in the form the behaviour
// coverage validator reads, so each stays verbatim and out of a doc comment.

// @scenario specs/behaviours/admission.feature: A swapUsedWarningMiB that is not positive is refused at load

func TestCompiledSwapUsedWarningMiBNotPositiveIsRefusedAtLoad(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"0", "-1"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			result := statusRefusedAtLoad(t, schemaThreeSwapUsedWarningDocument(value))
			requireConfigRefusal(t, result, "swap used warning must be positive")
		})
	}
}

// @scenario specs/behaviours/admission.feature: A swapUsedWarningMiB in a schema two file is refused at load

func TestCompiledSwapUsedWarningMiBInSchemaTwoFileIsRefusedAtLoad(t *testing.T) {
	t.Parallel()

	result := statusRefusedAtLoad(t, `{"schemaVersion":2,"coordination":{"swapUsedWarningMiB":12288}}`)
	requireConfigRefusal(t, result, "requires schema 3")
}
