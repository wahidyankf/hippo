package main

import "testing"

func TestMatchGlob(t *testing.T) {
	t.Parallel()

	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"internal/**/*_test.go", "internal/a/b_test.go", true},
		{"internal/**/*_test.go", "internal/b_test.go", true},
		{"internal/**/*_test.go", "internal/a/b.go", false},
		{"tests/bdd/unit_*_test.go", "tests/bdd/unit_x_test.go", true},
		{"tests/bdd/unit_*_test.go", "tests/bdd/integration_x_test.go", false},
		{"tests/bdd", "tests/bdd/x", false},
		{"a/**", "a", true},
		{"a/b", "a", false},
		{"a/b", "a/b/c", false},
	}
	for _, testCase := range cases {
		got, err := matchGlob(testCase.pattern, testCase.name)
		if err != nil {
			t.Fatalf("matchGlob(%q, %q): %v", testCase.pattern, testCase.name, err)
		}
		if got != testCase.want {
			t.Errorf("matchGlob(%q, %q) = %t, want %t", testCase.pattern, testCase.name, got, testCase.want)
		}
	}
}

func TestMatchGlobRejectsMalformedPatterns(t *testing.T) {
	t.Parallel()

	for _, pattern := range []string{"[", "**/["} {
		if _, err := matchGlob(pattern, "x"); err == nil {
			t.Errorf("matchGlob(%q) accepted a malformed pattern", pattern)
		}
	}
}

func TestMatchAny(t *testing.T) {
	t.Parallel()

	if got, err := matchAny([]string{"a/*", "b/**"}, "b/c/d"); err != nil || !got {
		t.Fatalf("matchAny = %t, %v; want a match", got, err)
	}
	if got, err := matchAny([]string{"a/*"}, "b/c"); err != nil || got {
		t.Fatalf("matchAny = %t, %v; want no match", got, err)
	}
	if _, err := matchAny([]string{"["}, "x"); err == nil {
		t.Fatal("matchAny accepted a malformed pattern")
	}
}
