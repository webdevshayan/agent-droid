package noadb

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"

	"github.com/webdevshayan/agent-droid/core/internal/uitree"
)

// The driver hook is the automation endpoint a runtime launcher exposes so
// this driver can read the view tree and the framebuffer and inject input —
// the integration docs/ADAPTERS.md spells out for the Android Translation
// Layer. The launcher enables it at start (the default argument template
// passes --agentdroid-driver=<address>) and serves newline-delimited JSON
// on an abstract Unix socket: one request object per line in, one response
// object per line out.

// Hook operation names — the verbs the hook understands.
const (
	// HookOpHello opens every hook connection: the first line on the wire
	// must be {"op":"hello","token":"<launch token>"}. The token is
	// minted by the driver at launch and reaches the launcher through
	// its environment; without a valid hello the hook serves nobody —
	// the loopback relay chain would otherwise let any local user drive
	// a foreign session.
	HookOpHello      = "hello"
	HookOpSnapshot   = "snapshot"
	HookOpTap        = "tap"
	HookOpType       = "type"
	HookOpSwipe      = "swipe"
	HookOpKey        = "key"
	HookOpScreenshot = "screenshot"
	HookOpClose      = "close"
)

// maxHookMessage bounds one NDJSON line in both directions. It is generous
// enough for a large view tree or a full-screen PNG; anything bigger is a
// protocol violation, not an allocation lever.
const maxHookMessage = 16 << 20

// MaxHookMessage is the wire bound both hook endpoints enforce, exported
// for reference implementations of the runtime side.
const MaxHookMessage = maxHookMessage

// HookRequest is one command sent to the driver hook. Coordinates are pixel
// coordinates inside the rendered frame, in the runtime's own screen space.
type HookRequest struct {
	Op    string `json:"op"`
	Token string `json:"token,omitempty"` // hello handshake only
	X     int    `json:"x,omitempty"`
	Y     int    `json:"y,omitempty"`
	X2    int    `json:"x2,omitempty"`
	Y2    int    `json:"y2,omitempty"`
	MS    int    `json:"ms,omitempty"`
	Text  string `json:"text,omitempty"`
	Code  int    `json:"code,omitempty"`
}

// HookResponse is the hook's reply. OK=false carries a human-readable
// Error. Tree carries the view hierarchy for snapshot requests as the
// uitree JSON schema (bounds are [x, y, width, height]); PNG carries raw
// PNG bytes for screenshot requests.
type HookResponse struct {
	OK    bool         `json:"ok"`
	Error string       `json:"error,omitempty"`
	Tree  *uitree.Node `json:"tree,omitempty"`
	PNG   []byte       `json:"png,omitempty"`
}

// callHook performs one request/response round trip against the hook at
// addr. Every call opens its own connection, opens it with the hello
// handshake (the session token from the state file) and writes the request
// right after it: the hook answers the request, never the handshake itself,
// so the wire stays one response per op. A fresh dial per command
// re-validates that the runtime is alive.
func callHook(addr, token string, req HookRequest, timeout time.Duration) (*HookResponse, error) {
	conn, err := net.DialTimeout("unix", addr, timeout)
	if err != nil {
		return nil, fmt.Errorf("%s: connect driver hook %s: %w", req.Op, addr, err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return nil, fmt.Errorf("%s: hook deadline: %w", req.Op, err)
	}

	hello, err := json.Marshal(HookRequest{Op: HookOpHello, Token: token})
	if err != nil {
		return nil, fmt.Errorf("%s: encode hook hello: %w", req.Op, err)
	}
	if _, err := conn.Write(append(hello, '\n')); err != nil {
		if hookDiedUnderneath(err) {
			return nil, hookClosedEarly(req.Op)
		}
		return nil, fmt.Errorf("%s: send hook hello: %w", req.Op, err)
	}
	line, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("%s: encode hook request: %w", req.Op, err)
	}
	line = append(line, '\n')
	if _, err := conn.Write(line); err != nil {
		if hookDiedUnderneath(err) {
			return nil, hookClosedEarly(req.Op)
		}
		return nil, fmt.Errorf("%s: send hook request: %w", req.Op, err)
	}

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), maxHookMessage)
	if !sc.Scan() {
		if serr := sc.Err(); serr != nil {
			if hookDiedUnderneath(serr) {
				return nil, hookClosedEarly(req.Op)
			}
			return nil, fmt.Errorf("%s: read hook response: %w", req.Op, serr)
		}
		return nil, hookClosedEarly(req.Op)
	}
	var resp HookResponse
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return nil, fmt.Errorf("%s: decode hook response: %w", req.Op, err)
	}
	return &resp, nil
}

// hookDiedUnderneath reports whether a transport error means the hook's
// socket died mid-handshake: the peer vanished (reset) or the pipe broke
// before any answer arrived. Deadline errors keep their own meaning — a
// hook that accepted but never answered is operationally different from one
// that dropped the connection.
func hookDiedUnderneath(err error) bool {
	return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

// hookClosedEarly is the single error callers get when the hook connection
// died before any answer arrived, whatever the kernel error class.
func hookClosedEarly(op string) error {
	return fmt.Errorf("%s: driver hook closed the connection before answering", op)
}

// hookError maps a hook's failure reply onto a plain error carrying the
// runtime's own explanation. Callers wrap it with the operation name.
func hookError(resp *HookResponse) error {
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	return errors.New("hook request failed without an error message")
}
