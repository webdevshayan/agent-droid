package apk_test

// Test-only helpers: reference implementations of the file-level reads the
// contract pins (zip access, hashing). Kept separate so the contract file
// reads like the pin table. The code under test must agree with these.

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func zipReader(f *os.File, size int64) (*zip.Reader, error) {
	return zip.NewReader(f, size)
}

func ioReadAll(rc io.Reader) ([]byte, error) {
	return io.ReadAll(rc)
}
