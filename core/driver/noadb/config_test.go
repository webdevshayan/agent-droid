package noadb

import (
	"errors"
	"strings"
	"testing"
)

func TestResolveLauncherDefaults(t *testing.T) {
	t.Setenv(EnvBin, "")
	t.Setenv(EnvArgs, "")
	cfg, err := atlConfig().resolveLauncher()
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if cfg.bin != DefaultLauncher {
		t.Fatalf("bin = %q, want %q", cfg.bin, DefaultLauncher)
	}
	args := cfg.substituteArgs("/tmp/demo.apk", HookAddrPrefix+"x")
	want := []string{"--agentdroid-driver=" + HookAddrPrefix + "x", "/tmp/demo.apk"}
	if len(args) != len(want) || args[0] != want[0] || args[1] != want[1] {
		t.Fatalf("args = %q, want %q", args, want)
	}
}

func TestResolveLauncherEnvOverrides(t *testing.T) {
	t.Setenv(EnvBin, "/opt/atl/launcher")
	t.Setenv(EnvArgs, "run --apk {apk} --hook {hook}")
	cfg, err := atlConfig().resolveLauncher()
	if err != nil {
		t.Fatalf("env override: %v", err)
	}
	args := cfg.substituteArgs("demo.apk", "@hook-addr")
	want := []string{"run", "--apk", "demo.apk", "--hook", "@hook-addr"}
	if len(args) != len(want) {
		t.Fatalf("args = %q, want %q", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("args = %q, want %q", args, want)
		}
	}
}

func TestResolveLauncherRejectsTemplateWithoutAPK(t *testing.T) {
	t.Setenv(EnvArgs, "--verbose --hook {hook}")
	_, err := atlConfig().resolveLauncher()
	if !errors.Is(err, ErrArgsTemplate) {
		t.Fatalf("template without {apk} = %v, want ErrArgsTemplate", err)
	}
}

func TestLauncherAvailableSurfacesErrATLMissing(t *testing.T) {
	t.Setenv(EnvBin, "definitely-not-a-real-launcher-binary-9f3a")
	cfg, err := atlConfig().resolveLauncher()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.available() {
		t.Fatal("a missing launcher must not report available")
	}
	if !strings.Contains(ErrATLMissing.Error(), "install it from") {
		t.Fatalf("missing-ATL error must tell the caller how to fix it: %v", ErrATLMissing)
	}
}
