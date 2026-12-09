package tests_test

// The no-adb runtime end to end through the real CLI: every command is a
// fresh process, launch spawns this same binary as the reference ATL hook
// peer (a stand-in for an Android Translation Layer launcher with its
// driver hook enabled), and the loop launch -> snapshot -> tap -> type ->
// screenshot -> close runs exactly as an operator would drive it.

import (
	"bytes"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webdevshayan/agent-droid/core/cli"
)

// runAppCLIWithEnv runs one agentdroid invocation as a fresh process with
// extra environment — the no-adb tests point the runtime at this test
// binary as the launcher and at a per-test state file.
func runAppCLIWithEnv(t *testing.T, extraEnv []string, args ...string) (string, string, int) {
	t.Helper()
	extra := append([]string{"AGENTDROID_TEST_APP=1"}, extraEnv...)
	return runAppCLIEnv(t, append(os.Environ(), extra...), args...)
}

// runAppCLIEnv is runAppCLI with a caller-supplied environment.
func runAppCLIEnv(t *testing.T, env []string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(testBinary(t), args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		code = 1
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
	}
	return stdout.String(), stderr.String(), code
}

func TestNoADBCLILoop(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "noadb-state.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	env := []string{
		"AGENTDROID_NOADB_BIN=" + exe,
		"AGENTDROID_NOADB_ARGS={hook} {apk}",
		"AGENTDROID_NOADB_STATE=" + statePath,
		"AGENTDROID_NOADB_TEST_PEER=1",
	}
	apk := makeSessionApk(t)

	// launch: spawns the runtime, waits for its driver hook, persists the
	// session to the state file.
	stdout, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", apk)
	if code != 0 {
		t.Fatalf("launch exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "launched "+apk) {
		t.Fatalf("launch output: %q", stdout)
	}

	// snapshot: the @eN refs come from the shared pipeline.
	stdout, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "snapshot")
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
	stdout, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "tap", "@e3")
	if code != 0 || !strings.Contains(stdout, "tapped @e3 at (540,260)") {
		t.Fatalf("tap: code=%d out=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "type", "hello")
	if code != 0 || !strings.Contains(stdout, "typed 5 bytes") {
		t.Fatalf("type: code=%d out=%q stderr=%q", code, stdout, stderr)
	}
	stdout, _, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "snapshot")
	if code != 0 || !strings.Contains(stdout, `text="hello"`) {
		t.Fatalf("snapshot after typing: code=%d\n%s", code, stdout)
	}

	// screenshot to a file via --out: a real, decodable PNG.
	shot := filepath.Join(t.TempDir(), "screen.png")
	stdout, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "screenshot", "--out", shot)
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

	// screenshot without --out: raw PNG on stdout, the documented
	// `agentdroid screenshot > screen.png` contract.
	stdout, _, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "screenshot")
	if code != 0 || !bytes.HasPrefix([]byte(stdout), []byte("\x89PNG")) {
		prefix := stdout
		if len(prefix) > 8 {
			prefix = prefix[:8]
		}
		t.Fatalf("stdout screenshot: code=%d prefix=%q", code, prefix)
	}

	// close ends the session; later commands report the honest no-session
	// error, and the state file is gone.
	stdout, _, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "close")
	if code != 0 || !strings.Contains(stdout, "closed") {
		t.Fatalf("close: code=%d out=%q", code, stdout)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("state file must be gone after close: %v", err)
	}
	_, stderr, code = runAppCLIWithEnv(t, env, "--runtime", "no-adb", "snapshot")
	if code != 1 || !strings.Contains(stderr, "no no-adb app running") {
		t.Fatalf("snapshot after close: code=%d stderr=%q", code, stderr)
	}
}

func TestNoADBLaunchWithoutTheRuntimeInstalled(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "noadb-state.json")
	env := []string{"AGENTDROID_NOADB_STATE=" + statePath, "AGENTDROID_NOADB_BIN=definitely-not-a-real-launcher-9f3a"}
	apk := makeSessionApk(t)
	_, stderr, code := runAppCLIWithEnv(t, env, "--runtime", "no-adb", "launch", apk)
	if code != 1 {
		t.Fatalf("launch exit = %d, want 1", code)
	}
	if !strings.Contains(stderr, "requires Android Translation Layer") {
		t.Fatalf("stderr must name the missing runtime: %q", stderr)
	}
}

func TestNoADBParserGuards(t *testing.T) {
	// The in-process no-adb runtime parses like sim...
	c, err := cli.Parse([]string{"--runtime", "no-adb", "launch", "demo.apk"})
	if err != nil || c.Runtime != cli.RuntimeNoADB || c.Verb != cli.VerbLaunch {
		t.Fatalf("launch parse = %+v, %v", c, err)
	}

	// ...and is refused where only session runtimes make sense.
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"devices", []string{"--runtime", "no-adb", "devices"}, "adb runtime only"},
		{"session attach", []string{"--runtime", "no-adb", "snapshot", "--session", "s1"}, "runtime daemon"},
		{"session launch", []string{"launch", "demo.apk", "--runtime", "no-adb", "--session", "s1"}, "in-process runtime"},
		{"serial", []string{"--runtime", "no-adb", "--serial", "x", "snapshot"}, "--serial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cli.Parse(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse(%v) = %v, want %q", tc.args, err, tc.want)
			}
		})
	}
}
