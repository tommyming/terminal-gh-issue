//go:build windows

package app

import "os/exec"

func detachCmd(*exec.Cmd) {}
