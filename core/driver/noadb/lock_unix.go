//go:build unix

package noadb

import (
	"os"
	"syscall"
)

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
