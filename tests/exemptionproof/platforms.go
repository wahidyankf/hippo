package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const platformPrefix = "# Platform("

// The systems a scenario may be bound to, as its tag and comment spell them.
const (
	linuxPlatform  = "linux"
	darwinPlatform = "darwin"
)

func platformNames() []string { return []string{linuxPlatform, darwinPlatform} }

var (
	platformTag = regexp.MustCompile(`^@([a-z0-9]+)-on-(.*)$`)
	// deniedReason matches an excuse the behaviour rules refuse as a reason. It is the deny list RHINO applies to an
	// exemption reason; RHINO does not read platform lines, so this check applies it to them.
	deniedReason = regexp.MustCompile(`(?i)\b(difficult(y|ies)?|runtime|run[- ]time|flak(y|iness)|costs?|costly|todo|fixme|tbd|wip|unfinished|work in progress|not yet)\b`)
)

// platformLine is one "# Platform(e2e): <os>; <reason>; alternative-proof: <ref>" comment. problem is empty when the
// line is well formed.
type platformLine struct {
	feature  string
	line     int
	level    string
	platform string
	reason   string
	proof    string
	problem  string
}

const malformedPlatform = `malformed platform line; write "# Platform(e2e): <linux|darwin>; <reason>; alternative-proof: test:<unit|integration> / <name>"`

// parsePlatform splits one platform comment into its level, system, reason, and proof, and names what is wrong with it.
func parsePlatform(file string, line int, text string) platformLine {
	parsed := platformLine{feature: file, line: line, problem: malformedPlatform}
	level, rest, found := strings.Cut(strings.TrimPrefix(text, platformPrefix), "): ")
	system, rest, separated := strings.Cut(rest, "; ")
	reason, proof, proven := strings.Cut(rest, "; alternative-proof:")
	if !found || !separated || !proven {
		return parsed
	}
	parsed.level, parsed.platform = level, system
	parsed.reason, parsed.proof = strings.TrimSpace(reason), strings.TrimSpace(proof)
	parsed.problem = parsed.fault()
	return parsed
}

// fault names why a line that has every part is still refused, or "".
func (p platformLine) fault() string {
	switch {
	case p.level != e2eLevel:
		return fmt.Sprintf("platform level %q: only the e2e level binds a platform", p.level)
	case !slices.Contains(platformNames(), p.platform):
		return fmt.Sprintf("platform %q must be %s", p.platform, strings.Join(platformNames(), " or "))
	case p.reason == "":
		return "the platform line gives no reason"
	case p.proof == "":
		return "the platform line names no alternative-proof"
	case deniedReason.MatchString(p.reason):
		return "the reason is on the deny list"
	}
	return ""
}

// platformTagSystem returns the system of a platform tag, and reports false for any other tag and for an unknown one.
func platformTagSystem(tag string) (string, bool) {
	match := platformTag.FindStringSubmatch(tag)
	if match == nil || match[1] != e2eLevel || !slices.Contains(platformNames(), match[2]) {
		return "", false
	}
	return match[2], true
}

// checkPlatforms verifies one feature's platform lines and counts its tags and lines per system. It returns how many of
// the lines are well formed, and the findings for the rest.
func (x index) checkPlatforms(feature parsedFeature, counts tally) (int, []string) {
	for system, n := range feature.platformTags {
		counts.platformTags[system] += n
	}
	valid := 0
	findings := slices.Clone(feature.misplaced)
	for _, line := range feature.platforms {
		counts.platformLines[line.platform]++
		where := fmt.Sprintf("%s:%d", line.feature, line.line)
		if line.problem != "" {
			findings = append(findings, where+": "+line.problem)
			continue
		}
		valid++
		counts.used[line.reason] = true
		if problem := x.proofProblem(exemption{level: line.level, proof: line.proof}); problem != "" {
			findings = append(findings, where+": "+problem)
		}
	}
	return valid, findings
}

// platformCountFindings compares each system's platform tags with its platform lines.
func platformCountFindings(counts tally) []string {
	var findings []string
	for _, system := range platformNames() {
		if counts.platformTags[system] != counts.platformLines[system] {
			findings = append(findings, fmt.Sprintf("%d @%s-on-%s tags but %d %s platform lines; they must match",
				counts.platformTags[system], e2eLevel, system, counts.platformLines[system], system))
		}
	}
	return findings
}
