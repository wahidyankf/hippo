package main

import (
	"reflect"
	"strings"
	"testing"
)

const featureSample = `@e2e-exempt
Feature: Admission

  # Exemption(e2e): requires synthetic samples; alternative-proof: test:integration / Healthy samples admit work
  @e2e-exempt
  Scenario: Healthy samples admit work
    Given a healthy host

  @integration-exempt @unit-exempt
  Scenario Outline: Strict work is refused
    Given strict work

  Scenario: Plain
    Given nothing
`

const samplePath = "specs/behaviours/admission.feature"

func TestParseFeatureScenarios(t *testing.T) {
	t.Parallel()

	want := []struct {
		title string
		line  int
		tags  []string
	}{
		{"Healthy samples admit work", 6, []string{"@e2e-exempt"}},
		{"Strict work is refused", 10, []string{"@integration-exempt", "@unit-exempt"}},
		{"Plain", 13, nil},
	}
	got := parseFeature(samplePath, featureSample).scenarios
	if len(got) != len(want) {
		t.Fatalf("scenarios = %d, want %d", len(got), len(want))
	}
	for i, wantScen := range want {
		scen := got[i]
		if scen.feature != samplePath || scen.title != wantScen.title || scen.line != wantScen.line {
			t.Fatalf("scenario %d = %+v, want %q at line %d", i, scen, wantScen.title, wantScen.line)
		}
		if len(scen.tags) != len(wantScen.tags) {
			t.Fatalf("scenario %q tags = %v, want %v", wantScen.title, scen.tags, wantScen.tags)
		}
		for _, tag := range wantScen.tags {
			if !scen.tags[tag] {
				t.Fatalf("scenario %q lacks tag %s", wantScen.title, tag)
			}
		}
	}
}

func TestParseFeatureExemptions(t *testing.T) {
	t.Parallel()

	got := parseFeature(samplePath, featureSample).exemptions
	want := []exemption{{
		feature: samplePath,
		line:    4,
		level:   "e2e",
		reason:  "requires synthetic samples",
		proof:   "test:integration / Healthy samples admit work",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("exemptions = %+v, want %+v", got, want)
	}
}

func TestParseFeatureCountsExemptTags(t *testing.T) {
	t.Parallel()

	got := parseFeature(samplePath, featureSample).exemptTags
	want := map[string]int{"e2e": 2, "integration": 1, "unit": 1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("exemptTags = %v, want %v", got, want)
	}
}

func TestExemptTagLevel(t *testing.T) {
	t.Parallel()

	cases := []struct {
		tag, level string
		ok         bool
	}{
		{"@e2e-exempt", "e2e", true},
		{"@unit-exempt", "unit", true},
		{"@foo-exempt", "", false},
		{"e2e-exempt", "", false},
		{"@e2e", "", false},
	}
	for _, testCase := range cases {
		level, ok := exemptTagLevel(testCase.tag)
		if level != testCase.level || ok != testCase.ok {
			t.Errorf("exemptTagLevel(%q) = %q, %t; want %q, %t", testCase.tag, level, ok, testCase.level, testCase.ok)
		}
	}
}

func TestParseExemption(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, text, level, reason, proof, problem string
	}{
		{
			name:  "well formed",
			text:  "# Exemption(e2e): r; alternative-proof: test:integration / T",
			level: "e2e", reason: "r", proof: "test:integration / T",
		},
		{
			name:  "integration level",
			text:  "# Exemption(integration): r; alternative-proof: test:unit / T",
			level: "integration", reason: "r", proof: "test:unit / T",
		},
		{name: "no header colon", text: "# Exemption(e2e) r", problem: "malformed exemption"},
		{name: "no proof label", text: "# Exemption(e2e): r; proof: x", level: "e2e", problem: "malformed exemption"},
		{
			name:  "unit level has no exemption",
			text:  "# Exemption(unit): r; alternative-proof: test:integration / T",
			level: "unit", reason: "r", proof: "test:integration / T",
			problem: "must be integration or e2e",
		},
		{
			name:  "blank reason",
			text:  "# Exemption(e2e): ; alternative-proof: test:integration / T",
			level: "e2e", proof: "test:integration / T", problem: "the exemption gives no reason",
		},
		{
			name:  "blank proof",
			text:  "# Exemption(e2e): r; alternative-proof: ",
			level: "e2e", reason: "r", problem: "the exemption names no alternative-proof",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got := parseExemption(samplePath, 7, testCase.text)
			if got.feature != samplePath || got.line != 7 {
				t.Fatalf("location = %s:%d", got.feature, got.line)
			}
			if got.level != testCase.level || got.reason != testCase.reason || got.proof != testCase.proof {
				t.Fatalf("parsed = %+v", got)
			}
			if !strings.Contains(got.problem, testCase.problem) || (testCase.problem == "" && got.problem != "") {
				t.Fatalf("problem = %q, want one containing %q", got.problem, testCase.problem)
			}
		})
	}
}
