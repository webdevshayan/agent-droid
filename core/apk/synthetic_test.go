package apk

// Synthetic-manifest builders and decoder edge-case tests. The official
// fixture exercises the UTF-16 pool path (modern aapt output); these
// builders exercise the UTF-8 pool path, relative component names, alias
// launchables, malformed headers and pool edges — the branches real APKs
// only half-cover.

import (
	"encoding/binary"
	"testing"
)

// axmlBuilder assembles a minimal-but-real binary manifest: top chunk,
// string pool (UTF-8 or UTF-16), then element chunks from events.
type axmlBuilder struct {
	utf8 bool
	strs []string
}

func (b *axmlBuilder) intern(s string) uint32 {
	for i, have := range b.strs {
		if have == s {
			return uint32(i)
		}
	}
	b.strs = append(b.strs, s)
	return uint32(len(b.strs) - 1)
}

func u16le(v uint16) []byte { return []byte{byte(v), byte(v >> 8)} }

func u32le(v uint32) []byte {
	return []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}
}

func (b *axmlBuilder) poolChunk() []byte {
	var stringsRegion []byte
	offsets := make([]uint32, len(b.strs))
	for i, s := range b.strs {
		offsets[i] = uint32(len(stringsRegion))
		if b.utf8 {
			stringsRegion = append(stringsRegion, utf8Len(len([]rune(s)))...)
			stringsRegion = append(stringsRegion, utf8Len(len(s))...)
			stringsRegion = append(stringsRegion, s...)
			stringsRegion = append(stringsRegion, 0)
		} else {
			stringsRegion = append(stringsRegion, u16le(uint16(len([]rune(s))))...)
			for _, r := range s {
				stringsRegion = append(stringsRegion, u16le(uint16(r))...)
			}
			stringsRegion = append(stringsRegion, 0, 0)
		}
	}
	const headerSize = 28
	stringsStart := headerSize + len(offsets)*4
	size := stringsStart + len(stringsRegion)
	chunk := make([]byte, 0, size)
	chunk = append(chunk, u16le(axmlChunkStringPool)...)
	chunk = append(chunk, u16le(headerSize)...)
	chunk = append(chunk, u32le(uint32(size))...)
	chunk = append(chunk, u32le(uint32(len(b.strs)))...)
	chunk = append(chunk, u32le(0)...) // styleCount
	flags := uint32(0)
	if b.utf8 {
		flags = poolFlagUTF8
	}
	chunk = append(chunk, u32le(flags)...)
	chunk = append(chunk, u32le(uint32(stringsStart))...)
	chunk = append(chunk, u32le(0)...) // stylesStart
	for _, o := range offsets {
		chunk = append(chunk, u32le(o)...)
	}
	chunk = append(chunk, stringsRegion...)
	return chunk
}

// startElemChunk emits one START_ELEMENT with attribute entries.
func startElemChunk(nameIdx uint32, attrs map[uint32]uint32) []byte {
	const attrSize = 20
	count := len(attrs)
	size := 16 + 20 + count*attrSize // node header + attrExt + attributes
	chunk := make([]byte, 0, size)
	chunk = append(chunk, u16le(axmlChunkStartElem)...)
	chunk = append(chunk, u16le(16)...)            // headerSize
	chunk = append(chunk, u32le(uint32(size))...)  // chunk size
	chunk = append(chunk, u32le(1)...)             // lineNumber
	chunk = append(chunk, u32le(noRef)...)         // comment
	chunk = append(chunk, u32le(noRef)...)         // ns
	chunk = append(chunk, u32le(nameIdx)...)       // name
	chunk = append(chunk, u16le(20)...)            // attributeStart
	chunk = append(chunk, u16le(attrSize)...)      // attributeSize
	chunk = append(chunk, u16le(uint16(count))...) // attributeCount
	chunk = append(chunk, u16le(0)...)             // idIndex
	chunk = append(chunk, u16le(0)...)             // classIndex
	chunk = append(chunk, u16le(0)...)             // styleIndex
	for attrIdx, valIdx := range attrs {
		chunk = append(chunk, u32le(noRef)...)   // attr ns
		chunk = append(chunk, u32le(attrIdx)...) // attr name
		chunk = append(chunk, u32le(valIdx)...)  // rawValue -> pool idx
		chunk = append(chunk, u16le(8)...)       // typed value size
		chunk = append(chunk, 0)                 // res0
		chunk = append(chunk, valueTypeString)   // dataType
		chunk = append(chunk, u32le(valIdx)...)  // data = pool idx
	}
	return chunk
}

func endElemChunk() []byte {
	chunk := make([]byte, 0, 24)
	chunk = append(chunk, u16le(axmlChunkEndElem)...)
	chunk = append(chunk, u16le(16)...)
	chunk = append(chunk, u32le(24)...)
	chunk = append(chunk, u32le(1)...)
	chunk = append(chunk, u32le(noRef)...)
	chunk = append(chunk, u32le(noRef)...)
	chunk = append(chunk, u32le(noRef)...)
	return chunk
}

// buildManifest assembles the full chunk stream. Elements marked "/" close
// the innermost open element; unclosed elements are closed automatically at
// the end, in stack order.
func buildManifest(t *testing.T, utf8 bool, elems [][2]any) []byte {
	t.Helper()
	b := &axmlBuilder{utf8: utf8}
	var body []byte
	open := 0
	for _, e := range elems {
		kind, _ := e[0].(string)
		if kind == "/" {
			body = append(body, endElemChunk()...)
			open--
			continue
		}
		attrs := map[uint32]uint32{}
		if m, ok := e[1].(map[string]string); ok {
			for k, v := range m {
				attrs[b.intern(k)] = b.intern(v)
			}
		}
		body = append(body, startElemChunk(b.intern(kind), attrs)...)
		open++
	}
	for ; open > 0; open-- {
		body = append(body, endElemChunk()...)
	}
	pool := b.poolChunk()
	total := 8 + len(pool) + len(body)
	top := make([]byte, 0, total)
	top = append(top, u16le(axmlChunkXML)...)
	top = append(top, u16le(8)...)
	top = append(top, u32le(uint32(total))...)
	top = append(top, pool...)
	top = append(top, body...)
	if len(top) != total {
		t.Fatalf("assembled %d bytes, declared %d", len(top), total)
	}
	return top
}

func TestParseManifestUTF8PoolIdentity(t *testing.T) {
	man := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": "com.example.app", "versionName": "1.2.3", "versionCode": "7"}},
		{"/", nil},
	})
	m, err := ParseManifest(man)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if m.Package != "com.example.app" || m.VersionName != "1.2.3" || m.VersionCode != 7 {
		t.Fatalf("identity mismatch: %+v", m)
	}
}

func TestParseManifestSDKAliasesAndLaunchables(t *testing.T) {
	man := buildManifest(t, false, [][2]any{
		{"manifest", map[string]string{"package": "com.example.app", "versionCode": "42"}},
		{"uses-sdk", map[string]string{"minSdkVersion": "21", "targetSdkVersion": "34"}},
		{"/", nil},
		{"uses-permission", map[string]string{"name": "android.permission.INTERNET"}},
		{"/", nil},
		{"uses-permission-sdk-23", map[string]string{"name": "android.permission.CAMERA"}},
		{"/", nil},
		{"application", map[string]string{"debuggable": "true"}},
		{"activity", map[string]string{"name": ".Plain"}},
		{"/", nil},
		{"activity-alias", map[string]string{"name": ".Launcher"}},
		{"intent-filter", nil},
		{"action", map[string]string{"name": "android.intent.action.MAIN"}},
		{"/", nil},
		{"category", map[string]string{"name": "android.intent.category.LAUNCHER"}},
		{"/", nil},
	})
	m, err := ParseManifest(man)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if m.MinSDK != 21 || m.TargetSDK != 34 {
		t.Errorf("sdk = %d/%d, want 21/34", m.MinSDK, m.TargetSDK)
	}
	if len(m.Permissions) != 2 {
		t.Errorf("permissions = %v, want INTERNET + CAMERA (sdk-23 entries count)", m.Permissions)
	}
	if !m.Debuggable {
		t.Error("debuggable should follow application@debuggable=true")
	}
	if len(m.Activities) != 1 || m.Activities[0] != "com.example.app.Plain" {
		t.Errorf("activities = %v, want the dot-relative name completed", m.Activities)
	}
	if len(m.ActivityAliases) != 1 || m.ActivityAliases[0] != "com.example.app.Launcher" {
		t.Errorf("aliases = %v, want the dot-relative alias completed", m.ActivityAliases)
	}
	if len(m.Launchables) != 1 || m.Launchables[0] != "com.example.app.Launcher" {
		t.Errorf("launchables = %v, want the alias as the launcher entry", m.Launchables)
	}
}

func TestParseManifestRejectsStructuralAbuse(t *testing.T) {
	man := buildManifest(t, true, [][2]any{
		{"manifest", map[string]string{"package": "x"}},
		{"/", nil},
	})

	cases := []struct {
		name string
		mut  func([]byte) []byte
	}{
		{"top size beyond file", func(b []byte) []byte {
			binary.LittleEndian.PutUint32(b[4:], 0xFFFF_FFFF)
			return b
		}},
		{"top header size too small", func(b []byte) []byte {
			binary.LittleEndian.PutUint16(b[2:], 3)
			return b
		}},
		{"chunk size below header", func(b []byte) []byte {
			binary.LittleEndian.PutUint32(b[8+4:], 3)
			return b
		}},
		{"unclosed element", func(b []byte) []byte {
			return b[:len(b)-24]
		}},
		{"pool header beyond chunk", func(b []byte) []byte {
			binary.LittleEndian.PutUint16(b[8+2:], 0xFFF0)
			return b
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := append([]byte(nil), man...)
			got = tc.mut(got)
			if _, err := ParseManifest(got); err == nil {
				t.Fatalf("%s accepted", tc.name)
			}
		})
	}
}

func TestParseManifestDeepNestingParses(t *testing.T) {
	var elems [][2]any
	elems = append(elems, [2]any{"manifest", map[string]string{"package": "x"}})
	for i := 0; i < 40; i++ {
		elems = append(elems, [2]any{"application", nil})
	}
	for i := 0; i < 41; i++ {
		elems = append(elems, [2]any{"/", nil})
	}
	deep := buildManifest(t, false, elems)
	if _, err := ParseManifest(deep); err != nil {
		t.Fatalf("40-deep nesting rejected: %v", err)
	}
}

func TestComponentNameCompletion(t *testing.T) {
	cases := []struct{ pkg, name, want string }{
		{"com.a", ".B", "com.a.B"},
		{"com.a", "com.a.B", "com.a.B"},
		{"com.a", "", ""},
	}
	for _, tc := range cases {
		if got := componentName(tc.pkg, tc.name); got != tc.want {
			t.Errorf("componentName(%q,%q) = %q, want %q", tc.pkg, tc.name, got, tc.want)
		}
	}
}

// utf8Len renders AXML's 7-bit-continuation length: one byte under 128,
// two bytes (high bit set) above it.
func utf8Len(n int) []byte {
	if n < 128 {
		return []byte{byte(n)}
	}
	return []byte{byte(0x80 | (n >> 8)), byte(n)}
}
