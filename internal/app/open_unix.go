//go:build !windows

package app

import (
	"os/exec"
	"syscall"
)

// detachCmd starts the browser opener in its own session so closing the
// terminal does not kill a newly launched browser.
func detachCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
