//go:build linux

package server

import (
	"os/exec"
	"syscall"
)

func setOpenVPNParentDeath(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}
