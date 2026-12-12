package apk

// Bounded binary AXML (AndroidManifest.xml) decoder.
//
// The format is a stream of typed chunks: a string pool (0x0001), namespace
// markers (0x0100/0x0101), start/end element (0x0102/0x0103) and a resource
// map (0x0180), all wrapped in a top-level RES_XML_TYPE (0x0003) chunk.
// Every length and offset below is validated against its enclosing chunk
// before it is used — corrupted or hostile manifests come back as errors,
// never as panics, out-of-bounds reads or unbounded allocations.

import (
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf16"
)

const (
	axmlChunkXML        = 0x0003 // RES_XML_TYPE
	axmlChunkStringPool = 0x0001 // RES_STRING_POOL_TYPE
	axmlChunkStartNS    = 0x0100 // RES_XML_START_NAMESPACE_TYPE
	axmlChunkEndNS      = 0x0101 // RES_XML_END_NAMESPACE_TYPE
	axmlChunkStartElem  = 0x0102 // RES_XML_START_ELEMENT_TYPE
	axmlChunkEndElem    = 0x0103 // RES_XML_END_ELEMENT_TYPE
	axmlChunkResMap     = 0x0180 // RES_XML_RESOURCE_MAP_TYPE

	poolFlagUTF8 = 0x100 // STRING_POOL_UTF8_FLAG

	valueTypeString = 0x03 // TypedValue TYPE_STRING
	valueTypeInt    = 0x10 // TYPE_INT_DEC
	valueTypeHex    = 0x11 // TYPE_INT_HEX
	valueTypeBool   = 0x12 // TYPE_INT_BOOLEAN

	noRef = 0xFFFF_FFFF // NO_REF sentinel for string indices

	// Bound caps: far above anything a real manifest uses, far below
	// anything that could exhaust memory from a crafted header.
	maxStringCount   = 1 << 16
	maxElementCount  = 1 << 16
	maxAttrCount     = 1 << 10
	maxDepth         = 1 << 10
	maxManifestBytes = 8 << 20 // 8 MiB: real manifests stay under 1 MiB
)

// axmlElem is one START_ELEMENT event with its resolved attributes.
type axmlElem struct {
	name   string
	parent *axmlElem
	attrs  map[string]string
}

// axmlParser walks the chunk stream with a cursor.
type axmlParser struct {
	data   []byte
	pool   []string
	elems  int
	depth  int
	stack  []*axmlElem
	byName map[string][]*axmlElem // element name -> events, in file order
}

func u16(b []byte, off int) (uint16, error) {
	if off < 0 || off+2 > len(b) {
		return 0, fmt.Errorf("axml: u16 read at %d is out of bounds (len %d)", off, len(b))
	}
	return binary.LittleEndian.Uint16(b[off:]), nil
}

func u32(b []byte, off int) (uint32, error) {
	if off < 0 || off+4 > len(b) {
		return 0, fmt.Errorf("axml: u32 read at %d is out of bounds (len %d)", off, len(b))
	}
	return binary.LittleEndian.Uint32(b[off:]), nil
}

func u8(b []byte, off int) (byte, error) {
	if off < 0 || off+1 > len(b) {
		return 0, fmt.Errorf("axml: u8 read at %d is out of bounds (len %d)", off, len(b))
	}
	return b[off], nil
}

// parseAXML decodes the binary manifest into the flat element events (file
// order) plus the string pool. Semantic extraction happens on top of this
// in manifestFromEvents.
func parseAXML(data []byte) ([]*axmlElem, []string, error) {
	if len(data) > maxManifestBytes {
		return nil, nil, fmt.Errorf("axml: manifest is %d bytes, over the %d-byte inspection cap", len(data), maxManifestBytes)
	}
	if len(data) < 8 {
		return nil, nil, fmt.Errorf("axml: manifest is %d bytes, too small for a chunk header", len(data))
	}
	typ, err := u16(data, 0)
	if err != nil {
		return nil, nil, err
	}
	if typ != axmlChunkXML {
		return nil, nil, fmt.Errorf("axml: top chunk type is 0x%04x, want 0x%04x (RES_XML_TYPE) — not a binary Android manifest", typ, axmlChunkXML)
	}
	hsz, err := u16(data, 2)
	if err != nil {
		return nil, nil, err
	}
	total, err := u32(data, 4)
	if err != nil {
		return nil, nil, err
	}
	if hsz < 8 || int(hsz) > len(data) {
		return nil, nil, fmt.Errorf("axml: top chunk header size %d is not within the file", hsz)
	}
	if total < uint32(hsz) || uint64(total) > uint64(len(data)) {
		return nil, nil, fmt.Errorf("axml: top chunk size %d is not within the %d-byte manifest", total, len(data))
	}

	p := &axmlParser{data: data[:total], byName: map[string][]*axmlElem{}}
	off := int(hsz)
	for off+8 <= int(total) {
		ctyp, err := u16(data, off)
		if err != nil {
			return nil, nil, err
		}
		chsz, err := u32(data, off+4)
		if err != nil {
			return nil, nil, err
		}
		if chsz < 8 {
			return nil, nil, fmt.Errorf("axml: chunk at %d declares size %d, smaller than a header", off, chsz)
		}
		if uint64(off)+uint64(chsz) > uint64(total) {
			return nil, nil, fmt.Errorf("axml: chunk at %d (type 0x%04x) declares size %d, over the manifest end", off, ctyp, chsz)
		}
		switch ctyp {
		case axmlChunkStringPool:
			if p.pool != nil {
				return nil, nil, fmt.Errorf("axml: more than one string pool (second at %d)", off)
			}
			pool, err := parseStringPool(data[off : off+int(chsz)])
			if err != nil {
				return nil, nil, fmt.Errorf("axml: string pool at %d: %w", off, err)
			}
			p.pool = pool
		case axmlChunkStartElem:
			if err := p.startElem(off); err != nil {
				return nil, nil, err
			}
		case axmlChunkEndElem:
			if err := p.endElem(); err != nil {
				return nil, nil, err
			}
		case axmlChunkStartNS, axmlChunkEndNS, axmlChunkResMap:
			// Namespace bookkeeping and the resource map carry nothing this
			// inspector reports — skipped, but their chunk sizes were still
			// bounds-validated above.
		default:
			// Unknown chunk types are tolerated: Android ships them
			// forward-compatibly. Their declared size still gates the walk.
		}
		off += int(chsz)
	}
	if p.depth != 0 {
		return nil, nil, fmt.Errorf("axml: manifest ends with %d unclosed elements", p.depth)
	}
	if p.pool == nil {
		return nil, nil, fmt.Errorf("axml: manifest carries no string pool")
	}
	return p.allEvents(), p.pool, nil
}

// allEvents returns every start-element event in file order, grouped
// deterministically by element name.
func (p *axmlParser) allEvents() []*axmlElem {
	var out []*axmlElem
	for _, name := range []string{"manifest", "uses-sdk", "uses-permission", "uses-permission-sdk-23",
		"application", "activity", "activity-alias", "service", "receiver", "provider", "intent-filter", "action", "category"} {
		out = append(out, p.byName[name]...)
	}
	return out
}

func (p *axmlParser) startElem(off int) error {
	p.elems++
	if p.elems > maxElementCount {
		return fmt.Errorf("axml: more than %d elements — hostile or not a manifest", maxElementCount)
	}
	p.depth++
	if p.depth > maxDepth {
		return fmt.Errorf("axml: element nesting deeper than %d — hostile or not a manifest", maxDepth)
	}
	hsz, err := u16(p.data, off+2)
	if err != nil {
		return err
	}
	if hsz < 16 {
		return fmt.Errorf("axml: start element at %d declares header size %d, smaller than the 16-byte node header", off, hsz)
	}
	if off+16 > len(p.data) {
		return fmt.Errorf("axml: start element at %d has no room for the node header", off)
	}
	nameIdx, err := u32(p.data, off+20)
	if err != nil {
		return fmt.Errorf("axml: start element at %d: %w", off, err)
	}
	attrStart, err := u16(p.data, off+24)
	if err != nil {
		return err
	}
	attrSize, err := u16(p.data, off+26)
	if err != nil {
		return err
	}
	attrCount, err := u16(p.data, off+28)
	if err != nil {
		return err
	}
	if attrCount > maxAttrCount {
		return fmt.Errorf("axml: element at %d declares %d attributes, over the %d cap", off, attrCount, maxAttrCount)
	}
	if attrSize < 20 {
		return fmt.Errorf("axml: element at %d declares attribute size %d, smaller than the 20-byte layout", off, attrSize)
	}

	var parent *axmlElem
	if len(p.stack) > 0 {
		parent = p.stack[len(p.stack)-1]
	}
	elem := &axmlElem{name: p.str(nameIdx), parent: parent, attrs: map[string]string{}}
	base := off + 16 + int(attrStart)
	for i := 0; i < int(attrCount); i++ {
		a := base + i*int(attrSize)
		if a < 0 || a+20 > len(p.data) {
			return fmt.Errorf("axml: attribute %d of element at %d lies outside the manifest", i, off)
		}
		aindex, err := u32(p.data, a+4)
		if err != nil {
			return err
		}
		rawIdx, err := u32(p.data, a+8)
		if err != nil {
			return err
		}
		// TypedValue: size u16, res0 u8, dataType u8, data u32 — dataType
		// is byte 15, data the u32 at 16.
		dtb, err := u8(p.data, a+15)
		if err != nil {
			return err
		}
		dval, err := u32(p.data, a+16)
		if err != nil {
			return err
		}
		elem.attrs[p.str(aindex)] = resolveValue(p.pool, dtb, rawIdx, dval)
	}
	p.stack = append(p.stack, elem)
	p.byName[elem.name] = append(p.byName[elem.name], elem)
	return nil
}

func (p *axmlParser) endElem() error {
	p.depth--
	if p.depth < 0 {
		return fmt.Errorf("axml: end element without a matching start")
	}
	p.stack = p.stack[:len(p.stack)-1]
	return nil
}

func (p *axmlParser) str(idx uint32) string {
	if idx == noRef || uint64(idx) >= uint64(len(p.pool)) {
		return ""
	}
	return p.pool[idx]
}

// resolveValue renders one attribute value per its TypedValue type.
func resolveValue(pool []string, dtype uint8, rawIdx, dval uint32) string {
	switch dtype {
	case valueTypeString:
		if rawIdx == noRef || uint64(rawIdx) >= uint64(len(pool)) {
			return ""
		}
		return pool[rawIdx]
	case valueTypeInt:
		return fmt.Sprintf("%d", int64(int32(dval)))
	case valueTypeHex:
		return fmt.Sprintf("%d", int64(dval))
	case valueTypeBool:
		if dval == 0 {
			return "false"
		}
		return "true"
	default:
		// Unknown value types (references, floats...) render as their raw
		// word: the inspector reports, it does not interpret.
		return fmt.Sprintf("%d", int64(dval))
	}
}

// parseStringPool decodes a RES_STRING_POOL chunk: header, the offset table,
// then the strings themselves (UTF-8 or UTF-16LE per the flag).
func parseStringPool(chunk []byte) ([]string, error) {
	if len(chunk) < 28 {
		return nil, fmt.Errorf("pool is %d bytes, too small for a header", len(chunk))
	}
	hsz, err := u16(chunk, 2)
	if err != nil {
		return nil, err
	}
	if int(hsz) < 28 || int(hsz) > len(chunk) {
		return nil, fmt.Errorf("pool header size %d is not within the %d-byte chunk", hsz, len(chunk))
	}
	count, err := u32(chunk, 8)
	if err != nil {
		return nil, err
	}
	if count > maxStringCount {
		return nil, fmt.Errorf("pool declares %d strings, over the %d cap — hostile or not a manifest", count, maxStringCount)
	}
	flags, err := u32(chunk, 16)
	if err != nil {
		return nil, err
	}
	start, err := u32(chunk, 20)
	if err != nil {
		return nil, err
	}
	if uint64(start) > uint64(len(chunk)) {
		return nil, fmt.Errorf("pool strings start at %d, outside the %d-byte chunk", start, len(chunk))
	}
	utf8 := flags&poolFlagUTF8 != 0
	out := make([]string, 0, count)
	for i := 0; i < int(count); i++ {
		o, err := u32(chunk, int(hsz)+i*4)
		if err != nil {
			return nil, fmt.Errorf("offset %d: %w", i, err)
		}
		pos := int(start) + int(o)
		if pos < int(start) || pos >= len(chunk) {
			return nil, fmt.Errorf("string %d lives at %d, outside the strings region", i, pos)
		}
		s, err := decodePoolString(chunk[pos:], utf8)
		if err != nil {
			return nil, fmt.Errorf("string %d: %w", i, err)
		}
		out = append(out, s)
	}
	return out, nil
}

// decodePoolString reads one length-prefixed pool string from data.
// UTF-8 pools carry two lengths (characters, then bytes); UTF-16 pools one
// (u16 units). Both use the 7-bit-continuation wide encoding.
func decodePoolString(data []byte, utf8 bool) (string, error) {
	if utf8 {
		_, pos, err := len7(data, 1) // character count — not used for slicing
		if err != nil {
			return "", err
		}
		n, pos2, err := len7(data[pos:], 1) // byte count — bounds the read
		if err != nil {
			return "", err
		}
		if pos+pos2+n > len(data) {
			return "", fmt.Errorf("utf8 string declares %d bytes, only %d remain", n, len(data)-pos-pos2)
		}
		return string(data[pos+pos2 : pos+pos2+n]), nil
	}
	n, pos, err := len7(data, 2)
	if err != nil {
		return "", err
	}
	if pos+2*n > len(data) {
		return "", fmt.Errorf("utf16 string declares %d units, only %d bytes remain", n, len(data)-pos)
	}
	units := make([]uint16, n)
	for i := 0; i < n; i++ {
		u, err := u16(data, pos+i*2)
		if err != nil {
			return "", err
		}
		units[i] = u
	}
	return string(utf16.Decode(units)), nil
}

// len7 reads AXML's 7-bit continuation length: one unit, or two when the
// high bit is set (the first unit's low 7 bits become the high bits).
func len7(data []byte, width int) (int, int, error) {
	if width == 1 {
		if len(data) < 1 {
			return 0, 0, fmt.Errorf("length prefix truncated")
		}
		b := data[0]
		if b&0x80 != 0 {
			if len(data) < 2 {
				return 0, 0, fmt.Errorf("two-byte length prefix truncated")
			}
			return (int(b&0x7F) << 8) | int(data[1]), 2, nil
		}
		return int(b), 1, nil
	}
	lo, err := u16(data, 0)
	if err != nil {
		return 0, 0, err
	}
	if lo&0x8000 != 0 {
		hi, err := u16(data, 2)
		if err != nil {
			return 0, 0, err
		}
		return (int(lo&0x7FFF) << 16) | int(hi), 4, nil
	}
	return int(lo), 2, nil
}

// componentName completes a component name the way PackageManager does:
// a leading dot is relative to the manifest package.
func componentName(pkg, name string) string {
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, ".") {
		return pkg + name
	}
	return name
}
