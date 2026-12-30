//go:build !windows

package upgrade

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

type FileLock struct {
	f *os.File
}

// TryAcquireLock acquires an exclusive non-blocking cross-process file lock.
func TryAcquireLock(path string) (*FileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, ErrUpgradeInProgress
		}
		return nil, err
	}
	return &FileLock{f: f}, nil
}

func (l *FileLock) Release() {
	if l == nil || l.f == nil {
		return
	}
	_ = unix.Flock(int(l.f.Fd()), unix.LOCK_UN)
	_ = l.f.Close()
	l.f = nil
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func signalRestart(pid int) error {
	if pid <= 0 {
		return errors.New("invalid server pid")
	}
	return syscall.Kill(pid, syscall.SIGUSR2)
}

func signalTerminate(pid int) error {
	if pid <= 0 {
		return errors.New("invalid server pid")
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}

func signalKill(pid int) error {
	if pid <= 0 {
		return nil
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}

func detachCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// atomicReplaceBinary replaces targetPath with stagedPath (must be in same directory).
func atomicReplaceBinary(stagedPath, targetPath string) error {
	if err := os.Chmod(stagedPath, 0755); err != nil {
		return err
	}
	if err := os.Rename(stagedPath, targetPath); err != nil {
		return err
	}
	_ = syncDir(filepath.Dir(targetPath))
	return nil
}

// ExecSelf replaces the current process image with binaryPath in place (preserving PID).
func ExecSelf(binaryPath string, argv []string, envv []string) error {
	return syscall.Exec(binaryPath, argv, envv)
}
