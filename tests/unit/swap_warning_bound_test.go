package unit_test

import (
	"strings"
	"testing"

	resourceconfig "github.com/wahidyankf/hippo/internal/adapters/config"
)

// TestSwapWarningRefusesALevelThatOverflowsBytes proves a swap warning too large
// to convert to bytes is refused at load, rather than compared against a value
// that has wrapped around.
func TestSwapWarningRefusesALevelThatOverflowsBytes(t *testing.T) {
	t.Parallel()

	document := strings.Replace(veryHeavyPool, `"coordination":{`, `"coordination":{"swapUsedWarningMiB":9007199254740992,`, 1) + "}}}"
	if _, err := resourceconfig.Load(writeConfig(t, document), true); err == nil ||
		!strings.Contains(err.Error(), "representable bytes") {
		t.Fatalf("overflowing swap warning error = %v, want the representable-bytes refusal", err)
	}
}
