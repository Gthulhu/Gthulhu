//go:build !linux

package scx

import (
	"fmt"
	"runtime"
)

func PreparePrivateHintMapPath(_ string) (string, error) {
	return "", fmt.Errorf("scx_layered hint map is only supported on linux (got %s)", runtime.GOOS)
}

func OpenBPFHintStore(_ string, _ func(tid int) (uint64, error)) (HintStore, error) {
	return nil, fmt.Errorf("scx_layered hint map is only supported on linux (got %s)", runtime.GOOS)
}
