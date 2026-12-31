package schedext

import (
	"os"
	"syscall"
)

// The daemon passes a private, one-shot pipe as the first ExtraFiles entry.
// A standalone scheduler has no reporting channel.
const FallbackPipeEnv = "GTHULHU_FALLBACK_FD"

func FallbackPipe() *os.File {
	if os.Getenv(FallbackPipeEnv) != "3" {
		return nil
	}
	// Only the Gthulhu wrapper reports fallback. Keep the descriptor out
	// of the upstream scheduler and any other subprocesses.
	syscall.CloseOnExec(3)
	return os.NewFile(3, "scheduler-fallback")
}

func ReportForcedFallback(pipe *os.File) error {
	if pipe == nil {
		return nil
	}
	_, err := pipe.Write([]byte{1})
	return err
}
