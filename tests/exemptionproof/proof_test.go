package main

import "testing"

func TestParseProof(t *testing.T) {
	t.Parallel()

	cases := []struct {
		proof, level, name string
		ok                 bool
	}{
		{"test:unit / TestThing", "unit", "TestThing", true},
		{"test:integration / Healthy samples admit work", "integration", "Healthy samples admit work", true},
		{"test:integration /  padded  ", "integration", "padded", true},
		{"test:e2e / Healthy", "", "", false},
		{"test:integration", "", "", false},
		{"test:integration /", "", "", false},
		{"test:integration / ", "", "", false},
		{"integration / Healthy", "", "", false},
	}
	for _, tc := range cases {
		level, name, ok := parseProof(tc.proof)
		if level != tc.level || name != tc.name || ok != tc.ok {
			t.Errorf("parseProof(%q) = %q, %q, %t; want %q, %q, %t",
				tc.proof, level, name, ok, tc.level, tc.name, tc.ok)
		}
	}
}
