package noadb

import (
	"os"
	"sync"
)

// stateLock guards read-modify-write on the state file across processes:
// concurrent agentdroid invocations racing on launch/close would otherwise
// last-write-win. A sidecar .lock file — a stable inode/handle, unlike the
// state file that close removes — is locked exclusively for the driver's
// lifetime; the OS releases it when the process exits (flock on unix,
// LockFileEx on windows — see lock_[unix|windows].go). Locks are
// reference-counted per process so several instances on one path (tests)
// do not deadlock. Locking stays best-effort: a failure to lock must not
// break a single-user machine that would never contend.
type stateLock struct {
	path string
	f    *os.File
	refs int
}

var stateLocks = struct {
	mu sync.Mutex
	m  map[string]*stateLock
}{m: map[string]*stateLock{}}
