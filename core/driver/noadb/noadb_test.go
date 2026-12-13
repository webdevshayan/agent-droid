//go:build unix

package noadb_test

// The no-adb runtime through its public contract: the launch handshake
// against a real child process (this test binary re-executing itself as
// the reference hook peer), re-attach across driver instances, the shared
// ref pipeline, and the never-panic error contract. White-box coverage of
// the translation and address-generation internals lives in
// internals_test.go.

import (
        "bufio"
        "encoding/json"
        "errors"
        "image/png"
        "net"
        "os"
        "os/exec"
        "path/filepath"
        "strings"
        "syscall"
        "testing"
        "time"

        "github.com/webdevshayan/agent-droid/core/driver/atlhook"
        "github.com/webdevshayan/agent-droid/core/driver/noadb"
        "github.com/webdevshayan/agent-droid/core/snapshot"
)

// TestMain doubles as the runtime launcher: with AGENTDROID_NOADB_TEST_PEER
// set, this binary starts as the reference hook peer — the stand-in for an
// Android Translation Layer launcher with its driver hook enabled.
func TestMain(m *testing.M) {
        if os.Getenv(peerEnvFlag) == "1" {
                os.Exit(atlhook.Main(os.Args[1:]))
        }
        os.Exit(m.Run())
}

// peerEnvFlag switches a re-exec'd test binary into hook-peer mode.
const peerEnvFlag = "AGENTDROID_NOADB_TEST_PEER"

// peerEnv points the driver at this test binary as the launcher: the child
// re-enters the hook peer with the {hook} and {apk} arguments. State is
// per-test so runs never share sessions.
func peerEnv(t *testing.T) {
        t.Helper()
        exe, err := os.Executable()
        if err != nil {
                t.Fatalf("resolve test binary: %v", err)
        }
        // A stub `import` on the PATH: Launch pins the hook's screenshot
        // binary into the launcher environment whenever the CLI can resolve
        // one, and the resolution must work on hosts (CI runners) where no
        // real ImageMagick exists.
        stub := t.TempDir()
        if err := os.WriteFile(filepath.Join(stub, "import"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
                t.Fatalf("write import stub: %v", err)
        }
        t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))
        t.Setenv(peerEnvFlag, "1")
        t.Setenv(noadb.EnvBin, exe)
        t.Setenv(noadb.EnvArgs, "{hook} {apk}")
        t.Setenv(noadb.EnvState, filepath.Join(t.TempDir(), "noadb-state.json"))
}

// demoAPK writes the synthetic APK the CLI smoke and the session tests use:
// a PK-header payload, enough for the accessibility rules to accept it.
func demoAPK(t *testing.T) string {
        t.Helper()
        p := filepath.Join(t.TempDir(), "demo.apk")
        if err := os.WriteFile(p, []byte("PK\x03\x04 demo payload"), 0o644); err != nil {
                t.Fatalf("write apk: %v", err)
        }
        return p
}

// stateFile mirrors the documented session state schema for assertions on
// what Launch persisted.
type stateFile struct {
        Version int    `json:"version"`
        PID     int    `json:"pid"`
        Hook    string `json:"hook"`
        HookDir string `json:"hook_dir,omitempty"`
        APK     string `json:"apk"`
        LogPath string `json:"log"`
        Token   string `json:"token,omitempty"`
}

func readStateFile(t *testing.T) stateFile {
        t.Helper()
        data, err := os.ReadFile(os.Getenv(noadb.EnvState))
        if err != nil {
                t.Fatalf("read state file: %v", err)
        }
        var s stateFile
        if err := json.Unmarshal(data, &s); err != nil {
                t.Fatalf("decode state file: %v", err)
        }
        return s
}

func writeStateFile(t *testing.T, s stateFile) {
        t.Helper()
        data, err := json.Marshal(s)
        if err != nil {
                t.Fatal(err)
        }
        if err := os.WriteFile(os.Getenv(noadb.EnvState), data, 0o600); err != nil {
                t.Fatal(err)
        }
}

func stateFileMissing(t *testing.T) bool {
        t.Helper()
        _, err := os.Stat(os.Getenv(noadb.EnvState))
        return os.IsNotExist(err)
}

func TestNoSessionEveryMethodDegradesCleanly(t *testing.T) {
        peerEnv(t)
        r := noadb.Open()

        if _, err := r.Dump(); err == nil || !strings.Contains(err.Error(), "no no-adb app running") {
                t.Fatalf("Dump without session = %v", err)
        }
        if err := r.Tap(540, 260); err == nil || !strings.Contains(err.Error(), "no no-adb app running") {
                t.Fatalf("Tap without session = %v", err)
        }
        if err := r.Type("x"); err == nil {
                t.Fatal("Type without session must fail")
        }
        if err := r.Swipe(0, 0, 1, 1, 10); err == nil {
                t.Fatal("Swipe without session must fail")
        }
        if err := r.Key(4); err == nil {
                t.Fatal("Key without session must fail")
        }
        if _, err := r.Screenshot(); err == nil {
                t.Fatal("Screenshot without session must fail")
        }
        if err := r.Close(); err == nil || !strings.Contains(err.Error(), "no no-adb app running") {
                t.Fatalf("Close without session = %v", err)
        }
        if _, err := r.Devices(); err == nil || !strings.Contains(err.Error(), "adb runtime only") {
                t.Fatalf("Devices = %v", err)
        }
}

func TestLaunchValidations(t *testing.T) {
        peerEnv(t)

        if err := noadb.Open().Launch("demo.exe"); err == nil || !strings.Contains(err.Error(), ".apk") {
                t.Fatalf("non-APK launch = %v", err)
        }
        if err := noadb.Open().Launch(filepath.Join(t.TempDir(), "missing.apk")); err == nil ||
                !strings.Contains(err.Error(), "apk not accessible") {
                t.Fatalf("missing APK launch = %v", err)
        }

        t.Setenv(noadb.EnvBin, "definitely-not-a-real-launcher-9f3a")
        err := noadb.Open().Launch(demoAPK(t))
        if !errors.Is(err, noadb.ErrATLMissing) {
                t.Fatalf("missing launcher = %v, want ErrATLMissing", err)
        }
        if !strings.Contains(err.Error(), "Android Translation Layer") {
                t.Fatalf("missing launcher error must name the cure: %v", err)
        }
}

func TestLaunchRejectsTemplateWithoutAPK(t *testing.T) {
        peerEnv(t)
        t.Setenv(noadb.EnvArgs, "--verbose --hook {hook}")
        if err := noadb.Open().Launch(demoAPK(t)); !errors.Is(err, noadb.ErrArgsTemplate) {
                t.Fatalf("template without {apk} = %v, want ErrArgsTemplate", err)
        }
}

func TestLifecycleLaunchDumpTapTypeScreenshotClose(t *testing.T) {
        peerEnv(t)
        r := noadb.Open()
        if err := r.Launch(demoAPK(t)); err != nil {
                t.Fatalf("Launch: %v", err)
        }
        // A failed assertion mid-lifecycle must not leak the runtime process:
        // best-effort close, a no-op once the session is already closed.
        t.Cleanup(func() { _ = r.Close() })

        // The state file must carry the live PID and the hook address so the
        // next agentdroid process can re-attach, plus where the runtime's own
        // logs went.
        st := readStateFile(t)
        if st.PID <= 0 || !strings.HasSuffix(st.Hook, "hook.sock") || !strings.Contains(st.Hook, "agentdroid-noadb-") {
                t.Fatalf("state after launch = %+v", st)
        }
        if st.LogPath == "" {
                t.Fatal("launch must persist the runtime log path")
        }
        if syscall.Kill(st.PID, 0) != nil {
                t.Fatalf("runtime pid %d must be alive after launch", st.PID)
        }

        raw, err := r.Dump()
        if err != nil {
                t.Fatalf("Dump: %v", err)
        }
        for _, want := range []string{"<hierarchy", "Sign in", `bounds="[340,400][740,520]"`} {
                if !strings.Contains(string(raw), want) {
                        t.Fatalf("dump missing %q:\n%s", want, raw)
                }
        }

        // Refs flow through the shared pipeline exactly as with a device:
        // root frame, title, username field, sign-in and about buttons.
        els, err := snapshot.Parse(raw)
        if err != nil {
                t.Fatalf("snapshot parse: %v", err)
        }
        if len(els) != 5 {
                t.Fatalf("elements = %d, want 5:\n%s", len(els), raw)
        }
        field, err := snapshot.Resolve(els, "@e3")
        if err != nil {
                t.Fatalf("resolve @e3: %v", err)
        }
        x, y := field.Bounds.Center()

        // Tap focuses the field, typing lands there — the device contract.
        if err := r.Tap(x, y); err != nil {
                t.Fatalf("Tap: %v", err)
        }
        if err := r.Type("hi there"); err != nil {
                t.Fatalf("Type: %v", err)
        }
        raw, err = r.Dump()
        if err != nil {
                t.Fatalf("Dump after typing: %v", err)
        }
        if !strings.Contains(string(raw), `text="hi there"`) {
                t.Fatalf("typed text missing from the field:\n%s", raw)
        }

        // Sign in moves to the welcome screen, which echoes the typed name.
        signin, err := snapshot.Resolve(els, "@e4")
        if err != nil {
                t.Fatalf("resolve @e4: %v", err)
        }
        sx, sy := signin.Bounds.Center()
        if err := r.Tap(sx, sy); err != nil {
                t.Fatalf("Tap sign in: %v", err)
        }
        raw, err = r.Dump()
        if err != nil {
                t.Fatalf("Dump after sign in: %v", err)
        }
        if !strings.Contains(string(raw), "Welcome, hi there") {
                t.Fatalf("typed text lost on the welcome screen:\n%s", raw)
        }

        // BACK restores the main screen; the gesture surface accepts a swipe.
        if err := r.Key(4); err != nil {
                t.Fatalf("Key BACK: %v", err)
        }
        raw, _ = r.Dump()
        if !strings.Contains(string(raw), "Sign in") {
                t.Fatalf("BACK did not restore the main screen:\n%s", raw)
        }

        if err := r.Swipe(0, 0, 1080, 2400, 300); err != nil {
                t.Fatalf("Swipe: %v", err)
        }

        shot, err := r.Screenshot()
        if err != nil {
                t.Fatalf("Screenshot: %v", err)
        }
        cfg, err := png.DecodeConfig(strings.NewReader(string(shot)))
        if err != nil {
                t.Fatalf("screenshot not a PNG: %v", err)
        }
        if cfg.Width != 1080 || cfg.Height != 2400 {
                t.Fatalf("screenshot = %dx%d, want 1080x2400", cfg.Width, cfg.Height)
        }

        if err := r.Close(); err != nil {
                t.Fatalf("Close: %v", err)
        }
        if !stateFileMissing(t) {
                t.Fatal("state file must be gone after close")
        }
        if syscall.Kill(st.PID, 0) == nil {
                t.Fatal("the runtime process must be reaped after close")
        }
        if err := r.Close(); err == nil || !strings.Contains(err.Error(), "no no-adb app running") {
                t.Fatalf("second close = %v", err)
        }
}

func TestReattachAcrossDriverInstances(t *testing.T) {
        peerEnv(t)
        r1 := noadb.Open()
        if err := r1.Launch(demoAPK(t)); err != nil {
                t.Fatalf("Launch: %v", err)
        }
        t.Cleanup(func() { _ = r1.Close() })

        // A fresh process would Open() its own view of the same state file;
        // everything must work through it without a new launch.
        r2 := noadb.Open()
        raw, err := r2.Dump()
        if err != nil {
                t.Fatalf("Dump via re-attached driver: %v", err)
        }
        if !strings.Contains(string(raw), "Demo App") {
                t.Fatalf("re-attached dump missing the app:\n%s", raw)
        }
        if err := r2.Tap(540, 260); err != nil {
                t.Fatalf("Tap via re-attached driver: %v", err)
        }
        if err := r2.Type("persisted"); err != nil {
                t.Fatalf("Type via re-attached driver: %v", err)
        }

        // The state lives in the runtime process, so both driver instances
        // observe the same app.
        raw, err = r1.Dump()
        if err != nil {
                t.Fatalf("Dump via original driver: %v", err)
        }
        if !strings.Contains(string(raw), "persisted") {
                t.Fatalf("state not shared with the original driver:\n%s", raw)
        }

        if err := r2.Close(); err != nil {
                t.Fatalf("Close via re-attached driver: %v", err)
        }
        // The peer exits on close; inside the process that launched it it may
        // linger for one scheduling instant as an unreaped zombie (the parent
        // here is the test process — a real re-attaching CLI process would see
        // the launcher re-parented and reaped by init immediately). The
        // no-session error must arrive as soon as the runtime is truly gone.
        deadline := time.Now().Add(3 * time.Second)
        for {
                _, err := r1.Dump()
                if err != nil && strings.Contains(err.Error(), "no no-adb app running") {
                        break
                }
                if time.Now().After(deadline) {
                        t.Fatalf("Dump after close = %v, want the no-session error", err)
                }
                time.Sleep(20 * time.Millisecond)
        }
}

func TestDoubleLaunchRejected(t *testing.T) {
        peerEnv(t)
        r := noadb.Open()
        if err := r.Launch(demoAPK(t)); err != nil {
                t.Fatalf("Launch: %v", err)
        }
        t.Cleanup(func() { _ = r.Close() })
        err := r.Launch(demoAPK(t))
        if err == nil || !strings.Contains(err.Error(), "already running") {
                t.Fatalf("second launch = %v, want an already-running error", err)
        }
        if err := r.Close(); err != nil {
                t.Fatalf("Close: %v", err)
        }
}

func TestStaleStateReadsAsNoSession(t *testing.T) {
        peerEnv(t)
        // A launcher that crashed without close leaves its state behind; the
        // liveness check must turn that into the standard no-session errors.
        dead := exec.Command("true")
        if err := dead.Run(); err != nil {
                t.Fatalf("probe child: %v", err)
        }
        writeStateFile(t, stateFile{Version: 1, PID: dead.Process.Pid,
                Hook: noadb.HookAddrPrefix + "deadbeef", APK: "demo.apk"})
        r := noadb.Open()
        if _, err := r.Dump(); err == nil || !strings.Contains(err.Error(), "no no-adb app running") {
                t.Fatalf("Dump on stale state = %v", err)
        }
        if err := os.Remove(os.Getenv(noadb.EnvState)); err != nil {
                t.Fatal(err)
        }
}

func TestLaunchOverStaleStateSucceeds(t *testing.T) {
        peerEnv(t)
        dead := exec.Command("true")
        if err := dead.Run(); err != nil {
                t.Fatal(err)
        }
        writeStateFile(t, stateFile{Version: 1, PID: dead.Process.Pid,
                Hook: noadb.HookAddrPrefix + "deadbeef", APK: "old.apk"})
        r := noadb.Open()
        if err := r.Launch(demoAPK(t)); err != nil {
                t.Fatalf("launch over stale state = %v, want success", err)
        }
        if err := r.Close(); err != nil {
                t.Fatalf("Close: %v", err)
        }
}

func TestCloseRemovesTheHookDir(t *testing.T) {
        // Close must clean up the per-launch socket directory, not just the
        // state file: the dir is driver-created (0700) and would otherwise
        // leak one directory per launch. The graceful close walks the real
        // filesystem hook socket on the way down.
        peerEnv(t)
        hookDir := filepath.Join(t.TempDir(), "agentdroid-noadb-test")
        if err := os.MkdirAll(hookDir, 0o700); err != nil {
                t.Fatal(err)
        }
        sock := filepath.Join(hookDir, "hook.sock")
        ln, err := net.Listen("unix", sock)
        if err != nil {
                t.Fatalf("listen: %v", err)
        }
        hookDone := make(chan struct{})
        go func() {
                defer close(hookDone)
                for {
                        conn, err := ln.Accept()
                        if err != nil {
                                return
                        }
                        // Drain the handshake (hello AND request) before answering:
                        // closing a unix socket that still holds unread peer data sends
                        // the reset, which can flush the response line before the client
                        // reads it - the client would report a dropped connection
                        // instead of the ok response this fixture exists to deliver.
                        r := bufio.NewReader(conn)
                        _, _, _ = r.ReadLine()
                        _, _, _ = r.ReadLine()
                        _, _ = conn.Write([]byte("{\"ok\":true}\n"))
                        conn.Close()
                }
        }()
        t.Cleanup(func() { ln.Close() })

        // A launcher stand-in in its own process group whose argv carries the
        // APK path: the recorded PID passes the identity check, so Close takes
        // the verified-kill branch against the sleeper only — never this test
        // process or its group.
        apk := demoAPK(t)
        sleeper := exec.Command("sh", "-c", "exec sleep 30", apk)
        sleeper.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
        if err := sleeper.Start(); err != nil {
                t.Fatalf("start sleeper: %v", err)
        }
        t.Cleanup(func() {
                _ = syscall.Kill(-sleeper.Process.Pid, syscall.SIGKILL)
                _ = sleeper.Wait()
        })

        writeStateFile(t, stateFile{Version: 1, PID: sleeper.Process.Pid,
                Hook: sock, HookDir: hookDir, APK: apk})
        r := noadb.Open()
        if err := r.Close(); err != nil {
                t.Fatalf("Close: %v", err)
        }
        if _, err := os.Stat(hookDir); !os.IsNotExist(err) {
                t.Fatalf("Close must remove the hook dir %s (stat err: %v)", hookDir, err)
        }
        if !stateFileMissing(t) {
                t.Fatal("Close must remove the state file")
        }
        select {
        case <-hookDone:
        default:
        }
}

// cannedHook serves exactly one canned response per connection — the
// stand-in for a runtime hook that misbehaves. It speaks the hook wire
// contract end to end: hello handshake, then the request line, then the
// answer — so the client's request write can never land on a socket the
// double already closed (the broken-pipe flake the race lane caught).
func startCannedHook(t *testing.T, resp *noadb.HookResponse) net.Listener {
        t.Helper()
        ln, err := net.Listen("unix", noadb.HookAddrPrefix+"canned-"+filepath.Base(t.Name()))
        if err != nil {
                t.Fatalf("listen: %v", err)
        }
        t.Cleanup(func() { ln.Close() })
        go func() {
                for {
                        conn, err := ln.Accept()
                        if err != nil {
                                return
                        }
                        // Drain the handshake (hello AND request) before answering:
                        // replying before the client has written would make the client's
                        // write land on a closed socket, and closing with the request
                        // unread would reset-flush the response - both test artifacts,
                        // not hook behavior.
                        r := bufio.NewReader(conn)
                        _, _, _ = r.ReadLine()
                        _, _, _ = r.ReadLine()
                        line, _ := json.Marshal(resp)
                        _, _ = conn.Write(append(line, '\n'))
                        conn.Close()
                }
        }()
        return ln
}

// fakeSession plants a state file pointing at a live PID (this test
// process) and a canned hook, so a driver instance believes a session is
// up without spawning anything.
func fakeSession(t *testing.T, hookAddr string) {
        t.Helper()
        peerEnv(t)
        writeStateFile(t, stateFile{Version: 1, PID: os.Getpid(), Hook: hookAddr, APK: "demo.apk"})
        t.Cleanup(func() { _ = os.Remove(os.Getenv(noadb.EnvState)) })
}

func TestHookErrorsSurfaceTheRuntimeExplanation(t *testing.T) {
        ln := startCannedHook(t, &noadb.HookResponse{OK: false, Error: "app crashed"})
        fakeSession(t, ln.Addr().String())

        _, err := noadb.Open().Dump()
        if err == nil || !strings.Contains(err.Error(), "app crashed") {
                t.Fatalf("Dump = %v, want the hook's own explanation", err)
        }
        if err := noadb.Open().Tap(1, 1); err == nil || !strings.Contains(err.Error(), "app crashed") {
                t.Fatalf("Tap = %v", err)
        }
        if err := noadb.Open().Key(4); err == nil {
                t.Fatal("Key must surface hook errors")
        }
}

func TestScreenshotRejectsNonPNGFrames(t *testing.T) {
        ln := startCannedHook(t, &noadb.HookResponse{OK: true, PNG: []byte("definitely not a png")})
        fakeSession(t, ln.Addr().String())

        _, err := noadb.Open().Screenshot()
        if err == nil || !strings.Contains(err.Error(), "not a decodable PNG") {
                t.Fatalf("Screenshot = %v, want a decode failure", err)
        }
}

func TestScreenshotRejectsEmptyFrames(t *testing.T) {
        ln := startCannedHook(t, &noadb.HookResponse{OK: true})
        fakeSession(t, ln.Addr().String())

        _, err := noadb.Open().Screenshot()
        if err == nil || !strings.Contains(err.Error(), "no image data") {
                t.Fatalf("Screenshot = %v", err)
        }
}

func TestSnapshotRejectsTreelessResponses(t *testing.T) {
        ln := startCannedHook(t, &noadb.HookResponse{OK: true})
        fakeSession(t, ln.Addr().String())

        _, err := noadb.Open().Dump()
        if err == nil || !strings.Contains(err.Error(), "no view tree") {
                t.Fatalf("Dump = %v", err)
        }
}

func TestInputValidationBeforeAnySessionWork(t *testing.T) {
        peerEnv(t) // no session — validation errors must fire first anyway
        r := noadb.Open()

        if err := r.Tap(-1, 0); err == nil || !strings.Contains(err.Error(), "out of range") {
                t.Fatalf("Tap(-1,0) = %v", err)
        }
        if err := r.Tap(0, noadb.MaxCoord+1); err == nil {
                t.Fatal("Tap over the coordinate cap must fail")
        }
        if err := r.Type(""); err == nil || !strings.Contains(err.Error(), "empty") {
                t.Fatalf("Type empty = %v", err)
        }
        if err := r.Type(strings.Repeat("x", noadb.MaxTextLen+1)); err == nil ||
                !strings.Contains(err.Error(), "over the") {
                t.Fatalf("Type oversized = %v", err)
        }
        if err := r.Swipe(-1, 0, 1, 1, 10); err == nil {
                t.Fatal("Swipe with a negative coordinate must fail")
        }
        if err := r.Swipe(0, 0, 1, 1, -1); err == nil ||
                !strings.Contains(err.Error(), "duration") {
                t.Fatalf("Swipe negative duration = %v", err)
        }
        if err := r.Swipe(0, 0, 1, 1, noadb.MaxSwipeMS+1); err == nil {
                t.Fatal("Swipe over the duration cap must fail")
        }
        if err := r.Key(-1); err == nil || !strings.Contains(err.Error(), "keycode") {
                t.Fatalf("Key(-1) = %v", err)
        }
        if err := r.Key(noadb.MaxKey + 1); err == nil {
                t.Fatal("Key over the keycode cap must fail")
        }
}

// ---------- hook authentication (review findings: R2 major 1, R1 minor 4) ----------
// The hook is the automation surface of a running app. The reviewed trust
// boundary — only whoever launched the runtime (or read the 0600 state
// file) may drive it — needs a per-launch token: the driver mints one at
// launch, hands it to the launcher through its environment (owner-readable
// only), and every hook connection must present it in a first-line hello
// handshake before any op is served.

func isHexToken(s string) bool {
        if len(s) < 32 {
                return false
        }
        for _, c := range s {
                if !strings.ContainsRune("0123456789abcdef", c) {
                        return false
                }
        }
        return true
}

func TestLaunchMintsAndPersistsHookToken(t *testing.T) {
        peerEnv(t)
        r := noadb.Open()
        if err := r.Launch(demoAPK(t)); err != nil {
                t.Fatalf("Launch: %v", err)
        }
        t.Cleanup(func() { _ = r.Close() })

        st := readStateFile(t)
        if st.Token == "" {
                t.Fatal("launch must mint and persist a hook token in the state file")
        }
        if !isHexToken(st.Token) {
                t.Fatalf("hook token = %q, want at least 32 lowercase hex chars (128 bits)", st.Token)
        }
}

func TestHookRejectsRequestsBeforeHelloHandshake(t *testing.T) {
        peerEnv(t)
        r := noadb.Open()
        if err := r.Launch(demoAPK(t)); err != nil {
                t.Fatalf("Launch: %v", err)
        }
        t.Cleanup(func() { _ = r.Close() })
        st := readStateFile(t)

        conn, err := net.DialTimeout("unix", st.Hook, 2*time.Second)
        if err != nil {
                t.Fatalf("dial hook: %v", err)
        }
        defer conn.Close()
        if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
                t.Fatal(err)
        }
        // An op sent before the hello handshake must never be served — not with
        // a tree, not with anything that looks like success.
        if _, err := conn.Write([]byte(`{"op":"snapshot"}` + "\n")); err != nil {
                t.Fatalf("write op without hello: %v", err)
        }
        sc := bufio.NewScanner(conn)
        if !sc.Scan() {
                t.Fatal("hook closed the connection without an authentication error reply")
        }
        var resp noadb.HookResponse
        if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
                t.Fatalf("decode reply %q: %v", sc.Bytes(), err)
        }
        if resp.OK || resp.Error == "" || !strings.Contains(resp.Error, "hello") {
                t.Fatalf("unauthenticated op = %+v, want a failed reply naming the hello handshake", resp)
        }
}

// ---------- launcher log hygiene (review finding: R1 minor 1) ----------

func TestCloseRemovesLauncherLog(t *testing.T) {
        peerEnv(t)
        r := noadb.Open()
        if err := r.Launch(demoAPK(t)); err != nil {
                t.Fatalf("Launch: %v", err)
        }
        st := readStateFile(t)
        if st.LogPath == "" {
                t.Fatal("launch must persist the runtime log path")
        }
        if _, err := os.Stat(st.LogPath); err != nil {
                t.Fatalf("launcher log missing while the session runs: %v", err)
        }
        if err := r.Close(); err != nil {
                t.Fatalf("Close: %v", err)
        }
        // Every launch→close cycle used to leak one 0600 log file in the OS
        // temp dir, forever.
        if _, err := os.Stat(st.LogPath); !os.IsNotExist(err) {
                t.Fatalf("Close must remove the launcher log %s (stat err: %v)", st.LogPath, err)
        }
}

// ---------- absolute APK identity in state (review finding: R1 minor 3) ----------

func TestLaunchPersistsAbsoluteAPKPath(t *testing.T) {
        peerEnv(t)
        dir := t.TempDir()
        if err := os.WriteFile(filepath.Join(dir, "demo.apk"), []byte("PK\x03\x04 demo payload"), 0o644); err != nil {
                t.Fatal(err)
        }
        oldWD, err := os.Getwd()
        if err != nil {
                t.Fatal(err)
        }
        if err := os.Chdir(dir); err != nil {
                t.Fatal(err)
        }
        t.Cleanup(func() { _ = os.Chdir(oldWD) })

        r := noadb.Open()
        if err := r.Launch("demo.apk"); err != nil {
                t.Fatalf("Launch relative: %v", err)
        }
        t.Cleanup(func() { _ = r.Close() })

        st := readStateFile(t)
        if !filepath.IsAbs(st.APK) {
                t.Fatalf("state APK = %q, want the resolved absolute path — the PID-reuse check matches whole argv elements", st.APK)
        }
}

// TestCannedHookNeverAnswersTheHelloHandshake pins the wire contract on the
// canned double: it must consume the hello handshake and block on the
// request line — answering or closing on the hello alone makes callHook's
// request write race the double's close, the broken-pipe flake the race
// lane caught (CI race-short red on the winedroid-driver head).
func TestCannedHookNeverAnswersTheHelloHandshake(t *testing.T) {
        ln := startCannedHook(t, &noadb.HookResponse{OK: true})
        conn, err := net.Dial("unix", ln.Addr().String())
        if err != nil {
                t.Fatalf("dial the double: %v", err)
        }
        defer conn.Close()
        hello := []byte("{\"op\":\"hello\",\"token\":\"t\"}\n")
        if _, err := conn.Write(hello); err != nil {
                t.Fatalf("write hello: %v", err)
        }
        if err := conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
                t.Fatalf("set read deadline: %v", err)
        }
        buf := make([]byte, 4096)
        n, rerr := conn.Read(buf)
        if rerr != nil && !os.IsTimeout(rerr) {
                t.Fatalf("startCannedHook closed the connection on the hello handshake")
        }
        if n > 0 {
                t.Fatalf("startCannedHook answered the hello handshake with %q", buf[:n])
        }
}
