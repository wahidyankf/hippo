package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system/systemtest"
)

// testBinary is a member body long enough for gzip to emit several blocks, and not a repetition of one byte, so a
// change in the compressed stream shows.
func testBinary() []byte {
	data := make([]byte, 70_000)
	seed := uint32(1)
	for index := range data {
		seed = seed*1664525 + 1013904223
		data[index] = byte(seed >> 24)
	}

	return data
}

// streamingWrite is the archive writer before the file port: it streams the binary from one real file into another.
// The test keeps it as the reference that the port-based write must match byte for byte.
func streamingWrite(binary, output string, modified time.Time) (err error) {
	source, err := os.Open(binary)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, source.Close()) }()

	info, err := source.Stat()
	if err != nil {
		return err
	}

	destination, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, destination.Close()) }()

	var stream bytes.Buffer
	archive := tar.NewWriter(&stream)
	header := &tar.Header{
		Typeflag: tar.TypeReg,
		Name:     "hippo",
		Mode:     0o755,
		Uname:    "root",
		Gname:    "root",
		Size:     info.Size(),
		ModTime:  modified,
		Format:   tar.FormatUSTAR,
	}
	if err = archive.WriteHeader(header); err != nil {
		return err
	}
	if _, err = io.Copy(archive, source); err != nil {
		return err
	}
	if err = archive.Close(); err != nil {
		return err
	}

	compressed := gzip.NewWriter(destination)
	compressed.OS = unixOS
	for stream.Len() > 0 {
		if _, err = io.CopyN(compressed, &stream, int64(min(stream.Len(), flushedBlockBytes))); err != nil {
			return err
		}
		if err = compressed.Flush(); err != nil {
			return err
		}
	}

	return compressed.Close()
}

//nolint:paralleltest // The test writes and then runs a fixture executable; a parallel fork could hold it open (ETXTBSY).
func TestWriteMatchesTheBytesTheStreamingCodeWrites(t *testing.T) {
	directory := t.TempDir()
	binary := filepath.Join(directory, "hippo")
	if err := os.WriteFile(binary, testBinary(), 0o755); err != nil {
		t.Fatal(err)
	}
	modified := time.Unix(1_800_000_000, 0)
	reference := filepath.Join(directory, "reference.tar.gz")
	if err := streamingWrite(binary, reference, modified); err != nil {
		t.Fatalf("streaming write: %v", err)
	}
	want, err := os.ReadFile(reference)
	if err != nil {
		t.Fatal(err)
	}

	host := systemtest.NewHost(time.Time{})
	host.Files.Contents["build/hippo"] = testBinary()
	if err := write(host.Port().Files, "build/hippo", modified, "dist/hippo.tar.gz"); err != nil {
		t.Fatalf("write() = %v, want nil", err)
	}
	if got := host.Files.Contents["dist/hippo.tar.gz"]; !bytes.Equal(got, want) {
		t.Fatalf("archive has %d bytes, want the %d bytes the streaming code writes", len(got), len(want))
	}
	if mode := host.Files.Modes["dist/hippo.tar.gz"]; mode != 0o644 {
		t.Fatalf("archive mode = %o, want 644", mode)
	}
}

// fusionInput is synthetic data, found by search, whose compressed form depended on whether the CPU fuses a
// multiply and an add: one of compress/flate's float32 size estimates lands on the other side of a block decision.
// It mimics a binary: short words drawn from a vocabulary that drifts from block to block.
func fusionInput() []byte {
	const size = 192 << 10
	seed := uint32(78397)
	next := func(limit uint32) uint32 {
		seed = seed*1664525 + 1013904223
		return (seed >> 8) % limit
	}
	alphabet := 24 + next(200)
	word := func() []byte {
		letters := make([]byte, 3+next(6))
		for index := range letters {
			letters[index] = byte(min(next(alphabet), next(alphabet)) & 0xff) // The alphabet has at most 223 letters.
		}
		return letters
	}
	var words [512][]byte
	for index := range words {
		words[index] = word()
	}
	data := make([]byte, 0, size+64)
	for len(data) < size {
		for range next(90) {
			words[next(512)] = word()
		}
		for end := len(data) + 65535; len(data) < end; {
			data = append(data, words[next(512)]...)
		}
	}
	return data[:size]
}

// One digest holds for every host: CI runs this on amd64, which does not fuse, and on arm64, which does. A Go release
// that changes compress/flate may move the digest; the reproducibility job must still pass when it is updated.
func TestArchiveBytesDoNotDependOnFusedFloatingPoint(t *testing.T) {
	t.Parallel()

	compressed, err := compress(fusionInput())
	if err != nil {
		t.Fatalf("compress() = %v, want nil", err)
	}
	const want = "2a852f126c8b7adbf4cafbdd4b63cc7c54d7e7a5afc038ffbb8fc6d970695b58"
	if got := fmt.Sprintf("%x", sha256.Sum256(compressed)); got != want {
		t.Fatalf("archive digest on %s/%s = %s, want %s", runtime.GOOS, runtime.GOARCH, got, want)
	}
}

func TestWriteReportsAMissingBinaryWithoutWritingTheArchive(t *testing.T) {
	t.Parallel()

	host := systemtest.NewHost(time.Time{})

	err := write(host.Port().Files, "build/hippo", time.Unix(0, 0), "dist/hippo.tar.gz")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("write() = %v, want a not-exist error", err)
	}
	if _, written := host.Files.Contents["dist/hippo.tar.gz"]; written {
		t.Fatal("archive written for a missing binary")
	}
}

func TestWriteReportsAModificationTimeTheTarHeaderCannotHold(t *testing.T) {
	t.Parallel()

	host := systemtest.NewHost(time.Time{})
	host.Files.Contents["build/hippo"] = []byte("hippo")

	// The USTAR header stores the modification time in 33 bits of seconds, so this value (year 2286) does not fit.
	err := write(host.Port().Files, "build/hippo", time.Unix(10_000_000_000, 0), "dist/hippo.tar.gz")
	if err == nil {
		t.Fatal("write() = nil, want a header error")
	}
	if _, written := host.Files.Contents["dist/hippo.tar.gz"]; written {
		t.Fatal("archive written after a header error")
	}
}

func TestWriteReturnsAFailedArchiveWrite(t *testing.T) {
	t.Parallel()

	host := systemtest.NewHost(time.Time{})
	host.Files.Contents["build/hippo"] = []byte("hippo")
	files := host.Port().Files
	failure := errors.New("disk full")
	files.WriteFile = func(string, []byte, fs.FileMode) error { return failure }

	if err := write(files, "build/hippo", time.Unix(0, 0), "dist/hippo.tar.gz"); !errors.Is(err, failure) {
		t.Fatalf("write() = %v, want %v", err, failure)
	}
}

func TestRunRejectsBadArguments(t *testing.T) {
	t.Parallel()

	for _, row := range []struct {
		name      string
		arguments []string
	}{
		{"no flags", []string{}},
		{"unknown flag", []string{"-bogus"}},
		{"stray argument", []string{"-binary", "build/hippo", "-mtime", "1", "-output", "dist/out", "extra"}},
		{"negative mtime", []string{"-binary", "build/hippo", "-mtime", "-1", "-output", "dist/out"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			host := systemtest.NewHost(time.Time{})
			if err := run(host.Port().Files, row.arguments); err == nil {
				t.Fatal("run() = nil, want an argument error")
			}
		})
	}
}

//nolint:paralleltest // The test replaces package-level state that a parallel test would observe.
func TestMainWritesTheArchiveAndExitsOnlyOnFailure(t *testing.T) {
	host := systemtest.NewHost(time.Time{})
	host.Files.Contents["build/hippo"] = []byte("hippo")
	original := process
	t.Cleanup(func() { process = original })

	// The port copies the arguments when it is built, so each run builds a fresh one.
	host.Environment.Arguments = []string{
		"release-archive", "-binary", "build/hippo", "-mtime", "1800000000", "-output", "dist/hippo.tar.gz",
	}
	process = host.Port()
	main()
	if want := []int(nil); !reflect.DeepEqual(host.Environment.Exits, want) {
		t.Fatalf("exit codes after a successful run = %v, want %v", host.Environment.Exits, want)
	}
	if _, written := host.Files.Contents["dist/hippo.tar.gz"]; !written {
		t.Fatal("successful run wrote no archive")
	}

	host.Environment.Arguments = []string{"release-archive"}
	process = host.Port()
	main()
	if want := []int{1}; !reflect.DeepEqual(host.Environment.Exits, want) {
		t.Fatalf("exit codes after a failed run = %v, want %v", host.Environment.Exits, want)
	}
	if got := host.Environment.Errors.String(); !strings.Contains(got, "release-archive:") {
		t.Fatalf("stderr = %q, want it to name the program", got)
	}
}
