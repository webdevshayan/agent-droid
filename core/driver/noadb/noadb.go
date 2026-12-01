package noadb

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image/png"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/webdevshayan/agent-droid/core/driver"
	"github.com/webdevshayan/agent-droid/core/internal/uitree"
)

// ATL is the no-adb runtime: it drives an APK through the Android
// Translation Layer as a plain Linux process — no adb, no device, no
// emulator. The spawned launcher exposes its driver hook on an abstract
// Unix socket; the address and PID persist in the state file so later
// agentdroid invocations re-attach to the same running app.
//
// Zero storage beyond the state file: the session lives in the launcher
// process and its kernel-only socket, exactly like the session runtimes.
type ATL struct {
	lock   *stateLock
	state  noadbState   // valid once a session exists
	live   bool         // this process launched the app (owns the child handle)
	cmd    *exec.Cmd    // non-nil only in the live case
	exited <-chan error // reaper result for the owned child
	closed bool         // set once Close removed the session
}

// Interface guard: the no-adb runtime is a first-class driver.
var _ driver.Driver = (*ATL)(nil)

// Open loads the persisted session (if any) and takes the state lock for
// this process's lifetime, mirroring the sim driver's constructor.
func Open() *ATL {
	p := statePath()
	r := &ATL{lock: acquireStateLock(p)}
	if s, ok := loadState(); ok {
		r.state = s
	}
	return r
}

// session returns the live session state or the standard no-session error.
// Liveness is derived from the PID: a launcher that crashed leaves a state
// file behind, and every command must read that as "no app running" — never
// as a live session pointing at a corpse.
func (r *ATL) session(op string) (noadbState, error) {
	if r.closed || r.state.PID <= 0 || !pidAlive(r.state.PID) {
		return noadbState{}, fmt.Errorf(
			"%s: no no-adb app running; run `agentdroid --runtime no-adb launch demo.apk` first", op)
	}
	return r.state, nil
}

// newHookID mints the random suffix of the hook address. The address is
// unguessable, so a hook can only be reached by whoever launched the
// runtime (or read the user's state file — the session trust boundary).
func newHookID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// The hook address must be unique per launch; a fallback that
		// still carries time keeps launches distinct without pretending
		// the strong guarantee held.
		return strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
	}
	return hex.EncodeToString(b[:])
}

// Launch starts the APK under the Android Translation Layer. The path must
// exist and end in .apk — the same accessibility rule the other runtimes
// enforce. On success the runtime PID and hook address persist in the state
// file; a launcher that fails to open its hook is killed before the error
// returns, so a failed launch never leaks a process.
func (r *ATL) Launch(apk string) error {
	if !strings.EqualFold(filepath.Ext(apk), ".apk") {
		return fmt.Errorf("launch: %q does not look like an APK (.apk)", apk)
	}
	if _, err := os.Stat(apk); err != nil {
		return fmt.Errorf("launch: apk not accessible: %w", err)
	}
	cfg, err := resolveLauncher()
	if err != nil {
		return fmt.Errorf("launch: %w", err)
	}
	if !cfg.launcherAvailable() {
		return fmt.Errorf("launch: %w", ErrATLMissing)
	}
	// Re-check under the lock: two concurrent launches must not leak one
	// runtime; the loser reports the winner instead of racing the state
	// file. (Best-effort, like every advisory lock.)
	if s, ok := loadState(); ok && pidAlive(s.PID) {
		return fmt.Errorf("launch: a no-adb app is already running (pid %d); run `agentdroid --runtime no-adb close` first", s.PID)
	}

	// A filesystem socket, not the abstract namespace: the abstract bind
	// worked in isolation but cross-process connects to the launcher's
	// listener were refused in restricted sandboxes (the listener showed up
	// in /proc/net/unix and connects still got ECONNREFUSED). The relay
	// supports both; the path form is portable. Deterministic per-launch
	// directory so a later `close` from another process can clean up.
	hookDir := filepath.Join(os.TempDir(), "agentdroid-noadb-"+newHookID())
	if err := os.MkdirAll(hookDir, 0o700); err != nil {
		return fmt.Errorf("launch: create hook socket dir: %w", err)
	}
	hook := filepath.Join(hookDir, "hook.sock")
	args := cfg.substituteArgs(apk, hook)
	cmd := exec.Command(cfg.bin, args...)
	// The hook's screenshot op execs ImageMagick's `import` from the
	// launcher's inherited PATH; sandboxes and minimal hosts often lack it
	// there while the CLI can still see it (e.g. a sysroot prepended to the
	// CLI's PATH). Pin the absolute path the CLI resolved into the child's
	// environment so the hook finds it regardless of the launcher's PATH.
	if imp, err := exec.LookPath("import"); err == nil {
		cmd.Env = append(os.Environ(), "AGENTDROID_IMPORT="+imp)
	}
	// The launcher must not inherit the CLI's stdio: a runtime holding the
	// caller's pipes keeps every pipeline open for as long as the app runs
	// (the session launcher hit the same trap). A dedicated 0600 log file
	// keeps the diagnostics reachable and frees the pipes.
	logf, lerr := os.CreateTemp("", "agentdroid-noadb-*.log")
	if lerr != nil {
		return fmt.Errorf("launch: create runtime log: %w", lerr)
	}
	logPath := logf.Name()
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		logf.Close()
		return fmt.Errorf("launch: start %s: %w", cfg.bin, err)
	}
	logf.Close() // the child owns its descriptor from here on
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	if err := awaitHook(hook, cmd, exited); err != nil {
		stopChild(cmd, exited)
		os.RemoveAll(hookDir)
		return fmt.Errorf("launch: %w (runtime log: %s)", err, logPath)
	}

	st := noadbState{Version: stateVersion, PID: cmd.Process.Pid, Hook: hook, APK: apk, LogPath: logPath, HookDir: hookDir}
	if err := saveState(st); err != nil {
		stopChild(cmd, exited)
		os.RemoveAll(hookDir)
		return fmt.Errorf("launch: %w", err)
	}
	r.state, r.live, r.cmd, r.exited = st, true, cmd, exited
	return nil
}

// awaitHook dials the hook address until the launcher accepts, the launcher
// dies, or the deadline passes. The deadline doubles as the answer to "does
// this launcher support the driver hook at all?" — a plain launcher without
// the hook fails here with a message that names the integration doc.
func awaitHook(hook string, cmd *exec.Cmd, exited <-chan error) error {
	deadline := time.Now().Add(launchHookDeadline)
	for {
		if c, err := net.DialTimeout("unix", hook, 100*time.Millisecond); err == nil {
			c.Close()
			return nil
		}
		select {
		case e := <-exited:
			return fmt.Errorf("%s exited before its driver hook became reachable: %v", cmd.Path, e)
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("driver hook %s did not open within %s — the launcher may not support the driver hook; see core/docs/ADAPTERS.md", hook, launchHookDeadline)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// stopChild terminates a launcher this process owns: SIGTERM to the whole
// process group first, SIGKILL after the grace period, and always a reap.
func stopChild(cmd *exec.Cmd, exited <-chan error) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-exited:
		return
	case <-time.After(closeGrace):
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	// The exited channel carries exactly one send, which an earlier
	// awaitHook may already have consumed (the child exited before the
	// hook opened). Poll liveness with a bound instead of blocking on the
	// channel forever.
	deadline := time.Now().Add(closeGrace)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			return
		default:
		}
		if !pidAlive(cmd.Process.Pid) {
			// reaped elsewhere or already gone
			select {
			case <-exited:
			default:
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	select {
	case <-exited:
	default:
	}
}

// stopAttached terminates a runtime launched by an earlier process. The
// child is not ours to reap (its original parent is gone; init reaps it),
// so the kill is by process group with a bounded escalation ladder.
func stopAttached(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	deadline := time.Now().Add(closeGrace)
	for time.Now().Before(deadline) {
		if !pidAlive(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	time.Sleep(100 * time.Millisecond)
}

// Close ends the session: a graceful close over the hook (best effort —
// a hook that already died must not block the shutdown), then termination
// of the runtime process group, then state file removal.
func (r *ATL) Close() error {
	s, err := r.session("close")
	if err != nil {
		return err
	}
	// A graceful close over the hook is best effort: a dead hook or an
	// unhappy reply both fall through to the process-group kill, which is
	// the authority on shutdown.
	if resp, cerr := callHook(s.Hook, HookRequest{Op: HookOpClose}, closeHookTimeout); cerr == nil {
		_ = hookErrorOnFail(resp)
	}
	if r.live {
		stopChild(r.cmd, r.exited)
	} else if verifyRuntimePID(s.PID, s.APK) {
		stopAttached(s.PID)
	}
	// else: the recorded PID is no longer the launcher — it exited and the
	// PID was reused, or the entry is stale. Sending its process group our
	// signals would hit an innocent process, so the kill is skipped and
	// only the (already dead) session is cleared below.
	if err := removeState(); err != nil {
		return err
	}
	// The per-launch socket directory is driver-created and user-only; a
	// missing HookDir (older state files) simply cleans nothing.
	if s.HookDir != "" {
		_ = os.RemoveAll(s.HookDir)
	}
	r.closed = true
	r.state = noadbState{}
	r.lock.release()
	r.lock = nil
	return nil
}

// Devices is an adb concept; the no-adb runtime has no device list.
func (r *ATL) Devices() (string, error) {
	return "", errors.New("devices applies to the adb runtime only")
}

// Dump snapshots the running app and renders its view tree as
// uiautomator-style XML — the byte shape every driver returns, so
// core/snapshot stays the single ref-assignment pipeline.
func (r *ATL) Dump() ([]byte, error) {
	s, err := r.session("snapshot")
	if err != nil {
		return nil, err
	}
	resp, err := callHook(s.Hook, HookRequest{Op: HookOpSnapshot}, hookCallTimeout)
	if err != nil {
		return nil, err
	}
	if err := hookErrorOnFail(resp); err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	if resp.Tree == nil {
		return nil, errors.New("snapshot: runtime hook returned no view tree")
	}
	root := pruneBoundless(resp.Tree)
	if err := uitree.Validate(root); err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	return uitree.XML(root)
}

// hookErrorOnFail converts a failed hook reply into a plain error; a
// successful reply returns nil.
func hookErrorOnFail(resp *HookResponse) error {
	if resp == nil {
		return errors.New("runtime hook returned no response")
	}
	if resp.Error != "" || !resp.OK {
		return hookError(resp)
	}
	return nil
}

// pruneBoundless drops childless nodes without geometry: a widget the
// runtime cannot place must never become a ref — its tap target would be a
// fiction. Children of a boundless container are kept; geometry may exist
// deeper in the tree.
func pruneBoundless(n *uitree.Node) *uitree.Node {
	if n == nil {
		return nil
	}
	children := make([]*uitree.Node, 0, len(n.Children))
	for _, c := range n.Children {
		if kept := pruneBoundless(c); kept != nil {
			children = append(children, kept)
		}
	}
	n.Children = children
	if len(children) == 0 && n.Bounds[2] == 0 && n.Bounds[3] == 0 {
		return nil
	}
	return n
}

// Tap taps screen coordinates.
func (r *ATL) Tap(x, y int) error {
	if err := checkCoord("tap", x); err != nil {
		return err
	}
	if err := checkCoord("tap", y); err != nil {
		return err
	}
	s, err := r.session("tap")
	if err != nil {
		return err
	}
	resp, err := callHook(s.Hook, HookRequest{Op: HookOpTap, X: x, Y: y}, hookCallTimeout)
	if err != nil {
		return err
	}
	if err := hookErrorOnFail(resp); err != nil {
		return fmt.Errorf("tap: %w", err)
	}
	return nil
}

// Type sends text to the focused element (the runtime keeps the focus
// across invocations, exactly like a real device).
func (r *ATL) Type(text string) error {
	if len(text) == 0 {
		return errors.New("type: text is empty")
	}
	if len(text) > MaxTextLen {
		return fmt.Errorf("type: text is %d bytes, over the %d-byte limit", len(text), MaxTextLen)
	}
	s, err := r.session("type")
	if err != nil {
		return err
	}
	resp, err := callHook(s.Hook, HookRequest{Op: HookOpType, Text: text}, hookCallTimeout)
	if err != nil {
		return err
	}
	if err := hookErrorOnFail(resp); err != nil {
		return fmt.Errorf("type: %w", err)
	}
	return nil
}

// Swipe drags from (x1,y1) to (x2,y2) over durationMs.
func (r *ATL) Swipe(x1, y1, x2, y2, durationMs int) error {
	for i, n := range []int{x1, y1, x2, y2} {
		if err := checkCoord("swipe", n); err != nil {
			return fmt.Errorf("swipe: coordinate %d: %w", i+1, err)
		}
	}
	if durationMs < 0 || durationMs > MaxSwipeMS {
		return fmt.Errorf("swipe: duration %dms out of range 0..%d", durationMs, MaxSwipeMS)
	}
	s, err := r.session("swipe")
	if err != nil {
		return err
	}
	req := HookRequest{Op: HookOpSwipe, X: x1, Y: y1, X2: x2, Y2: y2, MS: durationMs}
	resp, err := callHook(s.Hook, req, hookCallTimeout)
	if err != nil {
		return err
	}
	if err := hookErrorOnFail(resp); err != nil {
		return fmt.Errorf("swipe: %w", err)
	}
	return nil
}

// Key sends a keycode (4 = BACK, 3 = HOME, 66 = ENTER, ...).
func (r *ATL) Key(code int) error {
	if code < 0 || code > MaxKey {
		return fmt.Errorf("key: keycode %d out of range 0..%d", code, MaxKey)
	}
	s, err := r.session("key")
	if err != nil {
		return err
	}
	resp, err := callHook(s.Hook, HookRequest{Op: HookOpKey, Code: code}, hookCallTimeout)
	if err != nil {
		return err
	}
	if err := hookErrorOnFail(resp); err != nil {
		return fmt.Errorf("key %d: %w", code, err)
	}
	return nil
}

// Screenshot returns the runtime's PNG frame. The bytes are verified to be
// a decodable PNG before they leave the driver — a hook that hands back
// garbage must fail with a message, not poison the CLI's stdout.
func (r *ATL) Screenshot() ([]byte, error) {
	s, err := r.session("screenshot")
	if err != nil {
		return nil, err
	}
	resp, err := callHook(s.Hook, HookRequest{Op: HookOpScreenshot}, hookCallTimeout)
	if err != nil {
		return nil, err
	}
	if err := hookErrorOnFail(resp); err != nil {
		return nil, fmt.Errorf("screenshot: %w", err)
	}
	if len(resp.PNG) == 0 {
		return nil, errors.New("screenshot: runtime hook returned no image data")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(resp.PNG))
	if err != nil {
		return nil, fmt.Errorf("screenshot: runtime returned %d bytes that are not a decodable PNG", len(resp.PNG))
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("screenshot: runtime returned a %dx%d PNG", cfg.Width, cfg.Height)
	}
	return resp.PNG, nil
}

// checkCoord applies the shared coordinate range. The message mirrors the
// CLI's own diagnostic so direct Driver users see the same contract.
func checkCoord(op string, n int) error {
	if n < 0 || n > MaxCoord {
		return fmt.Errorf("%s: coordinate %d out of range 0..%d", op, n, MaxCoord)
	}
	return nil
}
