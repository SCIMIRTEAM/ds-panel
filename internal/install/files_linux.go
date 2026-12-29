package install

import (
	"golang.org/x/sys/unix"
	"os"
)

func protectDirectory(path string) error { return os.Chmod(path, 0700) }
func createPrivate(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
}
func private(_ string, info os.FileInfo) bool {
	return info.Mode().Perm() == 0400 || info.Mode().Perm() == 0600
}
func replace(from, to string) error { return os.Rename(from, to) }
func syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func lock(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX) }
