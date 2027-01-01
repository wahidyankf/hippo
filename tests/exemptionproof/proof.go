package main

import "strings"

// parseProof splits an alternative-proof of the form "test:<unit|integration> / <name>" into its level and name.
func parseProof(proof string) (string, string, bool) {
	rest, ok := strings.CutPrefix(proof, "test:")
	if !ok {
		return "", "", false
	}
	level, name, ok := strings.Cut(rest, " / ")
	if !ok || (level != unitLevel && level != integrationLevel) {
		return "", "", false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", "", false
	}
	return level, name, true
}
