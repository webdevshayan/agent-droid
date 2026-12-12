//go:build windows

package app

import (
	"os/exec"
	"strconv"
	"syscall"
)

// daemonProcAttr detaches the session daemon from the CLI's console
// (windows: DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP — the platform
// equivalent of the unix setsid contract). DETACHED_PROCESS (0x8) is not
// in the stdlib syscall constants; CREATE_NEW_PROCESS_GROUP is.
const detachedProcess = 0x00000008

func daemonProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: detachedProcess | syscall.CREATE_NEW_PROCESS_GROUP}
}

// taskkillTree force-terminates the process tree rooted at pid via
// taskkill.exe — the closest windows equivalent of the unix
// SIGTERM-to-the-group step (see the runtime package for the rationale).
func taskkillTree(pid int) error {
	return exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run()
}

// terminateDaemonTree terminates the daemon's whole process tree; when
// taskkill is unavailable or already too late, the direct process is
// killed instead, so a daemon never outlives a failed launch.
func terminateDaemonTree(daemon *exec.Cmd) {
	if daemon == nil || daemon.Process == nil {
		return
	}
	if err := taskkillTree(daemon.Process.Pid); err != nil {
		_ = daemon.Process.Kill()
	}
}
