package tests_test

// The WineDroid runtime end to end through the real CLI: every command is a
// fresh process, launch spawns this same binary as the reference driver-hook
// peer (a stand-in for a WineDroid launcher with its driver hook enabled),
// and the loop launch -> snapshot -> tap -> type -> screenshot -> close runs
// exactly as an operator would drive it. The no-adb suite (noadb_test.go)
// pins the same contract for the Android Translation Layer; this file pins
// it for WineDroid — issue #4 — including the parts that are NOT shared:
// the AGENTDROID_WINEDROID_* identity, the honest missing-launcher error,
// and state-file independence from a concurrent no-adb session.

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webdevshayan/agent-droid/core/cli"
	"github.com/webdevshayan/agent-droid/core/driver/winedroid"
)

func TestWineDroidCLILoop(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "winedroid-state.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	env := []string{
		"AGENTDROID_WINEDROID_BIN=" + exe,
		"AGENTDROID_WINEDROID_ARGS={hook} {apk}",
		"AGENTDROID_WINEDROID_STATE=" + statePath,
		"AGENTDROID_WINEDROID_TEST_PEER=1",
	}
	apk := makeSessionApk(t)

	// launch: spawns the runtime, waits for its driver hook, persists the
	// session to the state file.
	stdout, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "winedroid", "launch", apk)
	if code != 0 {
		t.Fatalf("launch exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "launched "+apk) {
		t.Fatalf("launch output: %q", stdout)
	}

	// snapshot: the @eN refs come from the shared pipeline.
	stdout, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "winedroid", "snapshot")
	if code != 0 {
		t.Fatalf("snapshot exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	for _, want := range []string{"@e1", "@e5", "Sign in", "demo:id/username"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("snapshot missing %q:\n%s", want, stdout)
		}
	}

	// tap the username field by ref, then type — focus survives across
	// the fresh processes because the runtime keeps it, like a device.
	stdout, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "winedroid", "tap", "@e3")
	if code != 0 || !strings.Contains(stdout, "tapped @e3 at (540,260)") {
		t.Fatalf("tap: code=%d out=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "winedroid", "type", "hello")
	if code != 0 || !strings.Contains(stdout, "typed 5 bytes") {
		t.Fatalf("type: code=%d out=%q stderr=%q", code, stdout, stderr)
	}
	stdout, _, code = runAppCLIWithEnv(t, env, "--runtime", "winedroid", "snapshot")
	if code != 0 || !strings.Contains(stdout, `text="hello"`) {
		t.Fatalf("snapshot after typing: code=%d\n%s", code, stdout)
	}

	// screenshot to a file via --out: a real, decodable PNG.
	shot := filepath.Join(t.TempDir(), "screen.png")
	stdout, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "winedroid", "screenshot", "--out", shot)
	if code != 0 || !strings.Contains(stdout, "saved "+shot) {
		t.Fatalf("screenshot --out: code=%d out=%q stderr=%q", code, stdout, stderr)
	}
	data, err := os.ReadFile(shot)
	if err != nil || len(data) == 0 {
		t.Fatalf("screenshot file missing or empty: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("screenshot is not a PNG: %v", err)
	}
	if cfg.Width != 1080 || cfg.Height != 2400 {
		t.Fatalf("screenshot = %dx%d, want 1080x2400", cfg.Width, cfg.Height)
	}

	// close ends the session; later commands report the honest no-session
	// error, and the state file is gone.
	stdout, _, code = runAppCLIWithEnv(t, env, "--runtime", "winedroid", "close")
	if code != 0 || !strings.Contains(stdout, "closed") {
		t.Fatalf("close: code=%d out=%q", code, stdout)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("state file must be gone after close: %v", err)
	}
	_, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "winedroid", "snapshot")
	if code != 1 || !strings.Contains(stderr, "no winedroid app running") {
		t.Fatalf("snapshot after close: code=%d stderr=%q", code, stderr)
	}
}

func TestWineDroidLaunchWithoutTheRuntimeInstalled(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "winedroid-state.json")
	env := []string{"AGENTDROID_WINEDROID_STATE=" + statePath, "AGENTDROID_WINEDROID_BIN=definitely-not-a-real-winedroid-4e7b"}
	apk := makeSessionApk(t)
	_, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "winedroid", "launch", apk)
	if code != 1 {
		t.Fatalf("launch exit = %d, want 1", code)
	}
	if !strings.Contains(stderr, "requires the WineDroid launcher") {
		t.Fatalf("stderr must name the missing runtime: %q", stderr)
	}
}

func TestWineDroidStateIsIndependentOfNoADB(t *testing.T) {
	// A stale no-adb state file must not satisfy a winedroid session —
	// the two runtimes keep separate state files, so they can coexist.
	statePath := filepath.Join(t.TempDir(), "winedroid-state.json")
	noadbState := filepath.Join(t.TempDir(), "noadb-state.json")
	if err := os.WriteFile(noadbState, []byte(
		`{"version":1,"pid":999999,"hook":"@agentdroid-noadb-ghost","apk":"/tmp/demo.apk"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"AGENTDROID_WINEDROID_STATE=" + statePath,
		"AGENTDROID_NOADB_STATE=" + noadbState,
		"AGENTDROID_WINEDROID_BIN=definitely-not-a-real-winedroid-4e7b",
	}
	_, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "winedroid", "snapshot")
	if code != 1 {
		t.Fatalf("snapshot exit = %d, want 1 (a no-adb state file is not a winedroid session)", code)
	}
	if !strings.Contains(stderr, "no winedroid app running") {
		t.Fatalf("stderr must be the winedroid no-session error: %q", stderr)
	}
}

func TestWineDroidParserGuards(t *testing.T) {
	// The winedroid runtime parses like no-adb: direct launch with no
	// --session, exactly the path the driver implements.
	c, err := cli.Parse([]string{"--runtime", "winedroid", "launch", "demo.apk"})
	if err != nil || c.Runtime != cli.RuntimeWineDroid || c.Verb != cli.VerbLaunch {
		t.Fatalf("launch parse = %+v, %v", c, err)
	}

	// ...and is refused where only the adb runtime makes sense.
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"devices", []string{"--runtime", "winedroid", "devices"}, "adb runtime only"},
		{"serial", []string{"--runtime", "winedroid", "--serial", "x", "snapshot"}, "--serial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cli.Parse(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse(%v) = %v, want %q", tc.args, err, tc.want)
			}
		})
	}

	// Session attach parses like the other session runtimes: the parser
	// points adb/sim/no-adb users at the daemon ("drop --runtime or pick
	// fake-login, atl or winedroid") and winedroid is one of those.
	c, err = cli.Parse([]string{"--runtime", "winedroid", "snapshot", "--session", "s1"})
	if err != nil || c.Session != "s1" {
		t.Fatalf("session attach parse = %+v, %v", c, err)
	}

	// launch --session stays available: it drives the session-backend path
	// (fake-login/atl/winedroid daemon), which is a separate contract.
	c, err = cli.Parse([]string{"launch", "demo.apk", "--runtime", "winedroid", "--session", "s1"})
	if err != nil || c.Session != "s1" {
		t.Fatalf("session launch parse = %+v, %v", c, err)
	}
}

func TestWineDroidMissingErrorIsTheContract(t *testing.T) {
	// The missing-launcher error must name the runtime and the cure without
	// inventing an upstream URL: WineDroid's launcher is identified by the
	// repo's own adapter docs (ADAPTERS.md), the way the honest-error law
	// wants it.
	if winedroid.ErrWineDroidMissing == nil ||
		!strings.Contains(winedroid.ErrWineDroidMissing.Error(), "WineDroid") ||
		!strings.Contains(winedroid.ErrWineDroidMissing.Error(), "ADAPTERS.md") {
		t.Fatalf("ErrWineDroidMissing = %v", winedroid.ErrWineDroidMissing)
	}
}
