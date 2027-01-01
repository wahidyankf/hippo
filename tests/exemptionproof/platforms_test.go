package main

import (
	"strings"
	"testing"
	"testing/fstest"
)

const boundLine = "  # Platform(e2e): linux; only a Linux kernel presents this host; alternative-proof: test:unit / Strict work is refused\n"

const platformReasonRow = "only a Linux kernel presents this host\tvalid: macOS reads no kernel evidence file\n"

// boundFixture is the clean fixture whose second scenario is bound to the Linux leg.
func boundFixture() fstest.MapFS {
	return edit(replaced("  Scenario: Strict work is refused", boundLine+"  @e2e-on-linux\n  Scenario: Strict work is refused"),
		reasonsFile, cleanReasons+platformReasonRow)
}

// rebound returns the bound fixture with one substitution applied to its feature.
func rebound(old, next string) fstest.MapFS {
	fsys := boundFixture()
	feature, found := fsys[featurePath]
	if !found {
		return fstest.MapFS{}
	}
	return edit(fsys, featurePath, strings.Replace(string(feature.Data), old, next, 1))
}

func TestCheckPassesAPlatformBinding(t *testing.T) {
	t.Parallel()

	got, err := check(boundFixture())
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if len(got.findings) != 0 || got.exemptions != 1 || got.platforms != 1 {
		t.Fatalf("report = %+v, want one exemption, one platform binding, and no finding", got)
	}
}

func TestCheckRejectsUnprovenPlatformBindings(t *testing.T) {
	t.Parallel()

	words := []string{"difficult", "runtime", "run time", "flaky", "costly", "todo", "fixme", "tbd", "wip", "unfinished", "work in progress", "not yet"}
	stated := []unproven{
		{name: "proof names no test", fsys: rebound("test:unit / Strict work is refused", "test:unit / Nowhere"), want: "is neither a Go test nor a scenario bound at the unit level"},
		{name: "reason has no verdict", fsys: edit(boundFixture(), reasonsFile, cleanReasons), want: `e2e reason not in specs/e2e-exemption-reasons.tsv: "only a Linux kernel presents this host"`},
		{name: "malformed line", fsys: rebound("linux; only", "linux only"), want: "malformed platform line"},
		{name: "another level", fsys: rebound("Platform(e2e)", "Platform(integration)"), want: "only the e2e level binds a platform"},
		{name: "unknown system", fsys: rebound("linux; only", "windows; only"), want: `platform "windows" must be linux or darwin`},
		{name: "blank reason", fsys: rebound("only a Linux kernel presents this host;", " ;"), want: "the platform line gives no reason"},
		{name: "blank proof", fsys: rebound("test:unit / Strict work is refused", " "), want: "the platform line names no alternative-proof"},
		{name: "tag without a line", fsys: rebound(boundLine, ""), want: "1 @e2e-on-linux tags but 0 linux platform lines"},
		{name: "line without a tag", fsys: rebound("  @e2e-on-linux\n", ""), want: "0 @e2e-on-linux tags but 1 linux platform lines"},
		{name: "tag names the other system", fsys: rebound("@e2e-on-linux", "@e2e-on-darwin"), want: "1 @e2e-on-darwin tags but 0 darwin platform lines"},
		{name: "unknown platform tag", fsys: rebound("@e2e-on-linux", "@e2e-on-windows"), want: "unknown platform tag @e2e-on-windows"},
		{name: "tag on the feature", fsys: rebound("Feature: Admission", "@e2e-on-linux\nFeature: Admission"), want: "a platform tag belongs on one scenario, not on a Feature"},
		{name: "tag on a rule", fsys: rebound("Feature: Admission\n", "Feature: Admission\n  @e2e-on-linux\n  Rule: R\n"), want: "not on a Rule"},
		{name: "tag on examples", fsys: rebound("    Given strict work\n", "    Given strict work\n  @e2e-on-linux\n    Examples:\n"), want: "not on Examples"},
	}
	cases := append(make([]unproven, 0, len(stated)+len(words)), stated...)
	for _, word := range words {
		reason := "only Linux has it, and this is " + word
		cases = append(cases, unproven{
			name: "deny-listed reason " + word,
			fsys: edit(rebound("only a Linux kernel presents this host", reason), reasonsFile, cleanReasons+reason+"\tvalid: a boundary\n"),
			want: "the reason is on the deny list",
		})
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got, err := check(testCase.fsys)
			if err != nil {
				t.Fatalf("check: %v", err)
			}
			if joined := strings.Join(got.findings, "\n"); !strings.Contains(joined, testCase.want) {
				t.Fatalf("findings = %q, want one containing %q", joined, testCase.want)
			}
		})
	}
}

func TestParseFeatureNeverPassesAnExamplesTagToTheNextScenario(t *testing.T) {
	t.Parallel()

	got := parseFeature(samplePath, "Feature: F\n  Scenario Outline: A\n  @e2e-on-linux\n    Examples:\n  Scenario: B\n")
	if len(got.scenarios) != 2 || len(got.scenarios[1].tags) != 0 {
		t.Fatalf("scenarios = %+v, want B untagged", got.scenarios)
	}
}
