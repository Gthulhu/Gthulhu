package scx

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"
)

// ChildProcess wraps an upstream scx_* child process with bounded graceful stop.
// Done is closed once the process exits, so multiple callers can observe exit
// safely and Stop can be called unconditionally in defer.
type ChildProcess struct {
	cmd  *exec.Cmd
	done chan struct{}

	mu      sync.Mutex
	exitErr error
}

// StartChild starts binary with args on a dedicated OS-thread-locked goroutine
// that stays alive until the child exits. Linux Pdeathsig tracks the spawning
// OS thread rather than the parent process, so locking the thread prevents Go
// thread retirement from sending spurious SIGKILL to the running scheduler.
func StartChild(binary string, args []string) (*ChildProcess, error) {
	cmd := exec.Command(binary, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	configureChildProcAttr(cmd)

	c := &ChildProcess{
		cmd:  cmd,
		done: make(chan struct{}),
	}
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		if err := cmd.Start(); err != nil {
			started <- fmt.Errorf("start %s: %w", binary, err)
			return
		}
		started <- nil

		err := cmd.Wait()
		c.mu.Lock()
		c.exitErr = err
		c.mu.Unlock()
		close(c.done)
	}()

	if err := <-started; err != nil {
		return nil, err
	}
	return c, nil
}

// Done returns a channel that is closed once the child terminates.
func (c *ChildProcess) Done() <-chan struct{} {
	return c.done
}

// ExitErr returns the child's wait error after Done is closed.
func (c *ChildProcess) ExitErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exitErr
}

// Stop sends SIGTERM and falls back to SIGKILL after timeout. It is safe to
// call even if the child has already exited.
func (c *ChildProcess) Stop(timeout time.Duration) error {
	if c == nil || c.cmd == nil || c.cmd.Process == nil {
		return nil
	}
	select {
	case <-c.done:
		return c.ExitErr()
	default:
	}
	_ = c.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-c.done:
		return c.ExitErr()
	case <-time.After(timeout):
		_ = c.cmd.Process.Kill()
		<-c.done
		return c.ExitErr()
	}
}

// WaitForPath polls until path exists, ctx is canceled, child exits, or timeout
// elapses.
func WaitForPath(ctx context.Context, path string, child *ChildProcess, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	var childDone <-chan struct{}
	if child != nil {
		childDone = child.Done()
	}

	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-childDone:
			if err := child.ExitErr(); err != nil {
				return fmt.Errorf("scx child exited before pinning %s: %w", path, err)
			}
			return fmt.Errorf("scx child exited with status 0 before pinning %s", path)
		case <-deadline.C:
			return fmt.Errorf("timed out waiting for %s after %s", path, timeout)
		case <-ticker.C:
		}
	}
}
