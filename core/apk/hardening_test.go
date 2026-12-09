package apk

// Hardening edges: the branches the real fixture and the happy-path
// synthetic manifests do not reach. Everything here targets the 90%
// coverage gate AND pins real rejection behavior — caps, truncated
// structures, malformed signing blocks, the UTF-8 pool path end to end.

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTemp(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "probe.apk")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInspectRejectsNonArchivesAndEmptyManifests(t *testing.T) {
	if _, err := Inspect(filepath.Join(t.TempDir(), "missing.apk")); err == nil {
		t.Fatal("missing file must error")
	}
	if _, err := Inspect(writeTemp(t, []byte("definitely not a zip"))); err == nil {
		t.Fatal("non-zip must error")
	}
	// A valid zip with no manifest entry.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("readme.txt")
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("hello"))
	zw.Close()
	if _, err := Inspect(writeTemp(t, buf.Bytes())); err == nil || !strings.Contains(err.Error(), "not an Android package") {
		t.Fatalf("manifest-less zip = %v, want the not-an-APK error", err)
	}
}

// buildZip makes a plain archive from name->content pairs.
func buildZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// appendSigBlock inserts an APK signing block before the central directory
// and rewrites the EOCD offset — the exact surgery apksigner performs.
func appendSigBlock(t *testing.T, apkBytes []byte, id uint32) []byte {
	t.Helper()
	size := int64(len(apkBytes))
	// Locate the EOCD (no comment): it ends at EOF.
	tail := apkBytes[size-22:]
	if string(tail[:4]) != "PK\x05\x06" {
		t.Fatal("fixture zip without comment-free EOCD")
	}
	cdOffset := int64(binary.LittleEndian.Uint32(tail[16:20]))

	pair := make([]byte, 8+4+4) // len u64 + id u32 + 4 bytes of value
	binary.LittleEndian.PutUint64(pair[0:8], 8)
	binary.LittleEndian.PutUint32(pair[8:12], id)
	pair[12] = 0xDE
	pair[13] = 0xAD

	blockSize := len(pair) + 8 + 16 // pairs + trailing size + magic
	block := make([]byte, 0, blockSize)
	block = append(block, pair...)
	block = append(block, make([]byte, 8)...) // trailing size placeholder
	block = append(block, sigBlockMagic...)

	out := make([]byte, 0, len(apkBytes)+blockSize)
	out = append(out, apkBytes[:cdOffset]...)
	out = append(out, block...)
	out = append(out, apkBytes[cdOffset:]...)

	newCD := cdOffset + int64(blockSize)
	newEOCD := int64(len(out)) - 22
	binary.LittleEndian.PutUint32(out[newEOCD+16:newEOCD+20], uint32(newCD))
	binary.LittleEndian.PutUint64(block[8+8:8+8+8], uint64(blockSize)) // trailing size
	copy(out[cdOffset:cdOffset+int64(blockSize)], block)
	return out
}

func TestInspectDetectsV2AndV3SigningBlocks(t *testing.T) {
	fixture, err := os.ReadFile("testdata/fdroid-client-2000053.apk")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id     uint32
		scheme string
	}{
		{sigIDV2, "v2"},
		{sigIDV3, "v3"},
		{sigIDV31, "v3.1"},
	} {
		signed := appendSigBlock(t, fixture, tc.id)
		info, err := Inspect(writeTemp(t, signed))
		if err != nil {
			t.Fatalf("%s block: Inspect = %v", tc.scheme, err)
		}
		found := false
		for _, s := range info.Signing {
			if s == tc.scheme {
				found = true
			}
		}
		if !found {
			t.Errorf("%s block not detected; signing = %v", tc.scheme, info.Signing)
		}
	}
}

func TestInspectRejectsMalformedSigningBlocks(t *testing.T) {
	fixture, err := os.ReadFile("testdata/fdroid-client-2000053.apk")
	if err != nil {
		t.Fatal(err)
	}
	// Oversized block size: the block claims more than the file holds.
	bad := appendSigBlock(t, fixture, sigIDV2)
	eocd := int64(len(bad)) - 22
	cdOffset := int64(binary.LittleEndian.Uint32(bad[eocd+16 : eocd+20]))
	binary.LittleEndian.PutUint64(bad[cdOffset-24:cdOffset-16], uint64(len(bad))+1024)
	if _, err := Inspect(writeTemp(t, bad)); err == nil {
		t.Fatal("oversized signing block must error")
	}
	// Garbage pair length inside the block.
	bad2 := appendSigBlock(t, fixture, sigIDV2)
	eocd2 := int64(len(bad2)) - 22
	cdOffset2 := int64(binary.LittleEndian.Uint32(bad2[eocd2+16 : eocd2+20]))
	blockStart := cdOffset2 - 8 - int64(binary.LittleEndian.Uint64(bad2[cdOffset2-24:cdOffset2-16]))
	binary.LittleEndian.PutUint64(bad2[blockStart+8:blockStart+16], 0xFFFF_FFFF)
	if _, err := Inspect(writeTemp(t, bad2)); err == nil {
		t.Fatal("garbage pair length must error")
	}
}

func TestPoolStringEdges(t *testing.T) {
	// UTF-8 pool: two-byte length prefixes for a long string.
	long := strings.Repeat("x", 300)
	man := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": long, "versionCode": "1"}},
		{"/", nil},
	})
	m, err := ParseManifest(man)
	if err != nil {
		t.Fatalf("long utf8 string: %v", err)
	}
	if m.Package != long {
		t.Fatalf("long package id corrupted: %d chars", len(m.Package))
	}
	// UTF-16 pool: truncated payload after the length prefix.
	man16 := buildManifest(t, false, [][2]any{
		{"manifest", map[string]string{"package": "com.a"}},
		{"/", nil},
	})
	cut := append([]byte(nil), man16[:len(man16)-10]...)
	if _, err := ParseManifest(cut); err == nil {
		t.Fatal("truncated utf16 payload must error")
	}
	// UTF-8 pool: truncated payload.
	man8 := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": "com.a"}},
		{"/", nil},
	})
	cut8 := append([]byte(nil), man8[:len(man8)-10]...)
	if _, err := ParseManifest(cut8); err == nil {
		t.Fatal("truncated utf8 payload must error")
	}
}

func TestDecoderCaps(t *testing.T) {
	// String pool count over the cap: craft a pool header directly.
	over := make([]byte, 64)
	binary.LittleEndian.PutUint16(over[0:], axmlChunkXML)
	binary.LittleEndian.PutUint16(over[2:], 8)
	binary.LittleEndian.PutUint32(over[4:], 64)
	// ...the pool arrives via buildManifest below; here we test the count
	// cap through a patched header on a real pool.
	man := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": "x"}},
		{"/", nil},
	})
	poolStart := 8
	binary.LittleEndian.PutUint32(man[poolStart+8:poolStart+12], maxStringCount+1)
	if _, err := ParseManifest(man); err == nil {
		t.Fatal("string count over the cap must error")
	}
	// Attribute count over the cap: patch the manifest element's count.
	man2 := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": "x", "versionName": "v"}},
		{"/", nil},
	})
	// Find the manifest start element: last 20-byte attr ext region before
	// the final end chunk. The manifest elem is the only start element, so
	// its attrExt sits right after the top chunk + pool; the pool size is
	// at poolStart+4.
	poolSize := int(binary.LittleEndian.Uint32(man2[poolStart+4 : poolStart+8]))
	startElem := poolStart + poolSize
	binary.LittleEndian.PutUint16(man2[startElem+28:startElem+30], maxAttrCount+1)
	if _, err := ParseManifest(man2); err == nil {
		t.Fatal("attribute count over the cap must error")
	}
	// attributeSize below the 20-byte layout.
	man3 := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": "x", "versionName": "v"}},
		{"/", nil},
	})
	poolSize3 := int(binary.LittleEndian.Uint32(man3[poolStart+4 : poolStart+8]))
	start3 := poolStart + poolSize3
	binary.LittleEndian.PutUint16(man3[start3+26:start3+28], 8)
	if _, err := ParseManifest(man3); err == nil {
		t.Fatal("attribute size below 20 must error")
	}
	// Attribute table outside the manifest.
	man4 := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": "x", "versionName": "v"}},
		{"/", nil},
	})
	poolSize4 := int(binary.LittleEndian.Uint32(man4[poolStart+4 : poolStart+8]))
	start4 := poolStart + poolSize4
	binary.LittleEndian.PutUint16(man4[start4+24:start4+26], 0xFFF0)
	if _, err := ParseManifest(man4); err == nil {
		t.Fatal("attribute start beyond the manifest must error")
	}
	// Nesting over the depth cap.
	var elems [][2]any
	elems = append(elems, [2]any{"manifest", nil})
	for i := 0; i < maxDepth+10; i++ {
		elems = append(elems, [2]any{"application", nil})
	}
	deep := buildManifest(t, false, elems)
	if _, err := ParseManifest(deep); err == nil {
		t.Fatal("nesting over the depth cap must error")
	}
}

func TestOutputNilGuards(t *testing.T) {
	var info *Info
	if _, err := info.JSON(); err == nil {
		t.Fatal("JSON of nil must error")
	}
	if info.Format() != "" {
		t.Fatal("Format of nil must be empty")
	}
}

func TestAttrIntStopsAtFirstNonDigit(t *testing.T) {
	if got := attrInt("12x"); got != 12 {
		t.Errorf("attrInt(12x) = %d, want 12", got)
	}
	if got := attrInt(""); got != 0 {
		t.Errorf("attrInt(empty) = %d", got)
	}
}

func TestDexAndCertNames(t *testing.T) {
	for _, ok := range []string{"classes.dex", "classes2.dex", "classes12.dex"} {
		if !isDexName(ok) {
			t.Errorf("isDexName(%q) = false", ok)
		}
	}
	for _, bad := range []string{"classesX.dex", "other.dex", "classes.dex.bak", "lib/x/classes.dex"} {
		if isDexName(bad) {
			t.Errorf("isDexName(%q) = true", bad)
		}
	}
	for _, ok := range []string{"META-INF/CERT.RSA", "META-INF/SIGN.DSA", "META-INF/KEY.EC"} {
		if !isV1CertName(ok) {
			t.Errorf("isV1CertName(%q) = false", ok)
		}
	}
	for _, bad := range []string{"META-INF/MANIFEST.MF", "META-INF/services/x", "lib/CERT.RSA", "META-INF/x.CER"} {
		if isV1CertName(bad) {
			t.Errorf("isV1CertName(%q) = true", bad)
		}
	}
}

func TestMultiplePoolsAndMissingPoolRejected(t *testing.T) {
	base := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": "x"}},
		{"/", nil},
	})
	// Duplicate the pool chunk right after the top chunk.
	poolSize := int(binary.LittleEndian.Uint32(base[8+4 : 8+8]))
	dup := make([]byte, 0, len(base)+poolSize)
	dup = append(dup, base[:8+poolSize]...)
	dup = append(dup, base[8:8+poolSize]...)
	dup = append(dup, base[8+poolSize:]...)
	if _, err := ParseManifest(dup); err == nil {
		t.Fatal("two string pools must error")
	}
	// A stream with no pool at all.
	noPool := append([]byte(nil), base[8+poolSize:]...)
	if _, err := ParseManifest(noPool); err == nil {
		t.Fatal("missing string pool must error")
	}
}

func TestReadU64AtAndBlockSchemesTinyFiles(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "tiny")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.Write([]byte("small file"))
	if _, err := blockSchemes(f, 10); err != nil {
		t.Errorf("tiny file should report no schemes, got %v", err)
	}
	if out, err := blockSchemes(f, 0); err != nil || len(out) != 0 {
		t.Fatalf("zero-size file should report no schemes, got %v / %v", out, err)
	}
}
