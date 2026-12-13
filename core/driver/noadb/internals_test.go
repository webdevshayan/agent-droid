//go:build unix

package noadb

// White-box coverage for the pieces the exported surface cannot reach:
// view-tree translation rules and the hook address generator. The
// black-box lifecycle suite lives in noadb_test.go (package noadb_test),
// which drives the runtime through its public contract.

import (
        "bufio"
        "fmt"
        "net"
        "os"
        "os/exec"
        "path/filepath"
        "strings"
        "syscall"
        "testing"
        "time"

        "github.com/webdevshayan/agent-droid/core/internal/uitree"
)

func TestTranslationPrunesBoundlessLeaves(t *testing.T) {
        root := &uitree.Node{
                Class:  "android.widget.FrameLayout",
                Bounds: uitree.Bounds{0, 0, 100, 200},
                Children: []*uitree.Node{
                        // A measured, interesting child must survive.
                        {Class: "android.widget.Button", Text: "Go", Bounds: uitree.Bounds{10, 10, 40, 20}},
                        // A widget the runtime could not place: no bounds, no ref.
                        {Class: "android.widget.TextView", Text: "unplaced"},
                        // A container without its own geometry stays because its
                        // children are measurable.
                        {Class: "android.widget.LinearLayout", Bounds: uitree.Bounds{0, 0, 0, 0},
                                Children: []*uitree.Node{
                                        {Class: "android.widget.Button", Text: "Deep", Bounds: uitree.Bounds{5, 5, 30, 15}},
                                }},
                        // A boundless leaf with no children anywhere below it goes.
                        {Class: "android.widget.View", Bounds: uitree.Bounds{0, 0, 0, 0}},
                },
        }
        pruned := pruneBoundless(root)
        if err := uitree.Validate(pruned); err != nil {
                t.Fatalf("pruned tree invalid: %v", err)
        }
        raw, err := uitree.XML(pruned)
        if err != nil {
                t.Fatalf("render: %v", err)
        }
        out := string(raw)
        if !strings.Contains(out, `text="Go"`) || !strings.Contains(out, `text="Deep"`) {
                t.Fatalf("measured children were dropped:\n%s", out)
        }
        if strings.Contains(out, "unplaced") {
                t.Fatalf("a boundless leaf must not become a ref:\n%s", out)
        }
        if !strings.Contains(out, "LinearLayout") {
                t.Fatalf("a boundless container with measurable children must stay:\n%s", out)
        }
}

func TestTranslationRejectsImpossibleGeometry(t *testing.T) {
        root := &uitree.Node{Class: "root", Bounds: uitree.Bounds{-1, 0, 10, 10}}
        if err := uitree.Validate(root); err == nil {
                t.Fatal("negative origins must fail validation before any XML is rendered")
        }
}

func TestVerifyRuntimePIDChecksTheCommandLine(t *testing.T) {
        apk := "/tmp/demo.apk"

        // A live process whose command line carries the APK is accepted. Two
        // commands keep the shell resident: dash exec-optimizes a single
        // simple command, replacing its own command line (and dropping the
        // APK argument) mid-flight.
        probe := exec.Command("sh", "-c", "sleep 30; sleep 30", apk)
        if err := probe.Start(); err != nil {
                t.Fatalf("start probe: %v", err)
        }
        defer func() {
                probe.Process.Kill()
                probe.Wait()
        }()
        // Between fork and exec the child's /proc cmdline still shows the
        // parent — poll until the child has exec'd instead of racing it.
        deadline := time.Now().Add(2 * time.Second)
        for !verifyRuntimePID(probe.Process.Pid, apk) {
                if time.Now().After(deadline) {
                        t.Fatal("the launcher's own command line must verify")
                }
                time.Sleep(10 * time.Millisecond)
        }

        // A process without the APK on its command line (this test binary) is
        // rejected — the kill must never land on it.
        if verifyRuntimePID(os.Getpid(), apk) {
                t.Fatal("an unrelated process must not verify")
        }
        if verifyRuntimePID(0, apk) || verifyRuntimePID(-1, apk) {
                t.Fatal("non-positive PIDs must not verify")
        }
}

func TestHookIDsAreUniqueAndHex(t *testing.T) {
        a, b := newHookID(), newHookID()
        if a == b {
                t.Fatal("two hook IDs collided")
        }
        if len(a) != 32 {
                t.Fatalf("hook id length = %d, want 32 hex characters (16 random bytes)", len(a))
        }
        for _, id := range []string{a, b} {
                for _, c := range id {
                        isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
                        if !isHex {
                                t.Fatalf("hook id %q is not hex", id)
                        }
                }
        }
}

func TestStatePathDefaultLandsInTheCacheDir(t *testing.T) {
        old, had := os.LookupEnv(EnvState)
        os.Unsetenv(EnvState)
        t.Cleanup(func() {
                if had {
                        os.Setenv(EnvState, old)
                } else {
                        os.Unsetenv(EnvState)
                }
        })
        p := statePath()
        if !strings.Contains(p, "noadb-state.json") {
                t.Fatalf("default state path = %q", p)
        }
}

func TestStatePathFallsBackToTempWithoutAHome(t *testing.T) {
        oldHome, hadHome := os.LookupEnv("HOME")
        oldXDG, hadXDG := os.LookupEnv("XDG_CACHE_HOME")
        os.Unsetenv("HOME")
        os.Unsetenv("XDG_CACHE_HOME")
        os.Unsetenv(EnvState)
        t.Cleanup(func() {
                if hadHome {
                        os.Setenv("HOME", oldHome)
                }
                if hadXDG {
                        os.Setenv("XDG_CACHE_HOME", oldXDG)
                }
                os.Unsetenv(EnvState)
        })
        // Headless containers without a HOME must not crash the driver: the
        // state path degrades into the OS temp dir.
        if p := statePath(); !strings.HasPrefix(p, os.TempDir()) {
                t.Fatalf("state path without a cache dir = %q, want it under %s", p, os.TempDir())
        }
}

func TestStateLockDegradesGracefullyWhenFilesFail(t *testing.T) {
        dir := t.TempDir()
        // A directory at the lock path: opening the lock file must fail and
        // the lock must degrade to nil, not crash the command.
        blocker := filepath.Join(dir, "state.json.lock")
        if err := os.MkdirAll(blocker, 0o700); err != nil {
                t.Fatal(err)
        }
        if l := acquireStateLock(filepath.Join(dir, "state.json")); l != nil {
                t.Fatal("a lock path that cannot be opened must degrade to nil")
        }
        // A state path under a FILE: creating the lock's parent fails too.
        file := filepath.Join(dir, "blocker2")
        if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
                t.Fatal(err)
        }
        if l := acquireStateLock(filepath.Join(file, "state.json")); l != nil {
                t.Fatal("an uncreatable lock parent must degrade to nil")
        }
}

func TestHookErrorOnFailHandlesMissingResponses(t *testing.T) {
        if err := hookErrorOnFail(nil); err == nil {
                t.Fatal("a nil response must be an error, not a success")
        }
}

// spawnSleeper starts a long-lived child in its own process group and
// returns a reap func.
func spawnSleeper(t *testing.T, script string) (*exec.Cmd, <-chan error, func()) {
        t.Helper()
        cmd := exec.Command("sh", "-c", script)
        cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
        if err := cmd.Start(); err != nil {
                t.Fatalf("start sleeper: %v", err)
        }
        exited := make(chan error, 1)
        go func() { exited <- cmd.Wait() }()
        return cmd, exited, func() {
                select {
                case <-exited:
                case <-time.After(3 * time.Second):
                        _ = cmd.Process.Kill()
                }
        }
}

func TestStopAttachedTerminatesTheProcessGroup(t *testing.T) {
        cmd, exited, reap := spawnSleeper(t, "sleep 30; sleep 30")
        defer reap()
        pid := cmd.Process.Pid
        if !pidAlive(pid) {
                t.Fatal("sleeper must be alive before the stop")
        }
        stopAttached(pid)
        select {
        case <-exited:
        case <-time.After(3 * time.Second):
                t.Fatal("stopAttached must terminate the process group")
        }
}

func TestStopAttachedEscalatesToSIGKILL(t *testing.T) {
        cmd, exited, reap := spawnSleeper(t, "trap '' TERM; sleep 30; sleep 30")
        defer reap()
        pid := cmd.Process.Pid
        stopAttached(pid) // TERM is trapped; the escalation ladder SIGKILLs
        select {
        case <-exited:
        case <-time.After(6 * time.Second):
                t.Fatal("SIGKILL escalation must terminate the trapped process group")
        }
        _ = pid
}

func TestStopChildEscalatesToSIGKILL(t *testing.T) {
        // A trailing builtin keeps the shell resident: dash exec-optimizes a
        // script ending in a simple command, which would drop the trap.
        cmd, exited, reap := spawnSleeper(t, "trap '' TERM; sleep 30; :")
        defer reap()
        // stopChild consumes the reaper result itself: when it returns, the
        // child is reaped, TERM-trapping or not.
        stopChild(cmd, exited)
        if pidAlive(cmd.Process.Pid) {
                t.Fatal("stopChild must reap even a TERM-trapping child")
        }
}

func TestStopChildReturnsImmediatelyForACompliantChild(t *testing.T) {
        cmd, exited, reap := spawnSleeper(t, "sleep 30")
        defer reap()
        stopChild(cmd, exited) // TERM is honored; the fast path reaps at once
        if pidAlive(cmd.Process.Pid) {
                t.Fatal("a TERM-compliant child must be gone when stopChild returns")
        }
}

func TestStopChildWithAConsumedExitResult(t *testing.T) {
        // An earlier awaitHook may have consumed the reaper result before
        // stopChild runs (the child died while the hook was still being
        // awaited). The bounded reap must then recognize the dead PID, drain
        // the channel defensively and return — never hang, never double-reap.
        cmd, exited, reap := spawnSleeper(t, "trap '' TERM; sleep 30; :")
        defer reap()
        _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
        <-exited // consumed elsewhere, exactly like the awaitHook race
        stopChild(cmd, exited)
        if pidAlive(cmd.Process.Pid) {
                t.Fatal("a dead child must be recognized as reaped")
        }
}

func TestAwaitHookReportsAnExitedLauncher(t *testing.T) {
        cmd := exec.Command("true")
        if err := cmd.Start(); err != nil {
                t.Fatal(err)
        }
        exited := make(chan error, 1)
        go func() { exited <- cmd.Wait() }()
        err := awaitHook(HookAddrPrefix+"never-opens", cmd, exited)
        if err == nil || !strings.Contains(err.Error(), "exited before its driver hook became reachable") {
                t.Fatalf("awaitHook = %v, want the exited-launcher error", err)
        }
}

// swallowHook accepts connections, consumes the hello handshake and the
// request line (the real hook reads both before it would answer), and
// closes without ever answering — the client must then see a clean EOF on
// the response read, never a reset from a socket the double closed while
// the client was still writing.
func swallowHook(t *testing.T) net.Listener {
        t.Helper()
        ln, err := net.Listen("unix", HookAddrPrefix+"swallow")
        if err != nil {
                t.Fatal(err)
        }
        t.Cleanup(func() { ln.Close() })
        go func() {
                for {
                        conn, err := ln.Accept()
                        if err != nil {
                                return
                        }
                        buf := bufio.NewReader(conn)
                        _, _, _ = buf.ReadLine() // hello handshake — consumed, never answered
                        _, _, _ = buf.ReadLine() // the request line itself
                        conn.Close()
                }
        }()
        return ln
}

// garbageHook accepts connections, consumes the handshake, and answers one
// malformed line before closing gracefully. The handshake reads matter: a
// close with unread peer data in the receive queue sends the unix reset,
// which flushes the garbage line before the client can read it - the client
// would then see the silent-close class instead of the decode failure this
// test pins. A hook that answered garbage and closed with a drained receive
// queue delivers the line cleanly and the client reports the decode failure;
// the reset variant is resetHook's contract.
func garbageHook(t *testing.T) net.Listener {
        t.Helper()
        ln, err := net.Listen("unix", HookAddrPrefix+"garbage")
        if err != nil {
                t.Fatal(err)
        }
        t.Cleanup(func() { ln.Close() })
        go func() {
                for {
                        conn, err := ln.Accept()
                        if err != nil {
                                return
                        }
                        readOneLine(conn) // hello
                        readOneLine(conn) // request - drain the receive queue
                        conn.Write([]byte("this is not json\n"))
                        conn.Close()
                }
        }()
        return ln
}

func TestCallHookReportsAConnectionClosedWithoutAnAnswer(t *testing.T) {
        ln := swallowHook(t)
        _, err := callHook(ln.Addr().String(), "some-token", HookRequest{Op: HookOpSnapshot}, 3*time.Second)
        if err == nil || !strings.Contains(err.Error(), "closed the connection before answering") {
                t.Fatalf("callHook = %v, want the silent-close error", err)
        }
}

// resetHook reads the hello, waits for the request line to ARRIVE at the
// kernel (MSG_PEEK — nothing consumed), and then closes the socket with that
// request still unread. Closing a unix socket that holds unread peer data is
// what produces ECONNRESET on the client — the exact error the CI race-short
// lane surfaced under scheduler timing. MSG_PEEK makes it deterministic: the
// request always sits unread in the receive queue before the close, so the
// reset always lands on the client, whether the kernel surfaces it on the
// request write or the response read. The contract under test: a connection
// that dies mid-handshake with no answer is one protocol event regardless of
// the kernel error class (reset vs graceful EOF) — it must report the
// silent-close error, not leak the raw syscall.
func resetHook(t *testing.T) net.Listener {
        t.Helper()
        ln, err := net.Listen("unix", HookAddrPrefix+"reset")
        if err != nil {
                t.Fatal(err)
        }
        t.Cleanup(func() { ln.Close() })
        go func() {
                for {
                        conn, err := ln.Accept()
                        if err != nil {
                                return
                        }
                        readOneLine(conn)    // the hello — byte-wise, never touches the request bytes
                        peekForRequest(conn) // wait for the request at the kernel, unread
                        conn.Close()         // close with unread peer data → ECONNRESET to the client
                }
        }()
        return ln
}

// readOneLine consumes exactly one '\n'-terminated line with 1-byte reads so
// the bufio layer cannot swallow the request line that follows (a buffered
// read would drain it into userspace and the close would degrade to a
// graceful EOF instead of the reset under test).
func readOneLine(conn net.Conn) {
        var buf [1]byte
        for {
                if _, err := conn.Read(buf[:]); err != nil || buf[0] == '\n' {
                        return
                }
        }
}

// peekForRequest blocks until at least one byte of the request line has
// arrived in the kernel receive queue and returns with that byte still
// unread (MSG_PEEK does not consume).
func peekForRequest(conn net.Conn) {
        uc, ok := conn.(*net.UnixConn)
        if !ok {
                return
        }
        rc, err := uc.SyscallConn()
        if err != nil {
                return
        }
        _ = rc.Read(func(fd uintptr) bool {
                var one [1]byte
                n, _, err := syscall.Recvfrom(int(fd), one[:], syscall.MSG_PEEK)
                return err == nil && n > 0
        })
}

func TestCallHookTreatsAForcibleResetAsASilentClose(t *testing.T) {
        ln := resetHook(t)
        for i := 0; i < 20; i++ {
                _, err := callHook(ln.Addr().String(), "some-token", HookRequest{Op: HookOpSnapshot}, 3*time.Second)
                if err == nil || !strings.Contains(err.Error(), "closed the connection before answering") {
                        t.Fatalf("callHook (iteration %d) = %v, want the silent-close error regardless of whether the RST lands on the write or the read", i, err)
                }
        }
}

func TestCallHookReportsMalformedResponses(t *testing.T) {
        ln := garbageHook(t)
        _, err := callHook(ln.Addr().String(), "some-token", HookRequest{Op: HookOpSnapshot}, 3*time.Second)
        if err == nil || !strings.Contains(err.Error(), "decode hook response") {
                t.Fatalf("callHook = %v, want a decode failure", err)
        }
}

func TestHookErrorWithoutAMessage(t *testing.T) {
        err := hookError(&HookResponse{OK: false})
        if err == nil || !strings.Contains(err.Error(), "without an error message") {
                t.Fatalf("hookError = %v", err)
        }
}

func TestRemoveStateSurfacesRemovalFailures(t *testing.T) {
        dir := t.TempDir()
        p := filepath.Join(dir, "state.json")
        t.Setenv(EnvState, p)
        // A non-empty directory at the state path cannot be removed.
        inner := filepath.Join(p, "occupied")
        if err := os.MkdirAll(inner, 0o700); err != nil {
                t.Fatal(err)
        }
        if err := os.WriteFile(filepath.Join(inner, "blocker"), []byte("x"), 0o600); err != nil {
                t.Fatal(err)
        }
        if err := removeState(); err == nil {
                t.Fatal("removing a non-empty directory must fail, not silently succeed")
        }
}

func TestVerifyRuntimePIDRejectsAReapedProcess(t *testing.T) {
        dead := exec.Command("true")
        if err := dead.Run(); err != nil {
                t.Fatal(err)
        }
        // Whether the PID is gone or instantly reused by something else, it
        // carries our APK path on its command line in neither case.
        if verifyRuntimePID(dead.Process.Pid, "/tmp/demo.apk") {
                t.Fatalf("reaped pid %d must not verify", dead.Process.Pid)
        }
}

func TestLaunchKillsTheRuntimeWhenStateCannotPersist(t *testing.T) {
        // The launcher binds instantly (this test binary as the peer), but the
        // state file cannot be written: launch must kill the freshly spawned
        // runtime instead of leaking it.
        dir := t.TempDir()
        p := filepath.Join(dir, "state.json")
        t.Setenv(EnvState, p)
        if err := os.MkdirAll(filepath.Join(p, "occupied"), 0o700); err != nil {
                t.Fatal(err)
        }
        if err := os.WriteFile(filepath.Join(p, "occupied", "blocker"), []byte("x"), 0o600); err != nil {
                t.Fatal(err)
        }
        exe, err := os.Executable()
        if err != nil {
                t.Fatal(err)
        }
        t.Setenv("AGENTDROID_NOADB_TEST_PEER", "1")
        t.Setenv(EnvBin, exe)
        t.Setenv(EnvArgs, "{hook} {apk}")
        apk := filepath.Join(t.TempDir(), "demo.apk")
        if err := os.WriteFile(apk, []byte("PK\x03\x04 demo payload"), 0o644); err != nil {
                t.Fatal(err)
        }
        r := Open()
        err = r.Launch(apk)
        if err == nil || !strings.Contains(err.Error(), "no-adb state write failed") {
                t.Fatalf("Launch = %v, want the state-write failure", err)
        }
        if r.state.PID != 0 {
                t.Fatalf("the failed launch must not leave live state: %+v", r.state)
        }
}

func TestLaunchReportsAStartFailure(t *testing.T) {
        // A launcher that LookPath accepts but exec always rejects: a file
        // whose interpreter does not exist. The start failure must surface
        // with the binary name, not a panic.
        bin := filepath.Join(t.TempDir(), "launcher")
        if err := os.WriteFile(bin, []byte("#!/no/such/interpreter\n"), 0o755); err != nil {
                t.Fatal(err)
        }
        t.Setenv(EnvBin, bin)
        t.Setenv(EnvState, filepath.Join(t.TempDir(), "state.json"))
        apk := filepath.Join(t.TempDir(), "demo.apk")
        if err := os.WriteFile(apk, []byte("PK\x03\x04 demo payload"), 0o644); err != nil {
                t.Fatal(err)
        }
        r := Open()
        err := r.Launch(apk)
        if err == nil || !strings.Contains(err.Error(), "start") {
                t.Fatalf("Launch = %v, want the start failure", err)
        }
}

func TestCallHookReportsADialFailure(t *testing.T) {
        addr := HookAddrPrefix + "nothing-listens-here"
        _, err := callHook(addr, "some-token", HookRequest{Op: HookOpSnapshot}, 2*time.Second)
        if err == nil || !strings.Contains(err.Error(), "connect driver hook") {
                t.Fatalf("callHook = %v, want a connect failure", err)
        }
}

func TestStopAttachedIgnoresNonPositivePIDs(t *testing.T) {
        stopAttached(0)
        stopAttached(-7)
}

// ---------- hook id strength (review findings: R1 nit 1, R2 consider 2) ----------

func TestNewHookIDIsSixteenRandomBytes(t *testing.T) {
        id := newHookID()
        if len(id) != 32 {
                t.Fatalf("hook id = %q (%d chars), want 32 hex chars — 16 random bytes; the address is the first line of the trust boundary", id, len(id))
        }
        for _, c := range id {
                if !strings.ContainsRune("0123456789abcdef", c) {
                        t.Fatalf("hook id %q is not lowercase hex", id)
                }
        }
}

// ---------- state path fallback (review finding: R1 minor 2) ----------

func TestStatePathTempFallbackIsPerUID(t *testing.T) {
        t.Setenv(EnvState, "")
        t.Setenv("HOME", "")
        t.Setenv("XDG_CACHE_HOME", "")

        p := statePath()
        if !strings.HasPrefix(p, os.TempDir()) {
                t.Fatalf("statePath without a cache dir = %q, want under %s", p, os.TempDir())
        }
        want := fmt.Sprintf("agentdroid-%d", os.Getuid())
        if !strings.Contains(p, want) {
                t.Fatalf("statePath without a cache dir = %q, want a per-UID scope containing %s — a fixed temp name is a pre-created-symlink lever", p, want)
        }
}

// ---------- PID-reuse proof (review finding: R1 minor 3) ----------

const pidHelperEnv = "AGENTDROID_TEST_PID_HELPER"

// TestHelperSleepForPIDCheck re-executes as a long-lived child whose
// /proc/<pid>/cmdline the parent inspects; argv carries the APK as one
// exact element, plus nothing else that would accidentally match.
func TestHelperSleepForPIDCheck(t *testing.T) {
        if os.Getenv(pidHelperEnv) != "1" {
                t.Skip("helper process only")
        }
        time.Sleep(120 * time.Second)
}

func TestVerifyRuntimePIDRequiresExactAbsoluteArgElement(t *testing.T) {
        dir := t.TempDir()
        apk := filepath.Join(dir, "demo.apk")

        exe, err := os.Executable()
        if err != nil {
                t.Fatalf("resolve test binary: %v", err)
        }
        cmd := exec.Command(exe, "-test.run=TestHelperSleepForPIDCheck$", "-test.timeout=130s", "--", apk)
        cmd.Env = append(os.Environ(), pidHelperEnv+"=1")
        if err := cmd.Start(); err != nil {
                t.Fatalf("start helper: %v", err)
        }
        t.Cleanup(func() {
                _ = cmd.Process.Kill()
                _ = cmd.Wait()
        })

        // Wait until /proc actually lists the helper's argv.
        ready := false
        for i := 0; i < 100; i++ {
                if verifyRuntimePID(cmd.Process.Pid, apk) {
                        ready = true
                        break
                }
                time.Sleep(10 * time.Millisecond)
        }
        if !ready {
                t.Fatal("exact argv element match must verify the launcher PID")
        }

        cases := []struct {
                name string
                apk  string
        }{
                // A substring hit used to pass: an APK path inside a longer argument
                // (here the directory prefix of the recorded element) must never
                // authorize signalling an innocent process group.
                {"substring of a longer arg is not a proof", dir},
                {"relative paths never match", "demo.apk"},
                {"a different apk is not ours", filepath.Join(dir, "other.apk")},
        }
        for _, tc := range cases {
                if verifyRuntimePID(cmd.Process.Pid, tc.apk) {
                        t.Fatalf("%s: verifyRuntimePID(pid, %q) = true, want false", tc.name, tc.apk)
                }
        }
}

// helloHandshakeViolation dials a hook double, performs only the hello
// handshake, and reports the contract violation, or "" when the double
// correctly stays silent until a request line arrives. The hook wire
// contract (hook.go: "the hook answers the request, never the handshake
// itself") obliges every stand-in to block on the request line: a double
// that acts on the hello alone makes the client's request write race the
// double's close — exactly the broken-pipe flake the race lane caught.
func helloHandshakeViolation(t *testing.T, ln net.Listener) string {
        t.Helper()
        conn, err := net.Dial("unix", ln.Addr().String())
        if err != nil {
                t.Fatalf("dial the double: %v", err)
        }
        defer conn.Close()
        // The exact hello line callHook writes first on every connection.
        hello := []byte("{\"op\":\"hello\",\"token\":\"t\"}\n")
        if _, err := conn.Write(hello); err != nil {
                t.Fatalf("write hello: %v", err)
        }
        // A protocol-true double is blocked reading the request line now: no
        // bytes and no close within the deadline. Bytes mean it answered the
        // handshake; an early EOF means it closed on the handshake. Both are
        // deterministic here — no scheduling lottery involved.
        if err := conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
                t.Fatalf("set read deadline: %v", err)
        }
        buf := make([]byte, 4096)
        n, rerr := conn.Read(buf)
        if rerr != nil && !os.IsTimeout(rerr) {
                return "closed the connection on the hello handshake"
        }
        if n > 0 {
                return fmt.Sprintf("answered the hello handshake with %q", buf[:n])
        }
        return ""
}

// TestHookDoublesNeverAnswerTheHelloHandshake pins the wire contract on the
// fault-injecting doubles: the hello handshake is consumed, never acted on.
func TestHookDoublesNeverAnswerTheHelloHandshake(t *testing.T) {
        t.Run("swallow closes on the hello", func(t *testing.T) {
                if v := helloHandshakeViolation(t, swallowHook(t)); v != "" {
                        t.Fatalf("swallowHook %s", v)
                }
        })
        t.Run("garbage answers the hello", func(t *testing.T) {
                if v := helloHandshakeViolation(t, garbageHook(t)); v != "" {
                        t.Fatalf("garbageHook %s", v)
                }
        })
}
