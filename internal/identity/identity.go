// Package identity validates privacy-safe labels attached to Hippo runs.
package identity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"strings"
)

const (
	// SchemaVersion is the current run-identity document schema.
	SchemaVersion = 1
	// MaximumTags bounds identity cardinality in shared state.
	MaximumTags = 8
	// MaximumJSONBytes bounds the complete encoded identity.
	MaximumJSONBytes = 512
)

// ErrSourceRequired is an identity that names no source: no file supplied
// one and no override did. The caller fixes it by naming one, which is why it
// is distinguishable from an identity that is present and invalid.
var ErrSourceRequired = errors.New("identity source is required")

var (
	sourcePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	keyPattern    = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,31}$`)
	valuePattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._:@+-]{0,63}$`)
)

// Value is the schema-stable, privacy-safe label set for one run.
type Value struct {
	SchemaVersion int               `json:"schemaVersion"`
	Source        string            `json:"source"`
	Tags          map[string]string `json:"tags,omitempty"`
}

// consumeUniqueObject consumes the members of an object whose opening brace was read, refusing a duplicate key.
func consumeUniqueObject(decoder *json.Decoder) error {
	seen := map[string]bool{}
	for decoder.More() {
		keyToken, keyError := decoder.Token()
		if keyError != nil {
			return fmt.Errorf("%w", keyError)
		}
		key, ok := keyToken.(string)
		if !ok {
			return errIdentityObjectKeyIsNot
		}
		if seen[key] {
			return fmt.Errorf("%w %q", errDuplicateIdentityField, key)
		}
		seen[key] = true
		if err := consumeUniqueJSON(decoder); err != nil {
			return err
		}
	}

	return nil
}

func consumeUniqueJSON(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("%w", err)
	}

	delimiter, compound := token.(json.Delim)
	if !compound {
		return nil
	}

	switch delimiter {
	case '{':
		if err = consumeUniqueObject(decoder); err != nil {
			return err
		}
	case '[':
		for decoder.More() {
			if err = consumeUniqueJSON(decoder); err != nil {
				return err
			}
		}
	}

	_, err = decoder.Token()
	return errors.Join(err)
}

// Decode validates strict identity document syntax.
func Decode(data []byte) (Value, error) {
	unique := json.NewDecoder(bytes.NewReader(data))
	if err := consumeUniqueJSON(unique); err != nil {
		return Value{}, err
	}
	if _, err := unique.Token(); !errors.Is(err, io.EOF) {
		return Value{}, errIdentityMustContainOneJSON
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var value Value
	if err := decoder.Decode(&value); err != nil {
		return Value{}, fmt.Errorf("%w", err)
	}

	return value, nil
}

func parseTag(raw string) (string, string, error) {
	key, value, found := strings.Cut(raw, "=")
	if !found || key == "" || value == "" {
		return "", "", errTagMustUseKeyValue
	}
	if !keyPattern.MatchString(key) {
		return "", "", fmt.Errorf("tag key %q %w", key, errIsInvalid)
	}
	if !valuePattern.MatchString(value) || strings.Contains(value, "..") {
		return "", "", fmt.Errorf("tag value for %q %w", key, errIsInvalidOrPathLike)
	}

	return key, value, nil
}

// ParseTags validates repeatable key=value filters with last-value-wins semantics.
func ParseTags(raw []string) (map[string]string, error) {
	tags := map[string]string{}
	for _, entry := range raw {
		key, value, err := parseTag(entry)
		if err != nil {
			return nil, err
		}
		tags[key] = value
	}
	if len(tags) > MaximumTags {
		return nil, fmt.Errorf("%w %d tags", errIdentityPermitsAtMost, MaximumTags)
	}

	return tags, nil
}

// validateTags refuses too many tags, an invalid key, and a value that is invalid or path-like.
func validateTags(tags map[string]string) error {
	if len(tags) > MaximumTags {
		return fmt.Errorf("%w %d tags", errIdentityPermitsAtMost, MaximumTags)
	}
	for key, tagValue := range tags {
		if !keyPattern.MatchString(key) {
			return fmt.Errorf("tag key %q %w", key, errIsInvalid)
		}
		if !valuePattern.MatchString(tagValue) || strings.Contains(tagValue, "..") {
			return fmt.Errorf("tag value for %q %w", key, errIsInvalidOrPathLike)
		}
	}

	return nil
}

// Validate rejects labels that could reveal paths or grow shared records without bound.
func Validate(value Value) error {
	if value.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w %d", errUnsupportedIdentitySchema, value.SchemaVersion)
	}
	if value.Source == "" {
		return ErrSourceRequired
	}
	if !sourcePattern.MatchString(value.Source) || strings.Contains(value.Source, "..") {
		return fmt.Errorf("identity source %q %w", value.Source, errIsInvalidOrPathLike)
	}
	if err := validateTags(value.Tags); err != nil {
		return err
	}
	encoded, err := json.Marshal(value)
	if err == nil && len(encoded) > MaximumJSONBytes {
		return fmt.Errorf("%w %d encoded bytes", errIdentityExceeds, MaximumJSONBytes)
	}

	return errors.Join(err)
}

// ValidateOverrides checks invocation overrides without reading any file, so
// a caller can reject its own mistyped flags before it does any work.
func ValidateOverrides(sourceOverride string, tagOverrides []string) error {
	if sourceOverride != "" && (!sourcePattern.MatchString(sourceOverride) || strings.Contains(sourceOverride, "..")) {
		return fmt.Errorf("identity source %q %w", sourceOverride, errIsInvalidOrPathLike)
	}
	_, err := ParseTags(tagOverrides)

	return err
}

// Resolve applies invocation overrides to an optional decoded document.
func Resolve(data []byte, present bool, sourceOverride string, tagOverrides []string) (Value, error) {
	value := Value{SchemaVersion: SchemaVersion, Tags: map[string]string{}}
	if present {
		var err error
		value, err = Decode(data)
		if err != nil {
			return Value{}, fmt.Errorf("decode identity: %w", err)
		}
		if value.Tags == nil {
			value.Tags = map[string]string{}
		}
	}
	if sourceOverride != "" {
		value.Source = sourceOverride
	}
	overrides, err := ParseTags(tagOverrides)
	if err != nil {
		return Value{}, err
	}
	maps.Copy(value.Tags, overrides)
	if err = Validate(value); err != nil {
		return Value{}, err
	}
	return value, nil
}
