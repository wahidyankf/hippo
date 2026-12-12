package evidence

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	domain "github.com/wahidyankf/hippo/internal/domain/evidence"
)

// Raw evidence is kept for a week and run summaries for thirty days.
const (
	rawRetention     = 7 * 24 * time.Hour
	summaryRetention = 30 * 24 * time.Hour
)

const (
	maximumInactiveBytes          int64 = 50 * 1024 * 1024
	atomicWriteTemporaryRetention       = domain.TemporaryRetention
)

func atomicWriteTemporary(name string) bool {
	return strings.HasPrefix(name, ".coordination-mode-") && strings.HasSuffix(name, ".tmp") ||
		strings.HasPrefix(name, ".reservations-") && strings.HasSuffix(name, ".tmp") ||
		strings.HasPrefix(name, ".summary-") && strings.HasSuffix(name, ".tmp") ||
		strings.HasPrefix(name, ".history-") && strings.HasSuffix(name, ".tmp") ||
		strings.HasPrefix(name, ".owner-metadata-") && strings.HasSuffix(name, ".tmp")
}

func runtimeInternalFile(name string) bool {
	return name == ".writers.lock" ||
		name == "coordination.lock" ||
		name == "coordination-mode.json" ||
		name == "reservations.json"
}

type retainedFile struct {
	path     string
	size     int64
	modified time.Time
}

// livePID reports whether a process with the identifier exists, or exists under another owner. A signal of zero
// is only a probe, so no process is affected.
func livePID(port system.System, pid int) bool {
	if pid <= 0 {
		return false
	}

	err := port.Processes.Kill(pid, 0)

	return err == nil || errors.Is(err, syscall.EPERM)
}

// liveActiveMarker reports whether data is a schema 1 active marker whose writer is still alive.
func liveActiveMarker(port system.System, data []byte) bool {
	var marker activeMarker

	return json.Unmarshal(data, &marker) == nil && marker.SchemaVersion == 1 && livePID(port, marker.PID)
}

func activePrefixes(port system.System, entries []fs.DirEntry, root string) (map[string]bool, error) {
	active := map[string]bool{}

	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".active.json") {
			continue
		}

		path := filepath.Join(root, entry.Name())
		data, err := port.Files.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}

		if liveActiveMarker(port, data) {
			prefix := strings.TrimSuffix(path, ".active.json") + "."
			active[prefix] = true

			continue
		}

		if err := port.Files.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}

	return active, nil
}

func protectedByActiveWriter(path string, active map[string]bool) bool {
	for prefix := range active {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}

	return false
}

// cleanupLocked compacts root, removes expired and stale evidence, then removes the oldest inactive evidence until
// it fits its cap. Preserved paths and active writers' streams are never removed.
func cleanupLocked(port system.System, root string, now time.Time, preserve ...string) error {
	entries, err := port.Files.ReadDir(root)
	if err != nil {
		return err
	}

	active, err := activePrefixes(port, entries, root)
	if err != nil {
		return err
	}

	preserved := map[string]bool{}
	for _, path := range preserve {
		preserved[path] = true
	}
	if err = compactLocked(port, root, now, active, preserved); err != nil {
		return err
	}
	entries, err = port.Files.ReadDir(root)
	if err != nil {
		return err
	}

	scope := cleanupScope{port: port, root: root, now: now, active: active, preserved: preserved}
	retained, err := scope.inactiveEvidence(entries)
	if err != nil {
		return err
	}

	sort.Slice(retained, func(i, j int) bool { return retained[i].modified.Before(retained[j].modified) })

	return scope.removeOldestInactive(retained)
}

// cleanupScope is what one evidence cleanup pass knows about its root.
type cleanupScope struct {
	port      system.System
	root      string
	now       time.Time
	active    map[string]bool
	preserved map[string]bool
}

// inactiveEvidence removes expired evidence and stale temporaries among entries, and returns the inactive
// evidence that remains.
func (scope cleanupScope) inactiveEvidence(entries []fs.DirEntry) ([]retainedFile, error) {
	retained := []retainedFile{}

	for _, entry := range entries {
		if !entry.Type().IsRegular() || runtimeInternalFile(entry.Name()) || strings.HasSuffix(entry.Name(), ".active.json") {
			continue
		}

		path := filepath.Join(scope.root, entry.Name())
		info, infoError := entry.Info()
		if errors.Is(infoError, fs.ErrNotExist) {
			continue
		}
		if infoError != nil {
			return nil, fmt.Errorf("%w", infoError)
		}
		kept, err := scope.keepEvidence(entry.Name(), path, info)
		if err != nil {
			return nil, err
		}
		if kept {
			retained = append(retained, retainedFile{path: path, size: info.Size(), modified: info.ModTime()})
		}
	}

	return retained, nil
}

// keepEvidence removes one entry when it is a stale temporary or expired unprotected evidence. It reports whether
// the entry remains as inactive evidence that counts toward the cap.
func (scope cleanupScope) keepEvidence(name, path string, info fs.FileInfo) (bool, error) {
	if atomicWriteTemporary(name) {
		age := scope.now.Sub(info.ModTime())
		if age < 0 || age < atomicWriteTemporaryRetention {
			return false, nil
		}

		return false, removeIfPresent(scope.port, path)
	}

	retention := rawRetention
	if strings.HasSuffix(name, ".summary.json") {
		retention = summaryRetention
	}

	protected := scope.preserved[path] || protectedByActiveWriter(path, scope.active)
	if scope.now.Sub(info.ModTime()) > retention && !protected {
		return false, removeIfPresent(scope.port, path)
	}

	return !protectedByActiveWriter(path, scope.active), nil
}

// removeOldestInactive removes unpreserved inactive evidence, oldest first, until the total fits the cap.
func (scope cleanupScope) removeOldestInactive(retained []retainedFile) error {
	var total int64
	for _, entry := range retained {
		total += entry.size
	}

	for _, entry := range retained {
		if total <= maximumInactiveBytes {
			break
		}
		if scope.preserved[entry.path] {
			continue
		}
		if err := removeIfPresent(scope.port, entry.path); err != nil {
			return err
		}

		total -= entry.size
	}

	return nil
}

// Cleanup removes expired evidence and prunes inactive files to the global cap.
// Active streams are excluded from that cap because each has its own hard limit.
func Cleanup(root string, now time.Time, preserve ...string) error {
	return cleanup(system.Production, root, now, preserve...)
}

func cleanup(port system.System, root string, now time.Time, preserve ...string) error {
	if root == "" {
		return errEvidenceRootIsEmpty
	}

	if err := port.Files.MkdirAll(root, system.OwnerAll); err != nil {
		return err
	}
	if err := port.Files.Chmod(root, system.OwnerAll); err != nil {
		return err
	}

	return withWriterLock(port, root, func() error {
		return cleanupLocked(port, root, now, preserve...)
	})
}
