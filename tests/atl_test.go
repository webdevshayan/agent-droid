package tests_test

// ATL runtime crash-recovery e2e (issue #5): the black-box contract the
// happy loop in noadb_test.go does not cover. Every command is a fresh
// agentdroid process; the state a crashed launcher leaves behind is crafted
// exactly as the driver writes it (a genuinely reaped PID with no zombie
// window, the per-launch socket dir, the launcher log), so the recovery
// contract is deterministic on every host: a crashed session stays closable
// and relaunching reclaims the dead session's artifacts instead of leaking
// one 0700 socket dir plus one 0600 log per crash.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// atlEnv returns the CLI environment and the per-test state path: the
// no-adb runtime is pointed at this test binary as the launcher (the
// reference hook peer) and at a state file inside the test's temp dir.
func atlEnv(t *testing.T) ([]string, string) {
	t.Helper()
	statePath := filepath.Join(t.TempDir(), "noadb-state.json")
	env := []string{
		"AGENTDROID_NOADB_BIN=" + testBinary(t),
		"AGENTDROID_NOADB_ARGS={hook} {apk}",
		"AGENTDROID_NOADB_STATE=" + statePath,
		"AGENTDROID_NOADB_TEST_PEER=1",
	}
	return env, statePath
}

// atlState mirrors the documented no-adb session state schema.
type atlState struct {
	Version int    `json:"version"`
	PID     int    `json:"pid"`
	Hook    string `json:"hook"`
	HookDir string `json:"hook_dir,omitempty"`
	APK     string `json:"apk"`
	LogPath string `json:"log,omitempty"`
	Token   string `json:"token,omitempty"`
}

func readAtlState(t *testing.T, path string) atlState {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	var s atlState
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("decode state file: %v", err)
	}
	return s
}

func writeAtlState(t *testing.T, path string, s atlState) {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// launchATL runs one `launch` invocation and requires success.
func launchATL(t *testing.T, env []string, apk string) {
	t.Helper()
	stdout, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", apk)
	if code != 0 {
		t.Fatalf("launch exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
}

// reapedChildPID returns the PID of a fully reaped child: this test process
// waited on it, so the PID is guaranteed dead with no zombie window — the
// exact value a crashed launcher's state file records.
func reapedChildPID(t *testing.T) int {
	t.Helper()
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatalf("probe child: %v", err)
	}
	return dead.Process.Pid
}

// crashedFixture plants the on-disk wreckage of a dead ATL launcher: a
// driver-shaped state file whose PID is deterministically dead, a non-empty
// per-launch socket dir and a non-empty launcher log.
func crashedFixture(t *testing.T, statePath string) atlState {
	t.Helper()
	hookDir := filepath.Join(t.TempDir(), "agentdroid-noadb-crashed")
	if err := os.MkdirAll(hookDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hookDir, "hook.sock"), []byte("socket file left behind"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "crashed-launcher.log")
	if err := os.WriteFile(logPath, []byte("launcher log the crash left behind\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	apk := makeSessionApk(t)
	st := atlState{
		// Version 1 is the only state schema the driver writes (pinned
		// white-box in core/driver/noadb/state_test.go).
		Version: 1,
		PID:     reapedChildPID(t),
		Hook:    filepath.Join(hookDir, "hook.sock"),
		HookDir: hookDir,
		APK:     apk,
		LogPath: logPath,
		Token:   "deadbeefdeadbeefdeadbeefdeadbeef",
	}
	writeAtlState(t, statePath, st)
	return st
}

// artifactGone asserts path no longer exists (a stat error other than
// NotExist fails the test loudly).
func artifactGone(t *testing.T, what, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("%s must be gone after recovery (stat err: %v)", what, err)
	}
}

func TestATLCrashedSessionStaysClosable(t *testing.T) {
	env, statePath := atlEnv(t)
	st := crashedFixture(t, statePath)

	// close is the recovery path after a crash: it must succeed against a
	// session whose launcher cannot answer and reclaim every artifact the
	// crash left behind.
	stdout, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close")
	if code != 0 {
		t.Fatalf("close after crash: exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	artifactGone(t, "state file", statePath)
	artifactGone(t, "per-launch socket dir", st.HookDir)
	artifactGone(t, "launcher log", st.LogPath)

	// and the runtime is honest afterwards: no session.
	_, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "snapshot")
	if code != 1 || !strings.Contains(stderr, "no no-adb app running") {
		t.Fatalf("snapshot after recovery close: code=%d stderr=%q", code, stderr)
	}
}

func TestATLLaunchOverCrashedSessionReclaimsArtifacts(t *testing.T) {
	env, statePath := atlEnv(t)
	st := crashedFixture(t, statePath)

	// relaunching over the wreckage must succeed and must reclaim the dead
	// session's socket dir and log — the state file they were recorded in is
	// replaced, so without reclaiming they are unreachable garbage.
	launchATL(t, env, st.APK)
	artifactGone(t, "crashed session's socket dir", st.HookDir)
	artifactGone(t, "crashed session's launcher log", st.LogPath)

	// the new session is a real one: fresh PID, fresh hook dir, drivable.
	fresh := readAtlState(t, statePath)
	if fresh.PID <= 0 || fresh.PID == st.PID {
		t.Fatalf("state after relaunch = %+v, want a live new PID", fresh)
	}
	if fresh.HookDir == "" || fresh.HookDir == st.HookDir {
		t.Fatalf("state after relaunch = %+v, want a fresh per-launch dir", fresh)
	}
	stdout, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "snapshot")
	if code != 0 || !strings.Contains(stdout, "Sign in") {
		t.Fatalf("snapshot on the relaunched session: code=%d out=%q stderr=%q", code, stdout, stderr)
	}
	if _, _, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close"); code != 0 {
		t.Fatalf("close of the relaunched session: exit %d", code)
	}
	artifactGone(t, "state file", statePath)
	artifactGone(t, "relaunched session's socket dir", fresh.HookDir)
}

// TestATLSessionKeepsAliveAcrossInvocations pins the keep-alive contract:
// one launch, then the whole drive loop through fresh agentdroid processes.
// Session identity (PID, hook socket, per-launch dir) must survive every
// invocation, input state must cross process boundaries, and the artifacts
// must all go at close.
func TestATLSessionKeepsAliveAcrossInvocations(t *testing.T) {
	env, statePath := atlEnv(t)
	apk := makeSessionApk(t)

	launchATL(t, env, apk)
	st := readAtlState(t, statePath)
	if st.PID <= 0 || st.HookDir == "" || st.LogPath == "" {
		t.Fatalf("state after launch = %+v", st)
	}
	sameSession := func(where string) {
		t.Helper()
		now := readAtlState(t, statePath)
		if now.PID != st.PID || now.Hook != st.Hook || now.HookDir != st.HookDir {
			t.Fatalf("%s: session identity drifted: %+v != %+v", where, now, st)
		}
		if _, err := os.Stat(st.HookDir); err != nil {
			t.Fatalf("%s: per-launch dir must still exist mid-session: %v", where, err)
		}
	}

	stdout, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "snapshot")
	if code != 0 || !strings.Contains(stdout, "Sign in") {
		t.Fatalf("snapshot: code=%d out=%q stderr=%q", code, stdout, stderr)
	}
	sameSession("after snapshot")

	// tap the username field by ref, then type - the input lands in the
	// runtime, and a later process reads it back: the runtime keeps app
	// state across invocations, like a device.
	if _, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "tap", "@e3"); code != 0 {
		t.Fatalf("tap @e3: code=%d stderr=%q", code, stderr)
	}
	sameSession("after tap")
	if _, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "type", "hello"); code != 0 {
		t.Fatalf("type: code=%d stderr=%q", code, stderr)
	}
	stdout, _, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "snapshot")
	if code != 0 || !strings.Contains(stdout, `text="hello"`) {
		t.Fatalf("snapshot after typing: code=%d\n%s", code, stdout)
	}
	sameSession("after typed snapshot")

	shot := filepath.Join(t.TempDir(), "keepalive.png")
	stdout, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "screenshot", "--out", shot)
	if code != 0 || !strings.Contains(stdout, "saved "+shot) {
		t.Fatalf("screenshot --out: code=%d out=%q stderr=%q", code, stdout, stderr)
	}
	data, err := os.ReadFile(shot)
	if err != nil || len(data) == 0 {
		t.Fatalf("screenshot file missing or empty: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 1080 || cfg.Height != 2400 {
		t.Fatalf("screenshot = %v (%dx%d), want a 1080x2400 PNG", err, cfg.Width, cfg.Height)
	}
	sameSession("after screenshot")

	// close ends the keep-alive: every artifact goes with the session.
	if _, _, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close"); code != 0 {
		t.Fatalf("close: exit %d", code)
	}
	artifactGone(t, "state file", statePath)
	artifactGone(t, "per-launch socket dir", st.HookDir)
}

// TestATLSecondLaunchOnLiveSessionIsRefused pins the concurrency guard from
// the operator's seat: while a session is live, a second launch exits 1,
// names the live PID and points at close - and the original session keeps
// working afterwards.
func TestATLSecondLaunchOnLiveSessionIsRefused(t *testing.T) {
	env, statePath := atlEnv(t)
	apk := makeSessionApk(t)

	launchATL(t, env, apk)
	st := readAtlState(t, statePath)

	_, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", apk)
	if code != 1 || !strings.Contains(stderr, "already running") {
		t.Fatalf("second launch: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, fmt.Sprintf("pid %d", st.PID)) || !strings.Contains(stderr, "close") {
		t.Fatalf("second launch must name the live pid and the close hint: %q", stderr)
	}

	// the refused launch must not have touched the live session
	same := readAtlState(t, statePath)
	if same.PID != st.PID || same.Hook != st.Hook {
		t.Fatalf("refused second launch mutated the state: %+v != %+v", same, st)
	}
	stdout, _, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "snapshot")
	if code != 0 || !strings.Contains(stdout, "Sign in") {
		t.Fatalf("snapshot after refused launch: code=%d out=%q", code, stdout)
	}
	if _, _, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close"); code != 0 {
		t.Fatalf("close: exit %d", code)
	}
}

// TestATLCloseRefusesLiveForeignSession pins the recovery guard for the one
// window the crashed-session tests cannot reach: a Launch landing between
// the failed session check and recoverStaleState's load replaces the state
// file with a live record, and reclamation must not delete a live session's
// artifacts. The pin is deterministic without sleeps: the planted state
// names this test process (os.Getpid()), which is alive by construction
// whenever the CLI child reads it. Against a head without the guard this
// test fails: recovery reclaims the live record's socket dir, log and state.
func TestATLCloseRefusesLiveForeignSession(t *testing.T) {
	env, statePath := atlEnv(t)

	hookDir := filepath.Join(t.TempDir(), "agentdroid-noadb-live")
	if err := os.MkdirAll(hookDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hookSock := filepath.Join(hookDir, "hook.sock")
	if err := os.WriteFile(hookSock, []byte("socket file of the live session"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "live-launcher.log")
	if err := os.WriteFile(logPath, []byte("log of the session that owns these artifacts\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := atlState{
		Version: 1,
		PID:     os.Getpid(),
		Hook:    hookSock,
		HookDir: hookDir,
		APK:     makeSessionApk(t),
		LogPath: logPath,
		Token:   "deadbeefdeadbeefdeadbeefdeadbeef",
	}
	writeAtlState(t, statePath, st)

	// close must refuse: the record it just loaded names a live process,
	// and reclaiming a live session's artifacts would wedge the running
	// launcher. The refusal names the live pid and says why.
	_, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close")
	if code == 0 {
		t.Fatal("close on a state file naming a live process must be refused, got exit 0")
	}
	if !strings.Contains(stderr, "live") || !strings.Contains(stderr, fmt.Sprintf("pid %d", os.Getpid())) {
		t.Fatalf("refusal must name the live pid and say why, got: %q", stderr)
	}

	// every artifact of the live session survives the refusal: the state
	// file, the per-launch socket dir, the launcher log.
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("state file must survive the refusal: %v", err)
	}
	if _, err := os.Stat(hookSock); err != nil {
		t.Fatalf("live session's socket must survive the refusal: %v", err)
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("live session's log must survive the refusal: %v", err)
	}
}
