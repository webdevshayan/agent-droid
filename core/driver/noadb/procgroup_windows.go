//go:build windows

package noadb

import (
	"os/exec"
	"strconv"
	"syscall"
)

// setLaunchProcessGroup isolates the launcher from the CLI's console
// process group (windows: CREATE_NEW_PROCESS_GROUP — the platform
// equivalent of the unix Setpgid contract).
func setLaunchProcessGroup(cmd *exec.Cmd) {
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

// terminateProcessTree terminates the whole launcher tree. The gentle pass
// is attempted for GUI hosts; console launchers only stop on the force
// pass, so the caller's grace-period escalation (forceKillProcessTree)
// stays the reliable path. When taskkill is unavailable or already too
// late, the direct child is killed instead.
func terminateProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := taskkillTree(cmd.Process.Pid, false); err != nil {
		_ = cmd.Process.Kill()
	}
}

// forceKillProcessTree force-kills the whole launcher tree.
func forceKillProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := taskkillTree(cmd.Process.Pid, true); err != nil {
		_ = cmd.Process.Kill()
	}
}

// terminatePID / forceKillPID handle an attached runtime by bare pid.
func terminatePID(pid int) {
	if pid > 0 {
		_ = taskkillTree(pid, false)
	}
}

func forceKillPID(pid int) {
	if pid > 0 {
		_ = taskkillTree(pid, true)
	}
}
