//go:build unix

package runtime

import (
	"os/exec"
	"syscall"
)

// setRuntimeProcessGroup puts the runtime launcher into its own process
// group so the whole tree goes down with the session (unix: Setpgid).
func setRuntimeProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// terminateRuntimeProcessTree asks the launcher's whole process group to
// exit (SIGTERM), falling back to the direct child when the group signal
// fails (e.g. the launcher died before the group could be signalled).
func terminateRuntimeProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pgid := -cmd.Process.Pid
	if err := syscall.Kill(pgid, syscall.SIGTERM); err != nil {
		_ = cmd.Process.Kill()
	}
}

// killRuntimeProcessTree force-kills the launcher's whole process group.
func killRuntimeProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
