package apk

// Semantic manifest extraction and file-level inspection (ZIP layout,
// signing schemes, provenance). All reads are bounded; nothing here writes
// payload to disk or executes anything.

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	manifestEntry = "AndroidManifest.xml"

	sigBlockMagic = "APK Sig Block 42"
	sigIDV2       = 0x7109871a // APK Signature Scheme v2 block ID
	sigIDV3       = 0xf05368c0 // APK Signature Scheme v3 block ID
	sigIDV31      = 0x1b93ad61 // v3.1 block ID

	mainAction     = "android.intent.action.MAIN"
	launcherAction = "android.intent.category.LAUNCHER"

	maxEOCDWindow = 1 << 16 // max ZIP comment + fixed part, per the ZIP spec
)

// ParseManifest decodes the binary AndroidManifest.xml (raw AXML bytes)
// into a Manifest. Bounded: see the package and axml.go docs.
func ParseManifest(man []byte) (*Manifest, error) {
	events, pool, err := parseAXML(man)
	if err != nil {
		return nil, err
	}
	return manifestFromEvents(events, pool)
}

// manifestFromEvents folds the parsed element events into a Manifest.
func manifestFromEvents(events []*axmlElem, pool []string) (*Manifest, error) {
	_ = pool
	m := &Manifest{}
	var pkg string
	seenRoot := false
	for _, e := range events {
		switch e.name {
		case "manifest":
			if seenRoot {
				return nil, fmt.Errorf("axml: more than one <manifest> element")
			}
			seenRoot = true
			pkg = e.attrs["package"]
			m.Package = pkg
			m.VersionName = e.attrs["versionName"]
			m.VersionCode = attrInt(e.attrs["versionCode"])
		case "uses-sdk":
			m.MinSDK = attrInt(e.attrs["minSdkVersion"])
			m.TargetSDK = attrInt(e.attrs["targetSdkVersion"])
		case "uses-permission", "uses-permission-sdk-23":
			// sdk-23 entries ARE requested permissions (PackageManager lists them)
			if n := e.attrs["name"]; n != "" {
				m.Permissions = append(m.Permissions, n)
			}
		case "application":
			m.Debuggable = e.attrs["debuggable"] == "true"
		case "activity", "activity-alias", "service", "receiver", "provider":
			if n := componentName(pkg, e.attrs["name"]); n != "" {
				switch e.name {
				case "activity":
					m.Activities = append(m.Activities, n)
				case "activity-alias":
					m.ActivityAliases = append(m.ActivityAliases, n)
				case "service":
					m.Services = append(m.Services, n)
				case "receiver":
					m.Receivers = append(m.Receivers, n)
				case "provider":
					m.Providers = append(m.Providers, n)
				}
			}
		// Launchable detection: a filter makes its parent entry point
		// launchable when it carries both the MAIN action and the LAUNCHER
		// category. Parents can be activities OR activity aliases — the
		// F-Droid client, among many real packages, registers its launcher
		// icons through aliases.
		case "intent-filter":
			hasMain, hasLauncher := false, false
			for _, child := range childEvents(events, e, "action") {
				if child.attrs["name"] == mainAction {
					hasMain = true
				}
			}
			for _, child := range childEvents(events, e, "category") {
				if child.attrs["name"] == launcherAction {
					hasLauncher = true
				}
			}
			if hasMain && hasLauncher && e.parent != nil &&
				(e.parent.name == "activity" || e.parent.name == "activity-alias") {
				if n := componentName(pkg, e.parent.attrs["name"]); n != "" {
					m.Launchables = append(m.Launchables, n)
				}
			}
		}
	}
	if !seenRoot {
		return nil, fmt.Errorf("axml: manifest has no <manifest> element")
	}
	sort.Strings(m.Permissions)
	sort.Strings(m.Launchables)
	return m, nil
}

// childEvents returns the children of parent with the given element name.
func childEvents(events []*axmlElem, parent *axmlElem, name string) []*axmlElem {
	var out []*axmlElem
	for _, e := range events {
		if e.name == name && e.parent == parent {
			out = append(out, e)
		}
	}
	return out
}

func attrInt(s string) int64 {
	var v int64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return v // stop at the first non-digit: the resolver already rendered numerics
		}
		v = v*10 + int64(s[i]-'0')
	}
	return v
}

// Inspect statically reads the APK at path. Zero-trust: the file is parsed
// as an archive only — no process spawns, nothing is written to disk.
func Inspect(path string) (*Info, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("apk: open %s: %w", filepath.Base(path), err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("apk: stat %s: %w", filepath.Base(path), err)
	}
	size := st.Size()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return nil, fmt.Errorf("apk: hash %s: %w", filepath.Base(path), err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("apk: rewind %s: %w", filepath.Base(path), err)
	}

	zr, err := zip.NewReader(f, size)
	if err != nil {
		return nil, fmt.Errorf("apk: %s is not a readable ZIP archive: %v", filepath.Base(path), err)
	}

	var manifestBytes []byte
	abis := map[string]bool{}
	var dex []string
	signing := map[string]bool{}
	for _, zf := range zr.File {
		switch {
		case zf.Name == manifestEntry:
			rc, err := zf.Open()
			if err != nil {
				return nil, fmt.Errorf("apk: open %s inside the archive: %w", zf.Name, err)
			}
			data, err := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
			_ = rc.Close()
			if err != nil {
				return nil, fmt.Errorf("apk: read %s: %w", zf.Name, err)
			}
			if int64(len(data)) > maxManifestBytes {
				return nil, fmt.Errorf("apk: %s is over the %d-byte inspection cap", zf.Name, maxManifestBytes)
			}
			manifestBytes = data
		case strings.HasPrefix(zf.Name, "lib/"):
			rest := strings.TrimPrefix(zf.Name, "lib/")
			if i := strings.IndexByte(rest, '/'); i > 0 {
				abis[rest[:i]] = true
			}
		case isDexName(zf.Name):
			dex = append(dex, zf.Name)
		case isV1CertName(zf.Name):
			signing["v1"] = true
		}
	}
	if manifestBytes == nil {
		return nil, fmt.Errorf("apk: no %s entry — not an Android package", manifestEntry)
	}
	m, err := ParseManifest(manifestBytes)
	if err != nil {
		return nil, fmt.Errorf("apk: manifest: %w", err)
	}

	v23, err := blockSchemes(f, size)
	if err != nil {
		return nil, fmt.Errorf("apk: signing block: %w", err)
	}
	for s := range v23 {
		signing[s] = true
	}

	info := &Info{Manifest: *m}
	for abi := range abis {
		info.ABIs = append(info.ABIs, abi)
	}
	sort.Strings(info.ABIs)
	sort.Strings(dex)
	info.DexFiles = dex
	for _, s := range []string{"v1", "v2", "v3", "v3.1"} {
		if signing[s] {
			info.Signing = append(info.Signing, s)
		}
	}
	info.SizeBytes = size
	info.SHA256 = hex.EncodeToString(hash.Sum(nil))
	return info, nil
}

func isDexName(name string) bool {
	if !strings.HasPrefix(name, "classes") || !strings.HasSuffix(name, ".dex") {
		return false
	}
	mid := strings.TrimSuffix(strings.TrimPrefix(name, "classes"), ".dex")
	if mid == "" {
		return true
	}
	for _, c := range mid {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func isV1CertName(name string) bool {
	if !strings.HasPrefix(name, "META-INF/") {
		return false
	}
	base := strings.ToUpper(filepath.Base(name))
	for _, ext := range []string{".RSA", ".DSA", ".EC"} {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	return false
}

// blockSchemes detects the v2/v3 signature schemes: the APK Signing Block
// sits immediately before the ZIP central directory and ends with the
// 16-byte magic. Block IDs map to schemes (0x7109871a v2, 0xf05368c0 v3,
// 0x1b93ad61 v3.1).
func blockSchemes(f *os.File, size int64) (map[string]bool, error) {
	out := map[string]bool{}
	if size < 16+24 {
		return out, nil // too small to carry a signing block: nothing detected
	}
	window := int64(maxEOCDWindow + 22)
	if window > size {
		window = size
	}
	tail := make([]byte, window)
	if _, err := f.ReadAt(tail, size-window); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	// Locate the EOCD: the last record whose comment length matches the
	// bytes after it (robust against a comment that embeds the magic).
	eocd := -1
	for i := len(tail) - 22; i >= 0; i-- {
		if string(tail[i:i+4]) != "PK\x05\x06" {
			continue
		}
		commentLen := int(binary.LittleEndian.Uint16(tail[i+20 : i+22]))
		if i+22+commentLen == len(tail) {
			eocd = i
			break
		}
	}
	if eocd < 0 {
		return nil, fmt.Errorf("no end-of-central-directory record found — truncated archive")
	}
	cdOffset := int64(binary.LittleEndian.Uint32(tail[eocd+16 : eocd+20]))
	if cdOffset < 32 || cdOffset > size {
		return out, nil // no room for a signing block before the directory
	}
	magic := make([]byte, 16)
	if _, err := f.ReadAt(magic, cdOffset-16); err != nil {
		return nil, err
	}
	if string(magic) != sigBlockMagic {
		return out, nil // unsigned with v2+: v1-only or plain archive
	}
	trailing, err := readU64At(f, cdOffset-24)
	if err != nil {
		return nil, err
	}
	// Signing block layout backwards from the directory: [pairs][trailing
	// size u64][magic 16B]. The recorded size covers everything after its
	// own field: pairs + trailing size + magic. So blockStart = cdOffset -
	// 8 - size, and the pairs region is [blockStart+8, cdOffset-24).
	if trailing > uint64(size) || trailing < 24 {
		return nil, fmt.Errorf("signing block size %d is not plausible for a %d-byte file", trailing, size)
	}
	blockStart := cdOffset - 8 - int64(trailing)
	if blockStart < 0 || blockStart+8 > cdOffset-24 {
		return nil, fmt.Errorf("signing block size %d does not fit before the directory", trailing)
	}
	pairs := make([]byte, cdOffset-24-(blockStart+8))
	if _, err := f.ReadAt(pairs, blockStart+8); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	for off := 0; off+12 <= len(pairs); {
		plen := binary.LittleEndian.Uint64(pairs[off : off+8])
		if plen < 4 || uint64(off)+8+plen > uint64(len(pairs)) {
			return nil, fmt.Errorf("signature pair at %d declares length %d, outside the block", off, plen)
		}
		id := binary.LittleEndian.Uint32(pairs[off+8 : off+12])
		switch id {
		case sigIDV2:
			out["v2"] = true
		case sigIDV3:
			out["v3"] = true
		case sigIDV31:
			out["v3.1"] = true
		}
		off += 8 + int(plen)
	}
	return out, nil
}

func readU64At(f *os.File, off int64) (uint64, error) {
	var b [8]byte
	if _, err := f.ReadAt(b[:], off); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b[:]), nil
}
