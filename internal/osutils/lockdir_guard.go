package osutils

import (
	"path/filepath"
	"strings"

	"github.com/ActiveState/cli/internal/errs"
)

// CheckLockTarget refuses a directory that LockDirToAdmins must never take over: a filesystem root, or the home
// directory or any directory that contains it. Locking re-owns and resets the ACL of everything beneath the directory,
// so on one of those it would rewrite ownership on files that are not part of the install.
func CheckLockTarget(dir, home string) error {
	// Resolve a relative dir first: ".." or "." says nothing about what it points at until it is absolute
	clean, err := filepath.Abs(dir)
	if err != nil {
		return errs.Wrap(err, "Could not resolve %s", dir)
	}
	if filepath.Dir(clean) == clean {
		return errs.New("refusing to restrict %s: it is a filesystem root", dir)
	}
	if home == "" {
		return nil
	}
	// Paths on Windows compare case-insensitively; being conservative on other systems only refuses more
	cleanLower := strings.ToLower(clean)
	homeLower := strings.ToLower(filepath.Clean(home))
	if cleanLower == homeLower || strings.HasPrefix(homeLower, strings.TrimSuffix(cleanLower, string(filepath.Separator))+string(filepath.Separator)) {
		return errs.New("refusing to restrict %s: it is, or contains, your home directory %s", dir, home)
	}
	return nil
}
