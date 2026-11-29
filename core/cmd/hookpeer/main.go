// Command hookpeer runs the reference no-adb driver hook endpoint: the
// launcher-side automation surface the no-adb runtime talks to, running a
// three-screen demo app. Point the runtime at it with
// AGENTDROID_NOADB_BIN=/path/to/hookpeer and AGENTDROID_NOADB_ARGS='{hook}
// {apk}' to drive the full loop with no adb, no device and no emulator.
// See package core/driver/atlhook for the app and the wire contract.
package main

import (
	"os"

	"github.com/webdevshayan/agent-droid/core/driver/atlhook"
)

func main() {
	os.Exit(atlhook.Main(os.Args[1:]))
}
