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
//
// The engine is runtime-agnostic: every piece that identifies a launcher —
// environment variable names, default binary and argument template, state
// file name, per-launch socket/log prefixes, and the missing-runtime error —
// is carried by Config. The ATL identity is this package's default
// (atlConfig / Open); other runtimes that speak the same hook contract plug
// in with their own Config via OpenWith. The first such runtime is WineDroid
// (core/driver/winedroid, agent-droid #4).
package noadb

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Environment overrides and defaults of the ATL identity. They mirror the
// session runtime's AGENTDROID_ATL_BIN / AGENTDROID_ATL_ARGS so one mental
// model covers both entry points to the Android Translation Layer.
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

// Config is the per-runtime identity the shared no-adb engine runs with.
// Everything that differs between two hook-driven runtimes lives here; the
// wire contract, the handshake, the PID-reuse proof and the process-group
// teardown are shared and identical for every Config.
type Config struct {
	// RuntimeName is the agent-facing name in every error string, and the
	// --runtime value the error hints at ("no-adb", "winedroid").
	RuntimeName string
	// EnvState, EnvBin and EnvArgs are the environment overrides for the
	// state file path, the launcher binary and the argument template.
	EnvState string
	EnvBin   string
	EnvArgs  string
	// DefaultBin is the launcher binary looked up in PATH when EnvBin is
	// unset; DefaultArgsTemplate the argument template used when EnvArgs is
	// unset ("{apk}" and "{hook}" are substituted at launch).
	DefaultBin          string
	DefaultArgsTemplate string
	// StateFileName is the state file's name under the user cache dir
	// (default: "<cache>/agentdroid/<name>"); each runtime owns one file so
	// separate sessions can coexist.
	StateFileName string
	// HookDirPrefix and LogPrefix name the per-launch socket directory and
	// launcher log file created under the OS temp dir.
	HookDirPrefix string
	LogPrefix     string
	// ErrMissing is returned by Launch when no launcher binary can be
	// found. It must name the runtime and the cure, never a generic
	// failure — and never an upstream URL the repo cannot vouch for.
	ErrMissing error
}

// validate rejects a Config that would silently misbehave: empty identity
// fields or a missing-runtime error would leak into agent-facing strings.
func (c Config) validate() error {
	switch {
	case c.RuntimeName == "":
		return errors.New("noadb.Config: RuntimeName is empty")
	case c.EnvState == "" || c.EnvBin == "" || c.EnvArgs == "":
		return errors.New("noadb.Config: environment override names are empty")
	case c.DefaultBin == "" || c.DefaultArgsTemplate == "":
		return errors.New("noadb.Config: default launcher command is empty")
	case c.StateFileName == "" || c.HookDirPrefix == "" || c.LogPrefix == "":
		return errors.New("noadb.Config: state or temp-file names are empty")
	case c.ErrMissing == nil:
		return errors.New("noadb.Config: ErrMissing must name the missing runtime")
	}
	return nil
}

// atlConfig is the package default: the Android Translation Layer identity
// the no-adb runtime shipped with, byte-for-byte the pre-Config behavior.
func atlConfig() Config {
	return Config{
		RuntimeName:         "no-adb",
		EnvState:            EnvState,
		EnvBin:              EnvBin,
		EnvArgs:             EnvArgs,
		DefaultBin:          DefaultLauncher,
		DefaultArgsTemplate: DefaultArgsTemplate,
		StateFileName:       "noadb-state.json",
		HookDirPrefix:       "agentdroid-noadb-",
		LogPrefix:           "agentdroid-noadb",
		ErrMissing:          ErrATLMissing,
	}
}

// ErrArgsTemplate is the sentinel beneath every per-runtime argument
// template error; errors.Is works across runtimes, ErrArgsTemplateFor
// names the env var that carries the template.
var ErrArgsTemplate = errors.New("template must contain {apk}")

// ErrArgsTemplateFor returns the error for an argument template that cannot
// carry the APK path, naming the env var that carries the template.
func ErrArgsTemplateFor(envArgs string) error {
	return fmt.Errorf("launch: %s %w", envArgs, ErrArgsTemplate)
}

// launcherCommand is the resolved command line used to start the runtime.
type launcherCommand struct {
	bin      string   // launcher binary, resolved from env or PATH
	argsTmpl []string // argument template words, before substitution
}

// resolveLauncher builds the launcher configuration from the environment:
// EnvBin chooses the binary (DefaultBin in PATH otherwise) and EnvArgs the
// argument template (DefaultArgsTemplate otherwise).
func (c Config) resolveLauncher() (launcherCommand, error) {
	var cmd launcherCommand
	cmd.bin = os.Getenv(c.EnvBin)
	if cmd.bin == "" {
		cmd.bin = c.DefaultBin
	}
	tmpl := os.Getenv(c.EnvArgs)
	if tmpl == "" {
		tmpl = c.DefaultArgsTemplate
	}
	cmd.argsTmpl = strings.Fields(tmpl)
	if len(cmd.argsTmpl) == 0 {
		return cmd, ErrArgsTemplateFor(c.EnvArgs)
	}
	found := false
	for _, a := range cmd.argsTmpl {
		if strings.Contains(a, "{apk}") {
			found = true
			break
		}
	}
	if !found {
		return cmd, ErrArgsTemplateFor(c.EnvArgs)
	}
	return cmd, nil
}

// available reports whether the configured launcher binary can be found for
// execution. Launch turns a miss into cfg.ErrMissing so the error names the
// cure, not just the symptom.
func (l launcherCommand) available() bool {
	_, err := exec.LookPath(l.bin)
	return err == nil
}

// substituteArgs fills the {apk} and {hook} placeholders of the argument
// template. The hook address is driver-generated, so the runtime cannot be
// talked to by anyone who did not launch it.
func (l launcherCommand) substituteArgs(apk, hook string) []string {
	args := make([]string, len(l.argsTmpl))
	for i, a := range l.argsTmpl {
		a = strings.ReplaceAll(a, "{apk}", apk)
		a = strings.ReplaceAll(a, "{hook}", hook)
		args[i] = a
	}
	return args
}
