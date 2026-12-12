//go:build windows

package runtime

import (
	"os/exec"
	"strconv"
	"syscall"
)

// setRuntimeProcessGroup isolates the launcher from the daemon's console
// process group (windows: CREATE_NEW_PROCESS_GROUP — the platform
// equivalent of the unix Setpgid contract).
func setRuntimeProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// taskkillTree terminates the process tree rooted at pid via taskkill.exe.
// Without /F taskkill can only deliver a WM_CLOSE-style request, which
// console launchers ignore; with /F it force-terminates the whole tree —
// the closest windows equivalent of the unix SIGKILL-to-the-group step.
func taskkillTree(pid int, force bool) error {
	args := []string{"/PID", strconv.Itoa(pid), "/T"}
	if force {
		args = append(args, "/F")
	}
	return exec.Command("taskkill", args...).Run()
}

// terminateRuntimeProcessTree terminates the whole launcher tree. The
// gentle pass is attempted for GUI hosts; console launchers only stop on
// the force pass, so the caller's grace-period escalation
// (killRuntimeProcessTree) stays the reliable path. When taskkill is
// unavailable or already too late, the direct child is killed instead.
func terminateRuntimeProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := taskkillTree(cmd.Process.Pid, false); err != nil {
		_ = cmd.Process.Kill()
	}
}

// killRuntimeProcessTree force-kills the whole launcher tree.
func killRuntimeProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := taskkillTree(cmd.Process.Pid, true); err != nil {
		_ = cmd.Process.Kill()
	}
}
