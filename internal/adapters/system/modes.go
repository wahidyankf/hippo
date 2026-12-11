package system

import "io/fs"

// Permission bits for what hippo creates. Coordination state and evidence stay private to the owner, and a launcher
// copied for one run is sealed to read and execute once it is in place.
const (
	// OwnerReadWrite is a private file.
	OwnerReadWrite fs.FileMode = 0o600
	// OwnerAll is a private directory or a private executable that is still being written.
	OwnerAll fs.FileMode = 0o700
	// OwnerReadExecute is a sealed executable or a sealed directory.
	OwnerReadExecute fs.FileMode = 0o500
	// OwnerAllOthersReadExecute is an executable other users may run.
	OwnerAllOthersReadExecute fs.FileMode = 0o755
	// OwnerReadWriteOthersRead is a published file other users may read.
	OwnerReadWriteOthersRead fs.FileMode = 0o644
)
