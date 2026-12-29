//go:build linux

package scx

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func configureChildProcAttr(cmd *exec.Cmd) {
	// SIGKILL only fires if the parent dies abruptly without cleanly stopping
	// the child first, guaranteeing a SIGTERM-ignoring scx_* child cannot
	// survive an ungraceful parent death.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Pdeathsig: syscall.SIGKILL,
	}
}

// ReadBootTime parses btime from /proc/stat for estimating new-thread age.
func ReadBootTime(procRoot string) time.Time {
	if procRoot == "" {
		procRoot = "/proc"
	}
	data, err := os.ReadFile(procRoot + "/stat")
	if err != nil {
		return time.Time{}
	}
	return parseProcBootTime(string(data))
}

func parseProcBootTime(content string) time.Time {
	for _, line := range strings.Split(content, "\n") {
		if !strings.HasPrefix(line, "btime ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return time.Time{}
		}
		sec, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || sec <= 0 {
			return time.Time{}
		}
		return time.Unix(sec, 0)
	}
	return time.Time{}
}
