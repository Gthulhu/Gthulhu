//go:build !linux

package scx

import (
	"os/exec"
	"time"
)

func configureChildProcAttr(_ *exec.Cmd) {}

func ReadBootTime(_ string) time.Time {
	return time.Time{}
}
