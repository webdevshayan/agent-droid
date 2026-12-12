//go:build windows

package noadb

import (
	"os"
	"syscall"
	"unsafe"
)

// kernel32 LockFileEx/UnlockFileEx are not in the stdlib syscall package
// for windows; resolve them lazily so the module keeps its zero-third-party
// dependency contract.
var (
	kernel32          = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx    = kernel32.NewProc("LockFileEx")
	procUnlockFileEx  = kernel32.NewProc("UnlockFileEx")
	lockExclusiveFlag = 0x00000002 // LOCKFILE_EXCLUSIVE_LOCK
	lockFailFastFlag  = 0x00000001 // LOCKFILE_FAIL_IMMEDIATELY
)

// acquireStateLock takes an exclusive byte-range lock (LockFileEx — the
// windows equivalent of an exclusive flock) on statePath+".lock". All
// lockers use the same one-byte-at-offset-0 convention, so the sidecar
// file behaves like a whole-file lock for every agentdroid process. The
// lock is fail-fast (LOCKFILE_FAIL_IMMEDIATELY): flock on unix blocks on
// contention, windows would need async IO to block, and the lock is
// best-effort by contract — a failure to lock must not break a
// single-user machine that would never contend.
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
	ol := new(syscall.Overlapped)
	r, _, callErr := procLockFileEx.Call(
		uintptr(syscall.Handle(f.Fd())),
		uintptr(lockExclusiveFlag|lockFailFastFlag),
		0, 1, 0,
		uintptr(unsafe.Pointer(ol)))
	if r == 0 {
		f.Close()
		_ = callErr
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
	ol := new(syscall.Overlapped)
	r, _, _ := procUnlockFileEx.Call(
		uintptr(syscall.Handle(l.f.Fd())),
		0, 1, 0,
		uintptr(unsafe.Pointer(ol)))
	_ = r
	l.f.Close()
	delete(stateLocks.m, l.path)
}
