//go:build windows
// +build windows

package osutils

import (
	"io/fs"
	"path/filepath"

	"github.com/ActiveState/cli/internal/errs"
	"github.com/ActiveState/cli/internal/osutils/user"
	"golang.org/x/sys/windows"
)

// lockedDirSDDL owns a directory by Administrators and, without inheriting from its parent, gives SYSTEM and
// Administrators full control and Users read and execute, for it and everything under it.
const lockedDirSDDL = "O:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"

// LockDirToAdmins makes dir and everything under it writable by administrators only. An elevated install that puts a
// directory on the system PATH must call it: a directory created under a drive root inherits the root's ACL, which
// lets any user create files there, and a file planted on the system PATH runs as whoever invokes it (CWE-427).
// Every entry under dir is owned by Administrators and reset to inherit from dir alone, so a file a user planted
// before the install neither keeps its owner nor an explicit grant. Links are not followed.
func LockDirToAdmins(dir string) error {
	home, err := user.HomeDir()
	if err != nil {
		return errs.Wrap(err, "Could not determine home directory")
	}
	if err := CheckLockTarget(dir, home); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(lockedDirSDDL)
	if err != nil {
		return errs.Wrap(err, "Could not parse security descriptor")
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return errs.Wrap(err, "Could not read owner from security descriptor")
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return errs.Wrap(err, "Could not read DACL from security descriptor")
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		owner, nil, dacl, nil); err != nil {
		return errs.Wrap(err, "Could not lock %s to administrators", dir)
	}

	// An empty DACL set as unprotected leaves an entry with only what it inherits from its parent. It must be a real
	// empty ACL: windows.ACLFromEntries(nil, nil) gives a NULL one, which leaves explicit grants in place.
	emptySD, err := windows.SecurityDescriptorFromString("D:")
	if err != nil {
		return errs.Wrap(err, "Could not parse empty security descriptor")
	}
	inheritOnly, _, err := emptySD.DACL()
	if err != nil {
		return errs.Wrap(err, "Could not read empty DACL")
	}
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return errs.Wrap(err, "Could not walk %s", path)
		}
		if path == dir || d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return nil
		}
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION,
			owner, nil, inheritOnly, nil); err != nil {
			return errs.Wrap(err, "Could not reset the ACL of %s", path)
		}
		return nil
	})
}
