package main

import (
	"strings"
	"testing"
	"testing/fstest"
)

func tsvFindings(tsv string, used ...string) []string {
	usedSet := map[string]bool{}
	for _, reason := range used {
		usedSet[reason] = true
	}
	fsys := fstest.MapFS{"specs/e2e-exemption-reasons.tsv": {Data: []byte(tsv)}}
	return checkReasons(fsys, usedSet)
}

func TestCheckReasons(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, tsv string
		used      []string
		want      string
	}{
		{name: "matching table passes", tsv: "a\tvalid: x\n", used: []string{"a"}},
		{name: "blank rows are ignored", tsv: "\na\tvalid: x\n\n", used: []string{"a"}},
		{name: "row without a tab", tsv: "a valid: x\n", used: []string{"a"}, want: "each row is a reason, a TAB, and a verdict"},
		{name: "verdict with a tab", tsv: "a\tvalid: x\tmore\n", used: []string{"a"}, want: "each row is a reason, a TAB, and a verdict"},
		{name: "verdict not valid", tsv: "a\tnot yet\n", used: []string{"a"}, want: `must start with "valid: "`},
		{name: "empty verdict", tsv: "a\tvalid: \n", used: []string{"a"}, want: `must start with "valid: "`},
		{name: "reason listed twice", tsv: "a\tvalid: x\na\tvalid: y\n", used: []string{"a"}, want: "listed twice"},
		{name: "reason not listed", tsv: "a\tvalid: x\n", used: []string{"a", "b"}, want: `e2e reason not in specs/e2e-exemption-reasons.tsv: "b"`},
		{name: "listed reason unused", tsv: "a\tvalid: x\nb\tvalid: y\n", used: []string{"a"}, want: `lists a reason no feature uses: "b"`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got := tsvFindings(testCase.tsv, testCase.used...)
			if testCase.want == "" {
				if len(got) != 0 {
					t.Fatalf("findings = %q, want none", got)
				}
				return
			}
			if joined := strings.Join(got, "\n"); !strings.Contains(joined, testCase.want) {
				t.Fatalf("findings = %q, want one containing %q", joined, testCase.want)
			}
		})
	}
}

func TestCheckReasonsReportsAMissingTable(t *testing.T) {
	t.Parallel()

	got := checkReasons(fstest.MapFS{}, map[string]bool{})
	if len(got) != 1 || !strings.Contains(got[0], "cannot be read") {
		t.Fatalf("findings = %q, want the unreadable table", got)
	}
}
