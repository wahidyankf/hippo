package main

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestLoadConfigReadsTheBehaviourSection(t *testing.T) {
	t.Parallel()

	cfg, err := loadConfig(cleanFixture())
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if !slices.Equal(cfg.corpus, []string{"specs/behaviours"}) {
		t.Fatalf("corpus = %q", cfg.corpus)
	}
	if len(cfg.levels) != 3 || len(cfg.levels["e2e"]) != 2 {
		t.Fatalf("levels = %q", cfg.levels)
	}
	if len(cfg.wholeFile) != 3 {
		t.Fatalf("wholeFile = %q", cfg.wholeFile)
	}
	if !slices.Equal(cfg.exclude, []string{"node_modules"}) {
		t.Fatalf("exclude = %q", cfg.exclude)
	}
}

func TestLoadConfigRejectsIncompleteConfigs(t *testing.T) {
	t.Parallel()

	noWhole := "policies:\n  behaviour:\n    corpus:\n      - specs/behaviours\n    levels:\n" +
		"      unit:\n        - a\n      integration:\n        - b\n      e2e:\n        - c\n"
	noE2E := "policies:\n  behaviour:\n    corpus:\n      - specs/behaviours\n    whole-file:\n      - a\n" +
		"    levels:\n      unit:\n        - a\n      integration:\n        - b\n"

	cases := []struct {
		name string
		fsys fstest.MapFS
		want string
	}{
		{name: "missing file", fsys: fstest.MapFS{}, want: "read repo-config.yml"},
		{
			name: "flow style instead of block style",
			fsys: fstest.MapFS{"repo-config.yml": {Data: []byte("policies: [\n")}},
			want: "names no behaviour corpus",
		},
		{
			name: "corpus written as a flow list",
			fsys: fstest.MapFS{"repo-config.yml": {Data: []byte(strings.Replace(cleanConfig,
				"    corpus:\n      - specs/behaviours\n", "    corpus: [specs/behaviours]\n", 1))}},
			want: "must be a block list",
		},
		{
			name: "no corpus",
			fsys: fstest.MapFS{"repo-config.yml": {Data: []byte(strings.Replace(cleanConfig,
				"      - specs/behaviours\n", "", 1))}},
			want: "names no behaviour corpus",
		},
		{name: "no whole-file runners", fsys: fstest.MapFS{"repo-config.yml": {Data: []byte(noWhole)}}, want: "names no whole-file runners"},
		{name: "no e2e level", fsys: fstest.MapFS{"repo-config.yml": {Data: []byte(noE2E)}}, want: "no test files for the e2e level"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := loadConfig(testCase.fsys)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("loadConfig error = %v, want one containing %q", err, testCase.want)
			}
		})
	}
}

func TestParseRegistryReadsKeysByPath(t *testing.T) {
	t.Parallel()

	text := "- orphan item\nschema: rhino/repo-config/v2\n# a comment line\nno colon here\npolicies:\n" +
		"  behaviour:\n    corpus:\n      - specs/behaviours\n    levels:\n      unit:\n        - internal/**/*_test.go\n" +
		"    whole-file:\n    - tests/bdd/unit_*_test.go\n" +
		"scan:\n  exclude-directories: [node_modules]\n  empty:\n"
	reg := parseRegistry(text)

	if got := reg.scalars["schema"]; got != "rhino/repo-config/v2" {
		t.Fatalf("schema = %q", got)
	}
	if got := reg.scalars["scan.exclude-directories"]; got != "[node_modules]" {
		t.Fatalf("exclude-directories = %q, want the flow value kept as written", got)
	}
	want := map[string][]string{
		"policies.behaviour.corpus":      {"specs/behaviours"},
		"policies.behaviour.levels.unit": {"internal/**/*_test.go"},
		"policies.behaviour.whole-file":  {"tests/bdd/unit_*_test.go"},
	}
	for key, items := range want {
		if !slices.Equal(reg.lists[key], items) {
			t.Fatalf("lists[%s] = %q, want %q", key, reg.lists[key], items)
		}
	}
	if len(reg.lists) != len(want) {
		t.Fatalf("lists = %q, want only the %d sequences above", reg.lists, len(want))
	}
	if _, ok := reg.scalars["scan.empty"]; ok {
		t.Fatal("a key with no value was read as a scalar")
	}
}
