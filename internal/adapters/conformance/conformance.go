// Package conformance runs manifest-driven checks without consumer-specific defaults.
package conformance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/application"
	"github.com/wahidyankf/hippo/internal/status"
)

// manifestConsumerCount is the number of consumers a conformance manifest names.
const manifestConsumerCount = 4

const (
	manifestSchemaVersion = 1
	commandStopGrace      = 100 * time.Millisecond
	// After SIGKILL the only remaining delay is the operating system retiring
	// and reaping the group, including descendants it reparents first. That
	// latency belongs to the host, not to the grace a cooperating child is
	// given, so it gets its own window.
	commandReapGrace    = 2 * time.Second
	commandGroupPoll    = 5 * time.Millisecond
	commandCancelled    = "cancelled"
	commandReapTimedOut = "force-stop reap timed out"
	// capacityDeferralDiagnostic is the closed reason a capacity deferral
	// names on stderr. The reason, not a progress sentence, is the contract a
	// consumer matches. It alone does not prove nothing started: the
	// never-started receipt cleanCapacitySkip also requires does that.
	capacityDeferralDiagnostic = "hippo: [" + string(status.CodeLimitCapacityDeferred) + "]"
	maximumReceiptBytes        = 64 * 1024
)

// Command describes an argv-safe command.
type Command = application.ConformanceCommand

// Consumer contains one validated checkout and its commands.
type Consumer = application.ConformanceConsumer

// Check describes a coordination command.
type Check = application.ConformanceCheck

// Manifest contains the runtime-supplied four-consumer input.
type Manifest = application.ConformanceManifest

type checkoutState struct {
	head  string
	dirty string
}

type checkoutIdentity struct {
	info os.FileInfo
}

type binaryIdentity struct {
	path           string
	executablePath string
	checksum       string
	info           os.FileInfo
	executableInfo os.FileInfo
	temporaryRoot  string
	content        []byte
}

type commandBinaryIdentity struct {
	executablePath string
	checksum       string
	info           os.FileInfo
	temporaryRoot  string
}

type commandError struct {
	category string
	exitCode int
	cause    error
}

type commandRuntime struct {
	start  func(*exec.Cmd) error
	wait   func(*exec.Cmd) error
	signal func(*os.Process, syscall.Signal) error
	alive  func(*os.Process) (bool, error)
}

func defaultCommandRuntime(port system.System) commandRuntime {
	return commandRuntime{
		start: port.Runner.Start,
		wait:  port.Runner.Wait,
		signal: func(process *os.Process, signal syscall.Signal) error {
			return signalProcessGroup(port, process, signal)
		},
		alive: func(process *os.Process) (bool, error) { return processGroupAlive(port, process) },
	}
}

func (failure *commandError) Error() string {
	if failure.exitCode >= 0 {
		return fmt.Sprintf("command %s with exit %d", failure.category, failure.exitCode)
	}

	return "command " + failure.category
}

func (failure *commandError) Unwrap() error {
	return failure.cause
}

// consumeManifestObject consumes the members of an object whose opening brace was read, refusing a duplicate key.
func consumeManifestObject(decoder *json.Decoder) error {
	seen := map[string]bool{}
	for decoder.More() {
		keyToken, keyError := decoder.Token()
		if keyError != nil {
			return fmt.Errorf("%w", keyError)
		}
		// Token returns a string for every object key; any other token is the keyError above.
		key := keyToken.(string) //nolint:forcetypeassert,errcheck // Token returns a string for every object key.
		if seen[key] {
			return fmt.Errorf("%w %q", errDuplicateConformanceManifestField, key)
		}
		seen[key] = true
		if valueError := consumeManifestJSON(decoder); valueError != nil {
			return valueError
		}
	}

	return nil
}

func consumeManifestJSON(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("%w", err)
	}
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return nil
	}
	switch delimiter {
	case '{':
		if objectError := consumeManifestObject(decoder); objectError != nil {
			return objectError
		}
	case '[':
		for decoder.More() {
			if itemError := consumeManifestJSON(decoder); itemError != nil {
				return itemError
			}
		}
	}
	_, err = decoder.Token()
	return errors.Join(err)
}

func decodeManifest(data []byte) (Manifest, error) {
	duplicateDecoder := json.NewDecoder(bytes.NewReader(data))
	if err := consumeManifestJSON(duplicateDecoder); err != nil {
		return Manifest{}, err
	}
	if _, err := duplicateDecoder.Token(); !errors.Is(err, io.EOF) {
		return Manifest{}, errConformanceManifestMustContainOne
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("%w", err)
	}

	return manifest, nil
}

func validateCommand(command Command) error {
	if len(command.Arguments) == 0 || command.Arguments[0] == "" {
		return errConformanceCommandMustContainAn
	}

	return nil
}

func validateRawManifest(manifest Manifest) error {
	if manifest.HIPPOBinary == "" || manifest.HIPPOSHA256 == "" || manifest.SharedRoot == "" {
		return errHippobinaryHipposha256AndSharedrootAre
	}
	for _, consumer := range manifest.Consumers {
		if consumer.Name == "" || consumer.Path == "" {
			return errConsumerNamesAndPathsAre
		}
	}

	return nil
}

// absolutePath makes a clean path absolute against the host's working directory, as filepath.Abs does.
func absolutePath(port system.System, path string) (string, error) {
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	working, err := port.Environment.Getwd()
	if err != nil {
		return "", err
	}

	return filepath.Join(working, path), nil
}

// nearestExistingAncestor walks up from absolute to the nearest path that exists. It returns that path and the
// missing components below it, nearest to absolute first; missing is the error when no ancestor exists.
func nearestExistingAncestor(port system.System, absolute string, missing error) (string, []string, error) {
	ancestor, suffix := absolute, []string{}
	for {
		_, statError := port.Files.Lstat(ancestor)
		if statError == nil {
			return ancestor, suffix, nil
		}
		if !errors.Is(statError, fs.ErrNotExist) {
			return "", nil, statError
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return "", nil, missing
		}
		suffix = append(suffix, filepath.Base(ancestor))
		ancestor = parent
	}
}

func canonicalPath(port system.System, base, value string, mustExist bool) (string, error) {
	path := value
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	absolute, err := absolutePath(port, filepath.Clean(path))
	if err != nil {
		return "", err
	}
	canonical, err := port.Files.EvalSymlinks(absolute)
	if err == nil {
		return filepath.Clean(canonical), nil
	}
	if mustExist || !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	ancestor, suffix, err := nearestExistingAncestor(port, absolute, err)
	if err != nil {
		return "", err
	}
	ancestor, err = port.Files.EvalSymlinks(ancestor)
	if err != nil {
		return "", err
	}
	for _, component := range slices.Backward(suffix) {
		ancestor = filepath.Join(ancestor, component)
	}

	return filepath.Clean(ancestor), nil
}

func pathsOverlap(first, second string) bool {
	relative, err := filepath.Rel(first, second)
	if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return true
	}
	relative, err = filepath.Rel(second, first)

	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func canonicalizeManifest(port system.System, manifest Manifest, base string) (Manifest, error) {
	var err error
	manifest.HIPPOBinary, err = canonicalPath(port, base, manifest.HIPPOBinary, true)
	if err != nil {
		return Manifest{}, errHippoBinaryIdentityIsUnavailable
	}
	manifest.SharedRoot, err = canonicalPath(port, base, manifest.SharedRoot, false)
	if err != nil {
		return Manifest{}, errSharedRootIdentityIsUnavailable
	}
	for index := range manifest.Consumers {
		manifest.Consumers[index].Path, err = canonicalPath(port, base, manifest.Consumers[index].Path, true)
		if err != nil {
			return Manifest{}, fmt.Errorf("consumer %q %w", manifest.Consumers[index].Name, errCheckoutIsUnavailable)
		}
	}

	return manifest, nil
}

// validateConsumer refuses a consumer with a missing or repeated name or path, a checkout that overlaps the
// shared root or is unavailable, no gate, or an invalid command. It records the consumer's name and path.
func validateConsumer(port system.System, sharedRoot string, consumer Consumer, names, paths map[string]bool) error {
	if consumer.Name == "" || consumer.Path == "" || names[consumer.Name] {
		return errConsumerNamesAndPathsMust
	}
	if paths[consumer.Path] {
		return errConsumerNamesAndPathsMust
	}
	if pathsOverlap(sharedRoot, consumer.Path) {
		return errSharedRootAndConsumerCheckout
	}
	names[consumer.Name], paths[consumer.Path] = true, true
	info, err := port.Files.Stat(consumer.Path)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("consumer %q %w", consumer.Name, errCheckoutIsUnavailable)
	}
	if len(consumer.Gates) == 0 {
		return fmt.Errorf("consumer %q %w", consumer.Name, errRequiresAtLeastOneGate)
	}

	return validateConsumerCommands(consumer)
}

// validateConsumerCommands refuses a consumer whose bootstrap or gate commands include an invalid one.
func validateConsumerCommands(consumer Consumer) error {
	for _, command := range slices.Concat(consumer.Bootstrap, consumer.Gates) {
		if err := validateCommand(command); err != nil {
			return fmt.Errorf("consumer %q: %w", consumer.Name, err)
		}
	}

	return nil
}

func validateManifest(port system.System, manifest Manifest) error {
	if manifest.SchemaVersion != manifestSchemaVersion {
		return fmt.Errorf("%w %d", errUnsupportedConformanceManifestSchema, manifest.SchemaVersion)
	}
	if len(manifest.Consumers) != manifestConsumerCount {
		return errConformanceManifestRequiresExactlyFour
	}
	if manifest.HIPPOBinary == "" || manifest.HIPPOSHA256 == "" || manifest.SharedRoot == "" {
		return errHippobinaryHipposha256AndSharedrootAre
	}
	names, paths := map[string]bool{}, map[string]bool{}
	for _, consumer := range manifest.Consumers {
		if err := validateConsumer(port, manifest.SharedRoot, consumer, names, paths); err != nil {
			return err
		}
	}
	return validateCoordinationChecks(manifest, names)
}

// validateCoordinationChecks refuses a coordination check that names an unknown consumer or an invalid command.
func validateCoordinationChecks(manifest Manifest, names map[string]bool) error {
	for _, check := range manifest.CoordinationChecks {
		if !names[check.Consumer] {
			return fmt.Errorf("%w %q", errCoordinationCheckNamesUnknownConsumer, check.Consumer)
		}
		if err := validateCommand(check.Command); err != nil {
			return err
		}
	}

	return nil
}

func captureCheckoutIdentities(port system.System, consumers []Consumer) (map[string]checkoutIdentity, error) {
	identities := make(map[string]checkoutIdentity, len(consumers))
	for _, consumer := range consumers {
		info, err := port.Files.Stat(consumer.Path)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("consumer %q %w", consumer.Name, errCheckoutIdentityIsUnavailable)
		}
		identities[consumer.Name] = checkoutIdentity{info: info}
	}

	return identities, nil
}

func verifyCheckoutIdentity(port system.System, consumer Consumer, identity checkoutIdentity) error {
	info, err := port.Files.Stat(consumer.Path)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("consumer %q %w", consumer.Name, errCheckoutIdentityIsUnavailable)
	}
	if !port.Files.SameFile(identity.info, info) {
		return fmt.Errorf("consumer %q %w", consumer.Name, errCheckoutIdentityChanged)
	}

	return nil
}

func captureSharedRootIdentity(port system.System, path string) (checkoutIdentity, error) {
	info, err := port.Files.Stat(path)
	if err != nil || !info.IsDir() {
		return checkoutIdentity{}, errConformanceSharedRootIdentityIs
	}

	return checkoutIdentity{info: info}, nil
}

func verifySharedRootIdentity(port system.System, path string, identity checkoutIdentity) error {
	info, err := port.Files.Stat(path)
	if err != nil || !info.IsDir() {
		return errConformanceSharedRootIdentityIs
	}
	if !port.Files.SameFile(identity.info, info) {
		return errConformanceSharedRootIdentityChanged
	}

	return nil
}

// openBinaryObject reads a regular executable file. The type is checked before the read, so a directory or a
// special file is never read.
func openBinaryObject(port system.System, path string) ([]byte, os.FileInfo, error) {
	cleaned := filepath.Clean(path)
	info, err := port.Files.Stat(cleaned)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return nil, nil, errBinaryObjectMustBeA
	}
	content, err := port.Files.ReadFile(cleaned)
	if err != nil {
		return nil, nil, err
	}

	return content, info, nil
}

func checksumContent(content []byte) string {
	digest := sha256.Sum256(content)

	return hex.EncodeToString(digest[:])
}

func captureBinaryIdentity(port system.System, manifest Manifest) (binaryIdentity, error) {
	decoded, err := hex.DecodeString(manifest.HIPPOSHA256)
	if err != nil || len(decoded) != sha256.Size || strings.ToLower(manifest.HIPPOSHA256) != manifest.HIPPOSHA256 {
		return binaryIdentity{}, errHippoBinaryChecksumMustBe
	}
	content, info, err := openBinaryObject(port, manifest.HIPPOBinary)
	if err != nil {
		return binaryIdentity{}, errHippoBinaryIdentityIsUnavailable
	}
	checksum := checksumContent(content)
	if checksum != manifest.HIPPOSHA256 {
		return binaryIdentity{}, errHippoBinaryChecksumDoesNot
	}
	stored, err := storeVerifiedBinary(port, content)
	if err != nil {
		return binaryIdentity{}, err
	}

	return binaryIdentity{
		path: manifest.HIPPOBinary, executablePath: stored.executablePath, checksum: checksum, info: info,
		executableInfo: stored.executableInfo, temporaryRoot: stored.temporaryRoot, content: content,
	}, nil
}

// storedBinary is the read-only private copy of a verified binary that conformance commands execute.
type storedBinary struct {
	executablePath string
	executableInfo os.FileInfo
	temporaryRoot  string
}

// storeVerifiedBinary writes content to a new private directory and makes the copy and its directory read-only.
// On any failure it removes what it wrote and reports the storage as unavailable.
func storeVerifiedBinary(port system.System, content []byte) (storedBinary, error) {
	temporaryRoot, err := port.Files.MkdirTemp("", "hippo-conformance-bin.")
	if err != nil {
		return storedBinary{}, errHippoVerifiedBinaryStorageIs
	}
	executablePath := filepath.Join(temporaryRoot, "hippo")
	if err = port.Files.WriteFile(executablePath, content, system.OwnerAll); err != nil {
		_ = port.Files.RemoveAll(temporaryRoot) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return storedBinary{}, errHippoVerifiedBinaryStorageIs
	}
	executableInfo, err := port.Files.Stat(executablePath)
	if err != nil {
		_ = port.Files.RemoveAll(temporaryRoot) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return storedBinary{}, errHippoVerifiedBinaryStorageIs
	}
	if err = port.Files.Chmod(executablePath, system.OwnerReadExecute); err != nil || port.Files.Chmod(temporaryRoot, system.OwnerReadExecute) != nil {
		_ = port.Files.Chmod(temporaryRoot, system.OwnerAll) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
		_ = port.Files.RemoveAll(temporaryRoot)              //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return storedBinary{}, errHippoVerifiedBinaryStorageIs
	}

	return storedBinary{executablePath: executablePath, executableInfo: executableInfo, temporaryRoot: temporaryRoot}, nil
}

func verifyBinaryObject(port system.System, path string, expected os.FileInfo, checksum string) error {
	content, info, err := openBinaryObject(port, path)
	if err != nil || !port.Files.SameFile(expected, info) {
		return errHippoBinaryIdentityChangedDuring
	}
	if checksumContent(content) != checksum {
		return errHippoBinaryIdentityChangedDuring
	}

	return nil
}

func (identity binaryIdentity) verify(port system.System) error {
	return errors.Join(
		verifyBinaryObject(port, identity.path, identity.info, identity.checksum),
		verifyBinaryObject(port, identity.executablePath, identity.executableInfo, identity.checksum),
	)
}

// removeTemporaryRoot makes a verified-binary directory writable and removes it with its contents.
func removeTemporaryRoot(port system.System, root string) error {
	return errors.Join(port.Files.Chmod(root, system.OwnerAll), port.Files.RemoveAll(root))
}

func (identity binaryIdentity) cleanup(port system.System) error {
	if identity.temporaryRoot == "" {
		return nil
	}

	return removeTemporaryRoot(port, identity.temporaryRoot)
}

func (identity binaryIdentity) materializeCommandBinary(port system.System) (commandBinaryIdentity, error) {
	temporaryRoot, err := port.Files.MkdirTemp("", "hippo-conformance-command.")
	if err != nil {
		return commandBinaryIdentity{}, errHippoVerifiedCommandBinaryStorage
	}
	executablePath := filepath.Join(temporaryRoot, "hippo")
	if err = port.Files.WriteFile(executablePath, identity.content, system.OwnerAll); err != nil {
		_ = port.Files.RemoveAll(temporaryRoot) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return commandBinaryIdentity{}, errHippoVerifiedCommandBinaryStorage
	}
	info, err := port.Files.Stat(executablePath)
	if err != nil {
		_ = port.Files.RemoveAll(temporaryRoot) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return commandBinaryIdentity{}, errHippoVerifiedCommandBinaryStorage
	}
	if err = port.Files.Chmod(executablePath, system.OwnerReadExecute); err != nil || port.Files.Chmod(temporaryRoot, system.OwnerReadExecute) != nil {
		_ = port.Files.Chmod(temporaryRoot, system.OwnerAll) //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
		_ = port.Files.RemoveAll(temporaryRoot)              //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return commandBinaryIdentity{}, errHippoVerifiedCommandBinaryStorage
	}

	return commandBinaryIdentity{
		executablePath: executablePath, checksum: identity.checksum, info: info, temporaryRoot: temporaryRoot,
	}, nil
}

func (identity commandBinaryIdentity) verify(port system.System) error {
	return verifyBinaryObject(port, identity.executablePath, identity.info, identity.checksum)
}

func (identity commandBinaryIdentity) cleanup(port system.System) error {
	return removeTemporaryRoot(port, identity.temporaryRoot)
}

func replaceEnvironment(environment []string, name, value string) []string {
	prefix := name + "="
	result := make([]string, 0, len(environment)+1)
	for _, entry := range environment {
		if !strings.HasPrefix(entry, prefix) {
			result = append(result, entry)
		}
	}

	return append(result, prefix+value)
}

func removeEnvironment(environment []string, names ...string) []string {
	removed := make(map[string]bool, len(names))
	for _, name := range names {
		removed[name] = true
	}
	result := make([]string, 0, len(environment))
	for _, entry := range environment {
		name, _, found := strings.Cut(entry, "=")
		if !found || !removed[name] {
			result = append(result, entry)
		}
	}

	return result
}

func signalProcessGroup(port system.System, process *os.Process, signal syscall.Signal) error {
	if process == nil {
		return nil
	}
	err := port.Processes.Kill(-process.Pid, signal)
	// ESRCH means the group is gone, and on Darwin EPERM means its members have
	// exited but have not been reaped yet, so no member is left to signal.
	// Neither answer says the group is still running, and retiring a group that
	// already stopped is not a failure of the run that owned it.
	if errors.Is(err, syscall.ESRCH) || errors.Is(err, syscall.EPERM) {
		return nil
	}

	return err
}

func processGroupAlive(port system.System, process *os.Process) (bool, error) {
	if process == nil {
		return false, nil
	}
	err := port.Processes.Kill(-process.Pid, 0)
	if err == nil || errors.Is(err, syscall.EPERM) {
		return true, nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}

	return true, err
}

func observeCommandGroupRetirement(port system.System, runtime commandRuntime, process *os.Process, limit time.Duration) (bool, error) {
	if runtime.alive == nil {
		return true, nil
	}
	deadline := port.Clock.Now().Add(limit)
	for {
		alive, err := runtime.alive(process)
		if err != nil || !alive {
			return !alive, err
		}
		if !port.Clock.Now().Before(deadline) {
			return false, nil
		}
		port.Clock.Sleep(min(commandGroupPoll, deadline.Sub(port.Clock.Now())))
	}
}

func retireCompletedCommandGroup(port system.System, runtime commandRuntime, process *os.Process) error {
	if runtime.alive == nil {
		return nil
	}
	alive, err := runtime.alive(process)
	if err != nil {
		return err
	}
	if !alive {
		return nil
	}
	termError := runtime.signal(process, syscall.SIGTERM)
	retired, observeError := observeCommandGroupRetirement(port, runtime, process, commandStopGrace)
	if retired {
		return errors.Join(termError, observeError)
	}
	killError := runtime.signal(process, syscall.SIGKILL)
	retired, reapError := observeCommandGroupRetirement(port, runtime, process, commandReapGrace)
	if !retired {
		return errors.Join(termError, observeError, killError, reapError, errCommandGroupRetirementTimedOut)
	}

	return errors.Join(termError, observeError, killError, reapError)
}

func commandResult(waitError error) error {
	if waitError == nil {
		return nil
	}
	if exitError, ok := errors.AsType[*exec.ExitError](waitError); ok {
		return &commandError{category: "exited", exitCode: exitError.ExitCode()}
	}

	return &commandError{category: "wait failed", exitCode: -1}
}

func receiptSnapshot(port system.System, root string) (map[string]struct{}, error) {
	entries, err := port.Files.ReadDir(filepath.Join(root, "receipts"))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]struct{}{}, nil
	}
	if err != nil {
		return nil, errCapacityReceiptInventoryIsUnavailable
	}

	names := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			names[entry.Name()] = struct{}{}
		}
	}

	return names, nil
}

// checkNeverStartedReceipt refuses a receipt that is not a small regular file holding exactly one schema 1
// never-started record.
func checkNeverStartedReceipt(port system.System, path string) error {
	pathInfo, lstatError := port.Files.Lstat(path)
	if lstatError != nil || !pathInfo.Mode().IsRegular() || pathInfo.Size() > maximumReceiptBytes {
		return errNewCapacityReceiptIsInvalid
	}
	data, readError := port.Files.ReadFile(path)
	if readError != nil {
		return errNewCapacityReceiptIsUnavailable
	}
	var receipt struct {
		SchemaVersion int    `json:"schemaVersion"`
		State         string `json:"state"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decodeError := decoder.Decode(&receipt)
	var trailing any
	trailingError := decoder.Decode(&trailing)
	if decodeError != nil || !errors.Is(trailingError, io.EOF) ||
		receipt.SchemaVersion != 1 || receipt.State != "never-started" {
		return errNewCapacityReceiptDoesNot
	}

	return nil
}

func newNeverStartedReceipt(port system.System, root string, before map[string]struct{}) (bool, error) {
	entries, err := port.Files.ReadDir(filepath.Join(root, "receipts"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, errCapacityReceiptInventoryIsUnavailable
	}

	found := false
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if _, existed := before[entry.Name()]; existed {
			continue
		}
		if err := checkNeverStartedReceipt(port, filepath.Join(root, "receipts", entry.Name())); err != nil {
			return false, err
		}
		found = true
	}

	return found, nil
}

func execute(port system.System, ctx context.Context, directory string, command Command, environment []string, output io.Writer) error { //nolint:revive // The system port leads every adapter signature; the context follows it.
	return executeWithRuntime(port, ctx, directory, command, environment, output, defaultCommandRuntime(port))
}

func executeVerifiedCommand(
	port system.System,
	ctx context.Context, //nolint:revive // The system port leads every adapter signature; the context follows it.
	directory string,
	command Command,
	environment []string,
	output io.Writer,
	identity binaryIdentity,
) error {
	executionIdentity, err := identity.materializeCommandBinary(port)
	if err != nil {
		return err
	}
	environment = replaceEnvironment(environment, "HIPPO_BIN", executionIdentity.executablePath)
	executeError := execute(port, ctx, directory, command, environment, output)
	verifyError := executionIdentity.verify(port)
	cleanupError := executionIdentity.cleanup(port)
	if cleanupError != nil {
		cleanupError = errVerifiedHippoBinaryCleanupFailed
	}

	return errors.Join(executeError, verifyError, cleanupError)
}

func executeWithRuntime(port system.System, ctx context.Context, directory string, command Command, environment []string, output io.Writer, runtime commandRuntime) error { //nolint:revive // The system port leads every adapter signature; the context follows it.
	if err := ctx.Err(); err != nil {
		return &commandError{category: "cancelled before start", exitCode: -1, cause: err}
	}
	process := exec.Command(command.Arguments[0], command.Arguments[1:]...) //nolint:noctx,gosec // The runner owns this child: on cancellation it signals the whole process group and reaps it, which a context kill of the leader alone would bypass.
	process.Dir = directory
	process.Env = environment
	process.Stdout, process.Stderr = output, output
	process.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := runtime.start(process); err != nil {
		return &commandError{category: "start failed", exitCode: -1}
	}
	done := make(chan error, 1)
	go func() { done <- runtime.wait(process) }()
	select {
	case err := <-done:
		if retireError := retireCompletedCommandGroup(port, runtime, process.Process); retireError != nil {
			return &commandError{category: "group retirement failed", exitCode: -1, cause: retireError}
		}

		return commandResult(err)
	case <-ctx.Done():
		return stopCancelledCommand(ctx, port, runtime, process.Process, done)
	}
}

// stopCancelledCommand stops a command whose caller cancelled it: SIGTERM to its process group, then SIGKILL once
// the stop grace passes.
func stopCancelledCommand(ctx context.Context, port system.System, runtime commandRuntime, process *os.Process, done <-chan error) error {
	termError := runtime.signal(process, syscall.SIGTERM)
	timer := port.Clock.After(commandStopGrace)
	select {
	case <-done: //nolint:errcheck // After cancellation the cancellation result replaces the command result read here.
		return retireTerminatedCommand(ctx, port, runtime, process, termError)
	case <-timer:
		return forceStopCommand(ctx, port, runtime, process, done, termError)
	}
}

// retireTerminatedCommand waits for the group of a command that exited after SIGTERM, and kills what remains of it
// after the stop grace.
func retireTerminatedCommand(ctx context.Context, port system.System, runtime commandRuntime, process *os.Process, termError error) error {
	retired, observeError := observeCommandGroupRetirement(port, runtime, process, commandStopGrace)
	if retired {
		return &commandError{category: commandCancelled, exitCode: -1, cause: errors.Join(ctx.Err(), termError, observeError)}
	}
	killError := runtime.signal(process, syscall.SIGKILL)
	retired, reapError := observeCommandGroupRetirement(port, runtime, process, commandReapGrace)
	if !retired {
		return &commandError{category: commandReapTimedOut, exitCode: -1, cause: ctx.Err()}
	}
	if killError != nil {
		return &commandError{category: "force-stop signal failed", exitCode: -1, cause: errors.Join(ctx.Err(), killError)}
	}

	return &commandError{category: commandCancelled, exitCode: -1, cause: errors.Join(ctx.Err(), termError, observeError, reapError)}
}

// forceStopCommand kills the group of a command that outlived its stop grace, and waits a bounded time for it to
// be reaped.
func forceStopCommand(ctx context.Context, port system.System, runtime commandRuntime, process *os.Process, done <-chan error, termError error) error {
	killError := runtime.signal(process, syscall.SIGKILL)
	reapTimer := port.Clock.After(commandReapGrace)
	select {
	case <-done: //nolint:errcheck // After cancellation the cancellation result replaces the command result read here.
		retired, observeError := observeCommandGroupRetirement(port, runtime, process, commandReapGrace)
		if !retired {
			return &commandError{category: commandReapTimedOut, exitCode: -1, cause: ctx.Err()}
		}
		if killError != nil {
			return &commandError{category: "force-stop signal failed", exitCode: -1, cause: errors.Join(ctx.Err(), killError)}
		}

		return &commandError{category: commandCancelled, exitCode: -1, cause: errors.Join(ctx.Err(), termError, observeError)}
	case <-reapTimer:
		return &commandError{category: commandReapTimedOut, exitCode: -1, cause: ctx.Err()}
	}
}

// gitOutput runs git in the directory. The capture port takes no directory, so git's own -C option selects it.
func gitOutput(port system.System, ctx context.Context, directory string, arguments ...string) (string, error) { //nolint:revive // The system port leads every adapter signature; the context follows it.
	output, err := port.Runner.CaptureOutput(ctx, "git", append([]string{"-C", directory}, arguments...)...)
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("%w", ctx.Err())
		}
		if exitError, ok := errors.AsType[*exec.ExitError](err); ok {
			return "", fmt.Errorf("%w %d", errGitCommandExitedWithStatus, exitError.ExitCode())
		}

		return "", errGitCommandStartFailed
	}

	return string(bytes.TrimSpace(output)), nil
}

func snapshot(port system.System, ctx context.Context, consumer Consumer, identity checkoutIdentity) (checkoutState, error) { //nolint:revive // The system port leads every adapter signature; the context follows it.
	if err := verifyCheckoutIdentity(port, consumer, identity); err != nil {
		return checkoutState{}, err
	}
	head, err := gitOutput(port, ctx, consumer.Path, "rev-parse", "HEAD")
	if err != nil {
		return checkoutState{}, fmt.Errorf("consumer %q HEAD snapshot: %w", consumer.Name, err)
	}
	if err = verifyCheckoutIdentity(port, consumer, identity); err != nil {
		return checkoutState{}, err
	}
	dirty, err := gitOutput(port, ctx, consumer.Path, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return checkoutState{}, fmt.Errorf("consumer %q dirty snapshot: %w", consumer.Name, err)
	}
	if err = verifyCheckoutIdentity(port, consumer, identity); err != nil {
		return checkoutState{}, err
	}

	return checkoutState{head: head, dirty: dirty}, nil
}
