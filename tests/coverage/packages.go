package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
)

// reportPackages prints one statement figure for each named import path and the
// figure over all of them together. It fails when the aggregate or any package
// that holds statements falls below the minimum, and it names every such package.
// A package whose profile holds no block has no executable statements (only
// declarations), so it is printed and not gated. The go list selection gives
// -coverpkg the same packages, so a package that no test reaches appears with
// zero covered statements rather than being absent.
func reportPackages(profilePath, list string, minimum float64) int {
	selected := map[string]bool{}
	for name := range strings.SplitSeq(list, ",") {
		if cleaned := strings.TrimSpace(name); cleaned != "" {
			selected[cleaned] = true
		}
	}
	if len(selected) == 0 {
		_, _ = fmt.Fprintln(os.Stderr, "coverage: no packages selected") //nolint:errcheck // A diagnostic on stdio has nowhere to report its own write failure.
		return 1
	}

	input, err := os.Open(profilePath)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "coverage:", err) //nolint:errcheck // A diagnostic on stdio has nowhere to report its own write failure.
		return 1
	}
	return reportPackagesStep1(input, selected, minimum)
}

// reportPackagesStep1 is one step of reportPackages.
func reportPackagesStep1(input *os.File, selected map[string]bool, minimum float64) int {
	defer func() { _ = input.Close() }() //nolint:errcheck // Closing at teardown only releases the descriptor; the test has already checked what it needed.

	counts, err := countPackages(input, selected)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "coverage:", err) //nolint:errcheck // A diagnostic on stdio has nowhere to report its own write failure.
		return 1
	}

	names := make([]string, 0, len(selected))
	for name := range selected {
		names = append(names, name)
	}
	sort.Strings(names)

	var total statementCoverage
	var below []string
	for _, name := range names {
		count := counts[name]
		total.covered += count.covered
		total.total += count.total
		if count.total == 0 {
			_, _ = fmt.Fprintf(os.Stdout, "package %s: no executable statements\n", name) //nolint:errcheck // A diagnostic on stdio has nowhere to report its own write failure.
			continue
		}
		percentage := count.percentage()
		_, _ = fmt.Fprintf(os.Stdout, "package %s: %.4f%% (%d/%d statements)\n", name, percentage, count.covered, count.total) //nolint:errcheck // A diagnostic on stdio has nowhere to report its own write failure.
		if percentage < minimum {
			below = append(below, name)
		}
	}
	if total.total == 0 {
		_, _ = fmt.Fprintln(os.Stderr, "coverage: the selected packages hold no statements") //nolint:errcheck // A diagnostic on stdio has nowhere to report its own write failure.
		return 1
	}

	aggregate := total.percentage()
	_, _ = fmt.Fprintf(os.Stdout, "selected production line coverage: %.4f%% (%d/%d statements)\n", aggregate, total.covered, total.total) //nolint:errcheck // A diagnostic on stdio has nowhere to report its own write failure.
	if len(below) > 0 {
		_, _ = fmt.Fprintf(os.Stderr, "packages below %g%%: %s\n", minimum, strings.Join(below, ", ")) //nolint:errcheck // A diagnostic on stdio has nowhere to report its own write failure.
	}
	if aggregate < minimum || len(below) > 0 {
		return 1
	}

	return 0
}

// countPackages unions the blocks of the profile by import path. A block belongs
// to the package whose import path is the directory of its file, and a block
// counts once however many test binaries record it.
func countPackages(input io.Reader, selected map[string]bool) (map[string]statementCoverage, error) {
	owners := map[string]string{}
	blocks := map[string]coverageBlock{}
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		fields, location, colon, ok := coverageLocation(scanner.Text())
		if !ok {
			continue
		}
		owner := path.Dir(location[:colon])
		if !selected[owner] {
			continue
		}
		if err := addCoverageBlock(blocks, location, fields); err != nil {
			return nil, err
		}
		owners[location] = owner
	}
	return countPackagesStep1(scanner, blocks, owners)
}

// countPackagesStep1 is one step of countPackages.
func countPackagesStep1(scanner *bufio.Scanner, blocks map[string]coverageBlock, owners map[string]string) (map[string]statementCoverage, error) {
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	counts := map[string]statementCoverage{}
	for location, block := range blocks {
		count := counts[owners[location]]
		count.total += block.statements
		if block.covered {
			count.covered += block.statements
		}
		counts[owners[location]] = count
	}

	return counts, nil
}

func (count statementCoverage) percentage() float64 {
	return float64(count.covered) * 100 / float64(count.total)
}
