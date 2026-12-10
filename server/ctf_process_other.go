//go:build !linux

package server

import "os/exec"

func setOpenVPNParentDeath(_ *exec.Cmd) {}
