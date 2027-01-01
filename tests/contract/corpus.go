package contract

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/cucumber/godog"
)

// SuiteOptionsAt returns strict execution options for an explicit recursive corpus on the system goos.
func SuiteOptionsAt(adapter Adapter, featurePath, goos string) (*godog.Options, error) {
	excluded, err := elsewhereTags(adapter, goos)
	if err != nil {
		return nil, err
	}
	if adapter.ExemptionTag != "" {
		excluded = append([]string{adapter.ExemptionTag}, excluded...)
	}
	for index, tag := range excluded {
		excluded[index] = "~" + tag
	}

	return &godog.Options{
		Format: "progress",
		Paths:  []string{featurePath},
		Tags:   strings.Join(excluded, " && "),
		Strict: true,
	}, nil
}

// RunAt validates and executes the complete explicit corpus through one strict adapter. It requires the run to execute
// exactly the scenarios this system's leg owns, and names the ones another system's leg runs.
func RunAt(t *testing.T, adapter Adapter, driver Driver, featurePath string) {
	t.Helper()
	defer driver.Close()

	bindings := driver.Bindings()
	if err := VerifyAt(adapter, bindings, featurePath); err != nil {
		t.Fatal(err)
	}
	inspection, err := inspectCorpus(featurePath)
	if err != nil {
		t.Fatal(err)
	}
	expected, elsewhere, err := selectScenarios(adapter, runtime.GOOS, inspection.scenarios)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range elsewhere {
		t.Logf("%s scenario left to another system's leg: %s: %q %v", adapter.Name, scenario.URI, scenario.Name, scenario.Tags)
	}

	options, err := SuiteOptionsAt(adapter, featurePath, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	options.TestingT = t
	var executed []Scenario
	initialize := func(scenarioContext *godog.ScenarioContext) {
		scenarioContext.Before(func(ctx context.Context, scenario *godog.Scenario) (context.Context, error) {
			executed = append(executed, Scenario{URI: scenario.Uri, Name: scenario.Name})
			driver.Reset()

			return ctx, nil
		})

		for _, binding := range bindings {
			scenarioContext.Step(binding.Pattern, binding.Handler)
		}
	}

	status := godog.TestSuite{
		Name:                "hippo-" + adapter.Name,
		ScenarioInitializer: initialize,
		Options:             options,
	}.Run()

	if status != 0 {
		t.Fatalf("%s behavior suite exited %d", adapter.Name, status)
	}
	if err = requireExecuted(expected, executed); err != nil {
		t.Fatalf("%s behavior suite did not run its selection: %v", adapter.Name, err)
	}
}

// inspectCorpus parses every feature file beneath featurePath, and fails if the parser saw fewer than the disk holds.
func inspectCorpus(featurePath string) (corpusInspection, error) {
	corpusOptions := &godog.Options{Paths: []string{featurePath}, Strict: true}
	features, err := (godog.TestSuite{Options: corpusOptions}).RetrieveFeatures()
	if err != nil {
		return corpusInspection{}, fmt.Errorf("retrieve behavior corpus: %w", err)
	}

	diskFeatures, err := countDiskFeaturesAt(featurePath)
	if err != nil {
		return corpusInspection{}, fmt.Errorf("walk behavior corpus: %w", err)
	}
	if diskFeatures == 0 || len(features) != diskFeatures {
		return corpusInspection{}, fmt.Errorf("parsed %d of %d canonical behavior features", len(features), diskFeatures)
	}

	inspection := corpusInspection{}

	for _, feature := range features {
		mergeInspection(&inspection, inspectFeature(feature.Uri, feature.Feature, feature.Pickles))
		inspection.platforms.inspectPlatformFeature(feature.Uri, feature.Feature, feature.Comments)
	}

	return inspection, nil
}

// VerifyAt validates the complete recursive corpus before any execution filtering.
func VerifyAt(adapter Adapter, bindings []StepBinding, featurePath string) error {
	inspection, err := inspectCorpus(featurePath)
	if err != nil {
		return err
	}

	if inspection.astScenarios == 0 || len(inspection.scenarios) == 0 {
		inspection.structuralError = append(inspection.structuralError, errors.New("behavior corpus has no scenarios"))
	}
	inspection.structuralError = append(inspection.structuralError, ValidateBindings(bindings, inspection.steps)...)
	inspection.structuralError = append(inspection.structuralError, ValidateExemptions(adapter, inspection.scenarios)...)
	inspection.structuralError = append(inspection.structuralError, validatePlatforms(adapter, inspection.platforms)...)
	if runnableScenarios(adapter, inspection.scenarios) == 0 {
		inspection.structuralError = append(inspection.structuralError, fmt.Errorf("%s adapter runs no scenarios", adapter.Name))
	}

	return combineErrors(inspection.structuralError)
}
