//go:build linux || darwin
// +build linux darwin

package updater

import (
	"os"

	"golang.org/x/sys/unix"
)

func checkAdmin() error {
	return nil
}

func isElevated() bool {
	return os.Geteuid() == 0
}

// freeSpace returns the number of bytes in dir that are available to the current user.
func freeSpace(dir string) (uint64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	return stat.Bavail * uint64(stat.Bsize), nil
}
