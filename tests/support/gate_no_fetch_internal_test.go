package support

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// v085Exception is the one end-to-end script that may still fetch at run time.
// No end-to-end suite runs it, and only its own preparation test in this package
// exercises it. Its archive is not committed, so it keeps the official HTTPS
// download it has always used. The exception is checked: the script must fetch.
const v085Exception = "tests/e2e/v085-release.sh"

// Every end-to-end preparation reads its pinned release archive from the
// repository, so the suite passes with the network denied. No script on that
// path may fetch at run time. Each script the suite runs or sources must be
// scanned, so that a rename cannot silently take it out of the check.
func TestEndToEndPathNeverFetchesAtRunTime(t *testing.T) {
	t.Parallel()
	root, err := toolRoot()
	if err != nil {
		t.Fatal(err)
	}
	scripts := endToEndScripts(t, root)
	for _, required := range []string{
		"tests/e2e/run.sh",
		"tests/e2e/mixed-version.sh",
		"tests/e2e/old-release.sh",
		"tests/e2e/v0100-release.sh",
		"tests/support/hostprobe/prepare.sh",
	} {
		if _, ok := scripts[required]; !ok {
			t.Fatalf("%s is run or sourced by the end-to-end suite but is not scanned", required)
		}
	}
	for rel, data := range scripts {
		fetcher := runtimeFetcherIn(data)
		if rel == v085Exception {
			if fetcher == "" {
				t.Fatalf("%s no longer fetches at run time; remove its exception", rel)
			}
			continue
		}
		if fetcher != "" {
			t.Fatalf("%s fetches at run time: found %q", rel, fetcher)
		}
	}
}

// endToEndScripts returns the contents of every shell script the end-to-end path
// can reach, keyed by its path relative to the repository root.
func endToEndScripts(t *testing.T, root string) map[string]string {
	t.Helper()
	scripts := map[string]string{}
	for _, pattern := range []string{
		filepath.Join(root, "tests", "e2e", "*.sh"),
		filepath.Join(root, "tests", "support", "hostprobe", "*.sh"),
	} {
		paths, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			scripts[filepath.ToSlash(rel)] = string(data)
		}
	}
	if len(scripts) == 0 {
		t.Fatal("no end-to-end scripts found")
	}
	return scripts
}

// runtimeFetcherIn names the first run-time fetch marker in a script, or returns "".
func runtimeFetcherIn(data string) string {
	for _, fetcher := range []string{"curl", "wget", "http://", "https://"} {
		if strings.Contains(data, fetcher) {
			return fetcher
		}
	}
	return ""
}
