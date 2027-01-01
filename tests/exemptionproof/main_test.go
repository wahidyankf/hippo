package main

import (
	"bytes"
	"strings"
	"testing"
	"testing/fstest"
)

func TestRunReportsSuccess(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run(cleanFixture(), &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "1 exemptions") {
		t.Fatalf("stdout = %q, want the exemption count", stdout.String())
	}
}

func TestRunReportsFindingsWithLocations(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	bare := withFeature(strings.Replace(cleanFeature, "test:integration / Healthy samples admit work", "test:integration", 1))
	if code := run(bare, &stdout, &stderr); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), featurePath+":3: ") {
		t.Fatalf("stderr = %q, want the file and line of the exemption", stderr.String())
	}
	if !strings.Contains(stderr.String(), "1 findings") {
		t.Fatalf("stderr = %q, want the finding count", stderr.String())
	}
}

func TestRunReportsCheckFailure(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run(fstest.MapFS{}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "repo-config.yml") {
		t.Fatalf("stderr = %q, want the missing config named", stderr.String())
	}
}

// failingWriter refuses every write, so the report's own write errors can be reached.
type failingWriter struct{}

func (failingWriter) Write(_ []byte) (int, error) {
	return 0, errBroken
}

func TestRunReportsUnwritableOutput(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run(cleanFixture(), failingWriter{}, &stderr); code != 2 {
		t.Fatalf("success with unwritable stdout: exit = %d, want 2", code)
	}
	if code := run(fstest.MapFS{}, &stdout, failingWriter{}); code != 2 {
		t.Fatalf("check error with unwritable stderr: exit = %d, want 2", code)
	}
	bare := withFeature(strings.Replace(cleanFeature, "test:integration / Healthy samples admit work", "test:integration", 1))
	if code := run(bare, &stdout, failingWriter{}); code != 2 {
		t.Fatalf("findings with unwritable stderr: exit = %d, want 2", code)
	}
}
