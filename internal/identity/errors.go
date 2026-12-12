package identity

import "errors"

// The static errors this package returns. Each keeps the exact text that its callers print and match.
var (
	errDisplayLabelMustContain1   = errors.New("display label must contain 1-64 safe ASCII characters and must not be path-like")
	errDuplicateIdentityField     = errors.New("duplicate identity field")
	errIdentityExceeds            = errors.New("identity exceeds")
	errIdentityMustContainOneJSON = errors.New("identity must contain one JSON value")
	errIdentityObjectKeyIsNot     = errors.New("identity object key is not a string")
	errIdentityPermitsAtMost      = errors.New("identity permits at most")
	errIsInvalid                  = errors.New("is invalid")
	errIsInvalidOrPathLike        = errors.New("is invalid or path-like")
	errTagMustUseKeyValue         = errors.New("tag must use key=value")
	errUnsupportedIdentitySchema  = errors.New("unsupported identity schema")
)
