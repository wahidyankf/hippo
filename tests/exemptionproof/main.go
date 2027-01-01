// Command exemptionproof checks that every behaviour exemption and platform binding names a test that proves its rule at
// another level, and that the e2e reasons and their tags stay in step with the features. It runs from the repository root.
package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
)

func main() {
	os.Exit(run(os.DirFS("."), os.Stdout, os.Stderr))
}

// run checks the repository behind fsys and reports to stdout or stderr. It returns 0 when every exemption resolves,
// 1 when the check finds a problem, and 2 when the check cannot run or its output cannot be written.
func run(fsys fs.FS, stdout, stderr io.Writer) int {
	result, err := check(fsys)
	if err != nil {
		return emit(stderr, 2, "exemption proof: "+err.Error())
	}
	if len(result.findings) > 0 {
		lines := slices.Clone(result.findings)
		lines = append(lines, fmt.Sprintf("exemption proof: %d findings", len(result.findings)))
		return emit(stderr, 1, lines...)
	}
	return emit(stdout, 0, fmt.Sprintf("exemption proof: %d exemptions and %d platform bindings, each with a resolvable alternative proof",
		result.exemptions, result.platforms))
}

// emit writes each line to w and returns code, or 2 when a line cannot be written.
func emit(w io.Writer, code int, lines ...string) int {
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return 2
		}
	}
	return code
}
