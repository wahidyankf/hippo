package evidence

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/wahidyankf/hippo/internal/adapters/system"
)

const (
	defaultChunkBytes  int64 = 400 * 1024
	defaultChunkCount        = 5
	maximumLiveWriters       = 20
)

// Writer stores newline-delimited JSON in a bounded set of recent chunks.
// A Writer is owned by one goroutine and is not safe for concurrent use.
type Writer struct {
	host       system.System
	path       string
	markerPath string
	file       system.File
	written    int64
	limits     Limits
}

type activeMarker struct {
	SchemaVersion int `json:"schemaVersion"`
	PID           int `json:"pid"`
}

func withWriterLock(port system.System, root string, operation func() error) error {
	lock, err := port.Files.OpenFile(filepath.Join(root, ".writers.lock"), os.O_RDWR|os.O_CREATE, system.OwnerReadWrite)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }() //nolint:errcheck // The file only carries a lock; closing or unlocking it loses no data, and the lock ends with the descriptor.

	if err := port.Files.Flock(lock, unix.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = port.Files.Flock(lock, unix.LOCK_UN) }() //nolint:errcheck // The file only carries a lock; closing or unlocking it loses no data, and the lock ends with the descriptor.

	return operation()
}

func normalizeLimits(limits Limits) (Limits, error) {
	defaults := DefaultLimits()
	if limits.ChunkBytes == 0 {
		limits.ChunkBytes = defaults.ChunkBytes
	}
	if limits.Chunks == 0 {
		limits.Chunks = defaults.Chunks
	}
	if limits.ChunkBytes < 0 || limits.Chunks < 1 {
		return Limits{}, errEvidenceRotationLimitsMustBe
	}

	return limits, nil
}

func markerPath(path string) string {
	extension := filepath.Ext(path)
	base := path[:len(path)-len(extension)]

	return base + ".active.json"
}

func rotatedPath(path string, generation int) string {
	extension := filepath.Ext(path)
	base := path[:len(path)-len(extension)]

	return fmt.Sprintf("%s.%d%s", base, generation, extension)
}

// NewWriter creates an exclusive current chunk and its live-owner marker.
func NewWriter(path string, limits Limits) (*Writer, error) {
	return newWriter(system.Production, path, limits)
}

func newWriter(port system.System, path string, limits Limits) (*Writer, error) {
	limits, err := normalizeLimits(limits)
	if err != nil {
		return nil, err
	}

	if mkdirAllError := port.Files.MkdirAll(filepath.Dir(path), system.OwnerAll); mkdirAllError != nil {
		return nil, mkdirAllError
	}

	marker := markerPath(path)
	var file system.File
	err = withWriterLock(port, filepath.Dir(path), func() error {
		entries, readError := port.Files.ReadDir(filepath.Dir(path))
		if readError != nil {
			return readError
		}

		active, activeError := activePrefixes(port, entries, filepath.Dir(path))
		if activeError != nil {
			return activeError
		}
		if len(active) >= maximumLiveWriters {
			return fmt.Errorf("%w (%d)", errLiveEvidenceSessionLimitReached, maximumLiveWriters)
		}

		file, readError = port.Files.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, system.OwnerReadWrite)
		if readError != nil {
			return readError
		}

		// The marker holds two integers, which encoding/json always encodes, so Marshal reports no error here.
		encoded, _ := json.Marshal(activeMarker{SchemaVersion: 1, PID: port.Processes.Getpid()}) //nolint:errcheck // The marker holds two integers, which encoding/json always encodes.

		return port.Files.WriteFile(marker, append(encoded, '\n'), system.OwnerReadWrite)
	})
	if err != nil {
		if file != nil {
			_ = file.Close() //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
		}
		_ = port.Files.Remove(path)   //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
		_ = port.Files.Remove(marker) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return nil, err
	}

	return &Writer{host: port, path: path, markerPath: marker, file: file, limits: limits}, nil
}

func (writer *Writer) abandon() {
	if writer.file != nil {
		_ = writer.file.Close() //nolint:errcheck // The writer is being abandoned after a failure; leftover files are swept by retention.
		writer.file = nil
	}
	_ = writer.host.Files.Remove(writer.markerPath) //nolint:errcheck // The writer is being abandoned after a failure; leftover files are swept by retention.
}

// shiftGenerations drops the oldest rotated chunk and moves every other rotated chunk one generation older.
func (writer *Writer) shiftGenerations() error {
	files := writer.host.Files
	oldestGeneration := writer.limits.Chunks - 1
	oldest := rotatedPath(writer.path, oldestGeneration)
	if err := files.Remove(oldest); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	for generation := oldestGeneration - 1; generation >= 1; generation-- {
		from := rotatedPath(writer.path, generation)
		to := rotatedPath(writer.path, generation+1)
		if err := files.Rename(from, to); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}

	return nil
}

func (writer *Writer) rotate() error {
	files := writer.host.Files
	if err := writer.file.Close(); err != nil {
		return err
	}
	writer.file = nil

	if err := writer.shiftGenerations(); err != nil {
		return err
	}

	if writer.limits.Chunks > 1 {
		if err := files.Rename(writer.path, rotatedPath(writer.path, 1)); err != nil {
			return err
		}
	} else if err := files.Remove(writer.path); err != nil {
		return err
	}

	file, err := files.OpenFile(writer.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, system.OwnerReadWrite)
	if err != nil {
		return err
	}

	writer.file = file
	writer.written = 0

	return nil
}

// AppendJSON writes one complete JSON line, rotating before it crosses the cap.
func (writer *Writer) AppendJSON(value any) error {
	if writer == nil || writer.file == nil {
		return errEvidenceWriterIsClosed
	}

	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("%w", err)
	}
	encoded = append(encoded, '\n')

	if int64(len(encoded)) > writer.limits.ChunkBytes {
		return errOneEvidenceSampleExceedsThe
	}
	if writer.written > 0 && writer.written+int64(len(encoded)) > writer.limits.ChunkBytes {
		if rotateError := writer.rotate(); rotateError != nil {
			writer.abandon()

			return rotateError
		}
	}

	written, err := writer.file.Write(encoded)
	writer.written += int64(written)

	return err
}

// Close closes the current chunk and removes its live-owner marker.
func (writer *Writer) Close() error {
	if writer == nil || writer.file == nil {
		return errEvidenceWriterIsClosed
	}

	closeError := writer.file.Close()
	writer.file = nil
	removeError := withWriterLock(writer.host, filepath.Dir(writer.path), func() error {
		return writer.host.Files.Remove(writer.markerPath)
	})
	if errors.Is(removeError, fs.ErrNotExist) {
		removeError = nil
	}

	return errors.Join(closeError, removeError)
}
