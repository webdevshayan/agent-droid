// Package apk reads Android package files statically: the binary
// AndroidManifest, the ZIP layout (dex files, native ABIs), and the
// signing schemes — no adb, no phone, no emulator, no setup.
//
// Zero-trust rules (issue #9, claims/2026-12-09-b2.md), enforced in code:
//
//   - inspect never executes payload code: this package opens the file as
//     an archive and parses bytes. It never spawns processes, never dlopens
//     natives, never interprets dex bytecode.
//   - extraction allowlists only: nothing here writes decoded payload to
//     disk — there is no extraction to disk at all, reads stay in memory
//     with hard size caps.
//   - provenance: every output (human and JSON) carries the input's byte
//     size and SHA-256, so a claim about an APK can always be checked
//     against the exact bytes.
//
// The manifest decoder is bounded: every chunk header, string-pool offset
// and attribute offset is validated against the enclosing chunk before it
// is dereferenced. Corrupted or hostile input comes back as a loud error,
// never a panic and never garbage output.
package apk

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Manifest is the subset of AndroidManifest.xml the inspector reports:
// identity, SDK floors, permissions, components, launchable entry points
// and the debuggable flag. It is the direct product of parsing the binary
// AXML — no file-level facts (sizes, hashes, signing) live here.
type Manifest struct {
	Package         string   `json:"package"`
	VersionName     string   `json:"version_name"`
	VersionCode     int64    `json:"version_code"`
	MinSDK          int64    `json:"min_sdk"`
	TargetSDK       int64    `json:"target_sdk"`
	Permissions     []string `json:"permissions"`
	Activities      []string `json:"activities"`
	ActivityAliases []string `json:"activity_aliases"`
	Services        []string `json:"services"`
	Receivers       []string `json:"receivers"`
	Providers       []string `json:"providers"`
	Launchables     []string `json:"launchables"`
	Debuggable      bool     `json:"debuggable"`
}

// Info is the full inspector report: the manifest facts plus the file-level
// facts (ZIP layout, signing schemes, provenance). SizeBytes and SHA256 are
// always present — they are the provenance contract, not optional extras.
type Info struct {
	Manifest
	ABIs      []string `json:"abis"`
	DexFiles  []string `json:"dex_files"`
	Signing   []string `json:"signing"`
	SizeBytes int64    `json:"size_bytes"`
	SHA256    string   `json:"sha256"`
}

// JSON renders the report as machine-readable JSON with the provenance
// fields (size_bytes, sha256) always included.
func (i *Info) JSON() ([]byte, error) {
	if i == nil {
		return nil, fmt.Errorf("apk: JSON of a nil report")
	}
	raw, err := json.MarshalIndent(i, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("apk: render JSON: %w", err)
	}
	return raw, nil
}

// Format renders the report as the human-readable table used by
// `agentdroid apk inspect`. The provenance line (bytes + SHA-256) is
// always included.
func (i *Info) Format() string {
	if i == nil {
		return ""
	}
	var b strings.Builder
	row := func(label, value string) {
		fmt.Fprintf(&b, "%-14s%s\n", label, value)
	}
	list := func(label string, items []string) {
		row(label, fmt.Sprintf("%d", len(items)))
		for _, s := range items {
			fmt.Fprintf(&b, "  %s\n", s)
		}
	}
	row("package", i.Package)
	row("versionName", i.VersionName)
	row("versionCode", fmt.Sprintf("%d", i.VersionCode))
	row("sdk", fmt.Sprintf("min %d / target %d", i.MinSDK, i.TargetSDK))
	list("permissions", i.Permissions)
	row("components", fmt.Sprintf("%d activities / %d services / %d receivers / %d providers",
		len(i.Activities), len(i.Services), len(i.Receivers), len(i.Providers)))
	list("activities", i.Activities)
	list("aliases", i.ActivityAliases)
	list("services", i.Services)
	list("receivers", i.Receivers)
	list("providers", i.Providers)
	row("launchables", strings.Join(i.Launchables, ", "))
	row("abis", strings.Join(i.ABIs, ", "))
	row("dex", strings.Join(i.DexFiles, ", "))
	row("signing", strings.Join(i.Signing, ", "))
	row("debuggable", fmt.Sprintf("%t", i.Debuggable))
	row("size", fmt.Sprintf("%d bytes", i.SizeBytes))
	row("sha256", i.SHA256)
	return b.String()
}
