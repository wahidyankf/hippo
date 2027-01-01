package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
)

// binding is one "// @scenario <feature>: <title>" comment. A title of "*" names every scenario of the feature.
type binding struct {
	feature string
	title   string
}

// parseBindings returns the scenario bindings written as line comments in one test file.
func parseBindings(text string) []binding {
	var found []binding
	for raw := range strings.SplitSeq(text, "\n") {
		if feature, title, ok := parseBinding(strings.TrimSpace(raw)); ok {
			found = append(found, binding{feature: feature, title: title})
		}
	}
	return found
}

// parseBinding reads the feature and title of one scenario binding line.
func parseBinding(line string) (string, string, bool) {
	comment, isComment := strings.CutPrefix(line, "//")
	if !isComment {
		return "", "", false
	}
	body, isBinding := strings.CutPrefix(strings.TrimSpace(comment), "@scenario ")
	if !isBinding {
		return "", "", false
	}
	feature, title, hasColon := strings.Cut(body, ":")
	if !hasColon {
		return "", "", false
	}
	return strings.TrimSpace(feature), strings.TrimSpace(title), true
}

// parseGoTests returns the names of the top-level Test functions declared in one Go file.
func parseGoTests(file, text string) ([]string, error) {
	parsed, err := parser.ParseFile(token.NewFileSet(), file, text, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
			names = append(names, fn.Name.Name)
		}
	}
	return names, nil
}
