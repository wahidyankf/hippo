package main

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

// repoConfigFile is the gate registry. Its policies.behaviour section names the corpus, the test files of each level,
// and the runners that execute whole feature files.
const repoConfigFile = "repo-config.yml"

// config is the behaviour section of the repository's gate registry, plus the directories the walk skips.
type config struct {
	corpus    []string
	levels    map[string][]string
	wholeFile []string
	exclude   []string
}

// registry holds the keys of a block-style YAML file by their dotted paths: block sequences in lists, and plain
// scalars in scalars.
type registry struct {
	lists   map[string][]string
	scalars map[string]string
}

// openKey is a mapping key whose children are still being read.
type openKey struct {
	indent int
	path   string
}

// The behaviour levels, as the corpus and the gate registry spell them.
const (
	unitLevel        = "unit"
	integrationLevel = "integration"
	e2eLevel         = "e2e"
)

// levelNames lists the behaviour levels in the order the checker reports them.
func levelNames() []string {
	return []string{unitLevel, integrationLevel, e2eLevel}
}

func isLevel(level string) bool {
	return slices.Contains(levelNames(), level)
}

// loadConfig reads the behaviour section of repo-config.yml. A missing part is an error, so the check never runs
// against an empty or partial layout.
func loadConfig(fsys fs.FS) (config, error) {
	data, err := fs.ReadFile(fsys, repoConfigFile)
	if err != nil {
		return config{}, fmt.Errorf("read %s: %w", repoConfigFile, err)
	}
	reg := parseRegistry(string(data))
	corpus, err := requireList(reg, "policies.behaviour.corpus", "behaviour corpus")
	if err != nil {
		return config{}, err
	}
	wholeFile, err := requireList(reg, "policies.behaviour.whole-file", "whole-file runners")
	if err != nil {
		return config{}, err
	}
	cfg := config{
		corpus:    corpus,
		levels:    map[string][]string{},
		wholeFile: wholeFile,
		exclude:   reg.lists["scan.exclude-directories"],
	}
	for _, level := range levelNames() {
		files, err := requireList(reg, "policies.behaviour.levels."+level, "test files for the "+level+" level")
		if err != nil {
			return config{}, err
		}
		cfg.levels[level] = files
	}
	return cfg, nil
}

// requireList returns the block sequence at key. A value written another way, or a missing or empty sequence, is an
// error that names what the check needed.
func requireList(reg registry, key, what string) ([]string, error) {
	if value, ok := reg.scalars[key]; ok {
		return nil, fmt.Errorf("repo-config.yml: %s must be a block list, not %q", key, value)
	}
	items := reg.lists[key]
	if len(items) == 0 {
		return nil, fmt.Errorf("repo-config.yml names no %s", what)
	}
	return items, nil
}

// parseRegistry reads the block-style subset of YAML the gate registry uses: nested mappings, block sequences, and
// plain scalars. A line outside that subset is skipped, and requireList fails when a key the check needs is missing
// or is written another way, so a registry changed in shape cannot be read silently.
func parseRegistry(text string) registry {
	reg := registry{lists: map[string][]string{}, scalars: map[string]string{}}
	var open []openKey
	for raw := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimLeft(raw, " ")
		indent := len(raw) - len(trimmed)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if item, ok := strings.CutPrefix(trimmed, "- "); ok {
			open = popTo(open, indent, false)
			if len(open) > 0 {
				top := open[len(open)-1].path
				reg.lists[top] = append(reg.lists[top], strings.TrimSpace(item))
			}
			continue
		}
		key, value, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		open = popTo(open, indent, true)
		path := strings.TrimSpace(key)
		if len(open) > 0 {
			path = open[len(open)-1].path + "." + path
		}
		if value = strings.TrimSpace(value); value == "" {
			open = append(open, openKey{indent: indent, path: path})
		} else {
			reg.scalars[path] = value
		}
	}
	return reg
}

// popTo drops the open keys that a line at indent has left. A key at the same indent stays open for a sequence
// written without extra indentation, unless the line is a key itself.
func popTo(open []openKey, indent int, inclusive bool) []openKey {
	for len(open) > 0 {
		top := open[len(open)-1].indent
		if top < indent || (!inclusive && top == indent) {
			break
		}
		open = open[:len(open)-1]
	}
	return open
}
