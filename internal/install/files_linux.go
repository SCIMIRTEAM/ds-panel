package install

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func protectDirectory(path string) error { return os.Chmod(path, 0700) }
func createPrivate(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
}
func private(_ string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && (info.Mode().Perm() == 0400 || info.Mode().Perm() == 0600)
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

func diskFree(dir string) (uint64, error) {
	var stat unix.Statfs_t
	err := unix.Statfs(dir, &stat)
	return stat.Bavail * uint64(stat.Bsize), err
}
func writableMode(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.Mode().Perm()&0222 != 0 && info.Mode().Perm()&0444 != 0
}
func clockSynced() bool {
	var tx unix.Timex // zero modes queries only
	state, err := unix.Adjtimex(&tx)
	return err == nil && state != unix.TIME_ERROR && tx.Status&unix.STA_UNSYNC == 0
}

func tryLock(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }
