// Package winedroid implements the WineDroid runtime: a driver.Driver that
// runs an APK through the WineDroid launcher as a plain Linux process —
// no adb, no device, no emulator. It is the shared no-adb engine
// (core/driver/noadb) running under the WineDroid identity: same driver
// hook wire contract, same hello-token handshake, same state-file session
// persistence, same uiautomator-style XML — a different launcher binary,
// environment identity and missing-runtime error (agent-droid #4).
//
// Protocol deviations from the ATL path are recorded in
// core/docs/ADAPTERS.md. The load-bearing one: WineDroid's upstream driver
// hook accessor (the window-management patch that would serve the view
// tree and the framebuffer) does not exist yet, so until it lands a real
// launch fails honestly at the hook deadline with a message that names
// that document — never a fake success.
package winedroid

import (
	"errors"

	"github.com/webdevshayan/agent-droid/core/driver"
	"github.com/webdevshayan/agent-droid/core/driver/noadb"
)

// Environment overrides of the WineDroid identity. They mirror the ATL
// trio (AGENTDROID_NOADB_STATE/BIN/ARGS) so one mental model covers both
// hook-driven runtimes; AGENTDROID_WINEDROID_BIN/ARGS were already
// documented for the session backend and are reused here.
const (
	// EnvState overrides the state file path (tests and CI use it).
	EnvState = "AGENTDROID_WINEDROID_STATE"
	// EnvBin overrides the WineDroid launcher binary.
	EnvBin = "AGENTDROID_WINEDROID_BIN"
	// EnvArgs overrides the launcher argument template; "{apk}" and
	// "{hook}" are substituted at launch.
	EnvArgs = "AGENTDROID_WINEDROID_ARGS"
)

// DefaultLauncher is the WineDroid launcher binary looked up in PATH.
const DefaultLauncher = "winedroid"

// DefaultArgsTemplate enables the driver hook on launchers that support it
// and hands over the APK — the same --agentdroid-driver convention the ATL
// launcher patch implements.
const DefaultArgsTemplate = "--agentdroid-driver={hook} {apk}"

// ErrWineDroidMissing is returned by Launch when no WineDroid launcher can
// be found. It names the runtime and the cure, and points at the repo's
// own adapter docs instead of inventing an upstream URL.
var ErrWineDroidMissing = errors.New(
	"winedroid runtime requires the WineDroid launcher on PATH " +
		"(override with AGENTDROID_WINEDROID_BIN); it must serve the AgentDroid " +
		"driver hook described in core/docs/ADAPTERS.md")

// config is the WineDroid identity handed to the shared engine.
func config() noadb.Config {
	return noadb.Config{
		RuntimeName:         "winedroid",
		EnvState:            EnvState,
		EnvBin:              EnvBin,
		EnvArgs:             EnvArgs,
		DefaultBin:          DefaultLauncher,
		DefaultArgsTemplate: DefaultArgsTemplate,
		StateFileName:       "winedroid-state.json",
		HookDirPrefix:       "agentdroid-winedroid-",
		LogPrefix:           "agentdroid-winedroid",
		ErrMissing:          ErrWineDroidMissing,
	}
}

// Open returns the WineDroid driver: the shared no-adb engine running as
// the WineDroid identity. It implements the full driver.Driver contract —
// launch, snapshot, input, screenshot, close — exactly like the no-adb
// runtime; only the launcher behind it differs.
func Open() (driver.Driver, error) {
	return noadb.OpenWith(config())
}
