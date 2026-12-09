# Runtime Adapters

An adapter implements the `Backend` interface (Go, `internal/runtime/backend.go`)
and serves it to the CLI over the session socket — see
[SESSION_PROTOCOL.md](SESSION_PROTOCOL.md) for the wire format.

```go
type Backend interface {
    Launch(apk string) *protocol.Response
    Snapshot() *protocol.Response
    Tap(x, y int) *protocol.Response
    Type(x, y int, text string) *protocol.Response
    Screenshot() *protocol.Response
    Close() *protocol.Response
    Stop() // kill any spawned runtime process; idempotent
}
```

The CLI spawns `agentdroid serve --backend <name> --session <name>` (or any
executable via `--runtime-bin`) as a detached daemon; `serve --stdio` runs the
same protocol on stdin/stdout for embedding or testing.

## Status matrix

| Backend    | Process lifecycle (spawn / keep alive / clean shutdown) | View tree (`snapshot`, tap/type targeting) | Framebuffer (`screenshot`) |
| ---------- | ------------------------------------------------------- | ------------------------------------------ | -------------------------- |
| `fake-login` | ✅ simulated, self-contained                             | ✅ full login app state machine             | ✅ real PNG (540×960)      |
| `atl`      | ✅ real: spawns the ATL launcher, kills the process group on close | ⚠️ needs upstream accessor | ⚠️ needs upstream accessor |
| `winedroid`| ✅ real: spawns the WineDroid launcher, kills the process group on close | ⚠️ needs upstream accessor | ⚠️ needs upstream accessor |

⚠️ means the adapter returns an explicit, documented `unsupported` protocol
error rather than pretending. Nothing in the orchestrator assumes data that is
not there.

**The no-adb runtime already delivers the full loop for ATL apps — and the
same engine now drives WineDroid.** The in-process `--runtime no-adb`
driver (`core/driver/noadb`) spawns the ATL launcher and consumes its
**driver hook** — an NDJSON endpoint on an abstract Unix socket carrying
the view tree, input events and PNG frames (contract:
`core/driver/noadb/hook.go`; reference implementation: `core/driver/atlhook`,
runnable via `core/cmd/hookpeer`). Since issue #4 the engine is identity-
parameterized (`noadb.Config` / `noadb.OpenWith`): `core/driver/winedroid`
runs the identical contract against the WineDroid launcher
(`agentdroid --runtime winedroid …`, state override
`AGENTDROID_WINEDROID_STATE`), with one honest deviation recorded below.
The upstream ATL side is no longer hypothetical: **a working patch ships in
`core/driver/noadb/atl/`** — it turns the ATL launcher into a driver-hook
endpoint (new `--agentdroid-driver=<address>` flag, loopback-TCP Java hook
plus an abstract-socket relay in the launcher). Build it with
`core/driver/noadb/atl/setup_atl.sh` (userspace, no root), put
`android-translation-layer` on PATH, and the no-adb runtime drives real APKs
end to end; see `core/driver/noadb/atl/README.md`.

## What the ATL / WineDroid hooks need

Both runtimes execute APKs as ordinary Linux processes (no emulator, no ADB,
no container), so process management is already real. The two missing pieces
are — and the no-adb driver hook defines their wire contract, so the
upstream work is to speak that contract, not to invent one:

0. **Hook authentication** — the hook is the automation surface of a running
   app, so every connection must open with a first-line
   `{"op":"hello","token":"..."}` handshake whose token the driver minted at
   launch and handed the launcher through its **environment**
   (`AGENTDROID_HOOK_TOKEN`, owner-readable on /proc — never argv, never a
   shared file). A connection without a valid hello gets one
   authentication-error reply and a closed socket; a launcher with no token
   configured serves nobody (fail closed). The handshake itself stays silent
   on the wire: the driver writes hello and op together and reads exactly
   one reply per op. The Java endpoint also publishes its relay port file
   0600. Any adapter that relays to a local endpoint (loopback TCP included)
   must enforce the same handshake — unauthenticated loopback control of a
   foreign user's running session is the failure mode this closes.
1. **View tree dump** — the runtime must expose the app's view hierarchy in
   the `snapshot` response schema (classes, text, ids, bounds, flags).
   * For ATL this is done: the shipped patch (`core/driver/noadb/atl/`)
     makes the launcher serve the tree through the
     `--agentdroid-driver=<address>` hook — the adapter only consumes it.
   * For WineDroid the equivalent hook is a small patch in its window
     management layer.
2. **Framebuffer capture** — the runtime must return the current frame as PNG
   bytes (or raw RGBA + geometry the adapter can convert). A window-surface
   read in the same hook is fine.

Both changes are additive, self-contained, and testable with the `fake-login`
backend as the reference implementation. Once a runtime exposes either hook,
wire it into `processBackend` (`internal/runtime/process.go`) — the session
protocol, refs, rendering and tests stay untouched.

## WineDroid driver deviations (issue #4)

The `winedroid` driver shares the no-adb engine, the hook wire contract and
the hello-token handshake; what differs, and why:

1. **Upstream accessor pending.** WineDroid's equivalent hook is a small
   patch in its window-management layer (see the table above); it does not
   exist upstream yet. Until it lands, `agentdroid --runtime winedroid
   launch demo.apk` spawns the launcher, waits the standard hook deadline,
   and fails with a message that names this document — never a fake
   success. Everything short of the runtime-side hook (process spawn,
   handshake, state persistence, close) is real and covered by the test
   suite, mirroring how the no-adb driver behaved before the ATL patch
   shipped.
2. **Driver default arguments carry the hook flag.** The driver's default
   `AGENTDROID_WINEDROID_ARGS` template is `--agentdroid-driver={hook}
   {apk}` — the same convention the ATL patch implements. The session
   backend (`processBackend`) keeps its documented `{apk}` default because
   it spawns the launcher without a hook. Two consumers of one variable,
   two documented defaults; set `AGENTDROID_WINEDROID_ARGS` explicitly if
   you need the other shape.
3. **Separate state identity.** The state file override is
   `AGENTDROID_WINEDROID_STATE` (default `<cache>/agentdroid/
   winedroid-state.json`), so a no-adb session and a winedroid session can
   coexist; a stale no-adb state file is never read as a winedroid session.
4. **Missing-launcher error is doc-anchored.** Unlike ATL, no upstream URL
   is promised: the error names the runtime, the `AGENTDROID_WINEDROID_BIN`
   override and this document.

## Environment overrides

| Variable                  | Effect                                        |
| ------------------------- | --------------------------------------------- |
| `AGENTDROID_ATL_BIN`      | ATL launcher binary (default: `android-translation-layer` in PATH) |
| `AGENTDROID_ATL_ARGS`     | Argument template for the launcher; `{apk}` is substituted (default: `{apk}`) |
| `AGENTDROID_HOOK_TOKEN`   | The per-launch hook authentication token. The driver mints it at launch and sets it in the launcher's environment; adapters that run the hook by hand (manual smoke tests) must set it themselves — the hook serves nobody without it |
| `AGENTDROID_WINEDROID_BIN`| WineDroid launcher binary (default: `winedroid` in PATH) |
| `AGENTDROID_WINEDROID_ARGS`| Argument template (default: `{apk}`; the `--runtime winedroid` driver defaults to `--agentdroid-driver={hook} {apk}` — see the deviations section) |
| `AGENTDROID_WINEDROID_STATE` | State file override for the winedroid driver (default `<cache>/agentdroid/winedroid-state.json`) |

`--runtime-bin` on the CLI overrides the adapter binary itself (used by the
test suite to re-exec its own binary).

## How this plugs into the driver contract

The CLI drives sessions through `driver.RT` (`core/driver/rt.go`), a
`driver.Driver` implementation over the session client — the same contract
as the adb and sim drivers. `agentdroid launch --session` spawns the
daemon and hands it the APK; `snapshot/tap/type/screenshot/close
--session` attach through `RT`, whose `Dump` renders the view tree as
uiautomator-style XML so `core/snapshot` stays the single ref pipeline.
`Swipe`/`Key`/`Devices` degrade to explicit errors over sessions — the
parser rejects them at exit code 2.

## Writing your own adapter

1. Implement `Backend` (or speak the NDJSON protocol directly and run `agentdroid
   serve --stdio` as a bridge).
2. Register it in `NewBackend` (`internal/runtime/backend.go`) or run it with
   `--runtime-bin`.
3. Add a session test against the `fake-login` flow in `tests/` —
   launch → snapshot → tap/type → screenshot → close is the full contract
   (see `tests/integration_test.go` and `core/driver/rt_test.go`).
