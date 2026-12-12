package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/identity"
	"github.com/wahidyankf/hippo/internal/policy"
)

const reservationMetadataSchemaVersion = 1

type reservationMetadataFile struct {
	SchemaVersion int               `json:"schemaVersion"`
	RunID         string            `json:"runId"`
	Source        string            `json:"source"`
	Tags          map[string]string `json:"tags,omitempty"`
	Tier          string            `json:"tier,omitempty"`
	Minimum       ReservationVector `json:"minimum"`
	Maximum       ReservationVector `json:"maximum"`
	RegisteredAt  string            `json:"registeredAt"`
	Deadline      string            `json:"deadline"`
}

func reservationMetadataPath(root, token string) (string, error) {
	if !sessionTokenPattern.MatchString(token) {
		return "", errInvalidReservationMetadataToken
	}

	return filepath.Join(root, "owner-metadata", token+".json"), nil
}

func writeReservationMetadata(
	port system.System,
	root, token string,
	metadata ReservationMetadata,
	minimum, maximum ReservationVector,
	registeredAt, deadline time.Time,
) (returnError error) {
	if err := identity.Validate(identity.Value{
		SchemaVersion: identity.SchemaVersion, Source: metadata.Source, Tags: metadata.Tags,
	}); err != nil {
		return err
	}
	path, err := reservationMetadataPath(root, token)
	if err != nil {
		return err
	}
	if err = port.Files.MkdirAll(filepath.Dir(path), system.OwnerAll); err != nil {
		return err
	}
	value := reservationMetadataFile{
		SchemaVersion: reservationMetadataSchemaVersion,
		RunID:         token, Source: metadata.Source, Tags: metadata.Tags, Tier: metadata.Tier,
		Minimum: minimum, Maximum: maximum,
		RegisteredAt: registeredAt.UTC().Format(time.RFC3339Nano),
		Deadline:     deadline.UTC().Format(time.RFC3339Nano),
	}
	temporary, err := port.Files.CreateTemp(filepath.Dir(path), ".owner-metadata-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer func() {
		returnError = errors.Join(returnError, temporary.Close())
		if removeError := port.Files.Remove(temporaryPath); !errors.Is(removeError, os.ErrNotExist) {
			returnError = errors.Join(returnError, removeError)
		}
	}()
	if err = temporary.Chmod(system.OwnerReadWrite); err != nil {
		return err
	}
	if err = json.NewEncoder(temporary).Encode(value); err != nil {
		return fmt.Errorf("%w", err)
	}
	if err = temporary.Sync(); err != nil {
		return err
	}

	return port.Files.Rename(temporaryPath, path)
}

func readReservationMetadata(port system.System, root, token string) (reservationMetadataFile, bool, error) {
	path, err := reservationMetadataPath(root, token)
	if err != nil {
		return reservationMetadataFile{}, false, err
	}
	data, err := port.Files.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return reservationMetadataFile{}, false, nil
	}
	if err != nil {
		return reservationMetadataFile{}, false, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var value reservationMetadataFile
	if err = decoder.Decode(&value); err != nil {
		return reservationMetadataFile{}, false, fmt.Errorf("%w", err)
	}
	if value.SchemaVersion != reservationMetadataSchemaVersion || value.RunID != token {
		return reservationMetadataFile{}, false, errReservationMetadataIdentityIsInvalid
	}
	if err = identity.Validate(identity.Value{
		SchemaVersion: identity.SchemaVersion, Source: value.Source, Tags: value.Tags,
	}); err != nil {
		return reservationMetadataFile{}, false, fmt.Errorf("reservation metadata: %w", err)
	}

	return value, true, nil
}

func removeReservationMetadata(port system.System, root, token string) error {
	path, err := reservationMetadataPath(root, token)
	if err != nil {
		return err
	}
	if err = port.Files.Remove(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}

	return err
}

// ledgerTokens is the set of every owner and waiter token in ledger.
func ledgerTokens(ledger reservationLedger) map[string]bool {
	live := map[string]bool{}
	for _, owner := range ledger.Owners {
		live[owner.Token] = true
	}
	for _, waiter := range ledger.Waiters {
		live[waiter.Token] = true
	}

	return live
}

// staleReservationMetadata reports whether entry is the metadata record of a well-formed token the ledger no
// longer holds.
func staleReservationMetadata(entry os.DirEntry, live map[string]bool) bool {
	if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
		return false
	}
	token := strings.TrimSuffix(entry.Name(), ".json")

	return !live[token] && sessionTokenPattern.MatchString(token)
}

func pruneReservationMetadata(port system.System, root string, ledger reservationLedger) error {
	directory := filepath.Join(root, "owner-metadata")
	entries, err := port.Files.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	live := ledgerTokens(ledger)
	for _, entry := range entries {
		if !staleReservationMetadata(entry, live) {
			continue
		}
		if err = port.Files.Remove(filepath.Join(directory, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	return nil
}

func reservationEntry(
	port system.System,
	root, token, state string,
	position int,
	class policy.TaskClass,
	profile policy.ProfileName,
	requested, allocated ReservationVector,
) (ReservationEntry, error) {
	entry := ReservationEntry{
		RunID: token, State: state, Position: position, Class: class, Profile: profile,
		Requested: requested, Allocated: allocated,
	}
	metadata, present, err := readReservationMetadata(port, root, token)
	if err != nil {
		return ReservationEntry{}, err
	}
	if !present {
		entry.Legacy = true

		return entry, nil
	}
	entry.Source, entry.Tags, entry.Tier = metadata.Source, metadata.Tags, metadata.Tier
	entry.Minimum, entry.Maximum = metadata.Minimum, metadata.Maximum
	entry.RegisteredAt, entry.Deadline = metadata.RegisteredAt, metadata.Deadline

	return entry, nil
}
