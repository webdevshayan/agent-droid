//go:build unix

package noadb

import (
	"os/exec"
	"syscall"
)

// setLaunchProcessGroup puts the launcher into its own process group so the
// whole tree goes down at close (unix: Setpgid).
func setLaunchProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// terminateProcessTree asks the launcher's whole process group to exit
// (SIGTERM). Group-level, so grandchildren spawned by the launcher die too.
func terminateProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

// forceKillProcessTree force-kills the launcher's whole process group.
func forceKillProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// terminatePID / forceKillPID handle an attached runtime by bare pid: the
// process is not ours to reap, so the kill is by process group only.
func terminatePID(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
	}
}

func forceKillPID(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}
