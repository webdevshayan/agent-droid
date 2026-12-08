# The no-adb driver hook for the Android Translation Layer

This directory contains a self-contained patch that turns the upstream ATL
launcher (https://gitlab.com/android_translation_layer/android_translation_layer)
into a launcher that speaks the driver hook contract of `core/driver/noadb/hook.go` —
the missing piece the no-adb runtime needs to drive real APKs without adb,
a device or an emulator.

## What the patch adds

| File | Role |
| --- | --- |
| `AgentDroidDriver.java` | the hook endpoint inside the running app: walks the live view tree for `snapshot`, injects `tap`/`swipe`/`type`/`key` through the same dispatch path real input takes, captures the framebuffer for `screenshot`, and answers `close`. Serves NDJSON on loopback TCP and writes its port to an **0600** port file. Completely inert unless `AGENTDROID_HOOK_PORTFILE` is set, and every connection must open with the `hello` token handshake (`AGENTDROID_HOOK_TOKEN`, the driver's per-launch secret shared only through the launcher's environment) — unauthenticated loopback clients get one error reply and a closed socket. |
| `driver_hook.c` / `driver_hook.h` | launcher-side relay: binds the driver's abstract Unix socket (Java cannot bind abstract sockets), waits for the port file, and pipes bytes between the two — no re-interpretation, so the wire contract stays exactly `hook.go`. |
| `apply_hook.py` | anchor-based patcher: copies the new files in and wires `main.c` (option parsing + hook startup), `WindowManagerImpl.java` (window-root registry), `Activity.java` (activity registry) and `meson.build`. Anchors are exact upstream text; version drift fails loudly instead of silently breaking the tree. |

## Building

`setup_atl.sh` builds the whole stack into a userspace prefix — no root
required, tested on Debian 13:

```sh
core/driver/noadb/atl/setup_atl.sh ./atl-build
# → ./atl-build/prefix/bin/android-translation-layer
```

The script extracts the Debian dependency closure (gtk4, webkitgtk-6.0, ...),
builds wolfSSL (JNI), bionic_translation and art_standalone, applies this
patch, then builds ATL with meson. Plan for roughly an hour on two cores.

## Running

The no-adb runtime picks the patched launcher up automatically once
`android-translation-layer` is on PATH (or via `AGENTDROID_NOADB_BIN`):

```sh
export PATH="$PWD/atl-build/prefix/bin:$PATH"
export LD_LIBRARY_PATH="$PWD/atl-build/prefix/lib:$PWD/atl-build/sysroot/usr/lib/x86_64-linux-gnu"
xvfb-run -a agentdroid --runtime no-adb launch demo.apk
agentdroid --runtime no-adb snapshot   # uiautomator-style XML with @e refs
agentdroid --runtime no-adb tap @e3
agentdroid --runtime no-adb type "hello"
agentdroid --runtime no-adb screenshot > screen.png
agentdroid --runtime no-adb close
```

ATL renders the app in a GTK window, so a display is required — `xvfb-run`
is the headless answer. The screenshot comes straight off that display and
therefore shows the app's real contents.

## Notes

- The patch is deliberately additive: without `--agentdroid-driver` or the
  port-file environment variable, the patched launcher behaves exactly like
  upstream.
- The hook is authenticated: the driver mints a per-launch token, passes it
  in `AGENTDROID_HOOK_TOKEN` (launcher environment), and requires a
  first-line `{"op":"hello","token":...}` handshake on every hook
  connection — on the driver side, the reference peer and the Java endpoint
  alike. Manual smoke tests must set `AGENTDROID_HOOK_TOKEN` themselves;
  the CLI does it automatically.
- CI does not exercise this path (no GUI stack on runners); the hook contract
  is covered end-to-end by the reference hook peer (`core/driver/atlhook`,
  `core/cmd/hookpeer`) that implements the same NDJSON protocol.
- Upstream anchors drift over time. If `apply_hook.py` reports a missing
  anchor, port the hunk — each one is a few lines, and the descriptions name
  their intent.
