package evidence //nolint:testpackage // Host-seam tests drive the unexported functions that take the system port.

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/adapters/system/systemtest"
	"github.com/wahidyankf/hippo/internal/policy"
)

// redStart is the fixed clock every host-seam test reads.
var redStart = time.Date(2026, time.November, 22, 0, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // A fixed instant the fixtures share; nothing writes it.

// redRoot is the evidence root the host-seam tests write under.
const redRoot = "/hippo/evidence"

// errRed is the failure a test injects into one port call.
var errRed = errors.New("injected port failure")

func redHost() *systemtest.Host { return systemtest.NewHost(redStart) }

// redDirs registers directories in the host so that its double lists them.
func redDirs(host *systemtest.Host, dirs ...string) {
	for _, dir := range dirs {
		host.Files.Dirs[dir] = true
	}
}

// redPlace stores data under name and stamps its modification time in the double.
func redPlace(host *systemtest.Host, name string, data []byte, modified time.Time) {
	host.Files.Contents[name] = data
	host.Files.Modified[name] = modified
}

// redMarshal encodes value as JSON or fails the test.
func redMarshal(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}

	return data
}

// redGzip compresses the lines, one record per line, the way an archive stores them.
func redGzip(t *testing.T, lines ...[]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	for _, line := range lines {
		if _, err := writer.Write(append(append([]byte{}, line...), '\n')); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	return buffer.Bytes()
}

// redSummary is a passed run that finished at the given instant.
func redSummary(runID string, finished time.Time) Summary {
	return Summary{
		SchemaVersion: 5, RunID: runID, Source: "hippo", ResourceTier: "standard",
		TaskClass: policy.RecordedClass(policy.TaskEphemeral), Outcome: Recorded(OutcomePassed),
		FinishedAt: finished.UTC().Format(time.RFC3339Nano),
	}
}

// redFileFaults names the calls on one file handle that fail. A zero field passes the call to the wrapped file.
type redFileFaults struct {
	read, sync, chmod, closeErr, stat error
	// writeFrom is the 1-based number of the first write that fails, and every write after it. Zero fails none.
	writeFrom int
	// info, when set, is what Stat reports in place of the wrapped file's information.
	info fs.FileInfo
}

// redFile applies redFileFaults to a file the host double opened or created.
type redFile struct {
	system.File

	faults redFileFaults
	writes int
}

func (file *redFile) Read(buffer []byte) (int, error) {
	if file.faults.read != nil {
		return 0, file.faults.read
	}

	return file.File.Read(buffer)
}

func (file *redFile) Write(data []byte) (int, error) {
	file.writes++
	if file.faults.writeFrom != 0 && file.writes >= file.faults.writeFrom {
		return 0, errRed
	}

	return file.File.Write(data)
}

func (file *redFile) Sync() error {
	if file.faults.sync != nil {
		return file.faults.sync
	}

	return file.File.Sync()
}

func (file *redFile) Chmod(mode fs.FileMode) error {
	if file.faults.chmod != nil {
		return file.faults.chmod
	}

	return file.File.Chmod(mode)
}

func (file *redFile) Close() error {
	err := file.File.Close()
	if file.faults.closeErr != nil {
		return file.faults.closeErr
	}

	return err
}

func (file *redFile) Stat() (fs.FileInfo, error) {
	if file.faults.stat != nil {
		return nil, file.faults.stat
	}
	if file.faults.info != nil {
		return file.faults.info, nil
	}

	return file.File.Stat()
}

// redWrapOpenFiles makes every file the host opens or creates carry the faults.
func redWrapOpenFiles(port *system.System, faults redFileFaults) {
	open := port.Files.OpenFile
	port.Files.OpenFile = func(name string, flag int, perm fs.FileMode) (system.File, error) {
		file, err := open(name, flag, perm)
		if err != nil {
			return nil, err
		}

		return &redFile{File: file, faults: faults}, nil
	}
	create := port.Files.CreateTemp
	port.Files.CreateTemp = func(dir, pattern string) (system.File, error) {
		file, err := create(dir, pattern)
		if err != nil {
			return nil, err
		}

		return &redFile{File: file, faults: faults}, nil
	}
}

// redListing runs change on the nth listing of dir, or on every listing when nth is zero.
// Other listings pass through the double unchanged.
func redListing(port *system.System, dir string, nth int, change func([]fs.DirEntry) ([]fs.DirEntry, error)) {
	base := port.Files.ReadDir
	calls := 0
	port.Files.ReadDir = func(name string) ([]fs.DirEntry, error) {
		if name != dir {
			return base(name)
		}
		calls++
		entries, err := base(name)
		if err != nil || nth != 0 && calls != nth {
			return entries, err
		}

		return change(entries)
	}
}

// redEntry is a listed entry whose Info is computed by a test.
type redEntry struct {
	fs.DirEntry

	info func(fs.DirEntry) (fs.FileInfo, error)
}

func (entry redEntry) Info() (fs.FileInfo, error) { return entry.info(entry.DirEntry) }

// redEntryInfo makes the listing of the entry's directory describe entryPath through info.
func redEntryInfo(port *system.System, entryPath string, info func(fs.DirEntry) (fs.FileInfo, error)) {
	dir := path.Dir(entryPath)
	redListing(port, dir, 0, func(entries []fs.DirEntry) ([]fs.DirEntry, error) {
		for index, entry := range entries {
			if path.Join(dir, entry.Name()) == entryPath {
				entries[index] = redEntry{DirEntry: entry, info: info}
			}
		}

		return entries, nil
	})
}

// redSized reports the real entry's identity with a size chosen by a test.
type redSized struct {
	fs.FileInfo

	size int64
}

func (info redSized) Size() int64 { return info.size }

// redEntrySize makes the entry at entryPath report the given size in every listing.
func redEntrySize(port *system.System, entryPath string, size int64) {
	redEntryInfo(port, entryPath, func(entry fs.DirEntry) (fs.FileInfo, error) {
		actual, err := entry.Info()
		if err != nil {
			return nil, err
		}

		return redSized{FileInfo: actual, size: size}, nil
	})
}

// redReadDirFails makes every listing of dir fail with err.
func redReadDirFails(port *system.System, dir string, err error) {
	base := port.Files.ReadDir
	port.Files.ReadDir = func(name string) ([]fs.DirEntry, error) {
		if name == dir {
			return nil, err
		}

		return base(name)
	}
}

// redReadFile makes the nth read of file return data and err. Zero for nth fails every read.
func redReadFile(port *system.System, file string, nth int, data []byte, err error) {
	base := port.Files.ReadFile
	calls := 0
	port.Files.ReadFile = func(name string) ([]byte, error) {
		if name != file {
			return base(name)
		}
		calls++
		if nth != 0 && calls != nth {
			return base(name)
		}

		return data, err
	}
}
