//go:build windows
// +build windows

package osutils

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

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
// Every file and folder under dir is owned by Administrators and reset to inherit from dir alone, so a file a user
// planted before the install neither keeps its owner nor an explicit grant. A link or junction is never followed: its
// own owner and ACL are reset the same way, and it must lead to a target inside dir or owned by SYSTEM,
// Administrators, TrustedInstaller or the account running the lock, otherwise the lock fails (a link a user planted
// would keep dir's contents writable through it).
// The target of a link that leaves dir is only checked for its owner, not locked.
func LockDirToAdmins(dir string) error {
	home, err := user.HomeDir()
	if err != nil {
		return errs.Wrap(err, "Could not determine home directory")
	}
	var protected []string
	for _, env := range []string{"SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "ProgramData"} {
		protected = append(protected, os.Getenv(env))
	}
	if err := CheckLockTarget(dir, home, protected...); err != nil {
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
		if path == dir {
			return nil
		}
		if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return lockLink(path, dir, owner, inheritOnly)
		}
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION,
			owner, nil, inheritOnly, nil); err != nil {
			return errs.Wrap(err, "Could not reset the ACL of %s", path)
		}
		return nil
	})
}

// trustedOwners are the owners a link target may have besides the account running the lock: SYSTEM, Administrators and
// TrustedInstaller.
var trustedOwners = []string{"S-1-5-18", "S-1-5-32-544", "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"}

// lockLink resets the owner and ACL of the link itself, not of its target, then refuses a target a user could change.
func lockLink(path, dir string, owner *windows.SID, dacl *windows.ACL) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return errs.Wrap(err, "Could not convert %s", path)
	}
	// Opening the reparse point itself, instead of what it leads to, keeps the change on the link
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_OWNER|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return errs.Wrap(err, "Could not open link %s", path)
	}
	defer windows.CloseHandle(h)
	if err := windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION,
		owner, nil, dacl, nil); err != nil {
		return errs.Wrap(err, "Could not reset the ACL of link %s", path)
	}

	target, err := finalPath(path)
	if err != nil {
		return errs.Wrap(err, "Refusing link %s: it does not lead anywhere that can be checked", path)
	}
	if resolvedDir, err := finalPath(dir); err == nil && containsDir(resolvedDir, target) {
		return nil
	}
	sd, err := windows.GetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return errs.Wrap(err, "Could not read the owner of %s, the target of link %s", target, path)
	}
	targetOwner, _, err := sd.Owner()
	if err != nil || targetOwner == nil {
		return errs.Wrap(err, "Could not read the owner of %s, the target of link %s", target, path)
	}
	for _, trusted := range trustedOwners {
		if targetOwner.String() == trusted {
			return nil
		}
	}
	// The account running the lock is an administrator, and it controls what it owns anyway
	if tu, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil && windows.EqualSid(targetOwner, tu.User.Sid) {
		return nil
	}
	return errs.New("Refusing link %s: its target %s is owned by %s, so a user can change what runs through it", path, target, targetOwner)
}

// finalPath returns the path the operating system resolves path to once every link in it is followed. It fails when
// the path leads nowhere. filepath.EvalSymlinks is not used: it can hand a junction back unresolved.
func finalPath(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", errs.Wrap(err, "Could not convert %s", path)
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", errs.Wrap(err, "Could not open %s", path)
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil {
		return "", errs.Wrap(err, "Could not resolve %s", path)
	}
	if n > uint32(len(buf)) {
		return "", errs.New("Path of %s is too long", path)
	}
	resolved := windows.UTF16ToString(buf[:n])
	// The final path comes with a \\?\ prefix, which \\?\UNC\ extends to network paths
	if strings.HasPrefix(resolved, `\\?\UNC\`) {
		return `\\` + resolved[len(`\\?\UNC\`):], nil
	}
	return strings.TrimPrefix(resolved, `\\?\`), nil
}
