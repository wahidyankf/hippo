package evidence

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	domain "github.com/wahidyankf/hippo/internal/domain/evidence"
)

func readSummaryFile(port system.System, path string, fallback time.Time) (Summary, error) {
	data, err := port.Files.ReadFile(path)
	if err != nil {
		return Summary{}, err
	}
	var summary Summary
	if err = json.Unmarshal(data, &summary); err != nil {
		return Summary{}, fmt.Errorf("%w", err)
	}
	if summary.FinishedAt == "" && !fallback.IsZero() {
		summary.FinishedAt = fallback.UTC().Format(time.RFC3339Nano)
	}

	return summary, nil
}

func readGzipSummaries(port system.System, path string, fallback time.Time) ([]Summary, error) {
	file, err := port.Files.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close() //nolint:errcheck // Read result already carries scanner/decompressor errors.
	reader, err := gzip.NewReader(file)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	defer reader.Close() //nolint:errcheck // Read result already carries scanner/decompressor errors.
	decoder := json.NewDecoder(reader)
	rows := []Summary{}
	for {
		var summary Summary
		if err = decoder.Decode(&summary); errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w", err)
		}
		if summary.FinishedAt == "" && !fallback.IsZero() {
			summary.FinishedAt = fallback.UTC().Format(time.RFC3339Nano)
		}
		rows = append(rows, summary)
	}
}

func archiveFallback(name string) time.Time {
	day := strings.TrimSuffix(name, ".jsonl.gz")
	parsed, _ := time.Parse("2006-01-02", day) //nolint:errcheck // A name that is not a date yields the zero time, which every caller reads as no fallback.

	return parsed
}

// ReadHistory reads current summaries and compacted daily archives.
func ReadHistory(root string, query Query) ([]Summary, error) {
	return readHistory(system.Production, root, query)
}

func readHistory(port system.System, root string, query Query) ([]Summary, error) {
	if query.Now.IsZero() {
		query.Now = port.Clock.Now()
	}
	entries, err := port.Files.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return []Summary{}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := appendLooseSummaries(port, root, entries, query, []Summary{})
	if err != nil {
		return nil, err
	}
	rows, err = appendArchivedSummaries(port, root, query, rows)
	if err != nil {
		return nil, err
	}
	sort.Slice(rows, func(left, right int) bool {
		return domain.SummaryTime(rows[left], time.Time{}).Before(domain.SummaryTime(rows[right], time.Time{}))
	})

	return rows, nil
}

// appendLooseSummaries appends each loose summary in root that matches query.
func appendLooseSummaries(port system.System, root string, entries []fs.DirEntry, query Query, rows []Summary) ([]Summary, error) {
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".summary.json") {
			continue
		}
		info, infoError := entry.Info()
		if infoError != nil {
			return nil, fmt.Errorf("%w", infoError)
		}
		summary, readError := readSummaryFile(port, filepath.Join(root, entry.Name()), info.ModTime())
		if readError != nil {
			return nil, readError
		}
		if domain.MatchesQuery(summary, query) {
			rows = append(rows, summary)
		}
	}

	return rows, nil
}

// appendArchivedSummaries appends each summary in root's daily history archives that matches query.
func appendArchivedSummaries(port system.System, root string, query Query, rows []Summary) ([]Summary, error) {
	historyEntries, err := port.Files.ReadDir(filepath.Join(root, "history"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, entry := range historyEntries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl.gz") {
			continue
		}
		archived, readError := readGzipSummaries(
			port, filepath.Join(root, "history", entry.Name()), archiveFallback(entry.Name()),
		)
		if readError != nil {
			return nil, readError
		}
		for _, summary := range archived {
			if domain.MatchesQuery(summary, query) {
				rows = append(rows, summary)
			}
		}
	}

	return rows, nil
}

// domain.HealthyPromotionSummary reports whether one run counts toward opening the
// optional owner slot. Only a recorded OutcomePassed does: a run that was shed,
// deferred, or recorded under a word this version does not know never counts,
// whatever its budget outcome says, so the budget outcome is not consulted.
func atomicGzipWrite(port system.System, path string, rows [][]byte, modified time.Time) (returnError error) {
	if err := port.Files.MkdirAll(filepath.Dir(path), system.OwnerAll); err != nil {
		return err
	}
	temporary, err := port.Files.CreateTemp(filepath.Dir(path), ".history-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	closed := false
	defer func() {
		if cleanupError := discardTemporary(port, temporary, temporaryPath, closed); cleanupError != nil {
			returnError = errors.Join(returnError, cleanupError)
		}
	}()
	if err = temporary.Chmod(system.OwnerReadWrite); err != nil {
		return err
	}
	if err = writeGzipRows(temporary, rows); err != nil {
		return err
	}
	if err = temporary.Sync(); err != nil {
		return err
	}
	if err = temporary.Close(); err != nil {
		return err
	}
	closed = true
	if err = port.Files.Rename(temporaryPath, path); err != nil {
		return err
	}
	if !modified.IsZero() {
		return port.Files.Chtimes(path, modified, modified)
	}

	return nil
}

// discardTemporary closes a temporary that is still open and removes it if it was not renamed into place.
func discardTemporary(port system.System, temporary io.Closer, temporaryPath string, closed bool) error {
	var closeError error
	if !closed {
		closeError = temporary.Close()
	}

	return errors.Join(closeError, removeIfPresent(port, temporaryPath))
}

// writeGzipRows writes each row as one line of a gzip stream to destination, and closes the stream.
func writeGzipRows(destination io.Writer, rows [][]byte) error {
	compressed := gzip.NewWriter(destination)
	for _, row := range rows {
		if _, err := compressed.Write(append(row, '\n')); err != nil {
			return fmt.Errorf("%w", err)
		}
	}
	if err := compressed.Close(); err != nil {
		return fmt.Errorf("%w", err)
	}

	return nil
}

// removeIfPresent removes path, treating a path that is already gone as removed.
func removeIfPresent(port system.System, path string) error {
	if err := port.Files.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	return nil
}

func compressRawFile(port system.System, source, destination string, modified time.Time) error {
	data, err := port.Files.ReadFile(source)
	if err != nil {
		return err
	}
	if err = atomicGzipWrite(port, destination, [][]byte{data}, modified); err != nil {
		return err
	}

	return port.Files.Remove(source)
}

func summaryArchiveDay(port system.System, path string, info fs.FileInfo) (time.Time, error) {
	summary, err := readSummaryFile(port, path, info.ModTime())
	if err != nil {
		return time.Time{}, err
	}
	measured := domain.SummaryTime(summary, info.ModTime())

	return time.Date(measured.UTC().Year(), measured.UTC().Month(), measured.UTC().Day(), 0, 0, 0, 0, time.UTC), nil
}

// compactSummaries merges each prior day's loose summaries into that day's gzip archive.
func compactSummaries(
	port system.System, root string, now time.Time, protected map[string]bool,
) error {
	groups, err := summaryArchiveGroups(port, root, now, protected)
	if err != nil {
		return err
	}
	for day, paths := range groups {
		if err = archiveSummaryDay(port, root, day, paths); err != nil {
			return err
		}
	}

	return nil
}

// unprotectedSummary is the path of entry when it is a loose summary that no caller protects.
func unprotectedSummary(root string, entry fs.DirEntry, protected map[string]bool) (string, bool) {
	if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".summary.json") {
		return "", false
	}
	path := filepath.Join(root, entry.Name())

	return path, !protected[path]
}

// summaryArchiveGroups groups the unprotected loose summaries in root by the prior day they belong to. It removes
// expired summaries on the way.
func summaryArchiveGroups(port system.System, root string, now time.Time, protected map[string]bool) (map[string][]string, error) {
	entries, err := port.Files.ReadDir(root)
	if err != nil {
		return nil, err
	}
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	groups := map[string][]string{}
	for _, entry := range entries {
		path, candidate := unprotectedSummary(root, entry, protected)
		if !candidate {
			continue
		}
		info, infoError := entry.Info()
		if infoError != nil {
			return nil, fmt.Errorf("%w", infoError)
		}
		// Expired loose summaries cannot contribute to the rolling history. Drop
		// them by their filesystem age before decoding so one corrupt, already
		// expired file cannot block retention for the shared machine log.
		if now.Sub(info.ModTime()) > HistoryRetention {
			if err = removeIfPresent(port, path); err != nil {
				return nil, err
			}

			continue
		}
		day, dayError := summaryArchiveDay(port, path, info)
		if dayError != nil {
			return nil, dayError
		}
		if day.Before(today) {
			groups[day.Format("2006-01-02")] = append(groups[day.Format("2006-01-02")], path)
		}
	}

	return groups, nil
}

// archiveSummaryDay merges one day's loose summaries into that day's archive, then removes them.
func archiveSummaryDay(port system.System, root, day string, paths []string) error {
	destination := filepath.Join(root, "history", day+".jsonl.gz")
	rows, err := archivedSummaryRows(port, destination)
	if err != nil {
		return err
	}
	if err = addLooseSummaryRows(port, paths, rows); err != nil {
		return err
	}
	keys := make([]string, 0, len(rows))
	for key := range rows {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	encoded := make([][]byte, 0, len(keys))
	for _, key := range keys {
		encoded = append(encoded, bytesTrimSpace(rows[key]))
	}
	modified, _ := time.Parse("2006-01-02", day) //nolint:errcheck // The day comes from a summary that was grouped by its valid date, and a zero time only leaves the archive undated.
	if err = atomicGzipWrite(port, destination, encoded, modified); err != nil {
		return err
	}
	for _, path := range paths {
		if err = removeIfPresent(port, path); err != nil {
			return err
		}
	}

	return nil
}

// archivedSummaryRows reads the rows an archive already holds, keyed by run; an absent archive holds none.
func archivedSummaryRows(port system.System, destination string) (map[string][]byte, error) {
	rows := map[string][]byte{}
	fallback := archiveFallback(filepath.Base(destination))
	archived, readError := readGzipSummaries(port, destination, fallback)
	if errors.Is(readError, fs.ErrNotExist) {
		return rows, nil
	}
	if readError != nil {
		return nil, readError
	}
	for _, summary := range archived {
		// A decoded summary holds only recorded words and finite numbers, so encoding it cannot fail.
		encoded, _ := json.Marshal(summary) //nolint:errchkjson,errcheck // A decoded summary holds only recorded words and finite numbers.
		rows[summary.RunID] = encoded
	}

	return rows, nil
}

// addLooseSummaryRows adds each loose summary to rows, keyed by its run, or by its content hash when it names none.
func addLooseSummaryRows(port system.System, paths []string, rows map[string][]byte) error {
	for _, path := range paths {
		data, readError := port.Files.ReadFile(path)
		if readError != nil {
			return readError
		}
		var summary Summary
		if readError = json.Unmarshal(data, &summary); readError != nil {
			return fmt.Errorf("%w", readError)
		}
		key := summary.RunID
		if key == "" {
			hash := sha256.Sum256(data)
			key = hex.EncodeToString(hash[:])
		}
		// Decoded from one summary, this value encodes for the same reason the archived rows above do.
		encoded, _ := json.Marshal(summary) //nolint:errchkjson,errcheck // Decoded from one summary, it holds only recorded words and finite numbers.
		rows[key] = encoded
	}

	return nil
}

func bytesTrimSpace(data []byte) []byte {
	return []byte(strings.TrimSpace(string(data)))
}

// rawStreamName reports whether name is a raw evidence stream, rather than a summary or an active marker.
func rawStreamName(name string) bool {
	return strings.Contains(name, ".jsonl") && !strings.HasSuffix(name, ".summary.json") && !strings.HasSuffix(name, ".active.json")
}

func compactRaw(port system.System, root string, now time.Time, active, preserved map[string]bool) error {
	entries, err := port.Files.ReadDir(root)
	if err != nil {
		return err
	}
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !rawStreamName(entry.Name()) {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if preserved[path] || protectedByActiveWriter(path, active) {
			continue
		}
		info, infoError := entry.Info()
		if infoError != nil {
			return fmt.Errorf("%w", infoError)
		}
		// Daily compaction keeps today's completed stream directly readable and
		// moves only prior-day raw evidence into the bounded gzip window.
		if !info.ModTime().Before(today) {
			continue
		}
		destination := filepath.Join(root, "raw", entry.Name()+".gz")
		if err = compressRawFile(port, path, destination, info.ModTime()); err != nil {
			return err
		}
	}

	return nil
}

// pruneDirectory removes expired files and stale temporaries from path, then its oldest files until it fits
// maximumBytes.
func pruneDirectory(
	port system.System, path string, now time.Time, retention time.Duration, maximumBytes int64,
) error {
	entries, err := port.Files.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	retained, total, err := unexpiredFiles(port, path, entries, now, retention)
	if err != nil {
		return err
	}
	sort.Slice(retained, func(left, right int) bool { return retained[left].modified.Before(retained[right].modified) })

	return removeOldestBeyond(port, retained, total, maximumBytes)
}

// unexpiredFiles removes expired files and stale temporaries among entries, and returns the files kept with their
// total size.
func unexpiredFiles(port system.System, path string, entries []fs.DirEntry, now time.Time, retention time.Duration) ([]retainedFile, int64, error) {
	retained := []retainedFile{}
	var total int64
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		info, infoError := entry.Info()
		if infoError != nil {
			return nil, 0, fmt.Errorf("%w", infoError)
		}
		entryPath := filepath.Join(path, entry.Name())
		if strings.HasPrefix(entry.Name(), ".") {
			if now.Sub(info.ModTime()) > atomicWriteTemporaryRetention {
				if err := removeIfPresent(port, entryPath); err != nil {
					return nil, 0, err
				}
			}
			continue
		}
		modified := retainedModified(entry.Name(), info)
		if now.Sub(modified) > retention {
			if err := removeIfPresent(port, entryPath); err != nil {
				return nil, 0, err
			}
			continue
		}
		retained = append(retained, retainedFile{path: entryPath, size: info.Size(), modified: modified})
		total += info.Size()
	}

	return retained, total, nil
}

// retainedModified is when a file counts as written: a daily archive's own day, else its modification time.
func retainedModified(name string, info fs.FileInfo) time.Time {
	if strings.HasSuffix(name, ".jsonl.gz") {
		if day := archiveFallback(name); !day.IsZero() {
			return day
		}
	}

	return info.ModTime()
}

// removeOldestBeyond removes retained files, oldest first, until their total fits maximumBytes.
func removeOldestBeyond(port system.System, retained []retainedFile, total, maximumBytes int64) error {
	for _, entry := range retained {
		if total <= maximumBytes {
			break
		}
		if err := removeIfPresent(port, entry.path); err != nil {
			return err
		}
		total -= entry.size
	}

	return nil
}

func pruneTemporaryFiles(port system.System, path string, now time.Time) error {
	entries, err := port.Files.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		info, infoError := entry.Info()
		if infoError != nil {
			return fmt.Errorf("%w", infoError)
		}
		if now.Sub(info.ModTime()) > atomicWriteTemporaryRetention {
			if err = port.Files.Remove(filepath.Join(path, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}

	return nil
}

// pruneHistory expires history archives, then aggregates or removes the oldest one until the history fits its
// size cap. It remeasures after each atomic aggregation or removal.
func pruneHistory(port system.System, path string, now time.Time) error {
	if err := pruneDirectory(port, path, now, HistoryRetention, int64(^uint64(0)>>1)); err != nil {
		return err
	}
	for {
		fits, err := shrinkOldestHistoryArchive(port, path)
		if err != nil || fits {
			return err
		}
	}
}

// shrinkOldestHistoryArchive aggregates the oldest history archive, or removes it when it is already aggregated.
// It reports whether the history already fits its size cap, in which case it changes nothing.
func shrinkOldestHistoryArchive(port system.System, path string) (bool, error) {
	entries, err := port.Files.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	retained, total, err := historyArchives(path, entries)
	if err != nil {
		return false, err
	}
	if total <= HistoryMaxBytes || len(retained) == 0 {
		return true, nil
	}
	sort.Slice(retained, func(left, right int) bool { return retained[left].modified.Before(retained[right].modified) })

	return false, aggregateHistoryArchive(port, retained[0])
}

// historyArchives lists the daily history archives among entries with their total size.
func historyArchives(path string, entries []fs.DirEntry) ([]retainedFile, int64, error) {
	retained := []retainedFile{}
	var total int64
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl.gz") {
			continue
		}
		info, infoError := entry.Info()
		if infoError != nil {
			return nil, 0, fmt.Errorf("%w", infoError)
		}
		modified := archiveFallback(entry.Name())
		retained = append(retained, retainedFile{
			path: filepath.Join(path, entry.Name()), size: info.Size(), modified: modified,
		})
		total += info.Size()
	}

	return retained, total, nil
}

// aggregateHistoryArchive rewrites an archive as its aggregate rows, or removes it when every row is already an
// aggregate.
func aggregateHistoryArchive(port system.System, oldest retainedFile) error {
	rows, readError := readGzipSummaries(port, oldest.path, oldest.modified)
	if readError != nil {
		return readError
	}
	alreadyAggregated := len(rows) > 0
	for _, row := range rows {
		alreadyAggregated = alreadyAggregated && row.AggregateCount > 0
	}
	if alreadyAggregated {
		return removeIfPresent(port, oldest.path)
	}
	aggregates := domain.AggregateHistoryRows(rows)
	encoded := make([][]byte, 0, len(aggregates))
	for _, aggregate := range aggregates {
		// An aggregate takes recorded words and the largest of finite decoded numbers, so encoding it cannot fail.
		row, _ := json.Marshal(aggregate) //nolint:errchkjson,errcheck // An aggregate takes recorded words and the largest of finite decoded numbers.
		encoded = append(encoded, row)
	}

	return atomicGzipWrite(port, oldest.path, encoded, oldest.modified)
}

func compactLocked(port system.System, root string, now time.Time, active, preserved map[string]bool) error {
	protected := map[string]bool{}
	for path := range preserved {
		protected[path] = true
	}
	for prefix := range active {
		protected[prefix] = true
	}
	if err := compactSummaries(port, root, now, protected); err != nil {
		return fmt.Errorf("compact summaries: %w", err)
	}
	if err := compactRaw(port, root, now, active, preserved); err != nil {
		return fmt.Errorf("compact raw evidence: %w", err)
	}
	if err := pruneDirectory(port, filepath.Join(root, "raw"), now, RawRetention, RawMaximumBytes); err != nil {
		return err
	}
	if err := pruneTemporaryFiles(port, filepath.Join(root, "owner-metadata"), now); err != nil {
		return err
	}
	if err := pruneDirectory(port, filepath.Join(root, "receipts"), now, HistoryRetention, HistoryMaxBytes); err != nil {
		return err
	}

	return pruneHistory(port, filepath.Join(root, "history"), now)
}

// CopyGzip expands one compressed raw stream for diagnostic tooling.
func CopyGzip(destination io.Writer, source string) error {
	return copyGzip(system.Production, destination, source)
}

func copyGzip(port system.System, destination io.Writer, source string) error {
	file, err := port.Files.OpenFile(source, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer file.Close() //nolint:errcheck // Copy/decompressor errors are returned.
	reader, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("%w", err)
	}
	defer reader.Close() //nolint:errcheck // Copy/decompressor errors are returned.
	_, err = io.CopyN(destination, reader, RawMaximumBytes+1)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w", err)
	}

	return errRawGzipExpandsBeyondThe
}

// EvaluatePromotion reads retained rows and delegates their pure evaluation.
func EvaluatePromotion(root string, criteria PromotionCriteria, now time.Time) (PromotionEvaluation, error) {
	return evaluatePromotion(system.Production, root, criteria, now)
}

func evaluatePromotion(
	port system.System, root string, criteria PromotionCriteria, now time.Time,
) (PromotionEvaluation, error) {
	rows, err := readHistory(port, root, Query{Since: HistoryRetention, Now: now})
	if err != nil {
		return PromotionEvaluation{}, err
	}
	return domain.EvaluatePromotion(rows, criteria)
}
