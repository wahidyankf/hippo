package config

// The aliases below let the external config_test package bind the host-taking seams through the in-memory
// doubles, so the production package exports nothing it does not already export.

// LoadWithHost is load, reading the local configuration through the given host.
var LoadWithHost = load //nolint:gochecknoglobals // The export_test idiom: external tests reach unexported functions through these aliases.

// LoadIdentityWithHost is loadIdentity, reading the identity file through the given host.
var LoadIdentityWithHost = loadIdentity //nolint:gochecknoglobals // The export_test idiom: external tests reach unexported functions through these aliases.

// IdentityPathWithHost is identityPath, resolving the identity file through the given host.
var IdentityPathWithHost = identityPath //nolint:gochecknoglobals // The export_test idiom: external tests reach unexported functions through these aliases.

// IdentityPresentWithHost is identityPresent, observing the identity file through the given host.
var IdentityPresentWithHost = identityPresent //nolint:gochecknoglobals // The export_test idiom: external tests reach unexported functions through these aliases.

// AbsolutePathWithHost is absolutePath, resolving a path against the given host's working directory.
var AbsolutePathWithHost = absolutePath //nolint:gochecknoglobals // The export_test idiom: external tests reach unexported functions through these aliases.

// DisplayPathWithHost is displayPath, formatting a path against the given host's working directory.
var DisplayPathWithHost = displayPath //nolint:gochecknoglobals // The export_test idiom: external tests reach unexported functions through these aliases.

// PortLeaseRootWithHost is portLeaseRoot, resolving the port-lease root through the given host.
var PortLeaseRootWithHost = portLeaseRoot //nolint:gochecknoglobals // The export_test idiom: external tests reach unexported functions through these aliases.

// EvidenceRootWithHost is evidenceRoot, resolving the evidence root through the given host.
var EvidenceRootWithHost = evidenceRoot //nolint:gochecknoglobals // The export_test idiom: external tests reach unexported functions through these aliases.

// BuildCoordination is buildCoordination, validating a decoded configuration against a catalog.
var BuildCoordination = buildCoordination //nolint:gochecknoglobals // The export_test idiom: external tests reach unexported functions through these aliases.

// File is the decoded configuration document.
type File = file

// ProfileOverride is one profile block of a decoded configuration document.
type ProfileOverride = profileOverride
