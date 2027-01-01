package main

import (
	"fmt"
	"strings"
)

const exemptionPrefix = "# Exemption("

// scenario is one Scenario or Scenario Outline of a feature, with the tags written directly above it.
type scenario struct {
	feature string
	title   string
	line    int
	tags    map[string]bool
}

// exemption is one "# Exemption(<level>): <reason>; alternative-proof: <ref>" comment. problem is empty when the line
// is well formed.
type exemption struct {
	feature string
	line    int
	level   string
	reason  string
	proof   string
	problem string
}

type parsedFeature struct {
	scenarios  []scenario
	exemptions []exemption
	exemptTags map[string]int
}

// parseFeature reads the scenarios, exemption comments, and exemption tags of one feature file.
func parseFeature(file, text string) parsedFeature {
	parsed := parsedFeature{exemptTags: map[string]int{}}
	pending := map[string]bool{}
	for index, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, exemptionPrefix):
			parsed.exemptions = append(parsed.exemptions, parseExemption(file, index+1, line))
		case strings.HasPrefix(line, "@"):
			for tag := range strings.FieldsSeq(line) {
				pending[tag] = true
				if level, ok := exemptTagLevel(tag); ok {
					parsed.exemptTags[level]++
				}
			}
		case strings.HasPrefix(line, "Feature:"):
			pending = map[string]bool{}
		case strings.HasPrefix(line, "Scenario:"), strings.HasPrefix(line, "Scenario Outline:"):
			_, title, _ := strings.Cut(line, ":")
			parsed.scenarios = append(parsed.scenarios, scenario{
				feature: file,
				title:   strings.TrimSpace(title),
				line:    index + 1,
				tags:    pending,
			})
			pending = map[string]bool{}
		}
	}
	return parsed
}

// parseExemption splits one exemption comment into its level, reason, and proof, and names what is wrong with it.
func parseExemption(file string, line int, text string) exemption {
	parsed := exemption{feature: file, line: line}
	rest := strings.TrimPrefix(text, exemptionPrefix)
	level, rest, found := strings.Cut(rest, "): ")
	if !found {
		parsed.problem = malformedExemption
		return parsed
	}
	parsed.level = level
	reason, proof, found := strings.Cut(rest, "; alternative-proof: ")
	if !found {
		parsed.problem = malformedExemption
		return parsed
	}
	parsed.reason = strings.TrimSpace(reason)
	parsed.proof = strings.TrimSpace(proof)
	switch {
	case level != integrationLevel && level != e2eLevel:
		parsed.problem = fmt.Sprintf("exemption level %q must be integration or e2e", level)
	case parsed.reason == "":
		parsed.problem = "the exemption gives no reason"
	case parsed.proof == "":
		parsed.problem = "the exemption names no alternative-proof"
	}
	return parsed
}

// exemptTagLevel returns the level of an exemption tag such as @e2e-exempt.
func exemptTagLevel(tag string) (string, bool) {
	name, ok := strings.CutPrefix(tag, "@")
	if !ok {
		return "", false
	}
	level, ok := strings.CutSuffix(name, "-exempt")
	if !ok || !isLevel(level) {
		return "", false
	}
	return level, true
}

const malformedExemption = `malformed exemption; write "# Exemption(<level>): <reason>; alternative-proof: test:<unit|integration> / <name>"`
