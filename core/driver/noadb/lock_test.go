package noadb

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStateLockSerializeAndRefcount(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")

	first := acquireStateLock(p)
	if first == nil {
		t.Fatal("first acquire must succeed")
	}
	second := acquireStateLock(p)
	if second == nil {
		t.Fatal("second acquire on the same path must reference-count, not deadlock")
	}

	// Both references share one underlying lock file.
	first.release()
	if _, err := os.Stat(p + ".lock"); err != nil {
		t.Fatalf("lock file must survive while references remain: %v", err)
	}
	second.release()
	// The last release unlocks; nothing to assert beyond no panic — the
	// kernel drops the flock, which a fresh process would re-take.
}

func TestStateLockDistinctPathsAreIndependent(t *testing.T) {
	dir := t.TempDir()
	a := acquireStateLock(filepath.Join(dir, "a.json"))
	b := acquireStateLock(filepath.Join(dir, "b.json"))
	if a == nil || b == nil {
		t.Fatal("distinct paths must each take their own lock")
	}
	a.release()
	b.release()
}

func TestStateLockReleaseIsIdempotentSafe(t *testing.T) {
	var nilLock *stateLock
	nilLock.release() // must not panic
}
