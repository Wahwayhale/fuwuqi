//go:build windows

// Package winproc hides console windows of child processes. HomeServ is built
// as a windowsgui binary (no console of its own), so every console subprocess
// it spawns (wsl.exe, cmd.exe, dism.exe) would otherwise pop a visible console
// window on each invocation.
package winproc

import (
	"os/exec"
	"syscall"
)

// Hide suppresses the console window of a not-yet-started command.
func Hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}
