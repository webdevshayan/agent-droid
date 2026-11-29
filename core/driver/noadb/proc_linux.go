//go:build linux

package noadb

import (
	"bytes"
	"fmt"
	"os"
)

// verifyRuntimePID guards the re-attach kill against PID reuse: the state
// file is the only record of which process was the launcher, and a reused
// PID must never receive the runtime's signals. /proc is consulted for the
// recorded APK path; an unreadable or mismatched PID reads as "not ours".
// On other Unix systems there is no /proc — see proc_other.go for the
// trust-the-record behavior the session backends share.
func verifyRuntimePID(pid int, apk string) bool {
	if pid <= 0 {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	// cmdline is NUL-separated; the APK path is one of the launcher's
	// arguments, so a substring hit is the identity proof.
	return bytes.Contains(data, []byte(apk))
}
