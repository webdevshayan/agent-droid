//go:build !linux

package noadb

// verifyRuntimePID is the non-Linux fallback: there is no /proc to check
// the recorded process against, so the state record is trusted — the same
// behavior the session backends have when they kill the process group they
// spawned. The Linux build verifies instead (proc_linux.go).
func verifyRuntimePID(pid int, apk string) bool {
	return pid > 0
}
