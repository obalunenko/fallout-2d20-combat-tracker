//go:build windows

package selfupdate

import (
	"os/exec"
	"syscall"
)

// detachedProcess is the DETACHED_PROCESS creation flag: the child does not
// inherit the parent's console.
const detachedProcess = 0x00000008

// detach starts the child without the parent's console and in a process
// group of its own, so a console signal to the original launch does not
// reach it.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess}
}
