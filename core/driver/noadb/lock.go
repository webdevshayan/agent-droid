package noadb

import (
	"os"
	"sync"
	"syscall"
)

// stateLock guards read-modify-write on the state file across processes:
// concurrent agentdroid invocations racing on launch/close would otherwise
// last-write-win. A sidecar .lock file — a stable inode, unlike the state
// file that close removes — is flock-ed exclusively for the driver's
// lifetime; the kernel releases it when the process exits. Locks are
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

// acquireStateLock flocks statePath+".lock" exclusively.
func acquireStateLock(statePath string) *stateLock {
	p := statePath + ".lock"
	if err := ensureStateDir(p); err != nil {
		return nil
	}
	stateLocks.mu.Lock()
	defer stateLocks.mu.Unlock()
	if l, ok := stateLocks.m[p]; ok {
		l.refs++
		return l
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil
	}
	l := &stateLock{path: p, f: f, refs: 1}
	stateLocks.m[p] = l
	return l
}

// release drops one reference; the last one unlocks and closes the file.
func (l *stateLock) release() {
	if l == nil {
		return
	}
	stateLocks.mu.Lock()
	defer stateLocks.mu.Unlock()
	l.refs--
	if l.refs > 0 {
		return
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	l.f.Close()
	delete(stateLocks.m, l.path)
}
