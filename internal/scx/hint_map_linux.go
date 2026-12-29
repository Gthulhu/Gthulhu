//go:build linux

package scx

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

const (
	hintMapFilename = "task_hint_map"
	bpfFSMagic      = 0xcafe4a11 // Linux BPF_FS_MAGIC
)

// PreparePrivateHintMapPath validates or creates a private root-owned (0700)
// bpffs directory for scx_layered's pinned task hint map and removes any stale
// pinned map from a previous run. Every filesystem check (bpffs magic, root
// ownership, no symlinks) runs before any mkdir/chmod/remove mutation.
func PreparePrivateHintMapPath(dir string) (string, error) {
	if dir == "" {
		dir = DefaultHintMapDir
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("hint map dir must be an absolute path: %q", dir)
	}
	cleanDir := filepath.Clean(dir)
	if cleanDir == "/" {
		return "", fmt.Errorf("hint map dir must be a dedicated subdirectory, not /")
	}

	info, err := os.Lstat(cleanDir)
	if errors.Is(err, fs.ErrNotExist) {
		if euid := os.Geteuid(); euid != 0 {
			return "", fmt.Errorf("creating root-owned hint map dir %s requires root (euid 0), got euid %d", cleanDir, euid)
		}
		existingAncestor, err := validateExistingAncestors(cleanDir)
		if err != nil {
			return "", err
		}
		if err := requireBPFFS(existingAncestor); err != nil {
			return "", err
		}
		if err := os.MkdirAll(cleanDir, 0o700); err != nil {
			return "", fmt.Errorf("create hint map dir %s: %w", cleanDir, err)
		}
		info, err = os.Lstat(cleanDir)
		if err != nil {
			return "", fmt.Errorf("lstat hint map dir %s: %w", cleanDir, err)
		}
	} else if err != nil {
		return "", fmt.Errorf("lstat hint map dir %s: %w", cleanDir, err)
	}

	if err := validatePrivateDir(cleanDir, info); err != nil {
		return "", err
	}
	if err := requireBPFFS(cleanDir); err != nil {
		return "", err
	}

	// Validate pinPath BEFORE mutating cleanDir permissions so rejecting a
	// directory or symlink at task_hint_map leaves cleanDir untouched.
	pinPath := filepath.Join(cleanDir, hintMapFilename)
	stalePinExists := false
	if pInfo, err := os.Lstat(pinPath); err == nil {
		if pInfo.IsDir() || pInfo.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("pinned hint map path %s must not be a directory or symlink", pinPath)
		}
		stalePinExists = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("lstat pinned hint map %s: %w", pinPath, err)
	}

	if info.Mode().Perm() != 0o700 {
		if err := os.Chmod(cleanDir, 0o700); err != nil {
			return "", fmt.Errorf("chmod hint map dir %s: %w", cleanDir, err)
		}
	}
	if stalePinExists {
		if err := os.Remove(pinPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("remove stale pinned hint map %s: %w", pinPath, err)
		}
	}
	return pinPath, nil
}

// validateExistingAncestors rejects symlink, non-root, or group/world-writable
// ancestors (preventing rename/swap races on parent directories) and returns
// the nearest existing ancestor directory.
func validateExistingAncestors(absPath string) (string, error) {
	var nearest string
	for cur := filepath.Dir(absPath); ; cur = filepath.Dir(cur) {
		info, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			if cur == "/" || cur == "." {
				break
			}
			continue
		}
		if err != nil {
			return "", fmt.Errorf("lstat ancestor %s: %w", cur, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("hint map ancestor %s must be a real directory", cur)
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return "", fmt.Errorf("hint map ancestor %s: unable to verify ownership", cur)
		}
		if st.Uid != 0 {
			return "", fmt.Errorf("hint map ancestor %s must be owned by root (uid 0), got uid %d", cur, st.Uid)
		}
		// Root-owned directories with the sticky bit (such as default 1777
		// bpffs mounts) prevent non-root users from renaming our subdirectory.
		if info.Mode().Perm()&0o022 != 0 && info.Mode()&os.ModeSticky == 0 {
			return "", fmt.Errorf("hint map ancestor %s must not be group/world writable without sticky bit (mode %04o)", cur, info.Mode().Perm())
		}
		if nearest == "" {
			nearest = cur
		}
		if cur == "/" || cur == "." {
			break
		}
	}
	if nearest == "" {
		nearest = "/"
	}
	return nearest, nil
}

func validatePrivateDir(cleanDir string, info os.FileInfo) error {
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("hint map dir %s must be a real directory", cleanDir)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("hint map dir %s: unable to verify ownership", cleanDir)
	}
	if st.Uid != 0 {
		return fmt.Errorf("hint map dir %s must be owned by root (uid 0), got uid %d", cleanDir, st.Uid)
	}
	if _, err := validateExistingAncestors(cleanDir); err != nil {
		return err
	}
	return nil
}

func requireBPFFS(path string) error {
	var sfs unix.Statfs_t
	if err := unix.Statfs(path, &sfs); err != nil {
		return fmt.Errorf("statfs %s: %w", path, err)
	}
	if uint64(sfs.Type) != bpfFSMagic {
		return fmt.Errorf("hint map dir %s is not on bpffs (fs type 0x%x, want 0x%x)", path, uint64(sfs.Type), uint64(bpfFSMagic))
	}
	return nil
}

// BPFHintStore accesses a pinned scx_layered_task_hint_map via thread pidfds.
type BPFHintStore struct {
	m         *ebpf.Map
	startTime func(tid int) (uint64, error)
}

// OpenBPFHintStore opens the pinned scx_layered task hint map and validates its
// type and value ABI (BPF_MAP_TYPE_TASK_STORAGE, 32-byte struct task_hint).
func OpenBPFHintStore(pinPath string, startTime func(tid int) (uint64, error)) (HintStore, error) {
	m, err := ebpf.LoadPinnedMap(pinPath, nil)
	if err != nil {
		return nil, fmt.Errorf("load pinned task hint map %s: %w", pinPath, err)
	}
	if m.Type() != ebpf.TaskStorage {
		_ = m.Close()
		return nil, fmt.Errorf("pinned map %s has type %s, want TaskStorage", pinPath, m.Type())
	}
	if m.ValueSize() != taskHintValueSize {
		_ = m.Close()
		return nil, fmt.Errorf("pinned map %s has value size %d, want %d", pinPath, m.ValueSize(), taskHintValueSize)
	}
	if startTime == nil {
		startTime = func(tid int) (uint64, error) {
			return ReadTaskStartTime("/proc", tid)
		}
	}
	return &BPFHintStore{m: m, startTime: startTime}, nil
}

// openVerifiedThreadFD opens a thread pidfd and verifies /proc/<tid>/stat
// start time while the fd is held, eliminating TID-reuse races (invariant I3).
// A non-zero start time is required so operations never run unverified.
func (s *BPFHintStore) openVerifiedThreadFD(tid int, wantStartTime uint64) (int, error) {
	if tid <= 0 {
		return -1, fmt.Errorf("invalid tid %d", tid)
	}
	if wantStartTime == 0 {
		return -1, fmt.Errorf("%w: missing start time for tid %d", ErrTaskIdentityMismatch, tid)
	}
	fd, err := unix.PidfdOpen(tid, unix.PIDFD_THREAD)
	if err != nil {
		if errors.Is(err, unix.ESRCH) {
			return -1, fmt.Errorf("pidfd_open(%d): %w", tid, fs.ErrNotExist)
		}
		return -1, fmt.Errorf("pidfd_open(%d): %w", tid, err)
	}
	got, err := s.startTime(tid)
	if err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	if got != wantStartTime {
		_ = unix.Close(fd)
		return -1, fmt.Errorf("%w: tid=%d want=%d got=%d", ErrTaskIdentityMismatch, tid, wantStartTime, got)
	}
	return fd, nil
}

func (s *BPFHintStore) SetHint(tid int, startTime uint64, hint uint64) error {
	fd, err := s.openVerifiedThreadFD(tid, startTime)
	if err != nil {
		return err
	}
	defer unix.Close(fd)

	key := int32(fd)
	val := TaskHintValue{Hint: hint}
	if err := s.m.Put(&key, &val); err != nil {
		if errors.Is(err, unix.ESRCH) || errors.Is(err, ebpf.ErrKeyNotExist) {
			return fmt.Errorf("update task hint for tid %d: %w", tid, fs.ErrNotExist)
		}
		return fmt.Errorf("update task hint for tid %d: %w", tid, err)
	}
	return nil
}

func (s *BPFHintStore) GetHint(tid int, startTime uint64) (uint64, bool, error) {
	fd, err := s.openVerifiedThreadFD(tid, startTime)
	if err != nil {
		return 0, false, err
	}
	defer unix.Close(fd)

	key := int32(fd)
	var val TaskHintValue
	err = s.m.Lookup(&key, &val)
	if err != nil {
		if errors.Is(err, ebpf.ErrKeyNotExist) || errors.Is(err, unix.ENOENT) {
			return 0, false, nil
		}
		if errors.Is(err, unix.ESRCH) {
			return 0, false, fmt.Errorf("lookup task hint for tid %d: %w", tid, fs.ErrNotExist)
		}
		return 0, false, fmt.Errorf("lookup task hint for tid %d: %w", tid, err)
	}
	return val.Hint, true, nil
}

func (s *BPFHintStore) DeleteHint(tid int, startTime uint64) error {
	fd, err := s.openVerifiedThreadFD(tid, startTime)
	if err != nil {
		return err
	}
	defer unix.Close(fd)

	key := int32(fd)
	if err := s.m.Delete(&key); err != nil {
		if errors.Is(err, ebpf.ErrKeyNotExist) || errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ESRCH) {
			return nil
		}
		return fmt.Errorf("delete task hint for tid %d: %w", tid, err)
	}
	return nil
}

func (s *BPFHintStore) Close() error {
	if s.m == nil {
		return nil
	}
	return s.m.Close()
}
