package architecture_test

import (
	"slices"
	"strings"
	"testing"
)

// Each row plants one edge in a synthetic file and states whether the layer model must reject it, so every rule is
// seen to fail on a violation without touching the real tree.
func TestLayerRulesRejectEachForbiddenEdge(t *testing.T) {
	t.Parallel()
	cases := slices.Concat(coreLayerRuleCases(), adapterLayerRuleCases())
	layerRulesRejectEachForbiddenEdgeStep1(t, cases)
}

// layerRuleCase plants one edge in a synthetic file; rejection is the text the layer model must report, or empty when it must accept it.
type layerRuleCase struct {
	name, directory, file, source, rejection string
}

// coreLayerRuleCases are the edges out of the domain and application layers.
func coreLayerRuleCases() []layerRuleCase {
	return []layerRuleCase{
		{
			"domain reaches the file system", "internal/domain/coordination", "a.go",
			"package coordination\nimport \"os\"\n", "host capability os",
		},
		{
			"domain imports the application", "internal/policy", "a.go",
			"package policy\nimport \"" + modulePath + "/internal/application\"\n", "domain imports application",
		},
		{
			"domain reads the clock", "internal/status", "a.go",
			"package status\nimport \"time\"\nvar _ = time.Now\n", "time.Now",
		},
		{
			"domain reads the clock under an alias", "internal/identity", "a.go",
			"package identity\nimport clock \"time\"\nfunc f() { clock.Sleep(1) }\n", "time.Sleep",
		},
		{
			"domain names a duration", "internal/domain/evidence", "a.go",
			"package evidence\nimport \"time\"\nvar _ time.Duration\n", "",
		},
		{
			"application imports an outbound adapter", "internal/application", "a.go",
			"package application\nimport \"" + modulePath + "/internal/adapters/runtime\"\n", "application imports outbound",
		},
		{
			"application starts a timer", "internal/application", "a.go",
			"package application\nimport \"time\"\nfunc f() { time.NewTimer(1) }\n", "time.NewTimer",
		},
		{
			"application parses a URL", "internal/application", "a.go",
			"package application\nimport \"net/url\"\n", "",
		},
		{
			"application test reads the clock", "internal/application", "a_test.go",
			"package application_test\nimport \"time\"\nvar _ = time.Now\n", "",
		},
	}
}

// adapterLayerRuleCases are the edges out of the adapters, the entries, and unlayered packages.
func adapterLayerRuleCases() []layerRuleCase {
	return []layerRuleCase{
		{
			"inbound adapter imports an outbound adapter", "internal/adapters/cli", "a.go",
			"package cli\nimport \"" + modulePath + "/internal/adapters/evidence\"\n", "inbound adapter imports outbound",
		},
		{
			"outbound adapter imports another", "internal/adapters/runtime", "a.go",
			"package runtime\nimport \"" + modulePath + "/internal/adapters/evidence\"\n", "outbound adapter imports outbound",
		},
		{
			"outbound adapter uses the host seam", "internal/adapters/runtime", "a.go",
			"package runtime\nimport \"" + modulePath + "/internal/adapters/system\"\n", "",
		},
		{
			"outbound adapter uses x/sys", "internal/adapters/host", "a.go",
			"package host\nimport \"golang.org/x/sys/unix\"\n", "",
		},
		{
			"outbound adapter imports Cobra", "internal/adapters/config", "a.go",
			"package config\nimport \"github.com/spf13/cobra\"\n", "unreviewed module",
		},
		{
			"outbound adapter imports an unknown module", "internal/adapters/health", "a.go",
			"package health\nimport \"example.com/thing\"\n", "unreviewed module",
		},
		{
			"platform imports the application", "internal/adapters/system", "a.go",
			"package system\nimport \"" + modulePath + "/internal/application\"\n", "platform imports application",
		},
		{
			"production imports the test kit", "internal/adapters/evidence", "a.go",
			"package evidence\nimport \"" + modulePath + "/internal/adapters/system/systemtest\"\n", "imports test kit",
		},
		{
			"a test imports the test kit", "internal/adapters/evidence", "a_test.go",
			"package evidence\nimport \"" + modulePath + "/internal/adapters/system/systemtest\"\n", "",
		},
		{
			"production imports the tests tree", "internal/bootstrap", "a.go",
			"package bootstrap\nimport \"" + modulePath + "/tests/support\"\n", "imports test-only",
		},
		{
			"entry imports an outbound adapter", "cmd/hippo", "main.go",
			"package main\nimport \"" + modulePath + "/internal/adapters/runtime\"\n", "entry imports outbound",
		},
		{
			"entry imports the composition root", "cmd/hippo", "main.go",
			"package main\nimport \"" + modulePath + "/internal/bootstrap\"\n", "",
		},
		{
			"tool entry imports the application", "scripts/release-archive", "main.go",
			"package main\nimport \"" + modulePath + "/internal/application\"\n", "tool entry imports application",
		},
		{
			"import of a package with no layer", "internal/bootstrap", "a.go",
			"package bootstrap\nimport \"" + modulePath + "/internal/adapters/fresh\"\n", "has no layer",
		},
		{"file in a package with no layer", "internal/adapters/fresh", "a.go", "package fresh\n", "has no layer"},
	}
}

// layerRulesRejectEachForbiddenEdgeStep1 is one step of TestLayerRulesRejectEachForbiddenEdge.
func layerRulesRejectEachForbiddenEdgeStep1(t *testing.T, cases []layerRuleCase) {
	t.Helper()

	for _, row := range cases {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			violations, err := fileViolations(row.directory, row.file, []byte(row.source))
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(violations, "; ")
			if row.rejection == "" && joined != "" {
				t.Fatalf("allowed edge rejected: %s", joined)
			}
			if row.rejection != "" && !strings.Contains(joined, row.rejection) {
				t.Fatalf("violations %q do not contain %q", joined, row.rejection)
			}
		})
	}
}

func TestPlacementsClassifyByPattern(t *testing.T) {
	t.Parallel()
	cases := map[string]role{
		"internal/domain/coordination":        domainRole,
		"internal/domain/coordination/nested": unclassified,
		"internal/adapters/system":            platformRole,
		"internal/adapters/system/systemtest": testKitRole,
		"internal/adapters/fresh":             unclassified,
		"cmd/hippo-conformance":               entryRole,
		"tests":                               testOnlyRole,
		"tests/support/hostprobe":             testOnlyRole,
		"scripts":                             unclassified,
	}
	for directory, want := range cases {
		if got := classify(directory); got != want {
			t.Errorf("classify(%q) = %q, want %q", directory, got, want)
		}
	}
}
