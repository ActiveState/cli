//go:build windows
// +build windows

package osutils

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestLockDirToAdmins(t *testing.T) {
	isAdmin, err := IsAdmin()
	require.NoError(t, err)
	if !isAdmin {
		t.Skip("setting Administrators as owner needs an elevated token")
	}

	dir := t.TempDir()
	sub := filepath.Join(dir, "bin")
	require.NoError(t, os.Mkdir(sub, 0755))
	planted := filepath.Join(sub, "perl.bat")
	require.NoError(t, os.WriteFile(planted, []byte("@echo planted"), 0644))
	// A grant a user could have left on a file planted before the install
	everyone, err := windows.SecurityDescriptorFromString("D:(A;;FA;;;WD)")
	require.NoError(t, err)
	everyoneDACL, _, err := everyone.DACL()
	require.NoError(t, err)
	require.NoError(t, windows.SetNamedSecurityInfo(planted, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION, nil, nil, everyoneDACL, nil))

	require.NoError(t, LockDirToAdmins(dir))

	root := sddl(t, dir)
	require.Contains(t, root, "O:BA")
	require.Contains(t, root, "D:PAI", "the root must not inherit from its parent")
	require.Contains(t, root, "(A;OICI;FA;;;SY)")
	require.Contains(t, root, "(A;OICI;FA;;;BA)")
	require.Contains(t, root, "(A;OICI;0x1200a9;;;BU)")
	require.Equal(t, 3, strings.Count(root, "(A;"), "the root must carry no other grant: %s", root)

	for _, path := range []string{sub, planted} {
		got := sddl(t, path)
		require.Contains(t, got, "O:BA", path)
		require.NotContains(t, got, ";;;WD)", "%s keeps a grant to Everyone: %s", path, got)
		require.NotContains(t, got, "(A;;", "%s keeps an explicit grant: %s", path, got)
		require.NotContains(t, got, "(A;OICI;", "%s keeps an explicit grant: %s", path, got)
		require.Contains(t, got, ";;;BU)", path)
	}
}

func sddl(t *testing.T, path string) string {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	return sd.String()
}

func TestLockDirToAdminsJunctions(t *testing.T) {
	isAdmin, err := IsAdmin()
	require.NoError(t, err)
	if !isAdmin {
		t.Skip("setting Administrators as owner needs an elevated token")
	}
	mkJunction := func(link, target string) {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	caseSensitiveDir := func(t *testing.T) string {
		dir := t.TempDir()
		if out, err := exec.Command("fsutil", "file", "setCaseSensitiveInfo", dir, "enable").CombinedOutput(); err != nil {
			t.Skipf("case-sensitive folders are not available: %s", out)
		}
		return dir
	}
	t.Run("a junction inside the tree is reset and its target is the tree's own", func(t *testing.T) {
		dir := t.TempDir()
		inner := filepath.Join(dir, "lib")
		require.NoError(t, os.Mkdir(inner, 0755))
		link := filepath.Join(dir, "alias")
		mkJunction(link, inner)
		grantEveryone(t, link)
		require.Contains(t, linkSDDL(t, link), ";;;WD)", "the grant is on the junction itself")
		require.NoError(t, LockDirToAdmins(dir))
		got := linkSDDL(t, link)
		assert.Contains(t, got, "O:BA", "the junction itself is owned by Administrators")
		assert.NotContains(t, got, ";;;WD)", "the junction itself keeps no grant to Everyone")
	})

	t.Run("a junction that leads nowhere fails the lock", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(t.TempDir(), "gone")
		require.NoError(t, os.Mkdir(target, 0755))
		mkJunction(filepath.Join(dir, "dangling"), target)
		require.NoError(t, os.Remove(target))
		assert.Error(t, LockDirToAdmins(dir))
	})

	t.Run("finalPath follows a junction to its target and fails on a dangling one", func(t *testing.T) {
		target := t.TempDir()
		link := filepath.Join(t.TempDir(), "j")
		mkJunction(link, target)
		got, err := finalPath(link)
		require.NoError(t, err)
		want, err := finalPath(target)
		require.NoError(t, err)
		assert.Equal(t, want, got)
		assert.False(t, strings.EqualFold(got, link), "not handed back unresolved")

		gone := filepath.Join(t.TempDir(), "gone")
		require.NoError(t, os.Mkdir(gone, 0755))
		dangling := filepath.Join(t.TempDir(), "d")
		mkJunction(dangling, gone)
		require.NoError(t, os.Remove(gone))
		_, err = finalPath(dangling)
		assert.Error(t, err)
	})

	t.Run("a junction that leaves the tree fails the lock, whoever owns its target", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		before := sddl(t, outside)
		mkJunction(filepath.Join(dir, "out"), outside)
		assert.Error(t, LockDirToAdmins(dir))
		assert.Equal(t, before, sddl(t, outside), "the junction's target is left alone")
	})

	t.Run("a junction that leaves the tree and comes back in fails the lock", func(t *testing.T) {
		dir := t.TempDir()
		inner := filepath.Join(dir, "lib")
		require.NoError(t, os.Mkdir(inner, 0755))
		relay := filepath.Join(t.TempDir(), "relay")
		mkJunction(relay, inner)
		mkJunction(filepath.Join(dir, "File"), relay)
		assert.ErrorContains(t, LockDirToAdmins(dir), "outside the folder being locked")
	})

	t.Run("a junction to the locked folder itself fails the lock and says so", func(t *testing.T) {
		dir := t.TempDir()
		mkJunction(filepath.Join(dir, "back"), dir)
		assert.ErrorContains(t, LockDirToAdmins(dir), "it points to the folder being locked itself")
	})

	t.Run("a junction whose chain ends at the locked folder itself fails the lock and says so", func(t *testing.T) {
		dir := t.TempDir()
		back := filepath.Join(dir, "z")
		mkJunction(back, dir)
		mkJunction(filepath.Join(dir, "a"), back) // listed, and so checked, before z
		assert.ErrorContains(t, LockDirToAdmins(dir), "it leads to the folder being locked itself")
	})

	t.Run("a junction to a lookalike folder next to the tree fails the lock", func(t *testing.T) {
		for name, lookalike := range map[string]string{"kit": "\u212Ait", "inst": "\u0130nst"} {
			base := t.TempDir()
			dir := filepath.Join(base, name)
			outside := filepath.Join(base, lookalike, "bin")
			require.NoError(t, os.Mkdir(dir, 0755))
			require.NoError(t, os.MkdirAll(outside, 0755), "the file system keeps the two names apart")
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Empty(t, entries, "the file system keeps the two names apart")
			before := sddl(t, outside)
			mkJunction(filepath.Join(dir, "bin"), outside)
			assert.ErrorContains(t, LockDirToAdmins(dir), "it points to", name)
			assert.Equal(t, before, sddl(t, outside), "the lookalike is left alone")
		}
	})

	t.Run("a junction to the same name in another case fails the lock below a case-sensitive parent", func(t *testing.T) {
		base := caseSensitiveDir(t)
		dir := filepath.Join(base, "kit")
		outside := filepath.Join(base, "KIT", "bin")
		require.NoError(t, os.MkdirAll(outside, 0755))
		require.NoError(t, os.Mkdir(dir, 0755))
		mkJunction(filepath.Join(dir, "bin"), outside)
		assert.ErrorContains(t, LockDirToAdmins(dir), "it points to")
	})

	t.Run("a junction that comes back in through the same name in another case fails the lock", func(t *testing.T) {
		base := caseSensitiveDir(t)
		dir := filepath.Join(base, "kit")
		inner := filepath.Join(dir, "lib")
		require.NoError(t, os.MkdirAll(inner, 0755))
		relay := filepath.Join(base, "KIT", "relay")
		require.NoError(t, os.Mkdir(filepath.Dir(relay), 0755))
		mkJunction(relay, inner)
		mkJunction(filepath.Join(dir, "bin"), relay)
		assert.ErrorContains(t, LockDirToAdmins(dir), "it points to")
	})

	t.Run("a junction may spell the tree as the caller or as the file system does", func(t *testing.T) {
		stored := filepath.Join(t.TempDir(), "Kit")
		require.NoError(t, os.MkdirAll(filepath.Join(stored, "lib"), 0755))
		asCalled := filepath.Join(filepath.Dir(stored), "KIT")
		resolved, err := finalPath(stored)
		require.NoError(t, err)
		mkJunction(filepath.Join(stored, "called"), filepath.Join(asCalled, "lib"))
		mkJunction(filepath.Join(stored, "resolved"), filepath.Join(resolved, "lib"))
		assert.NoError(t, LockDirToAdmins(asCalled))
	})

	// The two ways a swap during the walk shows up: the entry itself is a junction by the time it is opened, or a folder
	// above it is.
	t.Run("an entry that became a junction after it was listed is not followed", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		before := sddl(t, outside)
		link := filepath.Join(dir, "swapped")
		mkJunction(link, outside)
		tree := newTestTree(t, dir)
		assert.Error(t, tree.lockEntry(filepath.Join(tree.resolved, "swapped")))
		assert.Equal(t, before, sddl(t, outside), "the junction's target is left alone")
		assert.Contains(t, linkSDDL(t, link), "O:BA", "only the junction itself is changed")
	})

	t.Run("an entry below a folder that became a junction is refused before it changes", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		victim := filepath.Join(outside, "victim")
		require.NoError(t, os.WriteFile(victim, nil, 0644))
		before := sddl(t, victim)
		mkJunction(filepath.Join(dir, "swapped"), outside)
		tree := newTestTree(t, dir)
		assert.ErrorContains(t, tree.lockEntry(filepath.Join(tree.resolved, "swapped", "victim")), "it leads to")
		assert.Equal(t, before, sddl(t, victim), "the file behind the junction is left alone")
	})

	t.Run("an entry below a folder that became a junction to the same name in another case is refused", func(t *testing.T) {
		base := caseSensitiveDir(t)
		dir := filepath.Join(base, "kit")
		outside := filepath.Join(base, "KIT", "swapped")
		require.NoError(t, os.Mkdir(dir, 0755))
		require.NoError(t, os.MkdirAll(outside, 0755))
		victim := filepath.Join(outside, "victim")
		require.NoError(t, os.WriteFile(victim, nil, 0644))
		before := sddl(t, victim)
		mkJunction(filepath.Join(dir, "swapped"), outside)
		tree := newTestTree(t, dir)
		assert.ErrorContains(t, tree.lockEntry(filepath.Join(tree.resolved, "swapped", "victim")), "it leads to")
		assert.Equal(t, before, sddl(t, victim), "the file behind the junction is left alone")
	})

	t.Run("a lock target that is itself a junction is refused before anything changes", func(t *testing.T) {
		target := t.TempDir()
		before := sddl(t, target)
		link := filepath.Join(t.TempDir(), "Perl64")
		mkJunction(link, target)
		assert.Error(t, LockDirToAdmins(link))
		assert.Equal(t, before, sddl(t, target), "the junction's target is left alone")
	})

	t.Run("a lock target below a junction is refused", func(t *testing.T) {
		target := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(target, "Perl64"), 0755))
		link := filepath.Join(t.TempDir(), "alias")
		mkJunction(link, target)
		assert.Error(t, LockDirToAdmins(filepath.Join(link, "Perl64")))
	})

	t.Run("the guard follows a junction to the profiles directory", func(t *testing.T) {
		base := t.TempDir()
		users := filepath.Join(base, "Users")
		home := filepath.Join(users, "me")
		require.NoError(t, os.MkdirAll(home, 0755))
		alias := filepath.Join(base, "Alias")
		mkJunction(alias, users)
		assert.Error(t, CheckLockTarget(alias, home), "a junction to the folder that holds home")
		assert.Error(t, CheckLockTarget(filepath.Join(alias, "other"), home), "another profile through the junction")
		assert.NoError(t, CheckLockTarget(filepath.Join(alias, "me", "Perl64"), home), "below home through the junction")
	})
}

// newTestTree is the state LockDirToAdmins walks dir with.
func newTestTree(t *testing.T, dir string) *lockedTree {
	resolved, err := finalPath(dir)
	require.NoError(t, err)
	parse := func(sddl string) *windows.SECURITY_DESCRIPTOR {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		require.NoError(t, err)
		return sd
	}
	return &lockedTree{dir, resolved, parse(lockedDirSDDL), parse(inheritedDirSDDL), parse(inheritedFileSDDL)}
}

// openLink opens path itself, where the named calls follow a junction to its target.
func openLink(t *testing.T, path string, access uint32) windows.Handle {
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	require.NoError(t, err)
	return h
}

func linkSDDL(t *testing.T, path string) string {
	h := openLink(t, path, windows.READ_CONTROL)
	defer windows.CloseHandle(h)
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	return sd.String()
}

func grantEveryone(t *testing.T, path string) {
	h := openLink(t, path, windows.WRITE_DAC)
	defer windows.CloseHandle(h)
	sd, err := windows.SecurityDescriptorFromString("D:(A;;FA;;;WD)")
	require.NoError(t, err)
	require.NoError(t, windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, sd))
}

func TestLockDirToAdminsEntries(t *testing.T) {
	isAdmin, err := IsAdmin()
	require.NoError(t, err)
	if !isAdmin {
		t.Skip("setting Administrators as owner needs an elevated token")
	}

	t.Run("an entry another program can write to fails the lock", func(t *testing.T) {
		dir := t.TempDir()
		f, err := os.Create(filepath.Join(dir, "open.pm"))
		require.NoError(t, err)
		assert.Error(t, LockDirToAdmins(dir))
		require.NoError(t, f.Close())
		assert.NoError(t, LockDirToAdmins(dir), "and locks once it is closed")
	})

	t.Run("hard links, as the runtime depot uses, are locked", func(t *testing.T) {
		dir := t.TempDir()
		original := filepath.Join(t.TempDir(), "original")
		require.NoError(t, os.WriteFile(original, nil, 0644))
		require.NoError(t, os.Link(original, filepath.Join(dir, "a")))
		require.NoError(t, os.Link(original, filepath.Join(dir, "b")))
		require.NoError(t, LockDirToAdmins(dir))
		assert.Contains(t, sddl(t, filepath.Join(dir, "b")), "O:BA")
	})

	t.Run("a name that ends in a dot is locked, not its neighbour", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "x"), nil, 0644))
		dotted := `\\?\` + filepath.Join(dir, "x") + "."
		require.NoError(t, os.WriteFile(dotted, nil, 0644))
		t.Cleanup(func() { os.Remove(dotted) })
		grantEveryone(t, dotted)
		require.NoError(t, LockDirToAdmins(dir))
		assert.NotContains(t, linkSDDL(t, dotted), ";;;WD)")
	})

	t.Run("what is created after the lock inherits it", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "site", "bin"), 0755))
		require.NoError(t, LockDirToAdmins(dir))
		later := filepath.Join(dir, "site", "bin", "later.bat")
		require.NoError(t, os.WriteFile(later, nil, 0644))
		got := sddl(t, later)
		assert.Contains(t, got, "0x1200a9;;;BU)")
		assert.Equal(t, 3, strings.Count(got, "(A;"), got)
		assert.NoError(t, LockDirToAdmins(dir), "locking again works")
	})
}

func TestCheckLockTargetShortName(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	dir, err := os.MkdirTemp(home, "short name test ")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	short := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(windows.StringToUTF16Ptr(dir), &short[0], uint32(len(short)))
	require.NoError(t, err)
	shortDir := windows.UTF16ToString(short[:n])
	if strings.EqualFold(shortDir, dir) {
		t.Skip("8.3 short names are disabled on this volume")
	}

	assert.NoError(t, CheckLockTarget(shortDir, home), "a short spelling of a folder in your own profile is not another user's profile")
}

func TestLockDirToAdminsUntrustedParent(t *testing.T) {
	isAdmin, err := IsAdmin()
	require.NoError(t, err)
	if !isAdmin {
		t.Skip("setting another owner needs an elevated token")
	}
	enablePrivilege(t, "SeRestorePrivilege")

	parent := t.TempDir()
	dir := filepath.Join(parent, "Perl64")
	require.NoError(t, os.Mkdir(dir, 0755))
	users, err := windows.StringToSid("S-1-5-32-545")
	require.NoError(t, err)
	require.NoError(t, windows.SetNamedSecurityInfo(parent, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, users, nil, nil, nil))
	t.Cleanup(func() {
		admins, _ := windows.StringToSid("S-1-5-32-544")
		_ = windows.SetNamedSecurityInfo(parent, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, admins, nil, nil, nil)
	})

	before := sddl(t, dir)
	assert.Error(t, LockDirToAdmins(dir), "a parent a non-administrator owns could have the locked folder swapped out")
	assert.Equal(t, before, sddl(t, dir), "nothing is changed when the lock is refused")
}

func TestLockDirToAdminsUntrustedTarget(t *testing.T) {
	isAdmin, err := IsAdmin()
	require.NoError(t, err)
	if !isAdmin {
		t.Skip("setting another owner needs an elevated token")
	}
	enablePrivilege(t, "SeRestorePrivilege")

	dir := t.TempDir()
	users, err := windows.StringToSid("S-1-5-32-545")
	require.NoError(t, err)
	require.NoError(t, windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, users, nil, nil, nil))
	t.Cleanup(func() {
		admins, _ := windows.StringToSid("S-1-5-32-544")
		_ = windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, admins, nil, nil, nil)
	})

	before := sddl(t, dir)
	assert.Error(t, LockDirToAdmins(dir), "a folder a non-administrator created may already hold their files")
	assert.Equal(t, before, sddl(t, dir), "nothing is changed when the lock is refused")
}

// enablePrivilege enables a privilege the elevated test token holds but has disabled.
func enablePrivilege(t *testing.T, name string) {
	var luid windows.LUID
	require.NoError(t, windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &luid))
	var token windows.Token
	require.NoError(t, windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token))
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	require.NoError(t, windows.AdjustTokenPrivileges(token, false, &tp, 0, nil, nil))
	t.Cleanup(func() {
		tp.Privileges[0].Attributes = 0
		_ = windows.AdjustTokenPrivileges(token, false, &tp, 0, nil, nil)
		token.Close()
	})
}
