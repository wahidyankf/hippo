package runtime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/application"
	"github.com/wahidyankf/hippo/internal/domain/coordination"
	"github.com/wahidyankf/hippo/internal/identity"
	"github.com/wahidyankf/hippo/internal/policy"
)

// sessionTokenBytes is the random length of a session token, printed as 32 hexadecimal characters.
const sessionTokenBytes = 16

// Session identifies an owned or inherited guarded session.
type Session struct {
	Inherited    bool
	Path, Token  string
	RecordPath   string
	Requested    ReservationVector
	Allocation   ReservationVector
	WaitDuration time.Duration
	identityLock *os.File
	advisories   *application.DisplayAdvisories
}

// SerializesHeavyWork reports whether class competes for the single heavy-work lease.
// Long-lived services stay outside that lease so they never starve guarded gates.
func SerializesHeavyWork(class policy.TaskClass) bool {
	return class != policy.TaskService
}

// PortLease identifies ownership of one bounded service port.
type PortLease struct {
	Path, Owner, Token string
	Port               int
	identityLock       *os.File
}

func livePID(port system.System, pid int) bool {
	if pid <= 0 {
		return false
	}

	err := port.Processes.Kill(pid, 0)

	return err == nil || errors.Is(err, syscall.EPERM)
}

func readLeaseOwner(path string) (*leaseOwner, error) {
	data, err := os.ReadFile(filepath.Join(path, "owner.json")) //nolint:gosec // The path joins the configured coordination root with a fixed name or a validated token.
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}

	var owner leaseOwner
	if err = json.Unmarshal(data, &owner); err != nil {
		return nil, fmt.Errorf("%w", err)
	}

	return &owner, nil
}

// writeLeaseOwnerFile persists owner bytes. It is os.WriteFile in production;
// floor tests substitute a refusal to cover the caller's fault handling without
// changing the production wiring.
var writeLeaseOwnerFile = os.WriteFile //nolint:gochecknoglobals // One fault hook for the owner write, as the port doubles hook theirs.

func writeLeaseOwner(path string, owner leaseOwner) error {
	// CompatibilityOwnerRecord.Encode never fails (see its proof), so the error
	// below is discarded rather than exempted.
	data, _ := owner.Encode() //nolint:errcheck // Encode never fails: every field it marshals is an int, a string or an infallible text marshaler.

	return writeLeaseOwnerFile(filepath.Join(path, "owner.json"), data, system.OwnerReadWrite)
}

func token(port system.System) (string, error) {
	return tokenFromReader(port.Random)
}

func tokenFromReader(source system.TokenSource) (string, error) {
	bytes := make([]byte, sessionTokenBytes)
	if _, err := source.Read(bytes); err != nil {
		return "", err
	}

	return hex.EncodeToString(bytes), nil
}

var sessionTokenPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func sessionRecordPath(root, sessionToken string) (string, bool) {
	if !sessionTokenPattern.MatchString(sessionToken) {
		return "", false
	}
	return filepath.Join(root, "sessions", sessionToken+".json"), true
}

func readSessionRecord(root, sessionToken string) (*leaseOwner, error) {
	path, valid := sessionRecordPath(root, sessionToken)
	if !valid {
		return nil, errInvalidResourceSessionToken
	}

	data, err := os.ReadFile(path) //nolint:gosec // The path joins the configured coordination root with a fixed name or a validated token.
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}

	var owner leaseOwner
	if err = json.Unmarshal(data, &owner); err != nil {
		return nil, fmt.Errorf("%w", err)
	}

	return &owner, nil
}

func writeSessionRecord(root string, owner leaseOwner) (string, error) {
	path, valid := sessionRecordPath(root, owner.Token)
	if !valid {
		return "", errInvalidResourceSessionToken
	}

	if err := os.MkdirAll(filepath.Dir(path), system.OwnerAll); err != nil {
		return "", fmt.Errorf("%w", err)
	}

	// CompatibilityOwnerRecord.Encode never fails (see its proof), so the error
	// below is discarded rather than exempted.
	data, _ := owner.Encode() //nolint:errcheck // Encode never fails: every field it marshals is an int, a string or an infallible text marshaler.
	if err := os.WriteFile(path, data, system.OwnerReadWrite); err != nil {
		return "", fmt.Errorf("%w", err)
	}

	return path, nil
}

func validSessionRecord(owner *leaseOwner, recordToken string) bool {
	if owner == nil || owner.SchemaVersion != 1 || owner.PID <= 0 || owner.Token != recordToken {
		return false
	}

	_, known := owner.Class.TaskClass()

	return known
}

func compatibilityOwnerAlive(port system.System, root string, owner *leaseOwner) (bool, error) {
	if owner == nil {
		return false, errCompatibilityOwnerIsMissing
	}
	if (owner.IdentityDevice == 0) != (owner.IdentityInode == 0) {
		return false, errCompatibilityOwnerIdentityMetadataIs
	}
	if owner.IdentityDevice == 0 {
		return livePID(port, owner.PID), nil
	}

	return reservationIdentityAlive(port, root, owner.Token, owner.IdentityDevice, owner.IdentityInode)
}

func compatibilityStateError(reason string) error {
	return fmt.Errorf("%w: %s; inspect the private HIPPO state", errSharedCoordinationStateIsUnverifiable, reason)
}

// pruneSessionRecords removes only structurally valid records whose owning process is gone.
// Unreadable or malformed records remain fail-closed evidence until an operator resolves them.
func pruneSessionRecords(port system.System, root string) error {
	directory := filepath.Join(root, "sessions")
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return compatibilityStateError("exclusive compatibility session inventory cannot be enumerated")
	}

	for _, entry := range entries {
		recordToken := strings.TrimSuffix(entry.Name(), ".json")
		owner, readError := readSessionRecord(root, recordToken)
		if readError != nil || !validSessionRecord(owner, recordToken) {
			continue
		}
		alive, aliveError := compatibilityOwnerAlive(port, root, owner)
		if aliveError != nil {
			return compatibilityStateError("exclusive compatibility session identity is unverifiable")
		}
		if !alive {
			if err = removeStaleSession(root, filepath.Join(directory, entry.Name()), owner); err != nil {
				return err
			}
		}
	}

	return nil
}

// removeStaleSession removes a dead owner's heavy ownership, then its session record, then its identity, in that
// order.
func removeStaleSession(root, recordPath string, owner *leaseOwner) error {
	heavyPath := filepath.Join(root, "heavy.lock")
	heavyOwner, heavyError := readLeaseOwner(heavyPath)
	if heavyError == nil && heavyOwner.Token == owner.Token {
		if err := os.RemoveAll(heavyPath); err != nil {
			return compatibilityStateError("stale compatibility heavy ownership cannot be removed")
		}
	} else if heavyError != nil && !errors.Is(heavyError, os.ErrNotExist) {
		return compatibilityStateError("exclusive compatibility heavy ownership is unverifiable")
	}
	if err := os.Remove(recordPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return compatibilityStateError("a stale compatibility session record cannot be removed")
	}
	if err := removeReservationIdentity(root, owner.Token); err != nil {
		return compatibilityStateError("a stale compatibility session identity cannot be removed")
	}

	return nil
}

func hasLiveSessionRecords(port system.System, root string) (bool, error) {
	entries, err := os.ReadDir(filepath.Join(root, "sessions"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, compatibilityStateError("exclusive compatibility session inventory cannot be enumerated")
	}

	for _, entry := range entries {
		recordToken := strings.TrimSuffix(entry.Name(), ".json")
		owner, readError := readSessionRecord(root, recordToken)
		if readError != nil {
			return false, compatibilityStateError("exclusive compatibility session record cannot be decoded")
		}
		if owner.SchemaVersion != 1 {
			return false, coordinationProtocolMismatch(
				fmt.Sprintf("unsupported compatibility session schema %d", owner.SchemaVersion),
			)
		}
		if !validSessionRecord(owner, recordToken) {
			return false, compatibilityStateError("exclusive compatibility session record is invalid")
		}
		alive, aliveError := compatibilityOwnerAlive(port, root, owner)
		if aliveError != nil {
			return false, compatibilityStateError("exclusive compatibility session identity is unverifiable")
		}
		if alive {
			return true, nil
		}
	}

	return false, nil
}

func removeExclusiveMarkerIfIdle(port system.System, root string) error {
	if err := pruneSessionRecords(port, root); err != nil {
		return err
	}
	liveSessions, err := hasLiveSessionRecords(port, root)
	if err != nil {
		return err
	}
	if liveSessions {
		return nil
	}

	marker, present, err := readCoordinationMarker(root)
	if err != nil || !present || marker.Mode != coordinationModeExclusive {
		return err
	}

	if err = os.Remove(coordinationMarkerPath(root)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w", err)
	}

	return nil
}

// InheritedSession reports whether candidate belongs to a live guarded owner.
func InheritedSession(root, candidate string) bool {
	return inheritedSession(system.Production, root, candidate)
}

func inheritedSession(port system.System, root, candidate string) bool {
	if candidate == "" {
		return false
	}

	return liveInheritedRecord(port, root, candidate) || liveInheritedHeavy(port, root, candidate)
}

// liveInheritedRecord reports whether candidate names a schema 1 session record whose owner is alive.
func liveInheritedRecord(port system.System, root, candidate string) bool {
	owner, err := readSessionRecord(root, candidate)
	if err != nil || owner.SchemaVersion != 1 || owner.Token != candidate {
		return false
	}
	alive, aliveError := compatibilityOwnerAlive(port, root, owner)

	return aliveError == nil && alive
}

// liveInheritedHeavy reports whether candidate owns the schema 1 heavy lock and its owner is alive.
func liveInheritedHeavy(port system.System, root, candidate string) bool {
	owner, err := readLeaseOwner(filepath.Join(root, "heavy.lock"))

	if err != nil || owner.SchemaVersion != 1 || owner.Token != candidate {
		return false
	}
	alive, aliveError := compatibilityOwnerAlive(port, root, owner)

	return aliveError == nil && alive
}

// DescribeHeavyLease explains who holds the heavy-work lease, for actionable deferrals.
func DescribeHeavyLease(root string) string {
	owner, err := readLeaseOwner(filepath.Join(root, "heavy.lock"))
	alive := false
	if err == nil && owner.SchemaVersion == 1 {
		alive, err = compatibilityOwnerAlive(system.Production, root, owner)
	}
	if errors.Is(err, os.ErrNotExist) {
		return "the heavy-work lease reports no live owner"
	}
	//nolint:nilaway // readLeaseOwner returns a nil owner only with an error, which this condition tests first; NilAway loses that once err is reassigned above.
	if err != nil || owner.SchemaVersion != 1 {
		return "the heavy-work lease owner cannot be verified; inspect the shared HIPPO state before retrying"
	}
	if !alive {
		return "the heavy-work lease reports no live owner"
	}

	class := owner.Class.String()
	if class == "" {
		class = "unknown"
	}

	return fmt.Sprintf("the heavy-work lease is held by pid %d (class %s)", owner.PID, class)
}

func heavyLeaseHeld(port system.System, lockPath string) (bool, error) {
	owner, err := readLeaseOwner(lockPath)
	if err != nil {
		return false, compatibilityStateError("exclusive compatibility heavy owner cannot be decoded")
	}
	if owner.SchemaVersion != 1 {
		if owner.SchemaVersion > 0 {
			return false, coordinationProtocolMismatch(
				fmt.Sprintf("unsupported compatibility heavy-owner schema %d", owner.SchemaVersion),
			)
		}

		return false, compatibilityStateError("exclusive compatibility heavy owner schema is missing")
	}
	root := filepath.Dir(lockPath)
	alive, aliveError := compatibilityOwnerAlive(port, root, owner)
	if aliveError != nil {
		return false, compatibilityStateError("exclusive compatibility heavy owner identity is unverifiable")
	}

	return alive, nil
}

func acquireHeavySessionLocked(
	port system.System, root string, class policy.TaskClass, label identity.DisplayLabel,
	advisories *application.DisplayAdvisories,
) (*Session, bool, error) {
	lockPath := filepath.Join(root, "heavy.lock")

	for range 2 {
		if err := os.Mkdir(lockPath, system.OwnerAll); err == nil {
			session, registerError := registerSession(port, root, lockPath, class, label, advisories)
			if registerError != nil {
				_ = os.RemoveAll(lockPath)                  //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
				_ = removeExclusiveMarkerIfIdle(port, root) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
			}

			return session, false, registerError
		} else if !errors.Is(err, os.ErrExist) {
			_ = removeExclusiveMarkerIfIdle(port, root) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

			return nil, false, fmt.Errorf("%w", err)
		}

		held, heldError := heavyLeaseHeld(port, lockPath)
		if heldError != nil {
			return nil, false, heldError
		}
		if held {
			return nil, true, nil
		}
		if err := os.RemoveAll(lockPath); err != nil {
			return nil, false, fmt.Errorf("%w", err)
		}
	}

	return nil, true, nil
}

func acquireSessionLocked(root, inheritedToken string, class policy.TaskClass, label identity.DisplayLabel, state *admissionState) (*Session, bool, error) {
	if err := pruneSessionRecords(state.system, root); err != nil {
		return nil, false, err
	}
	// Validate any pre-marker heavy state before advertising exclusive mode.
	// Corrupt or future state must fail without making this client look like an
	// owner of a protocol it never successfully joined.
	heavyPath := filepath.Join(root, "heavy.lock")
	if _, err := os.Stat(heavyPath); err == nil {
		if _, heldError := heavyLeaseHeld(state.system, heavyPath); heldError != nil {
			return nil, false, heldError
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("%w", err)
	}
	if err := ensureExclusiveCoordination(root); err != nil {
		return nil, false, err
	}

	if inheritedSession(state.system, root, inheritedToken) {
		var session *Session
		err := application.RegisterDisplay(
			application.DisplayRegistration{RunID: inheritedToken, Label: label, Kind: application.DisplayExclusiveRegistration, Ownership: application.DisplayOwnershipInherited},
			displayRegistrationEffects(root, func() error { session = &Session{Inherited: true, Token: inheritedToken}; return nil }), state.displayAdvisories(),
		)
		return session, false, err
	}

	if SerializesHeavyWork(class) {
		return acquireHeavySessionLocked(state.system, root, class, label, state.displayAdvisories())
	}

	session, err := registerSession(state.system, root, "", class, label, state.displayAdvisories())
	if err != nil {
		_ = removeExclusiveMarkerIfIdle(state.system, root) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
	}

	return session, false, err
}

// registerSession mints one session, recording it on the heavy lease when lockPath is set.
func registerSession(
	port system.System, root, lockPath string, class policy.TaskClass, label identity.DisplayLabel,
	advisories *application.DisplayAdvisories,
) (*Session, error) {
	value, tokenError := token(port)
	if tokenError != nil {
		return nil, tokenError
	}

	identity, identityError := openReservationIdentity(port, root, value)
	if identityError != nil {
		return nil, identityError
	}
	// reservationIdentityMetadata fails only on a missing identity, an invalid
	// descriptor, or a non-digit device number. The identity above was just
	// opened successfully and Fstat reports kernel-assigned non-negative
	// numbers, so none of those is possible here; the error is discarded, not
	// exempted.
	identityDevice, identityInode, _ := reservationIdentityMetadata(identity) //nolint:errcheck // The identity was just opened and Fstat reports non-negative numbers, so this cannot fail.
	owner := NewExclusiveSessionRecord(os.Getpid(), value, class, identityDevice, identityInode)
	var recordPath string
	registrationError := application.RegisterDisplay(
		application.DisplayRegistration{RunID: value, Label: label, Kind: application.DisplayExclusiveRegistration, Ownership: application.DisplayOwnershipOwned},
		displayRegistrationEffects(root, func() error {
			if lockPath != "" {
				if err := writeLeaseOwner(lockPath, owner); err != nil {
					return err
				}
			}
			var err error
			recordPath, err = writeSessionRecord(root, owner)
			return err
		}), advisories,
	)
	if registrationError != nil {
		_ = identity.Close()                       //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
		_ = removeReservationIdentity(root, value) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return nil, registrationError
	}

	return &Session{
		Path:         lockPath,
		Token:        value,
		RecordPath:   recordPath,
		identityLock: identity,
		advisories:   advisories,
	}, nil
}

// ReleaseSession removes only the session record and heavy-work lease owned by session.
func ReleaseSession(root string, session *Session) error {
	return ReleaseSessionContext(context.Background(), root, session)
}

// ReleaseSessionContext retires the owned session using the caller's context
// values and the existing bounded cleanup wait, even after caller cancellation.
func ReleaseSessionContext(ctx context.Context, root string, session *Session) (returnError error) {
	if session == nil {
		return nil
	}
	if session.Inherited {
		return application.RetireDisplay(application.DisplayRetirement{RunID: session.Token, Ownership: application.DisplayOwnershipInherited}, application.DisplayRetirementEffects{}, session.advisories)
	}

	coordinationLock, err := lockCoordinationForReleaseContext(system.Production, ctx, root)
	if err != nil {
		return err
	}
	defer func() {
		returnError = errors.Join(returnError, releaseCoordinationLock(system.Production, coordinationLock))
	}()
	return application.RetireDisplay(
		application.DisplayRetirement{RunID: session.Token, Ownership: application.DisplayOwnershipOwned},
		displayRetirementEffects(root, func() (application.DisplayRetirementResult, error) {
			authenticated := session.identityLock != nil
			err := releaseSessionOwnershipLocked(system.Production, root, session)
			return application.DisplayRetirementResult{Confirmed: authenticated && err == nil}, err
		}), session.advisories,
	)
}

func releaseSessionOwnershipLocked(port system.System, root string, session *Session) error {
	if err := removeOwnSessionRecord(root, session); err != nil {
		return err
	}

	if session.Path == "" {
		return errors.Join(releaseReservationIdentity(root, session), removeExclusiveMarkerIfIdle(port, root))
	}

	if err := removeOwnHeavyLock(root, session); err != nil {
		return err
	}

	return errors.Join(releaseReservationIdentity(root, session), removeExclusiveMarkerIfIdle(port, root))
}

// removeOwnSessionRecord removes the session's own record, refusing a record path that is not the session's.
func removeOwnSessionRecord(root string, session *Session) error {
	if session.RecordPath == "" {
		return nil
	}
	expectedRecord, valid := sessionRecordPath(root, session.Token)
	if !valid || session.RecordPath != expectedRecord {
		return errRefusingToReleaseAnInvalid
	}
	if err := os.Remove(session.RecordPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("%w", err)
	}

	return nil
}

// removeOwnHeavyLock removes the heavy lock, refusing a path that is not the heavy lock or a lock this process
// and session do not own.
func removeOwnHeavyLock(root string, session *Session) error {
	expected := filepath.Join(root, "heavy.lock")
	if session.Path != expected {
		return errRefusingToReleaseAnInvalid
	}

	owner, err := readLeaseOwner(expected)
	if err != nil {
		return err
	}
	if owner.PID != os.Getpid() || owner.Token != session.Token {
		return errRefusingToReleaseAResource
	}

	if err = os.RemoveAll(expected); err != nil {
		return fmt.Errorf("%w", err)
	}

	return nil
}

func openPortLeaseIdentity(port system.System, path string) (*os.File, error) {
	identityPath := filepath.Join(path, "identity.lock")
	identity, err := os.OpenFile(identityPath, os.O_CREATE|os.O_RDWR, system.OwnerReadWrite) //nolint:gosec // The path joins the configured coordination root with a fixed name or a validated token.
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	if err = port.Files.Flock(identity, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = identity.Close() //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return nil, err
	}

	return identity, nil
}

// identityMatchesOwner reports whether the open identity file is the one the owner record names by device and
// inode.
func identityMatchesOwner(identity *os.File, owner *leaseOwner) bool {
	var identityInfo unix.Stat_t
	// Fstat fails only on an invalid descriptor or address. The descriptor was
	// just opened successfully and the buffer is kernel-provided, so
	// neither failure is possible here; the error is discarded, not exempted.
	_ = unix.Fstat(int(identity.Fd()), &identityInfo) //nolint:errcheck // Fstat on a descriptor just opened, with a kernel-provided buffer, cannot fail.
	device, deviceError := filesystemIdentifier(identityInfo.Dev)
	inode, inodeError := filesystemIdentifier(identityInfo.Ino)

	return deviceError == nil && inodeError == nil && owner.IdentityDevice != 0 && owner.IdentityInode != 0 &&
		owner.IdentityDevice == device && owner.IdentityInode == inode
}

func portLeaseIdentityLive(port system.System, path string, owner *leaseOwner) (bool, error) {
	if owner.Token == "" {
		return livePID(port, owner.PID), nil
	}
	if !sessionTokenPattern.MatchString(owner.Token) {
		return true, errPortLeaseIdentityIsUnverifiable
	}
	identity, err := os.OpenFile(filepath.Join(path, "identity.lock"), os.O_RDWR, system.OwnerReadWrite) //nolint:gosec // The path joins the configured coordination root with a fixed name or a validated token.
	if errors.Is(err, os.ErrNotExist) {
		return true, errPortLeaseIdentityIsUnverifiable
	}
	if err != nil {
		return true, errPortLeaseIdentityIsUnverifiable
	}
	defer func() { _ = identity.Close() }() //nolint:errcheck // The file only carries a lock; closing or unlocking it loses no data, and the lock ends with the descriptor.
	if !identityMatchesOwner(identity, owner) {
		return true, errPortLeaseIdentityIsUnverifiable
	}
	if err = port.Files.Flock(identity, unix.LOCK_EX|unix.LOCK_NB); errors.Is(err, unix.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return true, errPortLeaseIdentityIsUnverifiable
	}
	unlockError := port.Files.Flock(identity, unix.LOCK_UN)

	return false, unlockError
}

// ValidatePortLeaseRequest checks a port lease request before anything is
// acquired, so a caller can refuse a request it could never satisfy.
func ValidatePortLeaseRequest(port int, ownerName string, minimum, maximum int) error {
	return coordination.ValidatePortLeaseRequest(port, ownerName, minimum, maximum)
}

// attemptPortLease performs one create-or-reconcile identity transaction.
func attemptPortLease(
	port system.System, root string, leasePort int, ownerName string,
) (*PortLease, bool, error) {
	path := filepath.Join(root, fmt.Sprintf("%d.lock", leasePort))
	err := os.Mkdir(path, system.OwnerAll)
	if err == nil {
		return createPortLease(port, path, leasePort, ownerName)
	}
	if !errors.Is(err, os.ErrExist) {
		return nil, false, fmt.Errorf("%w", err)
	}

	return reconcilePortLease(port, path, leasePort)
}

// createPortLease takes a port lease whose directory this call just created: it locks a new identity and writes
// the owner record, removing the directory again on any failure.
func createPortLease(port system.System, path string, leasePort int, ownerName string) (*PortLease, bool, error) {
	value, tokenError := token(port)
	if tokenError != nil {
		_ = os.RemoveAll(path) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return nil, false, tokenError
	}
	identity, identityError := openPortLeaseIdentity(port, path)
	if identityError != nil {
		_ = os.RemoveAll(path) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return nil, false, identityError
	}
	var identityInfo unix.Stat_t
	// Fstat fails only on an invalid descriptor or address. The descriptor
	// was just opened successfully above and the buffer is
	// kernel-provided, so neither failure is possible here; the error is
	// discarded, not exempted.
	_ = unix.Fstat(int(identity.Fd()), &identityInfo) //nolint:errcheck // Fstat on a descriptor just opened, with a kernel-provided buffer, cannot fail.
	// Fstat above reports kernel-assigned device and inode numbers, which are
	// non-negative on every supported platform. Their Sprint forms are digit
	// strings, which ParseUint accepts, so both errors below are discarded,
	// not exempted.
	device, _ := filesystemIdentifier(identityInfo.Dev) //nolint:errcheck // Fstat reports non-negative kernel numbers, whose digit strings ParseUint always accepts.
	inode, _ := filesystemIdentifier(identityInfo.Ino)  //nolint:errcheck // Fstat reports non-negative kernel numbers, whose digit strings ParseUint always accepts.
	owner := leaseOwner{
		SchemaVersion:  1,
		PID:            os.Getpid(),
		Token:          value,
		Port:           leasePort,
		Owner:          ownerName,
		IdentityDevice: device,
		IdentityInode:  inode,
	}
	if writeError := writeLeaseOwner(path, owner); writeError != nil {
		_ = port.Files.Flock(identity, unix.LOCK_UN) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
		_ = identity.Close()                         //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
		_ = os.RemoveAll(path)                       //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
		return nil, false, writeError
	}

	return &PortLease{
		Path: path, Port: leasePort, Owner: ownerName, Token: value, identityLock: identity,
	}, false, nil
}

// reconcilePortLease inspects a port lease that already exists: a live owner defers this run, and a dead one's
// lease is removed so the caller may retry.
func reconcilePortLease(port system.System, path string, leasePort int) (*PortLease, bool, error) {
	marker, markerError := readLeaseOwner(path)
	if markerError != nil || marker.SchemaVersion != 1 || marker.Port != leasePort {
		return nil, false, fmt.Errorf("port %d %w", leasePort, errIsAlreadyLeased)
	}
	live, identityError := portLeaseIdentityLive(port, path, marker)
	if identityError != nil {
		return nil, false, fmt.Errorf("port %d %w", leasePort, errIsAlreadyLeased)
	}
	if live {
		// A live peer owning this port is retryable lease pressure, which the
		// public contract reports as exit 124 naming
		// hippo.limit.capacity-deferred, not a failure the caller has no
		// basis to retry.
		return nil, false, fmt.Errorf("%w: port %d is already leased", errCoordinationDeferred, leasePort)
	}
	if err := os.RemoveAll(path); err != nil {
		return nil, false, fmt.Errorf("%w", err)
	}
	return nil, true, nil
}

// ReleasePortLease removes only the port marker owned by lease.
func ReleasePortLease(root string, lease *PortLease) error {
	if lease == nil {
		return nil
	}

	expected := filepath.Join(root, fmt.Sprintf("%d.lock", lease.Port))
	if lease.Path != expected {
		return errRefusingToReleaseAnInvalid2
	}

	owner, err := readLeaseOwner(expected)
	if err != nil {
		return err
	}
	if owner.PID != os.Getpid() || owner.Port != lease.Port || owner.Owner != lease.Owner || owner.Token != lease.Token {
		return errRefusingToReleaseAPort
	}
	var releaseError error
	if lease.identityLock != nil {
		releaseError = lease.identityLock.Close()
		lease.identityLock = nil
	}

	return errors.Join(releaseError, os.RemoveAll(expected))
}

func abandonPortLeaseIdentity(lease *PortLease) error {
	if lease == nil || lease.identityLock == nil {
		return nil
	}
	err := lease.identityLock.Close()
	lease.identityLock = nil

	return errors.Join(err)
}
