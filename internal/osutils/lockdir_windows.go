//go:build windows
// +build windows

package osutils

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/ActiveState/cli/internal/errs"
	"github.com/ActiveState/cli/internal/osutils/user"
	"golang.org/x/sys/windows"
)

// lockedDirSDDL owns a directory by Administrators and, without inheriting from its parent, gives SYSTEM and
// Administrators full control and Users read and execute, for it and everything under it.
const lockedDirSDDL = "O:BAD:PARAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"

// inheritedDirSDDL and inheritedFileSDDL are what a folder and a file below lockedDirSDDL inherit from it, and nothing
// else. They are spelled out because the call that applies them (see lockedTree.lock) does not compute inheritance.
const (
	inheritedDirSDDL  = "O:BAD:ARAI(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)(A;OICIID;0x1200a9;;;BU)"
	inheritedFileSDDL = "O:BAD:ARAI(A;ID;FA;;;SY)(A;ID;FA;;;BA)(A;ID;0x1200a9;;;BU)"
)

// LockDirToAdmins makes dir and everything under it writable by administrators only. An elevated install that puts a
// directory on the system PATH must call it: a directory created under a drive root inherits the root's ACL, which
// lets any user create files there, and a file planted on the system PATH runs as whoever invokes it (CWE-427).
//
// It refuses, before changing anything, a dir that CheckLockTarget refuses, a dir that is or lies below a link or
// junction, and a dir that already exists or has a parent owned by someone other than SYSTEM, Administrators,
// TrustedInstaller or the account running the lock (that owner could have put files in it, or could rename the locked
// folder and put their own in its place).
//
// Every file and folder under dir is owned by Administrators and reset to inherit from dir alone, so a file a user
// planted before the install neither keeps its owner nor an explicit grant. A link or junction under dir is never
// followed: its own owner and ACL are reset the same way, and the lock fails unless both the path it names and the end
// of the chain it starts are inside dir, since nothing outside dir is locked.
//
// Each entry is checked and changed through one handle, so swapping it for a junction in between does not redirect the
// change. The lock fails if another process has an entry open for writing or deletion. It cannot see a handle opened
// before the lock with only the right to change permissions or attributes; such a handle keeps that right until closed.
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
	dir, err = filepath.Abs(dir)
	if err != nil {
		return errs.Wrap(err, "Could not resolve %s", dir)
	}
	tree := &lockedTree{dir: dir}
	for sddl, sd := range map[string]**windows.SECURITY_DESCRIPTOR{
		lockedDirSDDL: &tree.rootSD, inheritedDirSDDL: &tree.dirSD, inheritedFileSDDL: &tree.fileSD,
	} {
		if *sd, err = windows.SecurityDescriptorFromString(sddl); err != nil {
			return errs.Wrap(err, "Could not parse security descriptor %s", sddl)
		}
	}

	root, err := openEntry(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	// While root is open neither it nor a folder above it can be renamed or deleted, so what is checked by name from
	// here on stays true. Comparing the two paths rules out that root was opened through a parent swapped since.
	if err := checkLockParents(dir); err != nil {
		return err
	}
	if tree.resolved, err = finalPathOf(root); err != nil {
		return errs.Wrap(err, "Could not resolve %s", dir)
	}
	named, err := finalPath(dir)
	if err != nil {
		return errs.Wrap(err, "Could not resolve %s", dir)
	}
	if tree.resolved != named {
		return errs.New("refusing to restrict %s: it was replaced while it was being checked", dir)
	}
	return tree.lock(root, tree.resolved, tree.rootSD)
}

// lockedTree is a folder being locked, with the security descriptors for itself and for the folders and files below it.
type lockedTree struct {
	dir                   string // as the caller named it, made absolute
	resolved              string // as the operating system names it
	rootSD, dirSD, fileSD *windows.SECURITY_DESCRIPTOR
}

// openEntry opens a file, folder or link itself, never what a link leads to, to inspect and lock it. It fails if another
// process has the entry open for writing or deletion, and keeps others from opening it so until it is closed. Windows
// checks share modes only for a handle that asks to read, write or execute the data or to delete the entry, which is why
// it asks for FILE_READ_DATA (on a folder, the right to list it).
func openEntry(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(verbatim(path))
	if err != nil {
		return nil, errs.Wrap(err, "Could not convert %s", path)
	}
	h, err := windows.CreateFile(name,
		windows.FILE_READ_DATA|windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.WRITE_OWNER|windows.WRITE_DAC,
		windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, errs.Wrap(err, "Could not open %s to restrict it; close any program that is using it", path)
	}
	return os.NewFile(uintptr(h), path), nil
}

// lockEntry locks the entry at path, a resolved path below the locked folder, and everything under it.
func (t *lockedTree) lockEntry(path string) error {
	f, err := openEntry(path)
	if err != nil {
		return err
	}
	defer f.Close()
	// A folder on the way here could have been turned into a junction since it was listed
	opened, err := finalPathOf(f)
	if err != nil {
		return errs.Wrap(err, "Could not resolve %s", path)
	}
	if opened != path {
		return errs.New("Refusing %s: it leads to %s", path, opened)
	}
	return t.lock(f, path, nil)
}

// lock applies sd to an open entry, or what the entry should inherit if sd is nil, then locks everything under it. What
// the entry is gets decided from the handle that is changed, not from a listing. SetKernelObjectSecurity changes only
// that one object: SetSecurityInfo would also rewrite inherited entries on everything below it, finding it by name.
func (t *lockedTree) lock(f *os.File, path string, sd *windows.SECURITY_DESCRIPTOR) error {
	h := windows.Handle(f.Fd())
	var info struct{ Attributes, ReparseTag uint32 } // FILE_ATTRIBUTE_TAG_INFO
	if err := windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo,
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return errs.Wrap(err, "Could not inspect %s", path)
	}
	isDir := info.Attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	// Other reparse points, such as deduplicated files, hold their own content and do not lead anywhere
	isLink := info.Attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && info.ReparseTag&reparseTagNameSurrogate != 0
	switch {
	case sd != nil && (isLink || !isDir):
		return errs.New("refusing to restrict %s: it is not a plain folder", path)
	case sd == nil && isDir:
		sd = t.dirSD
	case sd == nil:
		sd = t.fileSD
	}
	if err := windows.SetKernelObjectSecurity(h, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION, sd); err != nil {
		return errs.Wrap(err, "Could not restrict %s to administrators", path)
	}
	if isLink {
		return t.checkLink(path)
	}
	if !isDir {
		return nil
	}
	// Listed after the folder is locked, so nothing can be added behind the listing
	names, err := f.Readdirnames(-1)
	if err != nil {
		return errs.Wrap(err, "Could not list %s", path)
	}
	for _, name := range names {
		if err := t.lockEntry(strings.TrimSuffix(path, `\`) + `\` + name); err != nil {
			return err
		}
	}
	return nil
}

// reparseTagNameSurrogate is the bit in a reparse tag that says the entry stands for another path, as symlinks and
// junctions do.
const reparseTagNameSurrogate = 0x20000000

// trustedOwners are the owners a parent of the locked folder may have besides the account running the lock: SYSTEM,
// Administrators and TrustedInstaller.
var trustedOwners = []string{"S-1-5-18", "S-1-5-32-544", "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"}

// checkLockParents refuses a dir that is a link or junction or lies below one, and a dir that exists or has a parent
// owned by anyone but a trusted owner or the account running the lock.
func checkLockParents(dir string) error {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return errs.Wrap(err, "Could not read the account running the lock")
	}
	for p := dir; ; {
		fi, err := os.Lstat(p)
		switch {
		case err == nil && fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0:
			return errs.New("refusing to restrict %s: %s is a link or junction", dir, p)
		case err == nil:
			owner, err := ownerOf(p)
			if err != nil {
				return err
			}
			if !isTrustedOwner(owner, tu.User.Sid) {
				if p == dir {
					return errs.New("refusing to restrict %s: it already exists and is owned by %s, who may have put files in it", dir, owner)
				}
				return errs.New("refusing to restrict %s: its parent %s is owned by %s, who could replace it", dir, p, owner)
			}
		case err != nil && !os.IsNotExist(err):
			return errs.Wrap(err, "Could not inspect %s", p)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return nil
		}
		p = parent
	}
}

func ownerOf(path string) (*windows.SID, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, errs.Wrap(err, "Could not read the owner of %s", path)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return nil, errs.Wrap(err, "Could not read the owner of %s", path)
	}
	return owner, nil
}

func isTrustedOwner(owner, runningAccount *windows.SID) bool {
	for _, trusted := range trustedOwners {
		if owner.String() == trusted {
			return true
		}
	}
	return windows.EqualSid(owner, runningAccount)
}

// checkLink refuses a link that leaves the locked folder. The path the link itself names must be inside: where its chain
// ends is not enough, as the chain could leave through a link someone else can point elsewhere later. Every link inside
// goes through this check, so a chain that starts inside stays inside.
func (t *lockedTree) checkLink(path string) error {
	target, err := os.Readlink(verbatim(path))
	if err != nil {
		return errs.Wrap(err, "Refusing link %s: could not read where it points", path)
	}
	switch {
	case target == "":
		return errs.New("Refusing link %s: it does not say where it points", path)
	case filepath.IsAbs(target):
	case filepath.VolumeName(target) != "":
		return errs.New("Refusing link %s: it points to %s, which depends on the current directory", path, target)
	case os.IsPathSeparator(target[0]):
		target = filepath.VolumeName(path) + target
	default:
		target = filepath.Join(filepath.Dir(path), target)
	}
	// Exact, with the folder spelled as the caller did or as Windows does: below a folder set to be case-sensitive, KIT
	// can sit next to kit. A link that spells the locked folder any other way is refused too.
	target = filepath.Clean(target)
	if target == t.dir || target == t.resolved {
		return errs.New("Refusing link %s: it points to the folder being locked itself", path)
	}
	if !strings.HasPrefix(target, t.dir+`\`) && !strings.HasPrefix(target, t.resolved+`\`) {
		return errs.New("Refusing link %s: it points to %s, which is outside the folder being locked or spells it differently from %s",
			path, target, t.dir)
	}
	end, err := finalPath(path)
	if err != nil {
		return errs.Wrap(err, "Refusing link %s: it does not lead anywhere that can be checked", path)
	}
	// Exact as well: both paths come from the operating system, in the case the names are stored in
	if end == t.resolved {
		return errs.New("Refusing link %s: it leads to the folder being locked itself", path)
	}
	if !strings.HasPrefix(end, t.resolved+`\`) {
		return errs.New("Refusing link %s: it leads to %s, outside the folder being locked", path, end)
	}
	return nil
}

// resolveLinks returns path with every link and junction in it followed.
func resolveLinks(path string) (string, error) {
	return finalPath(path)
}

// finalPath returns the path the operating system resolves path to once every link in it is followed. It fails when
// the path leads nowhere. filepath.EvalSymlinks is not used: it can hand a junction back unresolved.
func finalPath(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(verbatim(path))
	if err != nil {
		return "", errs.Wrap(err, "Could not convert %s", path)
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", errs.Wrap(err, "Could not open %s", path)
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	return finalPathOf(f)
}

// finalPathOf returns the path of an open file, folder or link.
func finalPathOf(f *os.File) (string, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), 0)
	if err != nil {
		return "", errs.Wrap(err, "Could not resolve %s", f.Name())
	}
	if n > uint32(len(buf)) {
		return "", errs.New("Path of %s is too long", f.Name())
	}
	resolved := windows.UTF16ToString(buf[:n])
	// The final path comes with a \\?\ prefix, which \\?\UNC\ extends to network paths
	if strings.HasPrefix(resolved, `\\?\UNC\`) {
		return `\\` + resolved[len(`\\?\UNC\`):], nil
	}
	return strings.TrimPrefix(resolved, `\\?\`), nil
}

// verbatim returns an absolute path in the \\?\ form, which Windows takes as it is: a name that ends in a dot or a space
// would otherwise open its neighbour without one.
func verbatim(path string) string {
	switch {
	case strings.HasPrefix(path, `\\?\`) || !filepath.IsAbs(path):
		return path
	case strings.HasPrefix(path, `\\`):
		return `\\?\UNC\` + path[2:]
	}
	return `\\?\` + path
}
