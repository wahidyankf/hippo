package main

import (
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
)

const (
	reasonsFile   = "specs/e2e-exemption-reasons.tsv"
	verdictPrefix = "valid: "
)

// checkReasons keeps the e2e reasons table in step with the reasons the e2e exemptions use. Each row is a reason, a
// TAB, and a verdict that starts with "valid: ". The verdicts are written by a person, not by this check.
func checkReasons(fsys fs.FS, used map[string]bool) []string {
	data, err := fs.ReadFile(fsys, reasonsFile)
	if err != nil {
		return []string{fmt.Sprintf("%s cannot be read: %v", reasonsFile, err)}
	}
	findings, listed := checkRows(string(data))
	for _, reason := range slices.Sorted(maps.Keys(used)) {
		if !listed[reason] {
			findings = append(findings, fmt.Sprintf("e2e reason not in %s: %q", reasonsFile, reason))
		}
	}
	for _, reason := range slices.Sorted(maps.Keys(listed)) {
		if !used[reason] {
			findings = append(findings, fmt.Sprintf("%s lists a reason no feature uses: %q", reasonsFile, reason))
		}
	}
	return findings
}

// checkRows validates each row of the table and returns the reasons the table lists.
func checkRows(text string) ([]string, map[string]bool) {
	var findings []string
	listed := map[string]bool{}
	for index, row := range strings.Split(text, "\n") {
		if row == "" {
			continue
		}
		where := fmt.Sprintf("%s:%d", reasonsFile, index+1)
		reason, verdict, ok := strings.Cut(row, "\t")
		if !ok || strings.Contains(verdict, "\t") {
			findings = append(findings, where+": each row is a reason, a TAB, and a verdict")
			continue
		}
		if !validVerdict(verdict) {
			findings = append(findings, fmt.Sprintf("%s: the verdict must start with %q and name the missing boundary", where, verdictPrefix))
		}
		if listed[reason] {
			findings = append(findings, where+": the reason is listed twice")
		}
		listed[reason] = true
	}
	return findings, listed
}

func validVerdict(verdict string) bool {
	rest, ok := strings.CutPrefix(verdict, verdictPrefix)
	return ok && strings.TrimSpace(rest) != ""
}
