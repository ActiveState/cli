//go:build !windows

package installmgr

import (
	"errors"
	"os"
	"syscall"
)

// lockFileFlags includes O_NONBLOCK so that a named pipe in place of the lock file does not hang the installer.
const lockFileFlags = os.O_CREATE | os.O_RDONLY | syscall.O_NONBLOCK

// tryLock takes an exclusive lock on f, and reports false without an error if another process has it.
func tryLock(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

// isElevatedOver reports whether this process runs as root while dir belongs to another user.
func isElevatedOver(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || os.Geteuid() != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid != 0
}
