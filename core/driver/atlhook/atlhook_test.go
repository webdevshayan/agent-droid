package atlhook

// In-process coverage of the reference hook: argument validation, the
// request dispatcher across every op and screen transition, the wire loop,
// and the deterministic frame renderer. The no-adb suite already drives
// this peer end to end as a child process; these tests pin the behaviors
// that child-process runs only exercise indirectly.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webdevshayan/agent-droid/core/driver/noadb"
	"github.com/webdevshayan/agent-droid/core/internal/uitree"
)

func TestParseArgs(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		addr string
		apk  string
		err  bool
	}{
		{"flag form", []string{"--agentdroid-driver=@h1", "demo.apk"}, "@h1", "demo.apk", false},
		{"bare form", []string{"@h2", "demo.apk"}, "@h2", "demo.apk", false},
		{"filesystem socket form", []string{"/tmp/agentdroid-noadb-x/hook.sock", "demo.apk"}, "/tmp/agentdroid-noadb-x/hook.sock", "demo.apk", false},
		{"no address", []string{"demo.apk"}, "", "", true},
		{"no apk", []string{"@h3"}, "", "", true},
		{"two apks", []string{"@h4", "a.apk", "b.apk"}, "", "", true},
		{"flag and empty rest", []string{"--agentdroid-driver=@h5"}, "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr, apk, err := parseArgs(tc.argv)
			if tc.err {
				if err == nil {
					t.Fatalf("parseArgs(%v) = %q, %q, want an error", tc.argv, addr, apk)
				}
				return
			}
			if err != nil || addr != tc.addr || apk != tc.apk {
				t.Fatalf("parseArgs(%v) = %q, %q, %v", tc.argv, addr, apk, err)
			}
		})
	}
}

func TestIsHookAddr(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"@agentdroid-noadb-x", true},               // abstract form
		{"--agentdroid-driver=@h1", true},           // flag form
		{"/tmp/agentdroid-noadb-x/hook.sock", true}, // the driver's per-launch socket
		{"/tmp/demo.apk", false},                    // an APK is never a hook address
		{"demo.apk", false},                         // relative paths are not addresses
		{"launch", false},                           // and neither is a CLI verb
		{"", false},
	}
	for _, tc := range cases {
		if got := IsHookAddr(tc.in); got != tc.want {
			t.Errorf("IsHookAddr(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestMainRejectsBadInvocations(t *testing.T) {
	dir := t.TempDir()
	cases := [][]string{
		nil,
		{"@h1"},
		{"@h1", "a.apk", "b.apk"},
		{"@h1", "not-an-apk.txt"},
		{"@h1", filepath.Join(dir, "missing.apk")},
	}
	for i, argv := range cases {
		if code := Main(argv); code != 2 {
			t.Fatalf("Main(case %d %v) = %d, want 2", i, argv, code)
		}
	}
}

func TestMainReportsABusyHookAddress(t *testing.T) {
	apk := filepath.Join(t.TempDir(), "demo.apk")
	if err := os.WriteFile(apk, []byte("PK\x03\x04 demo payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", "@agentdroid-noadb-hookpeer-busy")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if code := Main([]string{"@agentdroid-noadb-hookpeer-busy", apk}); code != 1 {
		t.Fatalf("Main on an occupied address = %d, want 1", code)
	}
}

func startedPeer() *peer {
	return &peer{apk: "demo.apk"}
}

func TestDispatchWithoutLaunchedApp(t *testing.T) {
	p := &peer{}
	for _, op := range []string{
		noadb.HookOpSnapshot, noadb.HookOpTap, noadb.HookOpType,
		noadb.HookOpSwipe, noadb.HookOpKey, noadb.HookOpScreenshot,
	} {
		resp := p.dispatch(&noadb.HookRequest{Op: op})
		if resp.Error == "" || !strings.Contains(resp.Error, "no app launched") {
			t.Fatalf("op %s without launch = %+v, want the no-app error", op, resp)
		}
	}
}

func TestDispatchSnapshotTree(t *testing.T) {
	p := startedPeer()
	resp := p.dispatch(&noadb.HookRequest{Op: noadb.HookOpSnapshot})
	if !resp.OK || resp.Tree == nil {
		t.Fatalf("snapshot = %+v, want a tree", resp)
	}
	if len(resp.Tree.Children) != 4 {
		t.Fatalf("main screen = %d children, want 4", len(resp.Tree.Children))
	}
	username := resp.Tree.Children[1]
	if username.ResourceID != "demo:id/username" || username.Text != "" {
		t.Fatalf("username element = %+v", username)
	}
}

func TestDispatchTapTypeFocusFlow(t *testing.T) {
	p := startedPeer()
	if resp := p.dispatch(&noadb.HookRequest{Op: noadb.HookOpTap, X: 540, Y: 260}); !resp.OK {
		t.Fatalf("tap username: %+v", resp)
	}
	if resp := p.dispatch(&noadb.HookRequest{Op: noadb.HookOpType, Text: "abc"}); !resp.OK {
		t.Fatalf("type: %+v", resp)
	}
	resp := p.dispatch(&noadb.HookRequest{Op: noadb.HookOpSnapshot})
	if resp.Tree.Children[1].Text != "abc" {
		t.Fatalf("typed text = %q, want %q", resp.Tree.Children[1].Text, "abc")
	}

	// Sign in moves to the welcome screen; Back returns.
	p.dispatch(&noadb.HookRequest{Op: noadb.HookOpTap, X: 540, Y: 460})
	resp = p.dispatch(&noadb.HookRequest{Op: noadb.HookOpSnapshot})
	if !strings.Contains(resp.Tree.Children[0].Text, "Welcome, abc") {
		t.Fatalf("welcome text = %q", resp.Tree.Children[0].Text)
	}
	p.dispatch(&noadb.HookRequest{Op: noadb.HookOpTap, X: 540, Y: 460})
	resp = p.dispatch(&noadb.HookRequest{Op: noadb.HookOpSnapshot})
	if resp.Tree.Children[1].ResourceID != "demo:id/username" {
		t.Fatalf("back did not restore the main screen")
	}
}

func TestDispatchScreensAndNoOps(t *testing.T) {
	p := startedPeer()
	// About branch.
	if resp := p.dispatch(&noadb.HookRequest{Op: noadb.HookOpTap, X: 540, Y: 620}); !resp.OK {
		t.Fatalf("tap about: %+v", resp)
	}
	resp := p.dispatch(&noadb.HookRequest{Op: noadb.HookOpSnapshot})
	if !strings.Contains(resp.Tree.Children[0].Text, "Demo App v") {
		t.Fatalf("about text = %q", resp.Tree.Children[0].Text)
	}
	// A tap on empty screen area is a no-op that clears focus.
	if resp := p.dispatch(&noadb.HookRequest{Op: noadb.HookOpTap, X: 1, Y: 2300}); !resp.OK {
		t.Fatalf("tap empty area: %+v", resp)
	}
	// Swipe is accepted and reported honestly as a no-op.
	if resp := p.dispatch(&noadb.HookRequest{Op: noadb.HookOpSwipe, X: 0, Y: 0, X2: 1080, Y2: 2400, MS: 300}); !resp.OK {
		t.Fatalf("swipe: %+v", resp)
	}
	// Screenshot renders a frame for the current screen.
	resp = p.dispatch(&noadb.HookRequest{Op: noadb.HookOpScreenshot})
	if !resp.OK || len(resp.PNG) == 0 {
		t.Fatalf("screenshot: %+v", resp)
	}
	// Unknown ops are rejected with the op echoed back.
	resp = p.dispatch(&noadb.HookRequest{Op: "frobnicate"})
	if resp.OK || !strings.Contains(resp.Error, "frobnicate") {
		t.Fatalf("unknown op = %+v", resp)
	}
}

func TestDispatchTypeWithoutFocus(t *testing.T) {
	p := startedPeer()
	resp := p.dispatch(&noadb.HookRequest{Op: noadb.HookOpType, Text: "x"})
	if resp.OK || !strings.Contains(resp.Error, "no focused text field") {
		t.Fatalf("type without focus = %+v", resp)
	}
}

func TestKeyHandling(t *testing.T) {
	p := startedPeer()
	p.tap(540, 260)
	p.typeText("hello")
	p.key(keyMoveEnd)
	p.typeText("!")
	if p.username != "hello!" {
		t.Fatalf("move-end append = %q", p.username)
	}
	p.key(keyDel)
	if p.username != "hello" {
		t.Fatalf("del = %q", p.username)
	}
	// ENTER on the focused field signs in; BACK returns.
	p.key(keyEnter)
	if p.screen != screenWelcome {
		t.Fatalf("enter = screen %d, want welcome", p.screen)
	}
	p.key(keyBack)
	if p.screen != screenMain || p.focused != "" {
		t.Fatalf("back = screen %d focused %q", p.screen, p.focused)
	}
	// HOME acts like BACK; DEL without focus is a no-op.
	p.key(keyHome)
	p.key(keyDel)
	if p.username != "hello" {
		t.Fatalf("del without focus changed %q", p.username)
	}
}

func TestElementsAcrossScreens(t *testing.T) {
	main := startedPeer()
	if els := main.elements(); len(els) != 4 {
		t.Fatalf("main = %d elements, want 4", len(els))
	}
	p := startedPeer()
	p.screen = screenWelcome
	welcome := p.elements()
	if !strings.HasPrefix(welcome[0].text, "Welcome, ") || welcome[0].class != "android.widget.TextView" {
		t.Fatalf("welcome element = %+v", welcome[0])
	}
	p.screen = screenAbout
	about := p.elements()
	if about[0].text != "Demo App v0.1.0" {
		t.Fatalf("about element = %+v", about[0])
	}
}

func TestRenderFramePerScreen(t *testing.T) {
	bases := map[int]color.RGBA{
		screenMain:    {0x1f, 0x6f, 0xeb, 0xff},
		screenWelcome: {0x23, 0x86, 0x36, 0xff},
		screenAbout:   {0x82, 0x50, 0xdf, 0xff},
	}
	for screen, want := range bases {
		data, err := renderFrame(screen)
		if err != nil {
			t.Fatalf("renderFrame(%d): %v", screen, err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("renderFrame(%d): not a PNG: %v", screen, err)
		}
		if got := img.At(5, 200); got != want {
			t.Fatalf("screen %d base pixel = %v, want %v", screen, got, want)
		}
		if got := img.At(5, 10); got != (color.RGBA{0xf0, 0xf6, 0xfc, 0xff}) {
			t.Fatalf("screen %d header pixel = %v", screen, got)
		}
	}
}

func request(t *testing.T, conn net.Conn, req noadb.HookRequest) *noadb.HookResponse {
	t.Helper()
	line, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		t.Fatalf("write request: %v", err)
	}
	reader := bufio.NewReader(conn)
	raw, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	var resp noadb.HookResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode response %q: %v", raw, err)
	}
	return &resp
}

func TestServeConnRoundTripAndClose(t *testing.T) {
	p := startedPeer()
	client, server := net.Pipe()
	defer client.Close()

	shutdownCalled := make(chan struct{})
	done := make(chan struct{})
	go func() {
		p.serveConn(server, func() { close(shutdownCalled); server.Close() })
		close(done)
	}()

	resp := request(t, client, noadb.HookRequest{Op: noadb.HookOpSnapshot})
	if !resp.OK || resp.Tree == nil {
		t.Fatalf("snapshot over the wire = %+v", resp)
	}

	resp = request(t, client, noadb.HookRequest{Op: noadb.HookOpClose})
	if !resp.OK {
		t.Fatalf("close over the wire = %+v", resp)
	}
	select {
	case <-shutdownCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("a completed close must shut the peer down")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("serveConn must return after a completed close")
	}
}

func TestServeConnGarbageLineAnswersWithError(t *testing.T) {
	p := startedPeer()
	client, server := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() {
		p.serveConn(server, func() {})
		close(done)
	}()

	if _, err := client.Write([]byte("{not json}\n")); err != nil {
		t.Fatal(err)
	}
	raw, err := bufio.NewReader(client).ReadString('\n')
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var resp noadb.HookResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.OK || !strings.Contains(resp.Error, "decode request") {
		t.Fatalf("garbage line = %+v", resp)
	}
	// The connection ends when the client stops writing.
	client.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("serveConn must return on EOF")
	}
}

func TestTreeBoundsAreHonestFrameCoordinates(t *testing.T) {
	p := startedPeer()
	tree := p.tree()
	if tree.Bounds != (uitree.Bounds{0, 0, 1080, 2400}) {
		t.Fatalf("root bounds = %v", tree.Bounds)
	}
	if err := uitree.Validate(tree); err != nil {
		t.Fatalf("tree invalid: %v", err)
	}
}
