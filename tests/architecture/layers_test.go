package architecture_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The layer model of this module. Every package directory under cmd, internal, scripts/release-archive and tests
// has exactly one role, and each role names the module-internal roles its production files may import. The model is
// checked from Go syntax alone, over every file whatever its build constraint, so a platform file cannot hide an edge.

const modulePath = "github.com/wahidyankf/hippo"

// role is the architectural role of one package directory.
type role string

const (
	unclassified role = ""
	domainRole   role = "domain"
	appRole      role = "application"
	inboundRole  role = "inbound adapter"
	outboundRole role = "outbound adapter"
	platformRole role = "platform"
	testKitRole  role = "test kit"
	wiringRole   role = "composition root"
	entryRole    role = "entry"
	toolRole     role = "tool entry"
	testOnlyRole role = "test-only"
)

// placement assigns a role to the directories a pattern matches. A pattern ending in "/*" matches each direct child
// of its prefix, one ending in "/**" matches the prefix and everything below it, and any other pattern matches one
// directory. Rows are tried in order, so a specific row precedes a general one.
type placement struct {
	pattern string
	role    role
}

func placements() []placement {
	return []placement{
		{"internal/domain/*", domainRole},
		{"internal/policy", domainRole},
		{"internal/identity", domainRole},
		{"internal/status", domainRole},
		{"internal/application", appRole},
		{"internal/adapters/cli", inboundRole},
		{"internal/adapters/config", outboundRole},
		{"internal/adapters/conformance", outboundRole},
		{"internal/adapters/evidence", outboundRole},
		{"internal/adapters/health", outboundRole},
		{"internal/adapters/host", outboundRole},
		{"internal/adapters/runtime", outboundRole},
		{"internal/adapters/system/systemtest", testKitRole},
		{"internal/adapters/system", platformRole},
		{"internal/bootstrap", wiringRole},
		{"cmd/*", entryRole},
		{"scripts/release-archive", toolRole},
		{"tests/exemptionproof", toolRole},
		{"tests/**", testOnlyRole},
	}
}

func matches(pattern, directory string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "/**"); ok {
		return directory == prefix || strings.HasPrefix(directory, prefix+"/")
	}
	if prefix, ok := strings.CutSuffix(pattern, "/*"); ok {
		return path.Dir(directory) == prefix
	}

	return directory == pattern
}

// classify returns the role of a module-relative package directory, or unclassified.
func classify(directory string) role {
	for _, row := range placements() {
		if matches(row.pattern, directory) {
			return row.role
		}
	}

	return unclassified
}

// reachable lists the module-internal roles a production file of each role may import. Test files are exempt: a
// test is composition and may assemble whatever it proves. Nothing production reaches the test kit or the tests tree.
func reachable(owner role) []role {
	switch owner {
	case domainRole:
		return []role{domainRole}
	case appRole:
		return []role{domainRole, appRole}
	case inboundRole, outboundRole:
		return []role{domainRole, appRole, platformRole}
	case testKitRole, toolRole:
		return []role{platformRole}
	case wiringRole:
		return []role{domainRole, appRole, inboundRole, outboundRole, platformRole}
	case entryRole:
		return []role{wiringRole, inboundRole, platformRole}
	case testOnlyRole:
		return []role{domainRole, appRole, inboundRole, outboundRole, platformRole, testKitRole, wiringRole, testOnlyRole}
	case platformRole, unclassified:
		return nil
	}

	return nil
}

// thirdParty lists the outside modules each role may import. A module that appears nowhere here is a dependency
// nobody reviewed for this layer.
func thirdParty(owner role, test bool) []string {
	testModules := []string{
		"github.com/cucumber/godog", "github.com/cucumber/messages/go/v34", "github.com/spf13/cobra", "golang.org/x/sys",
	}
	if test || owner == testOnlyRole {
		return testModules
	}
	switch owner {
	case inboundRole:
		return []string{"github.com/spf13/cobra"}
	case outboundRole, platformRole:
		return []string{"golang.org/x/sys"}
	case domainRole, appRole, testKitRole, wiringRole, entryRole, toolRole, testOnlyRole, unclassified:
		return nil
	}

	return nil
}

// pureRole reports whether a role decides rather than acts: it reaches the host only through ports.
func pureRole(owner role) bool {
	return owner == domainRole || owner == appRole
}

// hostCapability reports whether a standard-library import reaches the host: files, processes, sockets, the
// scheduler, raw memory, or nondeterministic entropy.
func hostCapability(imported string) bool {
	switch imported {
	case "os", "syscall", "unsafe", "io/fs", "runtime", "plugin", "net", "crypto/rand", "math/rand", "math/rand/v2",
		"database/sql":
		return true
	}
	for _, prefix := range []string{"os/", "runtime/", "database/sql/", "net/"} {
		if strings.HasPrefix(imported, prefix) && imported != "net/url" {
			return true
		}
	}

	return false
}

// clockReads names the time functions that read or wait on the real clock; a pure role takes time from a port.
func clockReads() []string {
	return []string{"Now", "Since", "Until", "Sleep", "After", "AfterFunc", "NewTimer", "NewTicker", "Tick"}
}

func standardLibrary(imported string) bool {
	first, _, _ := strings.Cut(imported, "/")

	return !strings.Contains(first, ".")
}

func moduleOf(imported string, allowed []string) (string, bool) {
	for _, module := range allowed {
		if imported == module || strings.HasPrefix(imported, module+"/") {
			return module, true
		}
	}

	return "", false
}

// importViolation explains why owner may not import imported, or returns "" when the edge is allowed.
func importViolation(owner role, test bool, imported string) string {
	if relative, internal := strings.CutPrefix(imported, modulePath+"/"); internal {
		target := classify(relative)
		if target == unclassified {
			return fmt.Sprintf("imports %s, which has no layer", imported)
		}
		if !test && !slices.Contains(reachable(owner), target) {
			return fmt.Sprintf("%s imports %s %s", owner, target, imported)
		}

		return ""
	}
	if !standardLibrary(imported) {
		if _, ok := moduleOf(imported, thirdParty(owner, test)); !ok {
			return fmt.Sprintf("%s imports unreviewed module %s", owner, imported)
		}

		return ""
	}
	if !test && pureRole(owner) && hostCapability(imported) {
		return fmt.Sprintf("%s imports host capability %s", owner, imported)
	}

	return ""
}

// clockViolations reports each reference to a real-clock function in a pure file, under whatever name the file gave
// the time package.
func clockViolations(file *ast.File) []string {
	timeName := ""
	for _, spec := range file.Imports {
		if imported, err := strconv.Unquote(spec.Path.Value); err == nil && imported == "time" {
			timeName = "time"
			if spec.Name != nil {
				timeName = spec.Name.Name
			}
		}
	}
	return clockViolationsStep1(timeName, file)
}

// clockViolationsStep1 is one step of clockViolations.
func clockViolationsStep1(timeName string, file *ast.File) []string {
	if timeName == "" || timeName == "_" {
		return nil
	}
	var found []string
	ast.Inspect(file, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if qualifier, ok := selector.X.(*ast.Ident); ok && qualifier.Name == timeName &&
			slices.Contains(clockReads(), selector.Sel.Name) {
			found = append(found, "reads the real clock through time."+selector.Sel.Name)
		}

		return true
	})

	return found
}

// fileViolations applies the layer model to one source file of a module-relative package directory.
func fileViolations(directory, name string, source []byte) ([]string, error) {
	owner := classify(directory)
	if owner == unclassified {
		return []string{directory + " has no layer"}, nil
	}
	test := strings.HasSuffix(name, "_test.go")
	mode := parser.ImportsOnly
	if pureRole(owner) && !test {
		mode = parser.SkipObjectResolution
	}
	file, err := parser.ParseFile(token.NewFileSet(), name, source, mode)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	var violations []string
	for _, spec := range file.Imports {
		imported, unquoteError := strconv.Unquote(spec.Path.Value)
		if unquoteError != nil {
			return nil, fmt.Errorf("import path in %s: %w", name, unquoteError)
		}
		if violation := importViolation(owner, test, imported); violation != "" {
			violations = append(violations, violation)
		}
	}
	if pureRole(owner) && !test {
		violations = append(violations, clockViolations(file)...)
	}

	return violations, nil
}

// sourceTrees are the module-relative trees that hold Go packages.
func sourceTrees() []string {
	return []string{"cmd", "internal", "scripts/release-archive", "tests"}
}

// walkModule calls visit for every Go file of the module's source trees. Go never builds a testdata directory, so the
// walk skips them as the toolchain does.
func walkModule(t *testing.T, visit func(name string, source []byte) error) {
	t.Helper()
	root, err := os.OpenRoot(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	walkModuleStep1(t, root, visit)
}

// walkModuleStep1 is one step of walkModule.
func walkModuleStep1(t *testing.T, root *os.Root, visit func(name string, source []byte) error) {
	t.Helper()

	t.Cleanup(func() {
		if closeError := root.Close(); closeError != nil {
			t.Error(closeError)
		}
	})
	for _, tree := range sourceTrees() {
		walkError := fs.WalkDir(root.FS(), tree, func(name string, entry fs.DirEntry, walkError error) error {
			if walkError != nil {
				return walkError
			}
			if entry.IsDir() && entry.Name() == "testdata" {
				return fs.SkipDir
			}
			if entry.IsDir() || !strings.HasSuffix(name, ".go") {
				return nil
			}
			source, readError := root.ReadFile(name)
			if readError != nil {
				return readError
			}

			return visit(name, source)
		})
		if walkError != nil {
			t.Fatal(walkError)
		}
	}
}

func TestEveryPackageHasALayer(t *testing.T) {
	t.Parallel()
	unplaced := map[string]bool{}
	walkModule(t, func(name string, _ []byte) error {
		if directory := path.Dir(name); classify(directory) == unclassified {
			unplaced[directory] = true
		}

		return nil
	})
	directories := make([]string, 0, len(unplaced))
	for directory := range unplaced {
		directories = append(directories, directory)
	}
	sort.Strings(directories)
	for _, directory := range directories {
		t.Errorf("package directory %s has no layer; add it to placements() in layers_test.go", directory)
	}
}

func TestLayerDependencies(t *testing.T) {
	t.Parallel()
	walkModule(t, func(name string, source []byte) error {
		directory := path.Dir(name)
		if classify(directory) == unclassified {
			return nil
		}
		violations, err := fileViolations(directory, path.Base(name), source)
		if err != nil {
			return err
		}
		for _, violation := range violations {
			t.Errorf("%s: %s", name, violation)
		}

		return nil
	})
}
