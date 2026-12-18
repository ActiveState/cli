//go:build !windows
// +build !windows

package osutils

// LockDirToAdmins is a no-op outside Windows, where an install's permissions come from its umask and target.
func LockDirToAdmins(dir string) error {
	return nil
}
