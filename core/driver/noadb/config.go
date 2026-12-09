// Package noadb implements the no-adb runtime: a driver.Driver that runs an
// APK as a plain Linux process through the Android Translation Layer (ATL),
// with no adb, no device and no emulator.
//
// The driver spawns the ATL launcher with the APK, connects to the launcher's
// driver hook (an automation endpoint the launcher exposes on an abstract
// Unix socket — see docs/ADAPTERS.md), and translates what the hook reports
// into the same uiautomator-style XML every other driver produces. The
// session persists across CLI invocations the way the sim driver's does: a
// small JSON state file (override: AGENTDROID_NOADB_STATE) holding the
// runtime PID and the hook address, guarded by an advisory flock.
//
// The hook wire contract lives in hook.go; a reference implementation of the
// runtime side ships in hookpeer for tests, demos and adapter authors.
package noadb

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Environment overrides and defaults. They mirror the session runtime's
// AGENTDROID_ATL_BIN / AGENTDROID_ATL_ARGS so one mental model covers both
// entry points to the Android Translation Layer.
const (
	// EnvState overrides the state file path (tests and CI use it).
	EnvState = "AGENTDROID_NOADB_STATE"
	// EnvBin overrides the ATL launcher binary.
	EnvBin = "AGENTDROID_NOADB_BIN"
	// EnvArgs overrides the launcher argument template; "{apk}" and "{hook}"
	// are substituted at launch.
	EnvArgs = "AGENTDROID_NOADB_ARGS"
	// EnvHookToken carries the per-launch hook authentication token from
	// the driver to the launcher: the driver mints it at launch, hands it
	// over through the launcher's environment (owner-readable only) and
	// every hook connection must present it in a first-line hello
	// handshake. See hook.go and docs/ADAPTERS.md.
	EnvHookToken = "AGENTDROID_HOOK_TOKEN"

	// DefaultLauncher is the ATL launcher binary looked up in PATH. This is
	// the name upstream installs (gitlab.com/android_translation_layer/
	// android_translation_layer); override with EnvBin for other setups.
	DefaultLauncher = "android-translation-layer"
	// DefaultArgsTemplate enables the driver hook on launchers that support
	// it and hands over the APK. The flag name matches docs/ADAPTERS.md.
	DefaultArgsTemplate = "--agentdroid-driver={hook} {apk}"

	// HookAddrPrefix names the abstract Unix sockets the driver hook listens
	// on: "@agentdroid-noadb-<id>". Kernel-only, nothing on disk.
	HookAddrPrefix = "@agentdroid-noadb-"
)

// Limits enforced defensively inside the driver. The CLI parser applies the
// same caps; the contract is "never trust the caller".
const (
	MaxCoord   = 100000 // swipe/tap coordinate range
	MaxTextLen = 4096   // type payload cap, in bytes
	MaxKey     = 65535  // sane keycode range
	MaxSwipeMS = 60000  // one swipe gesture never runs longer than a minute
)

// Timings for the launch handshake and hook calls. Bounds everywhere: a
// launcher that never opens its hook must fail with a message, not hang the
// CLI forever.
const (
	// ART's first boot compiles the boot image and the app dex (dex2oat)
	// before the launcher reaches the hook startup — measured at 9-20 s
	// even on a warm cache, so 10 s false-negatived every real launch.
	launchHookDeadline = 45 * time.Second
	hookCallTimeout    = 5 * time.Second
	closeHookTimeout   = 2 * time.Second
	closeGrace         = 2 * time.Second
)

// ErrATLMissing is returned by Launch when no Android Translation Layer
// launcher can be found. It is the runtime's contract to point at the
// upstream project instead of a generic failure.
var ErrATLMissing = errors.New(
	"no-adb runtime requires Android Translation Layer; " +
		"install it from https://gitlab.com/android_translation_layer/android_translation_layer")

// ErrArgsTemplate is returned when the launcher argument template cannot
// carry the APK path.
var ErrArgsTemplate = errors.New(
	"launch: " + EnvArgs + " template must contain {apk}")

// launcherConfig is the resolved command line used to start the runtime.
type launcherConfig struct {
	bin      string   // launcher binary, resolved from env or PATH
	argsTmpl []string // argument template words, before substitution
}

// resolveLauncher builds the launcher configuration from the environment:
// EnvBin chooses the binary (DefaultLauncher in PATH otherwise) and EnvArgs
// the argument template (DefaultArgsTemplate otherwise).
func resolveLauncher() (launcherConfig, error) {
	var cfg launcherConfig
	cfg.bin = os.Getenv(EnvBin)
	if cfg.bin == "" {
		cfg.bin = DefaultLauncher
	}
	tmpl := os.Getenv(EnvArgs)
	if tmpl == "" {
		tmpl = DefaultArgsTemplate
	}
	cfg.argsTmpl = strings.Fields(tmpl)
	if len(cfg.argsTmpl) == 0 {
		return cfg, ErrArgsTemplate
	}
	found := false
	for _, a := range cfg.argsTmpl {
		if strings.Contains(a, "{apk}") {
			found = true
			break
		}
	}
	if !found {
		return cfg, ErrArgsTemplate
	}
	return cfg, nil
}

// launcherAvailable reports whether the configured launcher binary can be
// found for execution. Launch turns a miss into ErrATLMissing so the error
// names the cure, not just the symptom.
func (c launcherConfig) launcherAvailable() bool {
	_, err := exec.LookPath(c.bin)
	return err == nil
}

// substituteArgs fills the {apk} and {hook} placeholders of the argument
// template. The hook address is driver-generated, so the runtime cannot be
// talked to by anyone who did not launch it.
func (c launcherConfig) substituteArgs(apk, hook string) []string {
	args := make([]string, len(c.argsTmpl))
	for i, a := range c.argsTmpl {
		a = strings.ReplaceAll(a, "{apk}", apk)
		a = strings.ReplaceAll(a, "{hook}", hook)
		args[i] = a
	}
	return args
}
