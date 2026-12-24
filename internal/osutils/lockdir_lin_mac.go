//go:build !windows
// +build !windows

package osutils

import "path/filepath"

// LockDirToAdmins is a no-op outside Windows, where an install's permissions come from its umask and target.
func LockDirToAdmins(dir string) error {
	return nil
}

// resolveLinks returns path with every link in it followed.
func resolveLinks(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
