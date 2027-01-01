package main

import (
	"slices"
	"testing"
)

func TestParseBindingsReadsScenarioComments(t *testing.T) {
	t.Parallel()

	text := "package bdd_test\n\n// @scenario specs/behaviours/a.feature: *\n" +
		"// @scenario specs/behaviours/a.feature: Title: with colon\n// plain comment\nvar x = 1\n"
	got := parseBindings(text)
	want := []binding{
		{feature: "specs/behaviours/a.feature", title: "*"},
		{feature: "specs/behaviours/a.feature", title: "Title: with colon"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("parseBindings = %+v, want %+v", got, want)
	}
}

func TestParseBinding(t *testing.T) {
	t.Parallel()

	cases := []struct {
		line, feature, title string
		ok                   bool
	}{
		{"// @scenario f.feature: T", "f.feature", "T", true},
		{"//@scenario f.feature:T", "f.feature", "T", true},
		{"// @scenario no colon", "", "", false},
		{"/* @scenario f: T", "", "", false},
		{"// just a comment", "", "", false},
		{"", "", "", false},
	}
	for _, tc := range cases {
		feature, title, ok := parseBinding(tc.line)
		if feature != tc.feature || title != tc.title || ok != tc.ok {
			t.Errorf("parseBinding(%q) = %q, %q, %t; want %q, %q, %t",
				tc.line, feature, title, ok, tc.feature, tc.title, tc.ok)
		}
	}
}

func TestParseGoTestsNamesTopLevelTests(t *testing.T) {
	t.Parallel()

	got, err := parseGoTests("x_test.go", "package x\nfunc TestA() {}\nfunc (T) TestB() {}\nfunc helper() {}\nfunc TestC() {}\n")
	if err != nil {
		t.Fatalf("parseGoTests: %v", err)
	}
	if !slices.Equal(got, []string{"TestA", "TestC"}) {
		t.Fatalf("parseGoTests = %q", got)
	}
	if _, err := parseGoTests("bad_test.go", "package x\nfunc ("); err == nil {
		t.Fatal("parseGoTests accepted unparseable source")
	}
}
