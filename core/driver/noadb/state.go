package noadb

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// noadbState is what persists between CLI invocations. Every agentdroid
// command is its own process, so the runtime session — a live ATL launcher
// process with a hook socket — has to outlive the process that started it.
// Launch writes the state, every later command loads it and re-attaches,
// close removes it. Shape mirrors the sim driver's state file on purpose:
// one mental model for both in-process runtimes.
type noadbState struct {
	Version int    `json:"version"`            // 1
	PID     int    `json:"pid"`                // the spawned launcher process
	Hook    string `json:"hook"`               // filesystem path of the driver hook socket
	HookDir string `json:"hook_dir,omitempty"` // the per-launch socket dir, removed at close
	APK     string `json:"apk"`                // absolute; the PID-reuse proof matches it in /proc argv
	LogPath string `json:"log,omitempty"`      // where the launcher's own logs go
	Token   string `json:"token,omitempty"`    // per-launch hook token, presented in the hello handshake
}

// stateVersion is stamped into every state file the driver writes.
const stateVersion = 1

// statePath comes from EnvState (tests and CI use it) and defaults to a file
// under the user's cache directory — user-scoped and 0700, unlike a fixed
// name in the OS temp dir that another user could pre-create as a symlink.
// The headless-container fallback (no usable cache dir) stays defensible on
// its own terms: it is scoped per-UID under the OS temp dir, so another
// user's pre-created path is not this user's path.
func statePath() string {
	if p := os.Getenv(EnvState); p != "" {
		return p
	}
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		dir = filepath.Join(os.TempDir(), fmt.Sprintf("agentdroid-%d", os.Getuid()))
	}
	return filepath.Join(dir, "agentdroid", "noadb-state.json")
}

// loadState reads the persisted session. A missing, empty or corrupt file
// means "no session" — a state file is driver-written only, so a corrupt
// one degrades to a fresh launch instead of poisoning every command.
func loadState() (noadbState, bool) {
	var s noadbState
	data, err := os.ReadFile(statePath())
	if err != nil {
		return s, false
	}
	if len(data) > maxStateBytes {
		return noadbState{}, false
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return noadbState{}, false
	}
	if s.Version != stateVersion {
		return noadbState{}, false
	}
	return s, true
}

// saveState persists the session with 0600 permissions. A write failure is
// surfaced, never swallowed: the command that triggered it must fail so the
// caller learns the session did not persist.
func saveState(s noadbState) error {
	data, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("no-adb state encode: %w", err)
	}
	p := statePath()
	if err := ensureStateDir(p); err != nil {
		return fmt.Errorf("no-adb state write failed (%s): %w", p, err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		return fmt.Errorf("no-adb state write failed (%s): %w", p, err)
	}
	return nil
}

// removeState deletes the state file at session end. A missing file is
// already the desired end state, not an error.
func removeState() error {
	if err := os.Remove(statePath()); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("close: %w", err)
	}
	return nil
}

// ensureStateDir creates the state file's parent directory when missing.
func ensureStateDir(p string) error {
	dir := filepath.Dir(p)
	if dir == "" || dir == "." {
		return nil
	}
	return os.MkdirAll(dir, 0o700)
}

// pidAlive reports whether a process with the given PID exists. It is the
// re-attach liveness check: a state file left behind by a crashed launcher
// must read as "no session", not as a live one.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

// maxStateBytes bounds the state file read. The file is driver-written and
// a few dozen bytes, so anything larger is treated as garbage rather than
// an allocation lever.
const maxStateBytes = 64 << 10
