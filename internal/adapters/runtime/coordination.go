package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	coordination "github.com/wahidyankf/hippo/internal/domain/coordination"

	"golang.org/x/sys/unix"
)

const (
	coordinationSchemaVersion   = 1
	coordinationModeExclusive   = "exclusive"
	coordinationModeReservation = "reservation"
	coordinationPollInterval    = 10 * time.Millisecond
	coordinationLifecycleWait   = 100 * time.Millisecond
	// Activation follows payload launch and must outwait the brief serialized
	// admissions created by a simultaneous multi-repository burst. A genuinely
	// stalled mutation still fails boundedly so unrecorded work cannot continue.
	coordinationActivationWait = 2 * time.Second
	coordinationSelectionWait  = 500 * time.Millisecond
	// Reading the shared root is an inspection every repository performs while
	// its peers hold the lock for their own bounded transactions, so it waits
	// out ordinary contention instead of reporting it as a coordination error.
	coordinationObservationWait = 2 * time.Second
)

var errCoordinationDeferred = coordination.ErrCoordinationDeferred

// ErrCoordinationProtocolMismatch identifies valid peer coordination state
// whose protocol this client cannot safely join.
var ErrCoordinationProtocolMismatch = coordination.ErrCoordinationProtocolMismatch

// ErrCoordinationCleanupDeferred reports that ownership cleanup could not take
// the shared lock but left a reconcilable owner mark behind. The work itself
// succeeded, so callers surface this as a note rather than a failure.
var ErrCoordinationCleanupDeferred = coordination.ErrCoordinationCleanupDeferred

type coordinationProcessIdentity struct {
	device uint64
	inode  uint64
}

type coordinationProcessGate struct {
	identity   coordinationProcessIdentity
	available  chan struct{}
	references int
}

var coordinationProcessGates = struct { //nolint:gochecknoglobals // Process-local flock serialization is shared by every guard entry point.
	sync.Mutex

	byIdentity map[coordinationProcessIdentity]*coordinationProcessGate
	held       map[*os.File]*coordinationProcessGate
}{
	byIdentity: make(map[coordinationProcessIdentity]*coordinationProcessGate),
	held:       make(map[*os.File]*coordinationProcessGate),
}

// IsCoordinationDeferred reports whether another compatible owner should be
// retried. The guard returns it as the internal capacity-deferral status,
// which callers see as exit 124 naming hippo.limit.capacity-deferred.
func IsCoordinationDeferred(err error) bool {
	return errors.Is(err, errCoordinationDeferred)
}

// IsCoordinationProtocolMismatch reports whether valid peer state requires a
// client upgrade or epoch drain rather than a capacity retry.
func IsCoordinationProtocolMismatch(err error) bool {
	return errors.Is(err, ErrCoordinationProtocolMismatch)
}

func coordinationProtocolMismatch(reason string) error {
	return fmt.Errorf("%w: %s; drain or upgrade the incompatible client before retrying", ErrCoordinationProtocolMismatch, reason)
}

func coordinationMarkerPath(root string) string {
	return filepath.Join(root, "coordination-mode.json")
}

func openCoordinationLock(root string) (*os.File, error) {
	lock, err := os.OpenFile(filepath.Join(root, "coordination.lock"), os.O_CREATE|os.O_RDWR, system.OwnerReadWrite) //nolint:gosec // The path joins the configured coordination root with a fixed name or a validated token.
	return lock, errors.Join(err)
}

func filesystemIdentifier(value any) (uint64, error) {
	identifier, err := strconv.ParseUint(fmt.Sprint(value), 10, 64)
	return identifier, errors.Join(err)
}

func acquireCoordinationProcessGate(ctx context.Context, lock *os.File, wait time.Duration) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w", err)
	}
	identity, err := coordinationLockIdentity(lock)
	if err != nil {
		return err
	}
	gate := referenceCoordinationProcessGate(identity)
	// A free gate is taken before any wait begins. A select that offered it
	// beside an already-expired timer would choose between them at random, so
	// a nearly spent budget could refuse a gate nobody held.
	select {
	case <-gate.available:
		gate.holdFor(lock)

		return nil
	default:
	}
	if wait <= 0 {
		gate.releaseReference()

		return fmt.Errorf("%w: another admission is updating the shared root", errCoordinationDeferred)
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-gate.available:
		gate.holdFor(lock)

		return nil
	case <-ctx.Done():
		gate.releaseReference()

		return fmt.Errorf("%w", ctx.Err())
	case <-timer.C:
		gate.releaseReference()

		return fmt.Errorf("%w: another admission is updating the shared root", errCoordinationDeferred)
	}
}

// coordinationLockIdentity is the device and inode of the open coordination lock file.
func coordinationLockIdentity(lock *os.File) (coordinationProcessIdentity, error) {
	var info unix.Stat_t
	if err := unix.Fstat(int(lock.Fd()), &info); err != nil {
		return coordinationProcessIdentity{}, fmt.Errorf("%w", err)
	}
	// Fstat above reports kernel-assigned device and inode numbers, which are
	// non-negative on every supported platform. Their Sprint forms are digit
	// strings, which ParseUint accepts, so both errors below are discarded,
	// not exempted.
	device, _ := filesystemIdentifier(info.Dev) //nolint:errcheck // Fstat reports non-negative kernel numbers, whose digit strings ParseUint always accepts.
	inode, _ := filesystemIdentifier(info.Ino)  //nolint:errcheck // Fstat reports non-negative kernel numbers, whose digit strings ParseUint always accepts.

	return coordinationProcessIdentity{device: device, inode: inode}, nil
}

// referenceCoordinationProcessGate returns the process gate for identity, creating it free if no admission in
// this process holds a reference to it, and counts one more reference.
func referenceCoordinationProcessGate(identity coordinationProcessIdentity) *coordinationProcessGate {
	coordinationProcessGates.Lock()
	defer coordinationProcessGates.Unlock()
	gate := coordinationProcessGates.byIdentity[identity]
	if gate == nil {
		gate = &coordinationProcessGate{identity: identity, available: make(chan struct{}, 1)}
		gate.available <- struct{}{}
		coordinationProcessGates.byIdentity[identity] = gate
	}
	gate.references++

	return gate
}

// releaseReference drops one reference to the gate, and forgets the gate once nothing references it.
func (gate *coordinationProcessGate) releaseReference() {
	coordinationProcessGates.Lock()
	gate.references--
	if gate.references == 0 {
		delete(coordinationProcessGates.byIdentity, gate.identity)
	}
	coordinationProcessGates.Unlock()
}

// holdFor records that lock now holds the gate.
func (gate *coordinationProcessGate) holdFor(lock *os.File) {
	coordinationProcessGates.Lock()
	coordinationProcessGates.held[lock] = gate
	coordinationProcessGates.Unlock()
}

func releaseCoordinationProcessGate(lock *os.File) {
	coordinationProcessGates.Lock()
	gate := coordinationProcessGates.held[lock]
	delete(coordinationProcessGates.held, lock)
	if gate != nil {
		gate.references--
		gate.available <- struct{}{}
		if gate.references == 0 {
			delete(coordinationProcessGates.byIdentity, gate.identity)
		}
	}
	coordinationProcessGates.Unlock()
}

func releaseCoordinationLock(port system.System, lock *os.File) error {
	if lock == nil {
		return nil
	}
	unlockError := port.Files.Flock(lock, unix.LOCK_UN)
	closeError := lock.Close()
	releaseCoordinationProcessGate(lock)

	return errors.Join(unlockError, closeError)
}

func acquireCoordinationLock(
	port system.System, ctx context.Context, root string, wait time.Duration, //nolint:revive // The system port leads every adapter signature; the context follows it.
) (*os.File, error) {
	lock, err := openCoordinationLock(root)
	if err != nil {
		return nil, err
	}

	deadline := time.Now().Add(wait)
	if err = acquireCoordinationProcessGate(ctx, lock, wait); err != nil {
		_ = lock.Close() //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return nil, err
	}
	for {
		err = port.Files.Flock(lock, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return lock, nil
		}
		if !flockContended(err) {
			return nil, abandonCoordinationLock(lock, err)
		}
		if wait == 0 || !time.Now().Before(deadline) {
			return nil, abandonCoordinationLock(lock, fmt.Errorf("%w: another admission is updating the shared root", errCoordinationDeferred))
		}
		if err = pollCoordinationLock(ctx, deadline); err != nil {
			return nil, abandonCoordinationLock(lock, err)
		}
	}
}

// flockContended reports whether a non-blocking flock failed only because another holder has the lock.
func flockContended(err error) bool {
	return errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN)
}

// abandonCoordinationLock gives up a lock attempt: it releases the process gate, closes the lock file, and returns
// the failure.
func abandonCoordinationLock(lock *os.File, failure error) error {
	releaseCoordinationProcessGate(lock)
	_ = lock.Close() //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

	return failure
}

// pollCoordinationLock waits one poll interval, bounded by deadline, before the next lock attempt. It fails only
// when the caller cancels.
func pollCoordinationLock(ctx context.Context, deadline time.Time) error {
	remaining := time.Until(deadline)
	delay := min(coordinationPollInterval, remaining)
	timer := time.NewTimer(delay)
	select {
	case <-ctx.Done():
		if !timer.Stop() {
			<-timer.C
		}

		return fmt.Errorf("%w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

func lockCoordinationForRelease(port system.System, root string) (*os.File, error) {
	return lockCoordinationForReleaseContext(port, context.Background(), root)
}

func lockCoordinationForReleaseContext(
	port system.System, ctx context.Context, root string, //nolint:revive // The system port leads every adapter signature; the context follows it.
) (*os.File, error) {
	// Retirement must survive caller cancellation while retaining its context
	// values and the same finite coordination-lock allowance as legacy release.
	return acquireCoordinationLock(port, context.WithoutCancel(ctx), root, coordinationLifecycleWait)
}

func lockCoordinationForActivation(port system.System, root string) (*os.File, error) {
	return acquireCoordinationLock(port, context.Background(), root, coordinationActivationWait)
}

func readCoordinationMarker(root string) (coordinationMarker, bool, error) {
	data, err := os.ReadFile(coordinationMarkerPath(root))
	if errors.Is(err, os.ErrNotExist) {
		return coordinationMarker{}, false, nil
	}
	if err != nil {
		return coordinationMarker{}, false, fmt.Errorf("%w", err)
	}

	marker, err := decodeCoordinationMarker(data)
	if err != nil {
		return coordinationMarker{}, false, err
	}
	if err = validateCoordinationMarker(marker); err != nil {
		return coordinationMarker{}, false, err
	}

	return marker, true, nil
}

// decodeCoordinationMarker decodes exactly one marker object with no repeated, unknown, or trailing content.
func decodeCoordinationMarker(data []byte) (coordinationMarker, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	var marker coordinationMarker
	token, err := decoder.Token()
	if err != nil {
		return coordinationMarker{}, fmt.Errorf("decode coordination marker: %w", err)
	}
	delimiter, ok := token.(json.Delim)
	if !ok || delimiter != '{' {
		return coordinationMarker{}, errCoordinationMarkerMustBeA
	}

	seen := map[string]bool{}
	for decoder.More() {
		keyToken, keyError := decoder.Token()
		if keyError != nil {
			return coordinationMarker{}, fmt.Errorf("decode coordination marker field: %w", keyError)
		}
		// A non-string object key fails the Token call above (encoding/json
		// ErrNonStringName), so the assertion below cannot fail.
		key := keyToken.(string) //nolint:forcetypeassert,errcheck // Token guarantees a string key when it returns nil.

		if seen[key] {
			return coordinationMarker{}, fmt.Errorf("%w %q", errDuplicateCoordinationMarkerField, key)
		}
		seen[key] = true
		if err = decodeCoordinationMarkerField(decoder, key, &marker); err != nil {
			return coordinationMarker{}, err
		}
	}

	if _, err = decoder.Token(); err != nil {
		return coordinationMarker{}, fmt.Errorf("decode coordination marker end: %w", err)
	}
	if err = decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return coordinationMarker{}, errCoordinationMarkerMustContainOne
	}

	return marker, nil
}

// decodeCoordinationMarkerField decodes the value of one known marker field into marker.
func decodeCoordinationMarkerField(decoder *json.Decoder, key string, marker *coordinationMarker) error {
	var err error
	switch key {
	case "schemaVersion":
		err = decoder.Decode(&marker.SchemaVersion)
	case "mode":
		err = decoder.Decode(&marker.Mode)
	default:
		return fmt.Errorf("%w %q", errUnknownCoordinationMarkerField, key)
	}
	if err != nil {
		return fmt.Errorf("decode coordination marker field %q: %w", key, err)
	}

	return nil
}

// validateCoordinationMarker refuses a marker schema or mode this build does not speak. A named one is a protocol
// mismatch; a missing one is a malformed marker.
func validateCoordinationMarker(marker coordinationMarker) error {
	if marker.SchemaVersion != coordinationSchemaVersion {
		if marker.SchemaVersion > 0 {
			return coordinationProtocolMismatch(
				fmt.Sprintf("unsupported coordination marker schema %d", marker.SchemaVersion),
			)
		}

		return errCoordinationMarkerSchemaMustBe
	}
	if marker.Mode != coordinationModeExclusive && marker.Mode != coordinationModeReservation {
		if marker.Mode != "" {
			return coordinationProtocolMismatch(
				fmt.Sprintf("unsupported coordination mode %q", marker.Mode),
			)
		}

		return errCoordinationMarkerModeIsMissing
	}

	return nil
}

// ActiveCoordinationMode returns the validated runtime marker when one exists.
func ActiveCoordinationMode(root string) (string, bool, error) {
	marker, present, err := readCoordinationMarker(root)
	if err != nil || !present {
		return "", present, err
	}

	return marker.Mode, true, nil
}

// discardMarkerTemporary closes the marker temporary and removes it if it was not renamed into place. A cleanup
// failure becomes the result only when the write itself succeeded.
func discardMarkerTemporary(temporary *os.File, temporaryPath string, returnError error) error {
	if closeError := temporary.Close(); returnError == nil && closeError != nil {
		returnError = closeError
	}
	if removeError := os.Remove(temporaryPath); returnError == nil && removeError != nil && !errors.Is(removeError, os.ErrNotExist) {
		returnError = removeError
	}

	return returnError
}

func writeCoordinationMarker(root string, marker coordinationMarker) (returnError error) {
	temporary, err := os.CreateTemp(root, ".coordination-mode-*.tmp")
	if err != nil {
		return fmt.Errorf("%w", err)
	}
	temporaryPath := temporary.Name()
	defer func() { returnError = discardMarkerTemporary(temporary, temporaryPath, returnError) }()

	if err = temporary.Chmod(system.OwnerReadWrite); err != nil {
		return fmt.Errorf("%w", err)
	}
	// CoordinationMarkerRecord.Encode never fails (see its proof), so the error
	// below is discarded rather than exempted.
	data, _ := marker.Encode() //nolint:errcheck // Encode never fails: every field it marshals is an int, a string or an infallible text marshaler.
	if _, err = temporary.Write(data); err != nil {
		return fmt.Errorf("%w", err)
	}
	if err = temporary.Sync(); err != nil {
		return fmt.Errorf("%w", err)
	}

	if err = os.Rename(temporaryPath, coordinationMarkerPath(root)); err != nil {
		return fmt.Errorf("%w", err)
	}

	return nil
}

func ensureExclusiveCoordination(root string) error {
	marker, present, err := readCoordinationMarker(root)
	if err != nil {
		return err
	}
	if !present {
		return writeCoordinationMarker(root, NewExclusiveCoordinationMarker())
	}
	if marker.Mode == coordinationModeReservation {
		return coordinationProtocolMismatch("reservation mode is active")
	}

	return nil
}
