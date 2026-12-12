package architecture_test

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// dependencyViolations applies capability rules to every source file, including
// mutually exclusive Darwin/Linux files; build selection cannot hide an edge.
func dependencyViolations(owner string, source []byte) ([]string, error) {
	parsed, err := parser.ParseFile(token.NewFileSet(), owner, source, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	var violations []string
	for _, declaration := range parsed.Imports {
		imported, quoteError := strconv.Unquote(declaration.Path.Value)
		if quoteError != nil {
			return nil, quoteError
		}
		if forbiddenImport(owner, imported) {
			violations = append(violations, fmt.Sprintf("%s imports %s", owner, imported))
		}
	}
	return violations, nil
}

func pureOwner(owner string) bool {
	return strings.HasPrefix(owner, "internal/domain/") || owner == "internal/policy" ||
		owner == "internal/identity" || owner == "internal/status"
}

func concreteIOImport(imported string) bool {
	return concreteIOImportPart1(imported) || concreteIOImportPart2(imported)
}

// concreteIOImportPart1 reports whether any of one group of the concreteIOImport terms holds.
func concreteIOImportPart1(imported string) bool {
	return imported == "os" ||
		strings.HasPrefix(imported, "os/") ||
		imported == "syscall" ||
		imported == "unsafe" ||
		imported == "net"
}

// concreteIOImportPart2 reports whether any of one group of the concreteIOImport terms holds.
func concreteIOImportPart2(imported string) bool {
	return strings.HasPrefix(imported, "net/") && imported != "net/url" ||
		imported == "io/fs" ||
		imported == "runtime" ||
		imported == "golang.org/x/sys/unix" ||
		imported == "golang.org/x/term"
}

func forbiddenImport(owner, imported string) bool {
	if forbiddenAnywhere(imported) {
		return true
	}
	if imported == "github.com/spf13/cobra" || imported == "github.com/spf13/pflag" {
		return owner != "internal/adapters/cli"
	}
	if outwardFromCore(owner, imported) {
		return true
	}
	if strings.HasPrefix(imported, modulePath+"/internal/bootstrap") && !strings.HasPrefix(owner, "cmd/") {
		return true
	}
	for _, legacy := range legacyPackages {
		if imported == modulePath+"/internal/"+legacy {
			return true
		}
	}
	return false
}

// forbiddenAnywhere reports whether no production package may import the path: a terminal UI library, or the
// in-memory system doubles.
func forbiddenAnywhere(imported string) bool {
	if strings.HasPrefix(imported, "charm.land/") || strings.HasPrefix(imported, "github.com/charmbracelet/") {
		return true
	}
	// In-memory system doubles are test support: only _test.go files and tests/ may import them (C21).
	return imported == modulePath+"/internal/adapters/system/systemtest"
}

// outwardFromCore reports whether a domain, pure, or application package imports concrete I/O or an internal
// package outside the layers it may depend on.
func outwardFromCore(owner, imported string) bool {
	application := strings.HasPrefix(owner, "internal/application")
	if !pureOwner(owner) && !application {
		return false
	}
	if concreteIOImport(imported) {
		return true
	}
	if strings.HasPrefix(imported, modulePath+"/internal/") {
		target := strings.TrimPrefix(imported, modulePath+"/")
		inward := pureOwner(target) || application && strings.HasPrefix(target, "internal/application")
		return !inward
	}
	return false
}

var legacyPackages = []string{"guard", "cli", "config", "host", "evidence", "release", "conformance"} //nolint:gochecknoglobals // A fixed table that the tests only read.

func TestProductionDependencies(t *testing.T) {
	t.Parallel()

	root, err := os.OpenRoot(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeError := root.Close(); closeError != nil {
			t.Error(closeError)
		}
	})
	for _, legacy := range legacyPackages {
		if _, err := root.Stat(filepath.Join("internal", legacy)); err == nil {
			t.Errorf("mixed legacy package internal/%s remains", legacy)
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	for _, owner := range []string{"internal/application", "internal/domain/coordination", "internal/domain/evidence", "internal/bootstrap"} {
		if _, err := root.Stat(owner); err != nil {
			t.Errorf("required migrated package %s: %v", owner, err)
		}
	}
	productionDependenciesStep1(t, root)
}

// productionDependenciesStep1 is one step of TestProductionDependencies.
func productionDependenciesStep1(t *testing.T, root *os.Root) {
	t.Helper()

	for _, tree := range []string{"internal", "cmd"} {
		err := fs.WalkDir(root.FS(), tree, func(name string, entry fs.DirEntry, walkError error) error {
			if walkError != nil {
				return walkError
			}
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			source, readError := root.ReadFile(name)
			if readError != nil {
				return readError
			}
			violations, parseError := dependencyViolations(path.Dir(name), source)
			if parseError != nil {
				return parseError
			}
			for _, violation := range violations {
				t.Errorf("%s: %s", name, violation)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestFixtureDependencies(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, owner string
		forbidden   bool
	}{
		{"application-runtime", "internal/application", true},
		{"domain-filesystem", "internal/domain/coordination", true},
		{"application-cobra", "internal/application", true},
		{"application-charm", "internal/application", true},
		{"inward", "internal/application", false},
		{"systemtest-production", "internal/adapters/cli", true},
		{"system-adapter", "internal/adapters/cli", false},
	}
	for _, fixture := range cases {
		t.Run(fixture.name, func(t *testing.T) {
			t.Parallel()

			source, err := os.ReadFile(filepath.Join("testdata", fixture.name+".go.txt"))
			if err != nil {
				t.Fatal(err)
			}
			violations, err := dependencyViolations(fixture.owner, source)
			if err != nil {
				t.Fatal(err)
			}
			if (len(violations) > 0) != fixture.forbidden {
				t.Fatalf("dependency fixture %s: forbidden=%t, violations=%v", fixture.name, fixture.forbidden, violations)
			}
		})
	}
}
