package main

import (
	"errors"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const cleanConfig = `policies:
  behaviour:
    corpus:
      - specs/behaviours
    levels:
      unit:
        - internal/**/*_test.go
        - tests/bdd/unit_*_test.go
      integration:
        - tests/integration/**/*_test.go
        - tests/bdd/integration_*_test.go
      e2e:
        - tests/e2e/**/*_test.go
        - tests/bdd/e2e_*_test.go
    whole-file:
      - tests/bdd/unit_*_test.go
      - tests/bdd/integration_*_test.go
      - tests/bdd/e2e_*_test.go
scan:
  exclude-directories:
    - node_modules
`

const cleanFeature = `Feature: Admission

  # Exemption(e2e): requires synthetic samples; alternative-proof: test:integration / Healthy samples admit work
  @e2e-exempt
  Scenario: Healthy samples admit work
    Given a healthy host

  Scenario: Strict work is refused
    Given strict work
`

const cleanReasons = "requires synthetic samples\tvalid: the binary cannot inject samples\n"

const wholeFileBinding = `package bdd_test

// @scenario specs/behaviours/admission.feature: *

func TestRunsBehaviours() {}
`

const featurePath = "specs/behaviours/admission.feature"

var errBroken = errors.New("broken read")

// brokenFS fails to open one name, so the checker's read errors can be reached.
type brokenFS struct {
	fs.FS

	failOpen string
}

func (b brokenFS) Open(name string) (fs.File, error) {
	if name == b.failOpen {
		return nil, errBroken
	}
	return b.FS.Open(name)
}

func cleanFixture() fstest.MapFS {
	return fstest.MapFS{
		"repo-config.yml":                          {Data: []byte(cleanConfig)},
		featurePath:                                {Data: []byte(cleanFeature)},
		"specs/e2e-exemption-reasons.tsv":          {Data: []byte(cleanReasons)},
		"tests/bdd/unit_behaviours_test.go":        {Data: []byte(wholeFileBinding)},
		"tests/bdd/integration_behaviours_test.go": {Data: []byte(wholeFileBinding)},
	}
}

// edit returns a copy of fsys with name holding text.
func edit(fsys fstest.MapFS, name, text string) fstest.MapFS {
	out := fstest.MapFS{}
	maps.Copy(out, fsys)
	out[name] = &fstest.MapFile{Data: []byte(text)}
	return out
}

// drop returns a copy of fsys without name.
func drop(fsys fstest.MapFS, name string) fstest.MapFS {
	out := fstest.MapFS{}
	for key, file := range fsys {
		if key != name {
			out[key] = file
		}
	}
	return out
}

// withFeature returns the clean fixture with its feature file replaced.
func withFeature(text string) fstest.MapFS {
	return edit(cleanFixture(), featurePath, text)
}

// replaced returns the clean feature with one exact substitution applied.
func replaced(old, next string) fstest.MapFS {
	return withFeature(strings.Replace(cleanFeature, old, next, 1))
}

// unproven is a corpus that must be rejected, and a fragment of the finding that rejects it.
type unproven struct {
	name string
	fsys fstest.MapFS
	want string
}

func TestCheckPassesCleanCorpus(t *testing.T) {
	t.Parallel()

	got, err := check(cleanFixture())
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if len(got.findings) != 0 {
		t.Fatalf("findings = %q, want none", got.findings)
	}
	if got.exemptions != 1 {
		t.Fatalf("exemptions = %d, want 1", got.exemptions)
	}
}

func TestCheckRejectsUnprovenExemptions(t *testing.T) {
	t.Parallel()

	cases := slices.Concat(proofCases(), formatCases(), corpusCases())
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got, err := check(testCase.fsys)
			if err != nil {
				t.Fatalf("check: %v", err)
			}
			joined := strings.Join(got.findings, "\n")
			if !strings.Contains(joined, testCase.want) {
				t.Fatalf("findings = %q, want one containing %q", joined, testCase.want)
			}
		})
	}
}

// proofCases are exemptions whose alternative-proof names no test at the level it needs.
func proofCases() []unproven {
	return []unproven{
		{
			name: "bare proof names no test",
			fsys: replaced("test:integration / Healthy samples admit work", "test:integration"),
			want: `alternative-proof must be "test:<unit|integration> / <name>"`,
		},
		{
			name: "proof names no existing test",
			fsys: replaced("test:integration / Healthy samples admit work", "test:integration / No such scenario"),
			want: "is neither a Go test nor a scenario bound at the integration level",
		},
		{
			name: "proof names a Go test that does not exist",
			fsys: replaced("test:integration / Healthy samples admit work", "test:unit / TestNowhere"),
			want: "is neither a Go test nor a scenario bound at the unit level",
		},
		{
			name: "proof at the exemption's own level",
			fsys: withFeature(strings.NewReplacer(
				"Exemption(e2e)", "Exemption(integration)",
				"@e2e-exempt", "@integration-exempt",
			).Replace(cleanFeature)),
			want: "must be at a level other than integration",
		},
		{
			name: "binding deleted",
			fsys: drop(cleanFixture(), "tests/bdd/integration_behaviours_test.go"),
			want: "is neither a Go test nor a scenario bound at the integration level",
		},
		{
			name: "star binding outside the whole-file runners",
			fsys: edit(drop(cleanFixture(), "tests/bdd/integration_behaviours_test.go"),
				"tests/integration/extra_test.go", wholeFileBinding),
			want: "is neither a Go test nor a scenario bound at the integration level",
		},
		{
			name: "proof scenario exempt at its level",
			fsys: withFeature(strings.NewReplacer(
				"test:integration / Healthy samples admit work", "test:integration / Strict work is refused",
				"  Scenario: Strict work is refused", "  @integration-exempt\n  Scenario: Strict work is refused",
			).Replace(cleanFeature)),
			want: "is exempt at the integration level",
		},
	}
}

// formatCases are exemption lines and tags that do not follow the form the check reads.
func formatCases() []unproven {
	return []unproven{
		{
			name: "malformed exemption",
			fsys: replaced("Exemption(e2e):", "Exemption(e2e)"),
			want: "malformed exemption",
		},
		{
			name: "unknown exemption level",
			fsys: replaced("Exemption(e2e):", "Exemption(unit):"),
			want: "must be integration or e2e",
		},
		{
			name: "exemption without a reason",
			fsys: replaced("requires synthetic samples; alternative", " ; alternative"),
			want: "the exemption gives no reason",
		},
		{
			name: "exemption without a proof",
			fsys: replaced("test:integration / Healthy samples admit work", ""),
			want: "malformed exemption",
		},
		{
			name: "tag without a matching exemption line",
			fsys: replaced("  Scenario: Strict work is refused", "  @e2e-exempt\n  Scenario: Strict work is refused"),
			want: "2 @e2e-exempt tags but 1 e2e exemption lines",
		},
		{
			name: "corpus with no exemption",
			fsys: withFeature("Feature: Plain\n\n  Scenario: Only\n    Given a host\n"),
			want: "the check cannot pass on an empty corpus",
		},
	}
}

// corpusCases are reasons tables and proofs that fail outside the feature files.
func corpusCases() []unproven {
	return []unproven{
		{
			name: "e2e reason missing from the table",
			fsys: edit(cleanFixture(), "specs/e2e-exemption-reasons.tsv", "other reason\tvalid: a boundary\n"),
			want: `e2e reason not in specs/e2e-exemption-reasons.tsv: "requires synthetic samples"`,
		},
		{
			name: "reasons table missing",
			fsys: drop(cleanFixture(), "specs/e2e-exemption-reasons.tsv"),
			want: "specs/e2e-exemption-reasons.tsv cannot be read",
		},
	}
}

func TestCheckAcceptsResolvableProofs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		fsys fstest.MapFS
	}{
		{
			name: "proof names a Go test at its level",
			fsys: edit(replaced("test:integration / Healthy samples admit work", "test:unit / TestHelper"),
				"internal/x/x_test.go", "package x\n\nfunc TestHelper() {}\n"),
		},
		{
			name: "named binding binds one scenario",
			fsys: edit(drop(replaced("test:integration / Healthy samples admit work",
				"test:unit / Strict work is refused"), "tests/bdd/unit_behaviours_test.go"),
				"tests/bdd/unit_named_test.go",
				"// @scenario specs/behaviours/admission.feature: Strict work is refused\n\npackage bdd_test\n"),
		},
		{
			name: "feature outside the corpus is not read",
			fsys: edit(cleanFixture(), "docs/example.feature", "# Exemption(e2e): r; alternative-proof: bare\n"),
		},
		{
			name: "excluded directory is skipped",
			fsys: edit(cleanFixture(), "node_modules/pkg/notes.txt", "not read\n"),
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got, err := check(testCase.fsys)
			if err != nil {
				t.Fatalf("check: %v", err)
			}
			if len(got.findings) != 0 {
				t.Fatalf("findings = %q, want none", got.findings)
			}
		})
	}
}

func TestCheckReportsErrorsThatStopTheRun(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		fsys fs.FS
	}{
		{name: "no repo config", fsys: fstest.MapFS{}},
		{name: "unparseable test file", fsys: edit(cleanFixture(), "tests/bdd/unit_bad_test.go", "package x\nfunc (")},
		{
			name: "malformed glob in the config",
			fsys: edit(cleanFixture(), "repo-config.yml", strings.Replace(cleanConfig,
				"tests/bdd/unit_*_test.go", "tests/bdd/[unit_*_test.go", 1)),
		},
		{
			name: "malformed whole-file glob in the config",
			fsys: edit(cleanFixture(), "repo-config.yml", strings.Replace(cleanConfig,
				"    whole-file:\n      - tests/bdd/unit_*_test.go", "    whole-file:\n      - tests/bdd/[unit_*_test.go\n      - tests/bdd/unit_*_test.go", 1)),
		},
		{name: "feature cannot be read", fsys: brokenFS{FS: cleanFixture(), failOpen: featurePath}},
		{name: "directory cannot be read", fsys: brokenFS{FS: cleanFixture(), failOpen: "specs"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if _, err := check(testCase.fsys); err == nil {
				t.Fatal("check succeeded, want an error")
			}
		})
	}
}
