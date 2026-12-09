package apk

// Micro-branch coverage: the bounds-check error paths of the readers and
// pool decoder. The corruption table and hardening tests reach most of
// these indirectly; these probes hit the rest deterministically so the
// coverage gate measures real confidence, not luck.

import (
	"encoding/binary"
	"os"
	"testing"
)

func TestReaderBoundsErrors(t *testing.T) {
	buf := []byte{1, 2, 3, 4}
	if _, err := u16(buf, -1); err == nil {
		t.Fatal("u16 negative offset must error")
	}
	if _, err := u16(buf, 3); err == nil {
		t.Fatal("u16 past end must error")
	}
	if _, err := u32(buf, 1); err == nil {
		t.Fatal("u32 past end must error")
	}
	if _, err := u8(buf, 4); err == nil {
		t.Fatal("u8 past end must error")
	}
	if v, err := u32(buf, 0); err != nil || v != 0x04030201 {
		t.Errorf("u32 = %x/%v, want 04030201/nil", v, err)
	}
}

func TestLen7Branches(t *testing.T) {
	// One-byte lengths.
	if n, w, err := len7([]byte{0x05}, 1); err != nil || n != 5 || w != 1 {
		t.Errorf("len7 1-byte = %d/%d/%v", n, w, err)
	}
	// Two-byte (high bit set) for width 1.
	if n, w, err := len7([]byte{0x81, 0x2C}, 1); err != nil || n != 300 || w != 2 {
		t.Errorf("len7 2-byte = %d/%d/%v, want 300/2", n, w, err)
	}
	// Truncated two-byte prefix.
	if _, _, err := len7([]byte{0x81}, 1); err == nil {
		t.Fatal("truncated 2-byte prefix must error")
	}
	// Empty input.
	if _, _, err := len7(nil, 1); err == nil {
		t.Fatal("empty input must error")
	}
	// UTF-16 one-unit length.
	if n, w, err := len7([]byte{0x09, 0x00}, 2); err != nil || n != 9 || w != 2 {
		t.Errorf("len7 utf16 1-unit = %d/%d/%v", n, w, err)
	}
	// UTF-16 wide length (high bit of the low u16 set).
	wide := []byte{0x01, 0x80, 0x02, 0x00}
	if n, w, err := len7(wide, 2); err != nil || n != (1<<16)|2 || w != 4 {
		t.Errorf("len7 utf16 wide = %d/%d/%v", n, w, err)
	}
	// Truncated wide prefix.
	if _, _, err := len7([]byte{0x01, 0x80}, 2); err == nil {
		t.Fatal("truncated wide prefix must error")
	}
}

func TestDecodePoolStringBranches(t *testing.T) {
	// UTF-8: payload shorter than declared.
	if _, err := decodePoolString([]byte{0x0A, 'x'}, true); err == nil {
		t.Fatal("utf8 payload shorter than declared must error")
	}
	// UTF-16: payload shorter than declared.
	if _, err := decodePoolString([]byte{0x05, 0x00, 'a', 0x00}, false); err == nil {
		t.Fatal("utf16 payload shorter than declared must error")
	}
	// UTF-16 valid decode round-trips.
	s, err := decodePoolString([]byte{0x02, 0x00, 'h', 0, 'i', 0, 0, 0}, false)
	if err != nil || s != "hi" {
		t.Fatalf("utf16 decode = %q/%v, want hi", s, err)
	}
	// UTF-8 valid with two-byte length prefixes for both fields (char
	// length, then byte length — the utf8Len helper builds them).
	long := make([]byte, 200)
	for i := range long {
		long[i] = 'z'
	}
	blob := append(append(append([]byte{}, utf8Len(200)...), utf8Len(200)...), long...)
	s8, err := decodePoolString(blob, true)
	if err != nil || s8 != string(long) {
		t.Fatalf("utf8 long decode = %d chars/%v", len(s8), err)
	}
	// Truncated length prefixes.
	if _, err := decodePoolString(nil, true); err == nil {
		t.Fatal("nil utf8 input must error")
	}
	if _, err := decodePoolString(nil, false); err == nil {
		t.Fatal("nil utf16 input must error")
	}
}

func TestParseStringPoolSmallAndOffsetErrors(t *testing.T) {
	// Pool smaller than a header.
	if _, err := parseStringPool([]byte{0x01, 0x00, 0x08, 0x00}); err == nil {
		t.Fatal("tiny pool must error")
	}
	// Strings start beyond the chunk.
	bad := make([]byte, 64)
	bad[0], bad[1] = 0x01, 0x00
	binaryPut16(bad, 2, 28)
	binaryPut32(bad, 4, 64)
	binaryPut32(bad, 8, 1)    // count
	binaryPut32(bad, 20, 100) // stringsStart beyond 64
	if _, err := parseStringPool(bad); err == nil {
		t.Fatal("stringsStart beyond the chunk must error")
	}
}

func binaryPut16(b []byte, off int, v uint16) { b[off] = byte(v); b[off+1] = byte(v >> 8) }
func binaryPut32(b []byte, off int, v uint32) {
	b[off] = byte(v)
	b[off+1] = byte(v >> 8)
	b[off+2] = byte(v >> 16)
	b[off+3] = byte(v >> 24)
}

func TestParseAXMLHeaderGuards(t *testing.T) {
	// Fewer than 8 bytes.
	if _, _, err := parseAXML([]byte{0x03, 0x00}); err == nil {
		t.Fatal("tiny manifest must error")
	}
	// Top header size larger than the file.
	bad := make([]byte, 16)
	binaryPut16(bad, 0, axmlChunkXML)
	binaryPut16(bad, 2, 200)
	if _, _, err := parseAXML(bad); err == nil {
		t.Fatal("header size beyond the file must error")
	}
	// Top size smaller than its own header.
	bad2 := make([]byte, 32)
	binaryPut16(bad2, 0, axmlChunkXML)
	binaryPut16(bad2, 2, 8)
	binaryPut32(bad2, 4, 4)
	if _, _, err := parseAXML(bad2); err == nil {
		t.Fatal("top size below the header must error")
	}
	// Trailing garbage shorter than a chunk header after a valid stream.
	man := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": "x"}},
		{"/", nil},
	})
	binaryPut32(man, 4, uint32(len(man)-3)) // top size no longer tiles
	if _, _, err := parseAXML(man); err == nil {
		t.Fatal("non-tiling top size must error")
	}
	// An end element without a start.
	loose := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": "x"}},
		{"/", nil},
	})
	poolSize := int(binary.LittleEndian.Uint32(loose[8+4 : 8+8]))
	startOff := 8 + poolSize
	endChunk := endElemChunk()
	withLooseEnd := append(append([]byte{}, loose[:startOff]...), endChunk...)
	withLooseEnd = append(withLooseEnd, loose[startOff:]...)
	binaryPut32(withLooseEnd, 4, uint32(len(withLooseEnd)))
	if _, _, err := parseAXML(withLooseEnd); err == nil {
		t.Fatal("a stray end element must error")
	}
}

func TestInspectFixtureSigningSchemeTruth(t *testing.T) {
	// Measured on the official fixture: it is JAR-signed (v1, META-INF
	// certificates) AND carries v2+v3 signing blocks — the spike claim
	// recorded "v1" because the Python prototype only checked META-INF.
	// The Go inspector sees the whole file; pin the full measured set so a
	// scheme regression is visible.
	f, err := os.Open("testdata/fdroid-client-2000053.apk")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	schemes, err := blockSchemes(f, st.Size())
	if err != nil {
		t.Fatalf("blockSchemes on the official fixture = %v", err)
	}
	if !schemes["v2"] || !schemes["v3"] {
		t.Errorf("official fixture signing block = %v, want v2+v3 present", schemes)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
}

func TestPoolOffsetBeyondChunk(t *testing.T) {
	// Valid pool header, but the offset table entry points past the chunk.
	bad := make([]byte, 64)
	bad[0], bad[1] = 0x01, 0x00
	binaryPut16(bad, 2, 28)
	binaryPut32(bad, 4, 64)
	binaryPut32(bad, 8, 1)  // one string
	binaryPut32(bad, 16, 0) // flags: utf16
	binaryPut32(bad, 20, 28)
	binaryPut32(bad, 28, 0xFFFF_FFFF) // offset beyond everything
	if _, err := parseStringPool(bad); err == nil {
		t.Fatal("string offset beyond the chunk must error")
	}
	// Header size below the 28-byte fixed layout.
	bad2 := append([]byte{}, bad...)
	binaryPut16(bad2, 2, 24)
	if _, err := parseStringPool(bad2); err == nil {
		t.Fatal("header size below 28 must error")
	}
}

func TestStartElemTruncationGuards(t *testing.T) {
	// A start-element chunk that stops right after the node header: the
	// attrExt name read must fail loudly, not panic.
	man := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": "x", "versionName": "v"}},
		{"/", nil},
	})
	poolSize := int(binary.LittleEndian.Uint32(man[8+4 : 8+8]))
	startOff := 8 + poolSize
	// Shrink the top chunk to exclude the attribute extension: declare the
	// chunk stream shorter than the attrExt needs.
	cut := append([]byte{}, man[:startOff+16]...)
	binaryPut32(cut, 4, uint32(len(cut)))
	if _, _, err := parseAXML(cut); err == nil {
		t.Fatal("start element without its attrExt must error")
	}
	// headerSize below the 16-byte node header.
	cut2 := append([]byte{}, man[:startOff+16]...)
	binaryPut32(cut2, 4, uint32(len(cut2)))
	binaryPut16(cut2, startOff+2, 8)
	if _, _, err := parseAXML(cut2); err == nil {
		t.Fatal("start element header below 16 bytes must error")
	}
}

func TestBlockSchemesPairGuards(t *testing.T) {
	fixture, err := os.ReadFile("testdata/fdroid-client-2000053.apk")
	if err != nil {
		t.Fatal(err)
	}
	// A pair whose length is below the 4-byte id: must error.
	bad := appendSigBlock(t, fixture, sigIDV2)
	eocd := int64(len(bad)) - 22
	cdOffset := int64(binary.LittleEndian.Uint32(bad[eocd+16 : eocd+20]))
	blockStart := cdOffset - 8 - int64(binary.LittleEndian.Uint64(bad[cdOffset-24:cdOffset-16]))
	binary.LittleEndian.PutUint64(bad[blockStart+8:blockStart+16], 2)
	if _, err := Inspect(writeTemp(t, bad)); err == nil {
		t.Fatal("pair length below 4 must error")
	}
	// An unknown block id is skipped silently: the scheme list stays empty.
	unknown := appendSigBlock(t, fixture, 0x1234_5678)
	info, err := Inspect(writeTemp(t, unknown))
	if err != nil {
		t.Fatalf("unknown block id must not error: %v", err)
	}
	for _, s := range info.Signing {
		if s == "v2" || s == "v3" {
			t.Errorf("unknown id leaked as %q; signing = %v", s, info.Signing)
		}
	}
}
