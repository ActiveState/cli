package installmgr

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"

	"github.com/ActiveState/cli/internal/osutils"
)

const lockFileFlags = os.O_CREATE | os.O_RDONLY

// tryLock takes an exclusive lock on f, and reports false without an error if another process has it.
func tryLock(f *os.File) (bool, error) {
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return false, nil
	}
	return err == nil, err
}

// isElevatedOver reports whether this process is elevated. The application data folder belongs to the user, who can
// change it without elevation.
func isElevatedOver(_ string) bool {
	isAdmin, err := osutils.IsAdmin()
	return err == nil && isAdmin
}
