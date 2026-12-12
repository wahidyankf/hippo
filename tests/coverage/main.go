package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"strconv"
	"strings"
)

func run() int {
	profile := flag.String("profile", "", "Go coverage profile")
	files := flag.String("files", "", "comma-separated production files")
	directories := flag.String("directories", "", "comma-separated deterministic production directories")
	minimum := flag.Float64("minimum", 99, "minimum covered statement percentage")
	packages := flag.String("packages", "", "comma-separated import paths, each gated on its own and on the aggregate")

	flag.Parse()

	if *packages != "" {
		return reportPackages(*profile, *packages, *minimum)
	}

	selected := map[string]bool{}
	runStep2(files, selected, directories)
	return runStep1(selected, profile, minimum)
}

// runStep1 is one step of run.
func runStep1(selected map[string]bool, profile *string, minimum *float64) int {
	// Declaration-only files have no blocks in a Go coverage profile. Discover
	// bodies rather than excluding filenames, so methods and global closures
	// remain selected even when their bodies contain zero statements.
	for file := range selected {
		source, readError := os.ReadFile(file)
		if readError != nil {
			panic(readError)
		}
		hasBody, parseError := coverageHasBody(source)
		if parseError != nil {
			panic(parseError)
		}
		if !hasBody {
			delete(selected, file)
		}
	}

	input, err := os.Open(*profile)
	if err != nil {
		panic(err)
	}
	defer func() { _ = input.Close() }() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.

	counts, countError := countCoverage(input, selected)
	if countError != nil {
		panic(countError)
	}
	covered, total := counts.covered, counts.total

	percentage := float64(covered) * 100 / float64(total)
	_, _ = fmt.Fprintf(os.Stdout, "selected production line coverage: %.2f%% (%d/%d statements)\n", percentage, covered, total) //nolint:errcheck // A diagnostic on stdio has nowhere to report its own write failure.

	if percentage < *minimum {
		return 1
	}

	return 0
}

// runStep2 is one step of run.
func runStep2(files *string, selected map[string]bool, directories *string) {
	for file := range strings.SplitSeq(*files, ",") {
		if cleaned := strings.TrimSpace(file); cleaned != "" {
			selected[cleaned] = true
		}
	}

	for directory := range strings.SplitSeq(*directories, ",") {
		directory = strings.TrimSpace(directory)
		if directory == "" {
			continue
		}

		entries, readError := os.ReadDir(directory)
		if readError != nil {
			panic(readError)
		}

		for _, entry := range entries {
			name := entry.Name()
			if !entry.Type().IsRegular() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}

			selected[directory+"/"+name] = true
		}
	}
}

func main() {
	os.Exit(run())
}

func coverageHasBody(source []byte) (bool, error) {
	file, err := parser.ParseFile(token.NewFileSet(), "", source, parser.SkipObjectResolution)
	if err != nil {
		return false, err
	}
	hasBody := false
	ast.Inspect(file, func(node ast.Node) bool {
		switch value := node.(type) { //nolint:exhaustive // The walk acts on a few node kinds; every other kind needs nothing from it.
		case *ast.FuncDecl:
			hasBody = hasBody || value.Body != nil
		case *ast.FuncLit:
			hasBody = hasBody || value.Body != nil
		}
		return !hasBody
	})
	return hasBody, nil
}

type statementCoverage struct{ covered, total int }

func countCoverage(input io.Reader, selected map[string]bool) (statementCoverage, error) {
	counts := statementCoverage{}
	matchedFiles := map[string]bool{}
	blocks := map[string]coverageBlock{}
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		fields, location, colon, ok := coverageLocation(scanner.Text())
		if !ok {
			continue
		}
		matched := countCoverageStep2(location, colon, selected, matchedFiles)
		if !matched {
			continue
		}
		if err := addCoverageBlock(blocks, location, fields); err != nil {
			return statementCoverage{}, err
		}
	}
	return countCoverageStep1(scanner, selected, matchedFiles, blocks, counts)
}

// coverageLocation splits one profile line into its fields, its block location, and the index of the colon that
// ends the file name. It reports false for the mode line and any line that names no block.
func coverageLocation(text string) ([]string, string, int, bool) {
	fields := strings.Fields(text)
	if len(fields) != 3 || fields[0] == "mode:" {
		return nil, "", 0, false
	}
	location := fields[0]
	colon := strings.LastIndex(location, ":")
	if colon < 0 {
		return nil, "", 0, false
	}
	return fields, location, colon, true
}

// addCoverageBlock records one profile block, counting it once however many test binaries record it.
func addCoverageBlock(blocks map[string]coverageBlock, location string, fields []string) error {
	statements, err := strconv.Atoi(fields[1])
	if err != nil {
		return err
	}
	count, err := strconv.Atoi(fields[2])
	if err != nil {
		return err
	}
	block, exists := blocks[location]
	if exists && block.statements != statements {
		return errors.New("inconsistent coverage block statement count for " + location)
	}
	blocks[location] = coverageBlock{statements: statements, covered: block.covered || count > 0}
	return nil
}

// countCoverageStep2 is one step of countCoverage.
func countCoverageStep2(location string, colon int, selected, matchedFiles map[string]bool) bool {
	path := location[:colon]
	matched := false
	for file := range selected {
		if strings.HasSuffix(path, file) {
			matched = true
			matchedFiles[file] = true
			break
		}
	}

	return matched
}

// countCoverageStep1 is one step of countCoverage.
func countCoverageStep1(scanner *bufio.Scanner, selected, matchedFiles map[string]bool, blocks map[string]coverageBlock, counts statementCoverage) (statementCoverage, error) {
	if err := scanner.Err(); err != nil {
		return statementCoverage{}, err
	}
	for file := range selected {
		if !matchedFiles[file] {
			return statementCoverage{}, errors.New("coverage selection matched no statements for " + file)
		}
	}
	for _, block := range blocks {
		counts.total += block.statements
		if block.covered {
			counts.covered += block.statements
		}
	}
	if counts.total == 0 {
		return statementCoverage{}, errors.New("coverage selection matched no statements")
	}
	return counts, nil
}

// coverageBlock is one location's union across all measured test packages.
type coverageBlock struct {
	statements int
	covered    bool
}
