package runtime

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/application"
	evidencedomain "github.com/wahidyankf/hippo/internal/domain/evidence"
	"github.com/wahidyankf/hippo/internal/identity"
)

// displayTemporarySuffixBytes is the random length that keeps concurrent temporary display files apart.
const displayTemporarySuffixBytes = 8

const maximumDisplayBytes = 512

var displayTokenPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type displayRecord struct {
	SchemaVersion int    `json:"schemaVersion"`
	RunID         string `json:"runId"`
	Label         string `json:"label"`
}

// DisplayRepository reads optional display context without affecting accounting.
type DisplayRepository struct{}

// openDisplayDirectory opens the run-display directory of root. With create, it makes the directory first and
// tolerates one that exists already.
func openDisplayDirectory(port system.System, root string, create bool) (system.Directory, error) { //nolint:ireturn // Callers share the Directory interface across host and double trees.
	rootDirectory, err := port.Files.OpenDirectory(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rootDirectory.Close() }() //nolint:errcheck // A directory handle opened for reading holds no data to lose on close.
	if create {
		if err = rootDirectory.Mkdir("run-display", system.OwnerAll); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	directory, err := rootDirectory.OpenDirectory("run-display")
	if err != nil {
		return nil, err
	}
	if create {
		if err = directory.Chmod(system.OwnerAll); err != nil {
			return nil, errors.Join(err, directory.Close())
		}
	}

	return directory, nil
}

// ReadDisplay returns one advisory result for each requested complete run ID.
func (DisplayRepository) ReadDisplay(
	ctx context.Context, root string, runIDs []string,
) (map[string]application.DisplayAnnotation, error) {
	return readDisplays(system.Production, ctx, root, runIDs)
}

func readDisplays(
	port system.System, ctx context.Context, root string, runIDs []string, //nolint:revive // The system port leads every adapter signature; the context follows it.
) (map[string]application.DisplayAnnotation, error) {
	result := make(map[string]application.DisplayAnnotation, len(runIDs))
	directory, directoryError := openDisplayDirectory(port, root, false)
	if directory != nil {
		defer func() { _ = directory.Close() }() //nolint:errcheck // A directory handle opened for reading holds no data to lose on close.
	}
	for _, runID := range runIDs {
		if err := ctx.Err(); err != nil {
			return result, fmt.Errorf("%w", err)
		}
		if !displayTokenPattern.MatchString(runID) {
			result[runID] = application.DisplayAnnotation{Availability: application.DisplayInvalid}
			continue
		}
		if directoryError != nil || directory == nil {
			availability := application.DisplayUnreadable
			if errors.Is(directoryError, fs.ErrNotExist) {
				availability = application.DisplayMissing
			}
			result[runID] = application.DisplayAnnotation{Availability: availability}
			continue
		}
		result[runID] = readDisplay(directory, runID)
	}
	if errors.Is(directoryError, fs.ErrNotExist) {
		return result, nil
	}

	return result, directoryError
}

func readDisplay(directory system.Directory, runID string) application.DisplayAnnotation {
	file, err := directory.OpenFile(runID+".json", os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		availability := application.DisplayUnreadable
		if errors.Is(err, fs.ErrNotExist) {
			availability = application.DisplayMissing
		}

		return application.DisplayAnnotation{Availability: availability}
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close() //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return application.DisplayAnnotation{Availability: application.DisplayUnreadable}
	}
	data, err := io.ReadAll(io.LimitReader(file, maximumDisplayBytes+1))
	if err = errors.Join(err, file.Close()); err != nil {
		return application.DisplayAnnotation{Availability: application.DisplayUnreadable}
	}
	if len(data) > maximumDisplayBytes {
		return application.DisplayAnnotation{Availability: application.DisplayInvalid}
	}

	return decodeDisplay(data, runID)
}

func decodeDisplay(data []byte, runID string) application.DisplayAnnotation {
	record, err := parseDisplayRecord(data)
	if err != nil || record.RunID != runID || record.SchemaVersion <= 0 {
		return application.DisplayAnnotation{Availability: application.DisplayInvalid}
	}
	if record.SchemaVersion != 1 {
		return application.DisplayAnnotation{Availability: application.DisplayUnsupported}
	}
	label, err := identity.ParseDisplayLabel(record.Label)
	if err != nil {
		return application.DisplayAnnotation{Availability: application.DisplayInvalid}
	}

	return application.DisplayAnnotation{Label: label, Availability: application.DisplayAvailable}
}

// nextDisplayKey reads the next annotation key, which must be a string not seen before.
func nextDisplayKey(decoder *json.Decoder, seen map[string]bool) (string, error) {
	value, readError := decoder.Token()
	key, valid := value.(string)
	if readError != nil || !valid || seen[key] {
		return "", errDisplayAnnotationFieldIsInvalid
	}

	return key, nil
}

// decodeDisplayField decodes the value of one known annotation field into record.
func decodeDisplayField(decoder *json.Decoder, key string, record *displayRecord) error {
	var err error
	switch key {
	case "schemaVersion":
		err = decoder.Decode(&record.SchemaVersion)
	case "runId":
		err = decoder.Decode(&record.RunID)
	case "label":
		err = decoder.Decode(&record.Label)
	default:
		return errDisplayAnnotationFieldIsUnknown
	}
	if err != nil {
		return fmt.Errorf("%w", err)
	}

	return nil
}

func parseDisplayRecord(data []byte) (displayRecord, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return displayRecord{}, errDisplayAnnotationMustBeAn
	}
	seen := map[string]bool{}
	var record displayRecord
	for decoder.More() {
		key, keyError := nextDisplayKey(decoder, seen)
		if keyError != nil {
			return displayRecord{}, keyError
		}
		seen[key] = true
		if err = decodeDisplayField(decoder, key, &record); err != nil {
			return displayRecord{}, err
		}
	}
	if _, err = decoder.Token(); err != nil {
		return displayRecord{}, fmt.Errorf("%w", err)
	}
	if err = decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) || len(seen) != 3 {
		return displayRecord{}, errDisplayAnnotationMustContainExactly
	}

	return record, nil
}

// WriteDisplay atomically publishes private schema-one context for an owned token.
// The runtime caller holds the coordination lock before making that token visible.
func WriteDisplay(root, runID string, label identity.DisplayLabel) error {
	return writeDisplay(system.Production, root, runID, label)
}

// validateDisplayWrite refuses an annotation for a malformed run identifier or label.
func validateDisplayWrite(runID string, label identity.DisplayLabel) error {
	if !displayTokenPattern.MatchString(runID) {
		return errDisplayAnnotationTokenIsInvalid
	}
	if _, err := identity.ParseDisplayLabel(label.String()); err != nil {
		return err
	}

	return nil
}

// discardDisplayTemporary closes a temporary that is still open and removes it if it was not renamed into place.
func discardDisplayTemporary(directory system.Directory, temporary io.Closer, temporaryName string) error {
	var closeError, removeError error
	if temporary != nil {
		closeError = temporary.Close()
	}
	if err := directory.Remove(temporaryName); !errors.Is(err, fs.ErrNotExist) {
		removeError = err
	}

	return errors.Join(closeError, removeError)
}

func writeDisplay(port system.System, root, runID string, label identity.DisplayLabel) (returnError error) {
	if err := validateDisplayWrite(runID, label); err != nil {
		return err
	}
	directory, err := openDisplayDirectory(port, root, true)
	if err != nil {
		return err
	}
	defer func() { returnError = errors.Join(returnError, directory.Close()) }()
	random := make([]byte, displayTemporarySuffixBytes)
	if _, err = port.Random.Read(random); err != nil {
		return err
	}
	temporaryName := ".run-display-" + runID + "-" + hex.EncodeToString(random) + ".tmp"
	temporary, err := directory.OpenFile(
		temporaryName, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, system.OwnerReadWrite,
	)
	if err != nil {
		return err
	}
	defer func() {
		if cleanupError := discardDisplayTemporary(directory, temporary, temporaryName); cleanupError != nil {
			returnError = errors.Join(returnError, cleanupError)
		}
	}()
	if err = temporary.Chmod(system.OwnerReadWrite); err != nil {
		return err
	}
	record := displayRecord{SchemaVersion: 1, RunID: runID, Label: label.String()}
	if err = json.NewEncoder(temporary).Encode(record); err != nil {
		return fmt.Errorf("%w", err)
	}
	if err = temporary.Sync(); err != nil {
		return err
	}
	err = temporary.Close()
	temporary = nil
	if err != nil {
		return err
	}

	return directory.Rename(temporaryName, runID+".json")
}

// removeDisplayAt removes the named entry of directory when it is a regular file. A name that is gone is not an error.
func removeDisplayAt(directory system.Directory, name string) error {
	info, err := directory.Stat(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		return err
	}
	if !info.Mode().IsRegular() {
		return errDisplayAnnotationIsNotA
	}
	err = directory.Remove(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	return err
}

// RemoveDisplay removes only a regular annotation for a validated owned token.
func RemoveDisplay(root, runID string) error {
	return removeDisplay(system.Production, root, runID)
}

func removeDisplay(port system.System, root, runID string) (returnError error) {
	if !displayTokenPattern.MatchString(runID) {
		return errDisplayAnnotationTokenIsInvalid
	}
	directory, err := openDisplayDirectory(port, root, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { returnError = errors.Join(returnError, directory.Close()) }()

	return removeDisplayAt(directory, runID+".json")
}

// DisplayTokens enumerates supported, strictly valid sidecars for orphan census.
// Unknown, invalid, and unreadable annotations cannot establish protocol ownership.
func DisplayTokens(root string) ([]string, error) {
	return displayTokens(system.Production, root)
}

func displayTokens(port system.System, root string) (_ []string, returnError error) {
	directory, err := openDisplayDirectory(port, root, false)
	if errors.Is(err, fs.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { returnError = errors.Join(returnError, directory.Close()) }()
	entries, err := directory.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	tokens := make([]string, 0, len(entries))
	for _, entry := range entries {
		runID, matched := strings.CutSuffix(entry.Name(), ".json")
		if !matched || !entry.Type().IsRegular() || !displayTokenPattern.MatchString(runID) {
			continue
		}
		if readDisplay(directory, runID).Availability == application.DisplayAvailable {
			tokens = append(tokens, runID)
		}
	}

	return tokens, nil
}

// PruneDisplay removes proven-stale annotations and expired regular owned temporaries.
// The caller supplies a complete liveness proof and holds the coordination lock.
func PruneDisplay(root string, provenStaleRunIDs []string, now time.Time) error {
	return pruneDisplay(system.Production, root, provenStaleRunIDs, now)
}

func pruneDisplay(port system.System, root string, provenStaleRunIDs []string, now time.Time) (returnError error) {
	directory, err := openDisplayDirectory(port, root, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { returnError = errors.Join(returnError, directory.Close()) }()
	for _, runID := range provenStaleRunIDs {
		if !displayTokenPattern.MatchString(runID) {
			return errDisplayAnnotationStaleTokenIs
		}
		returnError = errors.Join(returnError, removeDisplayAt(directory, runID+".json"))
	}
	entries, err := directory.ReadDir(-1)
	if err != nil {
		return errors.Join(returnError, err)
	}

	return errors.Join(returnError, pruneDisplayTemporaries(directory, entries, now))
}

// pruneDisplayTemporaries removes every expired annotation temporary among entries, and joins the failures.
func pruneDisplayTemporaries(directory system.Directory, entries []fs.DirEntry, now time.Time) error {
	var pruneError error
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !displayTemporary(entry.Name()) {
			continue
		}
		info, infoError := directory.Stat(entry.Name())
		if infoError != nil {
			if !errors.Is(infoError, fs.ErrNotExist) {
				pruneError = errors.Join(pruneError, infoError)
			}
			continue
		}
		if info.Mode().IsRegular() && now.Sub(info.ModTime()) >= evidencedomain.TemporaryRetention {
			pruneError = errors.Join(pruneError, removeDisplayAt(directory, entry.Name()))
		}
	}

	return pruneError
}

func displayTemporary(name string) bool {
	value, prefix := strings.CutPrefix(name, ".run-display-")
	value, suffix := strings.CutSuffix(value, ".tmp")
	if !prefix || !suffix || len(value) != 49 || value[32] != '-' || !displayTokenPattern.MatchString(value[:32]) {
		return false
	}
	_, err := hex.DecodeString(value[33:])

	return err == nil
}

var _ application.DisplayAnnotations = DisplayRepository{}
