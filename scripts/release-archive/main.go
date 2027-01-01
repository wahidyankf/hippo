// Package main writes one release archive whose bytes depend only on its
// inputs: the binary, and the time recorded for it.
//
// The host's tar and gzip cannot do this. GNU tar and bsdtar lay out headers
// differently, each gzip implementation compresses differently, and both stamp
// the build time unless told otherwise, so the same binary archived on Linux
// and on macOS produced different checksums. Go's archive/tar and
// compress/gzip are the same code on every host, and the release script pins
// the Go toolchain that builds this program. The same code does not give the
// same bytes on every CPU by itself; compress explains what it does about that.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"slices"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
)

// unixOS is the gzip header's operating-system byte for Unix, the value the
// archives carried when GNU tar on the Linux release runner wrote them.
const unixOS = 3

// process is the host the command runs against. A test replaces it with an in-memory host.
var process = system.Production //nolint:gochecknoglobals // The entry point's host seam: its tests swap this to run main against doubles.

func main() {
	if err := run(process.Files, process.Environment.Args[1:]); err != nil {
		_, _ = fmt.Fprintln(process.Environment.Stderr, "release-archive:", err) //nolint:errcheck // A diagnostic on stderr has nowhere to report its own write failure.
		process.Environment.Exit(1)
	}
}

func run(files system.FileSystem, arguments []string) error {
	flags := flag.NewFlagSet("release-archive", flag.ContinueOnError)
	binary := flags.String("binary", "", "the binary to archive as hippo")
	modified := flags.Int64("mtime", -1, "the member's modification time, in Unix seconds")
	output := flags.String("output", "", "the .tar.gz file to write")
	if err := flags.Parse(arguments); err != nil {
		return fmt.Errorf("%w", err)
	}
	if *binary == "" || *output == "" || *modified < 0 || flags.NArg() != 0 {
		return errUsageReleaseArchiveBinaryPath
	}

	return write(files, *binary, time.Unix(*modified, 0), *output)
}

// write archives the binary as the single member hippo: a regular file, mode
// 0755, owned by root, in the ustar format every tar implementation reads. It
// reads the binary and writes the archive as whole files, so a failed encoding
// leaves no archive behind.
func write(files system.FileSystem, binary string, modified time.Time, output string) error {
	data, err := files.ReadFile(binary)
	if err != nil {
		return err
	}
	archive, err := encode(data, modified)
	if err != nil {
		return err
	}

	return files.WriteFile(output, archive, system.OwnerReadWriteOthersRead)
}

// encode returns the gzip-compressed tar archive of the member. The header
// write decides whether the body is written; the closing calls always run, and
// the joined error keeps every failure that occurred.
func encode(data []byte, modified time.Time) ([]byte, error) {
	var buffer bytes.Buffer
	archive := tar.NewWriter(&buffer)
	header := &tar.Header{
		Typeflag: tar.TypeReg,
		Name:     "hippo",
		Mode:     int64(system.OwnerAllOthersReadExecute),
		Uname:    "root",
		Gname:    "root",
		Size:     int64(len(data)),
		ModTime:  modified,
		Format:   tar.FormatUSTAR,
	}
	err := archive.WriteHeader(header)
	if err == nil {
		_, err = archive.Write(data)
	}
	if err = errors.Join(err, archive.Close()); err != nil {
		return nil, err
	}

	return compress(buffer.Bytes())
}

// flushedBlockBytes is how much input compress hands the compressor before it flushes. It must stay below
// compress/flate's 65535-byte window, so that no block is ever emitted outside a flush.
const flushedBlockBytes = 32 << 10

// compress returns data as one gzip member whose bytes are the same on every CPU.
//
// compress/flate decides whether a block may reuse the previous Huffman table from a float32 size estimate. The Go
// compiler fuses a multiply and an add on arm64 (and amd64 v3) but not on baseline amd64, so the estimate, and with it
// the output, differed between the Linux release runner and a macOS rebuild. A flushed block never offers its table to
// the next one, so flushing after every chunk keeps that estimate out of the output. Matches still reach back across
// flushes, and each flush costs a few bytes.
func compress(data []byte) ([]byte, error) {
	var buffer bytes.Buffer
	compressed := gzip.NewWriter(&buffer)
	compressed.OS = unixOS

	var err error
	for chunk := range slices.Chunk(data, flushedBlockBytes) {
		_, writeError := compressed.Write(chunk)
		err = errors.Join(err, writeError, compressed.Flush())
	}
	err = errors.Join(err, compressed.Close())

	return buffer.Bytes(), err
}
