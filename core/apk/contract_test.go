package apk_test

// Contract tests for the static APK inspector (issue #9). These pin the
// public surface against a REAL APK fetched from its official distribution
// channel, and pin the zero-trust rejection behavior against the five
// corruption classes the spike probe proved loud. They ran RED against the
// contract-first stubs (TDD two-commit: this commit fails, the decoder
// lands green in the next one).
//
// Fixture provenance lives in testdata/PROVENANCE.md. The pinned SHA-256
// and byte size make a silently-swapped fixture impossible: the tests
// refuse to validate the decoder against different bytes.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webdevshayan/agent-droid/core/apk"
)

const (
	fixtureName = "fdroid-client-2000053.apk"
	fixtureSHA  = "dac55a0d17b1edf7e7286b48cfbd70c7c52fbb32a00af062c68830a437c47959"
	fixtureSize = 12_774_751

	// Field pins measured on the official artifact and recorded in
	// agents-db claims/2026-12-09-b2.md (same sha256 prefix).
	pinPackage     = "org.fdroid.fdroid"
	pinVersionName = "2.0.3"
	pinVersionCode = 2_000_053
	pinMinSDK      = 24
	pinTargetSDK   = 37

	pinPermissions     = 31
	pinActivities      = 10 // real <activity> elements — aliases are counted separately
	pinActivityAliases = 3
	pinServices        = 10
	pinReceivers       = 9
	pinProviders       = 4
	pinLaunchables     = 3
	pinDexCount        = 3
	pinABICount        = 4
	pinSigningScheme   = "v1"

	pinLaunchable = "org.fdroid.IconActivity"
	pinPermission = "android.permission.INTERNET"
)

func fixturePath(t *testing.T) string {
	t.Helper()
	p := filepath.Join("testdata", fixtureName)
	st, err := os.Stat(p)
	if err != nil {
		t.Fatalf("official fixture missing from testdata/: %v", err)
	}
	if st.Size() != fixtureSize {
		t.Fatalf("fixture is %d bytes; provenance pins %d — a swapped fixture must never be trusted", st.Size(), fixtureSize)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	// The pinned hash is checked by the inspector itself below; hashing
	// here too keeps the pin independent of the code under test.
	sum := fmtSHA(data)
	if sum != fixtureSHA {
		t.Fatalf("fixture sha256 = %s, want %s — refused", sum, fixtureSHA)
	}
	return p
}

// fmtSHA keeps this file honest without importing the hash package twice.
func fmtSHA(data []byte) string {
	// Imported lazily via a tiny wrapper so the test reads like the pin
	// table; see sha256Hex below.
	return sha256Hex(data)
}

func TestInspectReportsTheOfficialFixture(t *testing.T) {
	info, err := apk.Inspect(fixturePath(t))
	if err != nil {
		t.Fatalf("Inspect = %v", err)
	}

	if info.Package != pinPackage {
		t.Errorf("Package = %q, want %q", info.Package, pinPackage)
	}
	if info.VersionName != pinVersionName {
		t.Errorf("VersionName = %q, want %q", info.VersionName, pinVersionName)
	}
	if info.VersionCode != pinVersionCode {
		t.Errorf("VersionCode = %d, want %d", info.VersionCode, pinVersionCode)
	}
	if info.MinSDK != pinMinSDK {
		t.Errorf("MinSDK = %d, want %d", info.MinSDK, pinMinSDK)
	}
	if info.TargetSDK != pinTargetSDK {
		t.Errorf("TargetSDK = %d, want %d", info.TargetSDK, pinTargetSDK)
	}

	if len(info.Permissions) != pinPermissions {
		t.Errorf("permissions = %d entries, want %d", len(info.Permissions), pinPermissions)
	}
	if !contains(info.Permissions, pinPermission) {
		t.Errorf("permissions missing %q", pinPermission)
	}
	if len(info.Activities) != pinActivities || len(info.Services) != pinServices ||
		len(info.Receivers) != pinReceivers || len(info.Providers) != pinProviders {
		t.Errorf("components = %d/%d/%d/%d, want %d/%d/%d/%d",
			len(info.Activities), len(info.Services), len(info.Receivers), len(info.Providers),
			pinActivities, pinServices, pinReceivers, pinProviders)
	}
	if len(info.ActivityAliases) != pinActivityAliases {
		t.Errorf("activity aliases = %d (%v), want %d", len(info.ActivityAliases), info.ActivityAliases, pinActivityAliases)
	}
	if len(info.Launchables) != pinLaunchables {
		t.Errorf("launchables = %d entries, want %d (%v)", len(info.Launchables), pinLaunchables, info.Launchables)
	}
	if !contains(info.Launchables, pinLaunchable) {
		t.Errorf("launchables missing %q", pinLaunchable)
	}

	if len(info.ABIs) != pinABICount {
		t.Errorf("abis = %d entries (%v), want %d", len(info.ABIs), info.ABIs, pinABICount)
	}
	for _, want := range []string{"arm64-v8a", "armeabi-v7a", "x86", "x86_64"} {
		if !contains(info.ABIs, want) {
			t.Errorf("abis missing %q (%v)", want, info.ABIs)
		}
	}
	if len(info.DexFiles) != pinDexCount {
		t.Errorf("dex files = %d (%v), want %d", len(info.DexFiles), info.DexFiles, pinDexCount)
	}
	if len(info.Signing) == 0 || !contains(info.Signing, pinSigningScheme) {
		t.Errorf("signing = %v, want %q present", info.Signing, pinSigningScheme)
	}
	if info.Debuggable {
		t.Error("Debuggable = true for a production release build")
	}

	if info.SizeBytes != fixtureSize {
		t.Errorf("SizeBytes = %d, want %d", info.SizeBytes, fixtureSize)
	}
	if info.SHA256 != fixtureSHA {
		t.Errorf("SHA256 = %s, want %s", info.SHA256, fixtureSHA)
	}
}

func TestJSONCarriesProvenance(t *testing.T) {
	info, err := apk.Inspect(fixturePath(t))
	if err != nil {
		t.Fatalf("Inspect = %v", err)
	}
	raw, err := info.JSON()
	if err != nil {
		t.Fatalf("JSON = %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("JSON output does not parse: %v", err)
	}
	if doc["sha256"] != fixtureSHA {
		t.Errorf("JSON sha256 = %v, want the pinned hash", doc["sha256"])
	}
	if doc["size_bytes"] != float64(fixtureSize) {
		t.Errorf("JSON size_bytes = %v, want %d", doc["size_bytes"], fixtureSize)
	}
	if doc["package"] != pinPackage {
		t.Errorf("JSON package = %v, want %q", doc["package"], pinPackage)
	}
}

func TestFormatCarriesProvenance(t *testing.T) {
	info, err := apk.Inspect(fixturePath(t))
	if err != nil {
		t.Fatalf("Inspect = %v", err)
	}
	out := info.Format()
	for _, want := range []string{fixtureSHA, "12774751", pinPackage, pinVersionCode_()} {
		if !strings.Contains(out, want) {
			t.Errorf("Format output missing %q", want)
		}
	}
}

func pinVersionCode_() string { return "2000053" }

// TestParseManifestRejectsCorruption pins the five corruption classes the
// spike probe measured (claims/2026-12-09-b2.md): every one must come back
// as a loud, explained error — never a panic, never garbage output.
func TestParseManifestRejectsCorruption(t *testing.T) {
	good := manifestBytes(t)

	cases := []struct {
		name string
		mut  func([]byte) []byte
	}{
		{"tail truncation", func(b []byte) []byte { return b[:len(b)-7] }},
		{"half truncation", func(b []byte) []byte { return b[:len(b)/2] }},
		{"corrupted magic", func(b []byte) []byte {
			b[0], b[1] = 0x99, 0x99
			return b
		}},
		{"string count overflow", func(b []byte) []byte {
			// String pool lives early in the file: its count field sits at
			// chunk start + 8. Blast it to the maximum so any unbounded
			// allocation or dereference dies on the bounds check first.
			binary.LittleEndian.PutUint32(b[8:], 0xFFFF_FFFF)
			return b
		}},
		{"mid-file structural bit flip (first chunk size)", func(b []byte) []byte {
			// The first chunk after the top header starts at byte 8; its
			// declared size is the u32 at +4. Blasting it makes the chunk
			// claim space beyond the manifest — every bounded walk must
			// reject that. Payload-content flips carry no AXML checksum;
			// they are caught at the file layer (ZIP CRC) — see
			// TestInspectRejectsPayloadCorruption.
			hsz := int(binary.LittleEndian.Uint16(b[2:]))
			b[hsz+6] ^= 0xFF
			return b
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := bytes.Clone(good)
			got = tc.mut(got)
			m, err := apk.ParseManifest(got)
			if err == nil {
				t.Fatalf("ParseManifest(%s) accepted corrupted input, got %+v", tc.name, m)
			}
			if strings.TrimSpace(err.Error()) == "" {
				t.Fatalf("ParseManifest(%s) failed without an explanation", tc.name)
			}
		})
	}
}

func manifestBytes(t *testing.T) []byte {
	t.Helper()
	// Extract the real manifest from the fixture through the ZIP layer
	// without depending on the code under test: Go's archive/zip is the
	// reference reader here.
	f, err := os.Open(fixturePath(t))
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer f.Close()
	zr, err := zipReader(f, fixtureSize)
	if err != nil {
		t.Fatalf("fixture is not a valid zip: %v", err)
	}
	for _, zf := range zr.File {
		if zf.Name == "AndroidManifest.xml" {
			rc, err := zf.Open()
			if err != nil {
				t.Fatalf("open manifest: %v", err)
			}
			defer rc.Close()
			data, err := ioReadAll(rc)
			if err != nil {
				t.Fatalf("read manifest: %v", err)
			}
			return data
		}
	}
	t.Fatal("fixture has no AndroidManifest.xml")
	return nil
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
