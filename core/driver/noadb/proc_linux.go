//go:build linux

package noadb

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// verifyRuntimePID guards the re-attach kill against PID reuse: the state
// file is the only record of which process was the launcher, and a reused
// PID must never receive the runtime's signals. /proc is consulted for the
// recorded APK path; an unreadable or mismatched PID reads as "not ours".
// On other Unix systems there is no /proc — see proc_other.go for the
// trust-the-record behavior the session backends share.
func verifyRuntimePID(pid int, apk string) bool {
	if pid <= 0 || !filepath.IsAbs(apk) {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	// cmdline is NUL-separated argv. The proof is an exact element match of
	// the recorded absolute APK path: a substring hit would also match an
	// APK path living inside a longer argument (a directory prefix, a
	// longer filename) and authorize signalling an innocent process group.
	for _, arg := range strings.Split(string(data), "\x00") {
		if arg == apk {
			return true
		}
	}
	return false
}
