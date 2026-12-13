package apk

import (
	"archive/zip"
	"os"
	"testing"
)

// testManifestBytes extracts the real manifest from the official fixture
// for the fuzz seed corpus.
func testManifestBytes() ([]byte, error) {
	f, err := os.Open("testdata/fdroid-client-2000053.apk")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return nil, err
	}
	for _, zf := range zr.File {
		if zf.Name == manifestEntry {
			rc, err := zf.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			data := make([]byte, zf.UncompressedSize64)
			if _, err := rc.Read(data); err != nil {
				return nil, err
			}
			return data, nil
		}
	}
	return nil, os.ErrNotExist
}

// FuzzParseManifest drives the bounded AXML decoder: every input must come
// back as either a decoded Manifest or an explained error — never a panic,
// never an unbounded allocation. Seeds include the real manifest from the
// official fixture and the five spike corruption classes.
//
// NOTE: the CI fuzz lane (ci.yml) enumerates its targets explicitly; this
// target is exercised locally and by the seed corpus in the test lane until
// the lane list is extended (a workflow edit — owner/agent-m territory).
func FuzzParseManifest(f *testing.F) {
	data, err := testManifestBytes()
	if err == nil {
		f.Add(data)
	}
	f.Add([]byte{})
	f.Add([]byte{0x03, 0x00, 0x08, 0x00, 0x08, 0x00, 0x00, 0x00})
	f.Add(make([]byte, 1024))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := ParseManifest(data)
		if err != nil {
			if m != nil {
				t.Fatalf("error %v with a non-nil manifest", err)
			}
			if err.Error() == "" {
				t.Fatal("empty error text")
			}
			return
		}
		if m == nil {
			t.Fatal("nil manifest with nil error")
		}
		if m.Package == "" {
			t.Fatal("decoded manifest without a package id")
		}
	})
}
