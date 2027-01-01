package contract

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	fixtureReason = "only one kernel presents this fixture host"
	fixtureProof  = "test:unit / Nested portable scenario"
)

// platformComment is the comment a platform tag stands under.
func platformComment(goos string) string {
	return "# Platform(e2e): " + goos + "; " + fixtureReason + "; alternative-proof: " + fixtureProof + "\n"
}

// platformFixture writes one feature whose text the case states, beside the portable fixture steps.
func platformFixture(t *testing.T, feature string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "platform.feature"), []byte(feature), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

const fixtureSteps = "    Given a portable fixture seed\n    When the portable fixture advances\n    Then the portable fixture reaches eleven\n"

// boundScenario is one scenario under the given comment and tag lines.
func boundScenario(name, above string) string {
	return above + "  Scenario: " + name + "\n" + fixtureSteps
}

// withBindings replaces the reviewed platform inventory for one test, and empties the exemption inventory, whose
// scenarios a fixture corpus does not hold.
func withBindings(t *testing.T, bindings ...PlatformBinding) {
	t.Helper()
	original, exemptions := PlatformBindings[E2E], ApprovedExemptions[E2E]
	PlatformBindings[E2E], ApprovedExemptions[E2E] = bindings, nil
	t.Cleanup(func() { PlatformBindings[E2E], ApprovedExemptions[E2E] = original, exemptions })
}

func adapterNamed(t *testing.T, name string) Adapter {
	t.Helper()
	adapter, err := AdapterByName(name)
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

//nolint:paralleltest // The test swaps an entry of PlatformBindings, which the parallel compliance checks read.
func TestVerifyAtHoldsTagCommentAndInventoryToEachOther(t *testing.T) {
	linux := PlatformBinding{Scenario: "Bound", Platform: LinuxPlatform, Reason: fixtureReason}
	darwin := PlatformBinding{Scenario: "Bound", Platform: DarwinPlatform, Reason: fixtureReason}
	tagged := boundScenario("Bound", platformComment(LinuxPlatform)+"  @e2e-on-linux\n")
	free := boundScenario("Free", "")
	for _, row := range []struct {
		name, feature, want string
		inventory           []PlatformBinding
	}{
		{"exact linux", "Feature: F\n" + tagged + free, "", []PlatformBinding{linux}},
		{"exact darwin", "Feature: F\n" + boundScenario("Bound", platformComment(DarwinPlatform)+"  @e2e-on-darwin\n") + free, "", []PlatformBinding{darwin}},
		{"tag without comment", "Feature: F\n" + boundScenario("Bound", "  @e2e-on-linux\n") + free, "needs one \"# Platform(e2e):", []PlatformBinding{linux}},
		{"comment without tag", "Feature: F\n" + boundScenario("Bound", platformComment(LinuxPlatform)) + free, "has a platform comment and no platform tag", []PlatformBinding{linux}},
		{"comment names the other system", "Feature: F\n" + boundScenario("Bound", platformComment(DarwinPlatform)+"  @e2e-on-linux\n") + free, "comment names darwin", []PlatformBinding{linux}},
		{"inventory names the other system", "Feature: F\n" + tagged + free, "inventory names darwin", []PlatformBinding{darwin}},
		{"inventory gives another reason", "Feature: F\n" + tagged + free, "reason differs", []PlatformBinding{{Scenario: "Bound", Platform: LinuxPlatform, Reason: "another"}}},
		{"scenario absent from the inventory", "Feature: F\n" + tagged + free, "is not in the platform inventory", nil},
		{"inventory row without a scenario", "Feature: F\n" + free, "no scenario carries its tag", []PlatformBinding{linux}},
		{"inventory row twice", "Feature: F\n" + tagged + free, "is duplicated", []PlatformBinding{linux, linux}},
		{"two platform tags", "Feature: F\n" + boundScenario("Bound", platformComment(LinuxPlatform)+"  @e2e-on-linux @e2e-on-darwin\n") + free, "more than one platform tag", []PlatformBinding{linux}},
		{"exempt and bound", "Feature: F\n" + boundScenario("Bound", platformComment(LinuxPlatform)+"  @e2e-exempt @e2e-on-linux\n") + free, "both exempt and bound to a platform", []PlatformBinding{linux}},
		{"unknown system", "Feature: F\n" + boundScenario("Bound", "  @e2e-on-windows\n") + free, "unknown platform tag \"@e2e-on-windows\"", nil},
		{"level without platforms", "Feature: F\n" + boundScenario("Bound", "  @integration-on-linux\n") + free, "unknown platform tag \"@integration-on-linux\"", nil},
		{"tag on the feature", "@e2e-on-linux\nFeature: F\n" + free, "on a Feature", nil},
		{"tag on a rule", "Feature: F\n  @e2e-on-linux\n  Rule: R\n" + free, "on a Rule", nil},
		{"tag on examples", "Feature: F\n  Scenario Outline: Rows\n    Given a portable fixture <kind>\n    When the portable fixture advances\n    Then the portable fixture reaches eleven\n\n  @e2e-on-linux\n    Examples:\n      | kind |\n      | seed |\n" + free, "on Examples", nil},
		{"comment attached to nothing", "Feature: F\n" + free + platformComment(LinuxPlatform), "no scenario stands under", nil},
	} {
		t.Run(row.name, func(t *testing.T) {
			withBindings(t, row.inventory...)
			err := VerifyAt(adapterNamed(t, E2E), newCorpusFixtureDriver().Bindings(), platformFixture(t, row.feature))
			switch {
			case row.want == "" && err != nil:
				t.Fatalf("an exact platform binding was rejected: %v", err)
			case row.want != "" && (err == nil || !strings.Contains(err.Error(), row.want)):
				t.Fatalf("error=%v, want %q", err, row.want)
			}
		})
	}
}

func TestSelectScenariosLeavesOnlyTheOtherLegsScenariosToIt(t *testing.T) {
	t.Parallel()

	scenarios := []Scenario{
		{Name: "both"},
		{Name: "linux", Tags: []string{"@e2e-on-linux"}},
		{Name: "darwin", Tags: []string{"@e2e-on-darwin"}},
		{Name: "exempt", Tags: []string{"@e2e-exempt"}},
	}
	names := func(list []Scenario) []string {
		result := make([]string, 0, len(list))
		for _, scenario := range list {
			result = append(result, scenario.Name)
		}
		return result
	}
	for goos, want := range map[string][2][]string{
		LinuxPlatform:  {{"both", "linux"}, {"darwin"}},
		DarwinPlatform: {{"both", "darwin"}, {"linux"}},
	} {
		run, elsewhere, err := selectScenarios(adapterNamed(t, E2E), goos, scenarios)
		if err != nil || !slices.Equal(names(run), want[0]) || !slices.Equal(names(elsewhere), want[1]) {
			t.Fatalf("%s: run=%q elsewhere=%q err=%v, want %q", goos, names(run), names(elsewhere), err, want)
		}
	}
	if _, _, err := selectScenarios(adapterNamed(t, E2E), "windows", scenarios); err == nil {
		t.Fatal("an unknown system selected an end-to-end run instead of failing")
	}
	run, elsewhere, err := selectScenarios(adapterNamed(t, Unit), "windows", scenarios)
	if err != nil || len(run) != len(scenarios) || len(elsewhere) != 0 {
		t.Fatalf("the unit adapter did not run the whole corpus: run=%d elsewhere=%d err=%v", len(run), len(elsewhere), err)
	}
}

func TestSuiteOptionsAtFiltersByTheHostSystemAndRefusesAnUnknownOne(t *testing.T) {
	t.Parallel()

	for goos, want := range map[string]string{
		LinuxPlatform:  "~@e2e-exempt && ~@e2e-on-darwin",
		DarwinPlatform: "~@e2e-exempt && ~@e2e-on-linux",
	} {
		options, err := SuiteOptionsAt(adapterNamed(t, E2E), "unused", goos)
		if err != nil || options.Tags != want {
			t.Fatalf("%s: options=%+v err=%v, want tags %q", goos, options, err, want)
		}
	}
	if _, err := SuiteOptionsAt(adapterNamed(t, E2E), "unused", "windows"); err == nil {
		t.Fatal("an unknown system was given an end-to-end selection")
	}
}

func TestRequireExecutedHoldsTheRunToTheSelection(t *testing.T) {
	t.Parallel()

	expected := []Scenario{{URI: "a.feature", Name: "row"}, {URI: "a.feature", Name: "row"}, {URI: "b.feature", Name: "one"}}
	if err := requireExecuted(expected, []Scenario{expected[2], expected[0], expected[1]}); err != nil {
		t.Fatalf("the selected set in another order was rejected: %v", err)
	}
	for name, executed := range map[string][]Scenario{
		"one outline row missing": {expected[0], expected[2]},
		"nothing ran":             nil,
		"an unselected scenario":  append(slices.Clone(expected), Scenario{URI: "c.feature", Name: "extra"}),
	} {
		if err := requireExecuted(expected, executed); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

// requirePlatformLegs holds the workflow that runs the end-to-end suites to both systems a scenario may be bound to:
// its test job runs the main surface once on a Linux runner and once on a macOS runner of one matrix.
func requirePlatformLegs(workflow string) error {
	_, job, found := strings.Cut(workflow, "\n  test:\n")
	if !found {
		return errors.New("the main workflow has no test job")
	}
	if next := nextJob.FindStringIndex(job); next != nil {
		job = job[:next[0]]
	}
	matrix := matrixSystems.FindStringSubmatch(job)
	if matrix == nil || !strings.Contains(job, "runs-on: ${{ matrix.os }}") || strings.Contains(job, "exclude:") {
		return errors.New("the test job does not run its whole matrix of operating systems")
	}
	if !strings.Contains(job, "./rhino gate run --surface main") {
		return errors.New("the test job does not run the main surface")
	}
	for _, runner := range []string{"ubuntu-", "macos-"} {
		if !slices.ContainsFunc(strings.Split(matrix[1], ","), func(entry string) bool {
			return strings.HasPrefix(strings.TrimSpace(entry), runner)
		}) {
			return fmt.Errorf("the test job has no %s leg", strings.TrimSuffix(runner, "-"))
		}
	}
	return nil
}

var (
	nextJob       = regexp.MustCompile(`(?m)^  [A-Za-z0-9_-]+:$`)
	matrixSystems = regexp.MustCompile(`(?m)^\s+os: \[([^\]]*)\]$`)
)

func TestMainTestKeepsALinuxAndADarwinLeg(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "main-test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if err = requirePlatformLegs(string(data)); err != nil {
		t.Fatal(err)
	}
	valid := "jobs:\n  test:\n    runs-on: ${{ matrix.os }}\n    strategy:\n      matrix:\n        os: [%s]\n    steps:\n      - run: ./rhino gate run --surface main\n"
	if err = requirePlatformLegs(fmt.Sprintf(valid, "ubuntu-24.04, macos-15")); err != nil {
		t.Fatalf("a workflow with both legs was refused: %v", err)
	}
	for name, workflow := range map[string]string{
		"no macOS leg":        fmt.Sprintf(valid, "ubuntu-24.04"),
		"no Linux leg":        fmt.Sprintf(valid, "macos-15"),
		"no main surface":     strings.Replace(fmt.Sprintf(valid, "ubuntu-24.04, macos-15"), "--surface main", "--surface pull-request", 1),
		"legs in another job": fmt.Sprintf(valid, "ubuntu-24.04") + "  release:\n    runs-on: macos-15\n",
		"excluded leg":        strings.Replace(fmt.Sprintf(valid, "ubuntu-24.04, macos-15"), "    steps:", "        exclude:\n          - os: macos-15\n    steps:", 1),
		"no test job":         "jobs:\n",
	} {
		if err = requirePlatformLegs(workflow); err == nil {
			t.Fatalf("a workflow with %s was accepted", name)
		}
	}
}
