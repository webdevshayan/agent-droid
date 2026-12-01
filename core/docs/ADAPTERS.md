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

**The no-adb runtime already delivers the full loop for ATL apps.** The
in-process `--runtime no-adb` driver (`core/driver/noadb`) spawns the ATL
launcher and consumes its **driver hook** — an NDJSON endpoint on an
abstract Unix socket carrying the view tree, input events and PNG frames
(contract: `core/driver/noadb/hook.go`; reference implementation:
`core/driver/atlhook`, runnable via `core/cmd/hookpeer`). The upstream side
is no longer hypothetical: **a working patch ships in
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

## Environment overrides

| Variable                  | Effect                                        |
| ------------------------- | --------------------------------------------- |
| `AGENTDROID_ATL_BIN`      | ATL launcher binary (default: `android-translation-layer` in PATH) |
| `AGENTDROID_ATL_ARGS`     | Argument template for the launcher; `{apk}` is substituted (default: `{apk}`) |
| `AGENTDROID_WINEDROID_BIN`| WineDroid launcher binary (default: `winedroid` in PATH) |
| `AGENTDROID_WINEDROID_ARGS`| Argument template (default: `{apk}`)         |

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
