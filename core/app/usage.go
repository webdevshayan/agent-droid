package app

// Usage is the full help text, mirrored by core/README.md.
const Usage = `AgentDroid — an Android CLI for AI agents.

Every screen is dumped as numbered element refs @e1..@eN. Refs are resolved
against the CURRENT screen, so run ` + "`snapshot`" + ` again after every action.

Usage:
  agentdroid devices                      list attached devices (adb runtime)
  agentdroid launch <path.apk>            install+start an app (sim: session start)
  agentdroid install <path.apk>           alias of launch
  agentdroid close                        end the session (adb: HOME key)
  agentdroid apk inspect <apk> [--json]   statically inspect an APK: identity, permissions, components, ABIs, signing — no adb, no device
  agentdroid snapshot [--xml]             print screen elements as refs
  agentdroid tap @eN                      tap an element's center
  agentdroid type <text>                  type into the focused element
  agentdroid swipe @eA @eB                swipe between two elements
  agentdroid swipe x1 y1 x2 y2            swipe between coordinates
  agentdroid screenshot [--out <path>]    capture a PNG (no --out: stdout)
  agentdroid clear @eN                    focus element, then delete its text
  agentdroid back | home                  system navigation keys
  agentdroid --runtime sim <command>      run against the simulated app
  agentdroid --runtime no-adb <command>   run an APK via the Android Translation Layer
                                          (a plain Linux process — no adb, no emulator)
  agentdroid --runtime winedroid <command>  run an APK via the WineDroid launcher
                                          (same driver hook, different host layer)
  agentdroid [--serial <id>] <command>    target a specific device (adb)
  agentdroid launch <path.apk> --session <name> [--runtime fake-login|atl|winedroid]
                                          start a zero-storage runtime session
  agentdroid <command> --session <name>   snapshot/tap/type/screenshot/close a live session
  agentdroid serve --backend fake-login|atl|winedroid --session <name> [--stdio]
                                          serve a session (used by launch; scriptable)
  agentdroid help | --version             this text / build version

Try it with no device at all:
  agentdroid --runtime sim launch demo.apk
  agentdroid --runtime sim snapshot
  agentdroid --runtime sim tap @e3

Agent loop:
  1. agentdroid snapshot        -> read @eN refs, decide what to do
  2. agentdroid tap @e3         -> act by ref
  3. agentdroid type "hello"    -> fill the focused field
  4. agentdroid snapshot        -> verify the new screen

Exit codes: 0 success, 1 runtime error (no device, adb missing, install
failed, ...), 2 usage error (bad arguments).

Docs: https://github.com/webdevshayan/agent-droid
`
