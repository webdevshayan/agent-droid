package noadb

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// setStateDir points the state file at a fresh per-test directory.
func setStateDir(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "noadb-state.json")
	t.Setenv(EnvState, p)
	return p
}

func TestStateRoundTrip(t *testing.T) {
	setStateDir(t)
	if _, ok := atlConfig().loadState(); ok {
		t.Fatal("no state must read as no session")
	}
	want := noadbState{Version: stateVersion, PID: 4242, Hook: HookAddrPrefix + "abc", APK: "/tmp/demo.apk"}
	if err := atlConfig().saveState(want); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, ok := atlConfig().loadState()
	if !ok {
		t.Fatal("saved state must load")
	}
	if got != want {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
}

func TestStateCorruptFileReadsAsNoSession(t *testing.T) {
	p := setStateDir(t)
	if err := os.WriteFile(p, []byte("{\"version\": 1, \"pid\": "), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := atlConfig().loadState(); ok {
		t.Fatal("corrupt state must read as no session")
	}
}

func TestStateUnknownVersionReadsAsNoSession(t *testing.T) {
	p := setStateDir(t)
	if err := os.WriteFile(p, []byte("{\"version\": 99, \"pid\": 1, \"hook\": \"@x\", \"apk\": \"a\"}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := atlConfig().loadState(); ok {
		t.Fatal("a state file from another version must read as no session")
	}
}

func TestStateOversizedFileReadsAsNoSession(t *testing.T) {
	p := setStateDir(t)
	if err := os.WriteFile(p, []byte(strings.Repeat("x", maxStateBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := atlConfig().loadState(); ok {
		t.Fatal("oversized state must read as no session, never become an allocation lever")
	}
}

func TestStateSaveFailureSurfaces(t *testing.T) {
	// A directory at the state path makes the write fail; the error must
	// carry the path so the failure is diagnosable, not silent.
	p := setStateDir(t)
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	err := atlConfig().saveState(noadbState{Version: stateVersion, PID: 1})
	if err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("save failure = %v, want an error naming %s", err, p)
	}
}

func TestRemoveStateToleratesMissingFile(t *testing.T) {
	setStateDir(t)
	if err := atlConfig().removeState(); err != nil {
		t.Fatalf("remove without a file = %v", err)
	}
}

func TestEnsureStateDirUnderAFileFails(t *testing.T) {
	// A state path whose parent is a regular file must fail the directory
	// creation loudly — the state file would otherwise be unwritable with
	// no diagnosis.
	base := t.TempDir()
	file := filepath.Join(base, "blocker")
	if err := os.WriteFile(file, []byte("not a dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvState, filepath.Join(file, "nested", "noadb-state.json"))
	if err := ensureStateDir(atlConfig().statePath()); err == nil {
		t.Fatal("ensureStateDir must fail when the parent is a file")
	}
}

func TestPIDAliveRejectsDeadAndNegative(t *testing.T) {
	if pidAlive(0) || pidAlive(-1) {
		t.Fatal("non-positive PIDs must read as dead")
	}
	// Spawn a child that exits immediately and reap it; after the wait,
	// signal-0 must report it gone. This is exactly the stale-state case:
	// a launcher that crashed before the state file was removed.
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("probe child: %v", err)
	}
	if pidAlive(cmd.Process.Pid) {
		t.Fatalf("reaped pid %d must read as dead", cmd.Process.Pid)
	}
}
