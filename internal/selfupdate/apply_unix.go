//go:build unix

package selfupdate

import (
	"os/exec"
	"syscall"
)

// detach starts the child in a session of its own, so it has no controlling
// terminal and outlives a terminal that the original launch came from.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
