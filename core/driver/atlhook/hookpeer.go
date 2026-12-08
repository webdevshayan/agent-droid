// Package hookpeer is the reference implementation of the no-adb driver
// hook: the launcher-side endpoint that serves a running app's view tree,
// framebuffer and input surface over the NDJSON contract defined in
// core/driver/noadb/hook.go. Until the Android Translation Layer ships its
// own hook (docs/ADAPTERS.md), this peer implements the same contract end
// to end — it powers the test suite, the manual demo loop, and gives
// adapter authors a working model to port.
//
// The simulated app is the same three-screen demo the sim driver renders
// ("main", "welcome", "about"), so expected refs and taps stay consistent
// across the project's runtimes.
package atlhook

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/webdevshayan/agent-droid/core/driver/noadb"
	"github.com/webdevshayan/agent-droid/core/internal/uitree"
)

// Keycodes the peer interprets, mirroring the sim driver's IME behavior.
const (
	keyBack    = 4
	keyHome    = 3
	keyEnter   = 66
	keyMoveEnd = 123
	keyDel     = 67
)

// Screens of the simulated demo app.
const (
	screenMain    = 0
	screenWelcome = 1
	screenAbout   = 2
)

// peer is one running demo app served over a hook socket.
type peer struct {
	mu       sync.Mutex
	apk      string
	screen   int
	username string
	focused  string
	cursor   int // insertion position, in runes
}

// Main runs the peer: argv is `[--agentdroid-driver=]<hook-address> <apk>`.
// It binds the hook socket, serves requests until a client completes a
// close command or the process is signalled, then exits 0. A bad command
// line or an unusable APK exits non-zero with a diagnostic on stderr —
// exactly what the driver's launch handshake turns into a launch error.
//
// Authentication: the peer serves nobody until the driver's per-launch
// token arrives. AGENTDROID_HOOK_TOKEN (set by the driver in the launcher's
// environment) is required, and every connection must open with a
// first-line {"op":"hello","token":...} handshake — an unauthenticated
// loopback client (or a foreign local user who found the socket) gets an
// authentication error and a closed connection, never an op.
func Main(argv []string) int {
	addr, apk, err := parseArgs(argv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hookpeer: %v\n", err)
		return 2
	}
	if !strings.EqualFold(filepath.Ext(apk), ".apk") {
		fmt.Fprintf(os.Stderr, "hookpeer: %q does not look like an APK (.apk)\n", apk)
		return 2
	}
	if _, err := os.Stat(apk); err != nil {
		fmt.Fprintf(os.Stderr, "hookpeer: apk not accessible: %v\n", err)
		return 2
	}

	ln, err := net.Listen("unix", addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hookpeer: bind %s: %v\n", addr, err)
		return 1
	}

	p := &peer{apk: apk}
	done := make(chan struct{})
	var once sync.Once
	shutdown := func() { once.Do(func() { close(done); ln.Close() }) }

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-done:
				return 0 // a completed close command shut the peer down
			default:
				fmt.Fprintf(os.Stderr, "hookpeer: accept: %v\n", err)
				return 1
			}
		}
		go p.serveConn(conn, shutdown)
	}
}

// helloAuthError is the single reply an unauthenticated connection gets.
const helloAuthError = "hook authentication required: send {\"op\":\"hello\",\"token\":\"<launch token>\"} first"

// IsHookAddr reports whether s looks like a driver-hook address in any
// shape the contract allows: the "@name" abstract Unix socket form, the
// --agentdroid-driver=<address> flag form, or a bare filesystem socket
// path — what the driver's {hook} template expands to since the hook
// moved to per-launch socket dirs. Relative paths are not hook
// addresses; the driver always passes absolute ones.
func IsHookAddr(s string) bool {
	return strings.HasPrefix(s, "@") ||
		strings.HasPrefix(s, "--agentdroid-driver=") ||
		(filepath.IsAbs(s) && !strings.EqualFold(filepath.Ext(s), ".apk"))
}

// parseArgs accepts the hook address (with or without the
// --agentdroid-driver= flag prefix) and the APK path.
func parseArgs(argv []string) (addr, apk string, err error) {
	var rest []string
	for _, a := range argv {
		if s, ok := strings.CutPrefix(a, "--agentdroid-driver="); ok {
			addr = s
			continue
		}
		rest = append(rest, a)
	}
	if addr == "" && len(rest) > 0 &&
		(strings.HasPrefix(rest[0], "@") || (len(rest) == 2 && IsHookAddr(rest[0]))) {
		// The contract allows both forms: "@name" is an abstract Unix
		// socket, anything else a filesystem socket path. The driver's
		// {hook} template expansion passes a bare filesystem path.
		addr, rest = rest[0], rest[1:]
	}
	if addr == "" {
		return "", "", errors.New("no hook address (want --agentdroid-driver=<address>)")
	}
	if len(rest) != 1 || rest[0] == "" {
		return "", "", errors.New("want exactly one APK path")
	}
	return addr, rest[0], nil
}

// serveConn handles one client connection: newline-delimited requests in,
// one response per request out. The first line must be the hello handshake
// carrying the launch token (the driver sets it in the launcher's
// environment); the handshake itself stays silent on the wire — the driver
// writes hello and op together and reads exactly one reply per op. A
// single scanner owns the stream from the first byte, so a client that
// pipelines hello and op into one segment never loses the op line between
// readers. The connection closes on EOF; concurrent connections share the
// app state behind the mutex.
func (p *peer) serveConn(conn net.Conn, shutdown func()) {
	defer conn.Close()
	want := os.Getenv(noadb.EnvHookToken)
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), noadb.MaxHookMessage)
	if !sc.Scan() {
		return
	}
	var hello noadb.HookRequest
	err := json.Unmarshal(sc.Bytes(), &hello)
	if err != nil || want == "" || hello.Op != noadb.HookOpHello || hello.Token != want {
		writeResp(conn, &noadb.HookResponse{Error: helloAuthError})
		return
	}
	_ = conn.SetReadDeadline(time.Time{}) // the ops bound themselves
	for sc.Scan() {
		var req noadb.HookRequest
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			writeResp(conn, &noadb.HookResponse{Error: fmt.Sprintf("decode request: %v", err)})
			return
		}
		resp := p.dispatch(&req)
		writeResp(conn, resp)
		if req.Op == noadb.HookOpClose && resp.Error == "" {
			shutdown()
			return
		}
	}
}

// writeResp serializes one response line.
func writeResp(conn net.Conn, resp *noadb.HookResponse) {
	line, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_, _ = conn.Write(append(line, '\n'))
}

// dispatch runs one request against the app state. A panicking handler
// degrades to an error response, never a crashed peer process.
func (p *peer) dispatch(req *noadb.HookRequest) (resp *noadb.HookResponse) {
	defer func() {
		if r := recover(); r != nil {
			resp = &noadb.HookResponse{Error: fmt.Sprintf("peer panic: %v", r)}
		}
	}()
	p.mu.Lock()
	defer p.mu.Unlock()
	switch req.Op {
	case noadb.HookOpSnapshot:
		if err := p.startedErr(); err != nil {
			return &noadb.HookResponse{Error: err.Error()}
		}
		return &noadb.HookResponse{OK: true, Tree: p.tree()}
	case noadb.HookOpTap:
		if err := p.startedErr(); err != nil {
			return &noadb.HookResponse{Error: err.Error()}
		}
		p.tap(req.X, req.Y)
		return &noadb.HookResponse{OK: true}
	case noadb.HookOpType:
		if err := p.startedErr(); err != nil {
			return &noadb.HookResponse{Error: err.Error()}
		}
		return p.typeText(req.Text)
	case noadb.HookOpSwipe:
		if err := p.startedErr(); err != nil {
			return &noadb.HookResponse{Error: err.Error()}
		}
		// The demo screens do not scroll; the gesture is accepted and
		// reported honestly as a no-op in the docs.
		return &noadb.HookResponse{OK: true}
	case noadb.HookOpKey:
		if err := p.startedErr(); err != nil {
			return &noadb.HookResponse{Error: err.Error()}
		}
		p.key(req.Code)
		return &noadb.HookResponse{OK: true}
	case noadb.HookOpScreenshot:
		if err := p.startedErr(); err != nil {
			return &noadb.HookResponse{Error: err.Error()}
		}
		png, err := renderFrame(p.screen)
		if err != nil {
			return &noadb.HookResponse{Error: fmt.Sprintf("screenshot: %v", err)}
		}
		return &noadb.HookResponse{OK: true, PNG: png}
	case noadb.HookOpClose:
		return &noadb.HookResponse{OK: true}
	default:
		return &noadb.HookResponse{Error: fmt.Sprintf("unknown hook op %q", req.Op)}
	}
}

// startedErr is the honest state of the app inside the peer.
func (p *peer) startedErr() error {
	if p.apk == "" {
		return errors.New("no app launched in this hook session")
	}
	return nil
}

// layout is one element of the current screen: a view with its geometry.
type layout struct {
	class     string
	text      string
	id        string
	bounds    uitree.Bounds // [x, y, width, height]
	focusable bool
}

// elements renders the current screen's views, mirroring the sim driver.
func (p *peer) elements() []layout {
	switch p.screen {
	case screenWelcome:
		return []layout{
			{class: "android.widget.TextView", text: "Welcome, " + p.username, id: "demo:id/welcome", bounds: uitree.Bounds{0, 0, 1080, 140}},
			{class: "android.widget.Button", text: "Back", id: "demo:id/back", bounds: uitree.Bounds{340, 400, 400, 120}, focusable: true},
		}
	case screenAbout:
		return []layout{
			{class: "android.widget.TextView", text: "Demo App v0.1.0", id: "demo:id/about_text", bounds: uitree.Bounds{0, 0, 1080, 140}},
			{class: "android.widget.Button", text: "Back", id: "demo:id/back", bounds: uitree.Bounds{340, 400, 400, 120}, focusable: true},
		}
	default:
		return []layout{
			{class: "android.widget.TextView", text: "Demo App", id: "demo:id/title", bounds: uitree.Bounds{0, 0, 1080, 140}},
			{class: "android.widget.EditText", text: p.username, id: "demo:id/username", bounds: uitree.Bounds{54, 200, 972, 120}, focusable: true},
			{class: "android.widget.Button", text: "Sign in", id: "demo:id/signin", bounds: uitree.Bounds{340, 400, 400, 120}, focusable: true},
			{class: "android.widget.Button", text: "About", id: "demo:id/about", bounds: uitree.Bounds{340, 560, 400, 120}, focusable: true},
		}
	}
}

// tree builds the view hierarchy the hook reports. Bounds are honest frame
// coordinates in the peer's own 1080x2400 screen space.
func (p *peer) tree() *uitree.Node {
	els := p.elements()
	kids := make([]*uitree.Node, 0, len(els))
	for _, el := range els {
		kids = append(kids, &uitree.Node{
			Class:      el.class,
			Text:       el.text,
			ResourceID: el.id,
			Bounds:     el.bounds,
			Clickable:  el.class == "android.widget.Button" || el.focusable,
			Focusable:  el.focusable,
		})
	}
	return &uitree.Node{
		Class:    "android.widget.FrameLayout",
		Bounds:   uitree.Bounds{0, 0, 1080, 2400},
		Children: kids,
	}
}

// inside reports whether (x, y) falls within a view's bounds.
func inside(x, y int, b uitree.Bounds) bool {
	return x >= b[0] && x < b[0]+b[2] && y >= b[1] && y < b[1]+b[3]
}

// tap hit-tests the point and applies the screen's action, like the sim
// driver. A tap on empty screen area is a no-op that clears focus, exactly
// like a real touch outside any widget.
func (p *peer) tap(x, y int) {
	for _, el := range p.elements() {
		if !inside(x, y, el.bounds) {
			continue
		}
		switch el.id {
		case "demo:id/username":
			p.focused = "username"
			p.cursor = len([]rune(p.username))
		case "demo:id/signin":
			p.screen, p.focused, p.cursor = screenWelcome, "", 0
		case "demo:id/about":
			p.screen, p.focused, p.cursor = screenAbout, "", 0
		case "demo:id/back":
			p.screen, p.focused, p.cursor = screenMain, "", 0
		default:
			p.focused = ""
		}
		return
	}
	p.focused = ""
}

// typeText appends text to the focused field at the cursor.
func (p *peer) typeText(text string) *noadb.HookResponse {
	if p.focused != "username" {
		return &noadb.HookResponse{Error: "type: no focused text field; tap the field first"}
	}
	runes := []rune(p.username)
	at := p.cursor
	if at < 0 || at > len(runes) {
		at = len(runes)
	}
	p.username = string(runes[:at]) + text + string(runes[at:])
	p.cursor = at + len([]rune(text))
	return &noadb.HookResponse{OK: true}
}

// key handles BACK, HOME, ENTER, MOVE_END and DEL like a real IME; unknown
// keycodes are accepted no-ops.
func (p *peer) key(code int) {
	runes := []rune(p.username)
	switch code {
	case keyBack, keyHome:
		p.screen, p.focused, p.cursor = screenMain, "", 0
	case keyEnter:
		if p.screen == screenMain && p.focused == "username" {
			p.screen, p.focused, p.cursor = screenWelcome, "", 0
		}
	case keyMoveEnd:
		if p.focused == "username" {
			p.cursor = len(runes)
		}
	case keyDel:
		if p.focused == "username" && p.cursor > 0 && p.cursor <= len(runes) {
			p.username = string(runes[:p.cursor-1]) + string(runes[p.cursor:])
			p.cursor--
		}
	}
}

// renderFrame draws the current screen as a deterministic 1080x2400 PNG —
// geometry only, no fonts, no platform graphics stack.
func renderFrame(screen int) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 1080, 2400))
	var base color.RGBA
	switch screen {
	case screenWelcome:
		base = color.RGBA{0x23, 0x86, 0x36, 0xff}
	case screenAbout:
		base = color.RGBA{0x82, 0x50, 0xdf, 0xff}
	default:
		base = color.RGBA{0x1f, 0x6f, 0xeb, 0xff}
	}
	draw.Draw(img, img.Bounds(), &image.Uniform{base}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, 0, 1080, 140), &image.Uniform{color.RGBA{0xf0, 0xf6, 0xfc, 0xff}}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
