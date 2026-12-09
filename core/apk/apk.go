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
	"errors"
	"fmt"
)

// errNotImplemented marks the contract-first stubs: the surface below is
// pinned by contract_test.go before the decoder exists (TDD two-commit).
var errNotImplemented = errors.New("apk: decoder not implemented yet — contract tests pin the surface first")

// Manifest is the subset of AndroidManifest.xml the inspector reports:
// identity, SDK floors, permissions, components, launchable entry points
// and the debuggable flag. It is the direct product of parsing the binary
// AXML — no file-level facts (sizes, hashes, signing) live here.
type Manifest struct {
	Package     string   `json:"package"`
	VersionName string   `json:"version_name"`
	VersionCode int64    `json:"version_code"`
	MinSDK      int64    `json:"min_sdk"`
	TargetSDK   int64    `json:"target_sdk"`
	Permissions []string `json:"permissions"`
	Activities  []string `json:"activities"`
	Services    []string `json:"services"`
	Receivers   []string `json:"receivers"`
	Providers   []string `json:"providers"`
	Launchables []string `json:"launchables"`
	Debuggable  bool     `json:"debuggable"`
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

// ParseManifest decodes a binary AndroidManifest.xml (the raw AXML bytes)
// into a Manifest. The input must be exactly the manifest chunk stream —
// bounded validation rejects truncations, corrupted headers, string-pool
// overflows and mid-file corruption with loud errors.
func ParseManifest(man []byte) (*Manifest, error) {
	return nil, fmt.Errorf("%w (ParseManifest)", errNotImplemented)
}

// Inspect statically reads the APK at path and returns the full report.
// It never runs the APK, never extracts payload to disk, and rejects
// files that are not valid ZIP archives or whose manifest does not decode.
func Inspect(path string) (*Info, error) {
	return nil, fmt.Errorf("%w (Inspect)", errNotImplemented)
}

// JSON renders the report as machine-readable JSON. The provenance fields
// (size_bytes, sha256) are always included.
func (i *Info) JSON() ([]byte, error) {
	return nil, fmt.Errorf("%w (JSON)", errNotImplemented)
}

// Format renders the report as the human-readable table used by
// `agentdroid apk inspect`. The provenance line (bytes + SHA-256) is
// always included.
func (i *Info) Format() string {
	return ""
}
