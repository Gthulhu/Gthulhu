package scx

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	SchedulerLayered = "scx_layered"
	SchedulerLAVD    = "scx_lavd"
)

var allowedSchedulers = map[string]struct{}{
	"scx_beerland":    {},
	"scx_bpfland":     {},
	"scx_cake":        {},
	"scx_chaos":       {},
	"scx_cosmos":      {},
	"scx_flash":       {},
	"scx_lavd":        {},
	"scx_layered":     {},
	"scx_mitosis":     {},
	"scx_p2dq":        {},
	"scx_pandemonium": {},
	"scx_rlfifo":      {},
	"scx_rustland":    {},
	"scx_rusty":       {},
	"scx_tickless":    {},
	"scx_timely":      {},
	"scx_wd40":        {},
}

// ValidateSchedulerName checks that name is a bare binary name in the allowed
// scx_* allowlist.
func ValidateSchedulerName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("schedulerName is required when mode is scx")
	}
	if filepath.Base(trimmed) != trimmed || strings.Contains(trimmed, string(filepath.Separator)) {
		return fmt.Errorf("schedulerName must be a binary name, got %q", name)
	}
	if _, ok := allowedSchedulers[trimmed]; !ok {
		return fmt.Errorf("schedulerName %q is not in the allowed scx scheduler list", trimmed)
	}
	return nil
}

// ResolveBinary validates name and verifies it resolves to an executable
// directly inside dir, returning its absolute path.
func ResolveBinary(dir, name string) (string, error) {
	if err := ValidateSchedulerName(name); err != nil {
		return "", err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve scheduler binary directory %q: %w", dir, err)
	}
	trimmed := strings.TrimSpace(name)
	cleanPath := filepath.Join(absDir, trimmed)
	if filepath.Dir(cleanPath) != absDir {
		return "", fmt.Errorf("scheduler binary path %q is outside the allowed directory", name)
	}
	info, err := os.Stat(cleanPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("scheduler binary not found: %s", cleanPath)
		}
		return "", fmt.Errorf("stat scheduler binary %s: %w", cleanPath, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("scheduler binary path is a directory: %s", cleanPath)
	}
	if info.Mode()&0o111 == 0 {
		return "", fmt.Errorf("scheduler binary is not executable: %s", cleanPath)
	}
	return cleanPath, nil
}
