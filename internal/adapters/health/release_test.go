package health_test

import (
	"slices"
	"testing"

	releaseguard "github.com/wahidyankf/hippo/internal/adapters/health"
)

func TestRoutedProbeFollowsOnlyBoundedRedirects(t *testing.T) {
	t.Parallel()

	routed := releaseguard.HTTPProbeArguments("https://example.invalid/", true)
	if !slices.Contains(routed, "--location") || !slices.Contains(routed, "--max-redirs") || !slices.Contains(routed, "3") {
		t.Fatalf("routed probe does not follow bounded redirects: %v", routed)
	}

	local := releaseguard.HTTPProbeArguments("http://127.0.0.1:8080/health/ready", false)
	if slices.Contains(local, "--location") {
		t.Fatalf("local health probe unexpectedly follows redirects: %v", local)
	}
}
