//go:build unix

package app

import (
	"os/exec"
	"syscall"
)

// daemonProcAttr detaches the session daemon into its own session (setsid)
// so it outlives the CLI process and its whole tree is addressable by
// process group.
func daemonProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// terminateDaemonTree asks the daemon's whole process group to exit
// (SIGTERM), falling back to the single process when the group signal
// fails.
func terminateDaemonTree(daemon *exec.Cmd) {
	if daemon == nil || daemon.Process == nil {
		return
	}
	if err := syscall.Kill(-daemon.Process.Pid, syscall.SIGTERM); err != nil {
		_ = daemon.Process.Kill()
	}
}
