package main

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

// report is the result of one check: the numbers of well-formed exemptions and platform bindings, and every problem
// found.
type report struct {
	exemptions int
	platforms  int
	findings   []string
}

type levelName struct{ level, name string }

type levelBinding struct{ level, feature, title string }

// testFile is one test file of one or more levels, with what it declares.
type testFile struct {
	levels   []string
	funcs    []string
	bindings []binding
	whole    bool
}

// index holds what the tests of every level declare, so a proof can be looked up by level and name.
type index struct {
	tests    map[levelName]bool
	bindings map[levelBinding]bool
	byTitle  map[string][]scenario
}

// tally counts what the corpus declares per level and per system, so the tags and their comment lines can be compared.
type tally struct {
	tags          map[string]int
	lines         map[string]int
	platformTags  map[string]int
	platformLines map[string]int
	used          map[string]bool
}

// check reads the behaviour corpus and the test files it names, and verifies every exemption against them.
func check(fsys fs.FS) (report, error) {
	cfg, err := loadConfig(fsys)
	if err != nil {
		return report{}, err
	}
	features, tests, err := collect(fsys, cfg)
	if err != nil {
		return report{}, err
	}
	idx := newIndex(tests, features)
	counts := tally{
		tags: map[string]int{}, lines: map[string]int{},
		platformTags: map[string]int{}, platformLines: map[string]int{},
		used: map[string]bool{},
	}
	var out report
	for _, feature := range features {
		valid, findings := idx.checkFeature(feature, counts)
		out.exemptions += valid
		out.findings = append(out.findings, findings...)
		bound, findings := idx.checkPlatforms(feature, counts)
		out.platforms += bound
		out.findings = append(out.findings, findings...)
	}
	out.findings = append(out.findings, countFindings(counts)...)
	out.findings = append(out.findings, platformCountFindings(counts)...)
	if out.exemptions == 0 {
		out.findings = append(out.findings, "no exemption found under the corpus; the check cannot pass on an empty corpus")
	}
	out.findings = append(out.findings, checkReasons(fsys, counts.used)...)
	return out, nil
}

func newIndex(tests []testFile, features []parsedFeature) index {
	idx := index{tests: map[levelName]bool{}, bindings: map[levelBinding]bool{}, byTitle: map[string][]scenario{}}
	for _, file := range tests {
		idx.addTestFile(file)
	}
	for _, feature := range features {
		for _, s := range feature.scenarios {
			idx.byTitle[s.title] = append(idx.byTitle[s.title], s)
		}
	}
	return idx
}

// checkFeature tallies the exemption tags and lines of one feature. It returns how many of its exemptions are well
// formed, and the findings for the rest and for every proof that does not resolve.
func (x index) checkFeature(feature parsedFeature, counts tally) (int, []string) {
	for level, n := range feature.exemptTags {
		counts.tags[level] += n
	}
	valid := 0
	var findings []string
	for _, comment := range feature.exemptions {
		counts.lines[comment.level]++
		where := fmt.Sprintf("%s:%d", comment.feature, comment.line)
		if comment.problem != "" {
			findings = append(findings, where+": "+comment.problem)
			continue
		}
		valid++
		if comment.level == e2eLevel {
			counts.used[comment.reason] = true
		}
		if problem := x.proofProblem(comment); problem != "" {
			findings = append(findings, where+": "+problem)
		}
	}
	return valid, findings
}

// countFindings compares each level's exemption tags with its exemption lines.
func countFindings(counts tally) []string {
	var findings []string
	for _, level := range levelNames() {
		if counts.tags[level] != counts.lines[level] {
			findings = append(findings, fmt.Sprintf("%d @%s-exempt tags but %d %s exemption lines; they must match",
				counts.tags[level], level, counts.lines[level], level))
		}
	}
	return findings
}

// walker gathers the corpus features and the test files of any level in one walk.
type walker struct {
	fsys     fs.FS
	cfg      config
	features []parsedFeature
	tests    []testFile
}

// collect walks the repository once. It returns the corpus features and the test files of any level, skipping the
// directories the scan excludes.
func collect(fsys fs.FS, cfg config) ([]parsedFeature, []testFile, error) {
	w := &walker{fsys: fsys, cfg: cfg}
	err := fs.WalkDir(fsys, ".", w.visit)
	return w.features, w.tests, err
}

func (w *walker) visit(name string, entry fs.DirEntry, walkErr error) error {
	switch {
	case walkErr != nil:
		return walkErr
	case entry.IsDir():
		if name != "." && slices.Contains(w.cfg.exclude, entry.Name()) {
			return fs.SkipDir
		}
		return nil
	}
	return w.visitFile(name)
}

func (w *walker) visitFile(name string) error {
	levels, err := levelsOf(w.cfg, name)
	if err != nil {
		return err
	}
	corpus := isCorpusFeature(w.cfg.corpus, name)
	if len(levels) == 0 && !corpus {
		return nil
	}
	text, err := fs.ReadFile(w.fsys, name)
	if err != nil {
		return err
	}
	if corpus {
		w.features = append(w.features, parseFeature(name, string(text)))
	}
	if len(levels) == 0 {
		return nil
	}
	whole, err := matchAny(w.cfg.wholeFile, name)
	if err != nil {
		return err
	}
	file, err := parseTestFile(name, string(text), levels, whole)
	if err != nil {
		return err
	}
	w.tests = append(w.tests, file)
	return nil
}

func parseTestFile(name, text string, levels []string, whole bool) (testFile, error) {
	funcs, err := parseGoTests(name, text)
	if err != nil {
		return testFile{}, fmt.Errorf("parse %s: %w", name, err)
	}
	return testFile{levels: levels, funcs: funcs, bindings: parseBindings(text), whole: whole}, nil
}

func levelsOf(cfg config, name string) ([]string, error) {
	var levels []string
	for _, level := range levelNames() {
		matched, err := matchAny(cfg.levels[level], name)
		if err != nil {
			return nil, err
		}
		if matched {
			levels = append(levels, level)
		}
	}
	return levels, nil
}

func isCorpusFeature(roots []string, name string) bool {
	if !strings.HasSuffix(name, ".feature") {
		return false
	}
	for _, root := range roots {
		if strings.HasPrefix(name, strings.TrimSuffix(root, "/")+"/") {
			return true
		}
	}
	return false
}

func (x index) addTestFile(file testFile) {
	for _, level := range file.levels {
		for _, name := range file.funcs {
			x.tests[levelName{level, name}] = true
		}
		for _, b := range file.bindings {
			if b.title != "*" {
				x.bindings[levelBinding{level, b.feature, b.title}] = true
			} else if file.whole {
				x.bindings[levelBinding{level, b.feature, "*"}] = true
			}
		}
	}
}

// proofProblem returns why the alternative-proof of a well-formed exemption does not resolve, or "" when it does.
func (x index) proofProblem(comment exemption) string {
	level, name, ok := parseProof(comment.proof)
	if !ok {
		return fmt.Sprintf("alternative-proof must be \"test:<unit|integration> / <name>\", got %q", comment.proof)
	}
	if level == comment.level {
		return "alternative-proof must be at a level other than " + comment.level
	}
	return x.targetProblem(level, name)
}

// targetProblem returns "" when name is a Go test of the level, or a scenario the level's tests bind and that the
// level does not exempt. Otherwise it names why not.
func (x index) targetProblem(level, name string) string {
	if x.tests[levelName{level, name}] {
		return ""
	}
	exempt := false
	for _, s := range x.byTitle[name] {
		switch {
		case s.tags["@"+level+"-exempt"]:
			exempt = true
		case x.bindings[levelBinding{level, s.feature, name}], x.bindings[levelBinding{level, s.feature, "*"}]:
			return ""
		}
	}
	if exempt {
		return fmt.Sprintf("scenario %q is exempt at the %s level", name, level)
	}
	return fmt.Sprintf("%q is neither a Go test nor a scenario bound at the %s level", name, level)
}
