//go:build !windows

package tests_test

// ATL lifecycle e2e and hardening (issue #5): spawn, keep-alive across fresh
// CLI processes, clean shutdown, and the launcher-spawn hardening contracts.
// Every command is a real `agentdroid` invocation of this test binary; the
// launcher is a real spawned process — a /bin/sh wrapper that records its
// argv and then execs the reference ATL hook peer served by TestMain — so
// the whole loop exercises the same path an Android Translation Layer
// launcher would. Linux/unix only: the assertions read the state file, the
// recorded argv and process liveness (kill(pid, 0)).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// noadbStateFile mirrors the persisted session state (core/driver/noadb/state.go):
// only the fields the lifecycle tests need.
type noadbStateFile struct {
	Version int    `json:"version"`
	PID     int    `json:"pid"`
	Hook    string `json:"hook"`
	HookDir string `json:"hook_dir,omitempty"`
	APK     string `json:"apk"`
}

// buildDumpLauncher writes the launcher wrapper: record argv (NUL-separated)
// into $AGENTDROID_B1_ARGV_DUMP, then exec the peer binary — which TestMain
// turns into the reference ATL hook peer when AGENTDROID_NOADB_TEST_PEER=1
// and argv[1] is a hook address. Exec keeps one process: the PID the driver
// records is the PID that serves the hook, exactly like the real launcher.
func buildDumpLauncher(t *testing.T, peerBin string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "dump-launcher.sh")
	// The reference hook peer accepts exactly the driver flag and the APK
	// path; the full argv (whatever template the test configured) is
	// recorded first, then the first two arguments are passed through.
	body := "#!/bin/sh\n" +
		"printf '%s\\0' \"$@\" > \"$AGENTDROID_B1_ARGV_DUMP\"\n" +
		"exec \"" + peerBin + "\" \"$1\" \"$2\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write launcher script: %v", err)
	}
	return script
}

// launchEnv assembles the per-test no-adb environment: dump launcher as the
// ATL binary, the peer marker so TestMain serves the hook, and a private
// state file.
func launchEnv(t *testing.T, launcher, dump, statePath string) []string {
	t.Helper()
	return []string{
		"AGENTDROID_NOADB_BIN=" + launcher,
		"AGENTDROID_NOADB_STATE=" + statePath,
		"AGENTDROID_B1_ARGV_DUMP=" + dump,
		"AGENTDROID_NOADB_TEST_PEER=1",
		"AGENTDROID_TEST_APP=1",
	}
}

func readNoADBState(t *testing.T, statePath string) noadbStateFile {
	t.Helper()
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	var s noadbStateFile
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("parse state file %q: %v", data, err)
	}
	if s.PID <= 0 {
		t.Fatalf("state file has no live pid: %q", data)
	}
	return s
}

func pidDead(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == syscall.ESRCH
}

// TestNoADBKeepAliveLifecycle drives the full spawn -> keep-alive -> clean
// shutdown lifecycle: one launch, ten mixed commands across fresh CLI
// processes re-attaching to the same runtime, then a close that really kills
// the spawned process and leaves an honest no-session world behind.
func TestNoADBKeepAliveLifecycle(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "noadb-state.json")
	dump := filepath.Join(t.TempDir(), "argv.dump")
	launcher := buildDumpLauncher(t, testBinary(t))
	apk := makeSessionApk(t)

	stdout, stderr, code := runAppCLIWithEnv(t, launchEnv(t, launcher, dump, statePath),
		"--runtime", "no-adb", "launch", apk)
	if code != 0 {
		t.Fatalf("launch exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}

	first := readNoADBState(t, statePath)

	// Keep-alive: interleaved snapshot/tap/type invocations, each a fresh
	// process, all attaching to the same runtime process. The state file
	// must keep naming the same PID the whole way, and typed text must
	// accumulate like it would on a device.
	for i := 0; i < 10; i++ {
		_, stderr, code := runAppCLIWithEnv(t, launchEnv(t, launcher, dump, statePath),
			"--runtime", "no-adb", "snapshot")
		if code != 0 {
			t.Fatalf("snapshot %d exit %d: %s", i, code, stderr)
		}
		_, _, code = runAppCLIWithEnv(t, launchEnv(t, launcher, dump, statePath),
			"--runtime", "no-adb", "tap", "@e3")
		if code != 0 {
			t.Fatalf("tap %d exit %d", i, code)
		}
		word := []string{"w", "oo", "rd3", "keep", "alive", "across", "fresh", "cli", "procs", "!"}[i]
		_, stderr, code = runAppCLIWithEnv(t, launchEnv(t, launcher, dump, statePath),
			"--runtime", "no-adb", "type", word)
		if code != 0 {
			t.Fatalf("type %d exit %d: %s", i, code, stderr)
		}
		if got := readNoADBState(t, statePath).PID; got != first.PID {
			t.Fatalf("command %d: state pid changed %d -> %d (keep-alive broken)", i, first.PID, got)
		}
	}
	stdout, _, code = runAppCLIWithEnv(t, launchEnv(t, launcher, dump, statePath),
		"--runtime", "no-adb", "snapshot")
	if code != 0 || !strings.Contains(stdout, `text="woord3keepaliveacrossfreshcliprocs!"`) {
		t.Fatalf("accumulated text missing after keep-alive loop: code=%d\n%s", code, stdout)
	}

	// Clean shutdown: close ends the session, the spawned process really
	// dies, the hook dir is cleaned up, and the world after close is the
	// documented no-session state.
	stdout, _, code = runAppCLIWithEnv(t, launchEnv(t, launcher, dump, statePath),
		"--runtime", "no-adb", "close")
	if code != 0 || !strings.Contains(stdout, "closed") {
		t.Fatalf("close: code=%d out=%q", code, stdout)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if pidDead(first.PID) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !pidDead(first.PID) {
		t.Fatalf("runtime pid %d still alive after close (clean shutdown broken)", first.PID)
	}
	if _, err := os.Stat(first.HookDir); !os.IsNotExist(err) {
		t.Fatalf("hook dir %q must be gone after close: %v", first.HookDir, err)
	}
	_, stderr, code = runAppCLIWithEnv(t, launchEnv(t, launcher, dump, statePath),
		"--runtime", "no-adb", "snapshot")
	if code != 1 || !strings.Contains(stderr, "no no-adb app running") {
		t.Fatalf("snapshot after close must fail honestly: code=%d stderr=%q", code, stderr)
	}
}

// TestNoADBLauncherArgvIsLiteral pins the spawn hardening contract: the
// argument template is split into argv elements and substituted verbatim —
// never routed through a shell — so hostile template words, shell
// metacharacters and APK paths with spaces all arrive as single literal
// argv elements and nothing executes.
func TestNoADBLauncherArgvIsLiteral(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "noadb-state.json")
	dump := filepath.Join(t.TempDir(), "argv.dump")
	launcher := buildDumpLauncher(t, testBinary(t))
	apkDir := t.TempDir()
	apk := filepath.Join(apkDir, "demo app; $(touch pwned) 'quoted'.apk")
	if err := os.WriteFile(apk, []byte("PK\x03\x04 sim apk payload"), 0o644); err != nil {
		t.Fatalf("write apk: %v", err)
	}

	hostile := "--agentdroid-driver={hook} {apk} ; rm -rf $HOME \"quoted arg\" $(touch pwned)"
	env := append(launchEnv(t, launcher, dump, statePath), "AGENTDROID_NOADB_ARGS="+hostile)

	stdout, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", apk)
	if code != 0 {
		t.Fatalf("launch exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	defer func() {
		_, _, _ = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close")
	}()

	raw, err := os.ReadFile(dump)
	if err != nil {
		t.Fatalf("launcher argv dump missing: %v", err)
	}
	argv := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	// The template words, after {hook}/{apk} substitution, must arrive
	// literally: hook address, apk (spaces intact), then every hostile
	// word as its own argv element — never shell-joined, never expanded.
	want := []string{argv[0], apk, ";", "rm", "-rf", "$HOME", "\"quoted", "arg\"", "$(touch", "pwned)"}
	if len(argv) != len(want) {
		t.Fatalf("launcher argv = %q, want %q", argv, want)
	}
	for i := range want {
		if argv[i] != want[i] {
			t.Fatalf("launcher argv[%d] = %q, want %q (full argv %q)", i, argv[i], want[i], argv)
		}
	}
}

// TestNoADBSecondLaunchRefusesWhileRunning pins the double-launch guard: the
// loser reports the winner and its pid, tells the operator the cure, and the
// winning session stays untouched.
func TestNoADBSecondLaunchRefusesWhileRunning(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "noadb-state.json")
	dump := filepath.Join(t.TempDir(), "argv.dump")
	launcher := buildDumpLauncher(t, testBinary(t))
	apk := makeSessionApk(t)
	env := launchEnv(t, launcher, dump, statePath)

	stdout, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", apk)
	if code != 0 {
		t.Fatalf("first launch exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	first := readNoADBState(t, statePath)
	defer func() {
		_, _, _ = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close")
	}()

	other := makeSessionApk(t)
	_, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", other)
	if code != 1 {
		t.Fatalf("second launch exit = %d, want 1\nstderr: %s", code, stderr)
	}
	if !strings.Contains(stderr, "already running") || !strings.Contains(stderr, "close") {
		t.Fatalf("second launch must name the running pid and the cure: %q", stderr)
	}
	if got := readNoADBState(t, statePath); got.PID != first.PID || got.APK != first.APK {
		t.Fatalf("state file must keep naming the winner: %+v vs %+v", got, first)
	}
	_, _, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "snapshot")
	if code != 0 {
		t.Fatalf("winner session must keep serving after a refused second launch: code=%d", code)
	}
}

// TestNoADBMidSessionLauncherDeath pins the crash contract: a launcher that
// dies mid-session leaves the world honest — the next command reports
// "no no-adb app running" within a bounded time instead of hanging or
// panicking, and close afterwards is a clean no-op.
func TestNoADBMidSessionLauncherDeath(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "noadb-state.json")
	dump := filepath.Join(t.TempDir(), "argv.dump")
	apk := makeSessionApk(t)

	// Suicide launcher: dump argv, serve the hook from a background child
	// (so the handshake succeeds and launch returns), then kill the child
	// and exit — the recorded pid is the launcher process, and it dies.
	script := filepath.Join(t.TempDir(), "suicide-launcher.sh")
	body := "#!/bin/sh\n" +
		"printf '%s\\0' \"$@\" > \"$AGENTDROID_B1_ARGV_DUMP\"\n" +
		"AGENTDROID_TEST_APP=1 \"" + testBinary(t) + "\" \"$@\" &\n" +
		"peer=$!\n" +
		"sleep 2\n" +
		"kill -9 $peer 2>/dev/null\n" +
		"exit 0\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write launcher script: %v", err)
	}
	env := launchEnv(t, script, dump, statePath)

	stdout, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", apk)
	if code != 0 {
		t.Fatalf("launch exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	state := readNoADBState(t, statePath)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && !pidDead(state.PID) {
		time.Sleep(50 * time.Millisecond)
	}

	start := time.Now()
	_, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "snapshot")
	if code != 1 || !strings.Contains(stderr, "no no-adb app running") {
		t.Fatalf("snapshot after launcher death: code=%d stderr=%q (want honest no-session)", code, stderr)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("snapshot after death took %s — a corpse must fail fast, not hang", elapsed)
	}
	// Close reads the same corpse as the recovery path (agent-m arbitration
	// 2026-12-16, #14 vs #18): close is the crash-recovery command — it
	// succeeds and reclaims what the death left behind (state file, socket
	// dir, launcher log). The honesty contract is kept one command later:
	// the runtime then reports the no-session truth, never a fake "closed".
	_, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close")
	if code != 0 {
		t.Fatalf("close after death must reclaim the corpse and succeed: code=%d\nstderr: %s", code, stderr)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("close after death must remove the stale state file: %v", err)
	}
	// And the stale state does not wedge the runtime: the next launch
	// (fresh peer) starts a new session cleanly.
	stdout, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", apk)
	if code != 0 {
		t.Fatalf("launch after a dead session must recycle the state: code=%d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	fresh := readNoADBState(t, statePath)
	if fresh.PID == state.PID {
		t.Fatalf("state pid must move to the new launcher: %d", fresh.PID)
	}
	_, _, _ = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close")
}

// TestNoADBNonExecutableLauncherFailsFast pins the pre-spawn guard: a
// launcher that cannot be executed fails the launch fast, names the cure
// (the Android Translation Layer contract), and leaves no state file behind
// for later commands to trip over.
func TestNoADBNonExecutableLauncherFailsFast(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "noadb-state.json")
	notExec := filepath.Join(t.TempDir(), "not-a-launcher")
	if err := os.WriteFile(notExec, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
		t.Fatalf("write non-exec launcher: %v", err)
	}
	env := []string{
		"AGENTDROID_NOADB_BIN=" + notExec,
		"AGENTDROID_NOADB_STATE=" + statePath,
		"AGENTDROID_TEST_APP=1",
	}
	apk := makeSessionApk(t)

	start := time.Now()
	_, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", apk)
	if code != 1 {
		t.Fatalf("launch exit = %d, want 1\nstderr: %s", code, stderr)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("launch with a dead launcher took %s — must fail fast", elapsed)
	}
	if !strings.Contains(stderr, "requires Android Translation Layer") {
		t.Fatalf("stderr must name the cure: %q", stderr)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("failed launch must leave no state file: %v", err)
	}
}

// TestNoADBMissingApkFailsBeforeSpawn pins the apk guard: a missing or
// non-.apk path is rejected before any process is spawned.
func TestNoADBMissingApkFailsBeforeSpawn(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "noadb-state.json")
	dump := filepath.Join(t.TempDir(), "argv.dump")
	launcher := buildDumpLauncher(t, testBinary(t))
	env := launchEnv(t, launcher, dump, statePath)

	missing := filepath.Join(t.TempDir(), "ghost.apk")
	_, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", missing)
	if code != 1 || !strings.Contains(stderr, "apk not accessible") {
		t.Fatalf("missing apk: code=%d stderr=%q", code, stderr)
	}
	if _, err := os.Stat(dump); !os.IsNotExist(err) {
		t.Fatalf("launcher must not spawn for a missing apk (argv dump exists)")
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("failed launch must leave no state file: %v", err)
	}

	notApk := filepath.Join(t.TempDir(), "demo.zip")
	if err := os.WriteFile(notApk, []byte("PK\x03\x04 zip"), 0o644); err != nil {
		t.Fatalf("write zip: %v", err)
	}
	_, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", notApk)
	if code != 1 || !strings.Contains(stderr, "does not look like an APK") {
		t.Fatalf("non-apk path: code=%d stderr=%q", code, stderr)
	}
	if _, err := os.Stat(dump); !os.IsNotExist(err) {
		t.Fatalf("launcher must not spawn for a non-apk path (argv dump exists)")
	}
}

// TestNoADBTypeAbuseBounds pins the input hardening at the CLI level: text
// beyond the documented cap is refused with a bounded, honest error, and
// coordinates beyond the documented range are refused — no panic, no
// unbounded write into the runtime.
func TestNoADBTypeAbuseBounds(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "noadb-state.json")
	dump := filepath.Join(t.TempDir(), "argv.dump")
	launcher := buildDumpLauncher(t, testBinary(t))
	apk := makeSessionApk(t)
	env := launchEnv(t, launcher, dump, statePath)

	stdout, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", apk)
	if code != 0 {
		t.Fatalf("launch exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	defer func() {
		_, _, _ = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close")
	}()

	_, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "tap", "@e3")
	if code != 0 {
		t.Fatalf("tap before typing: code=%d stderr=%q", code, stderr)
	}

	huge := strings.Repeat("A", 5000)
	_, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "type", huge)
	if code == 0 {
		t.Fatalf("5000-byte type must be refused (cap is 4096)")
	}
	if !strings.Contains(stderr, "4096") {
		t.Fatalf("type refusal must name the cap: %q", stderr)
	}

	stdout, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "type", "ok")
	if code != 0 || !strings.Contains(stdout, "typed 2 bytes") {
		t.Fatalf("type within the cap works: code=%d out=%q stderr=%q", code, stdout, stderr)
	}

	for _, coords := range [][2]string{{"100001", "0"}, {"0", "-1"}, {"-1", "0"}} {
		_, _, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "tap", coords[0], coords[1])
		if code == 0 {
			t.Fatalf("tap %v outside the documented range must be refused", coords)
		}
	}
}

// TestNoADBConcurrentCommandsSerialize pins the concurrent-invocation
// contract at the e2e level: two fresh CLI processes driving one session at
// the same time both finish within a bounded window — the state lock
// serializes them, neither corrupts the other and neither hangs.
func TestNoADBConcurrentCommandsSerialize(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "noadb-state.json")
	dump := filepath.Join(t.TempDir(), "argv.dump")
	launcher := buildDumpLauncher(t, testBinary(t))
	apk := makeSessionApk(t)
	env := launchEnv(t, launcher, dump, statePath)

	stdout, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", apk)
	if code != 0 {
		t.Fatalf("launch exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	defer func() {
		_, _, _ = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close")
	}()

	done := make(chan string, 2)
	for i := 0; i < 2; i++ {
		go func(tag string) {
			_, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "snapshot")
			if code != 0 {
				done <- tag + " failed: " + stderr
				return
			}
			done <- ""
		}([]string{"a", "b"}[i])
	}
	deadline := time.After(30 * time.Second)
	for i := 0; i < 2; i++ {
		select {
		case msg := <-done:
			if msg != "" {
				t.Fatalf("concurrent snapshot failure: %s", msg)
			}
		case <-deadline:
			t.Fatalf("concurrent snapshots did not both finish in 30s (lock deadlock?)")
		}
	}
	if got := readNoADBState(t, statePath); got.PID <= 0 {
		t.Fatalf("state file corrupted by concurrent access: %+v", got)
	}
}
