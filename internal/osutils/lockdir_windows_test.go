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
	ownerOf := func(path string) string {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
		require.NoError(t, err)
		o, _, err := sd.Owner()
		require.NoError(t, err)
		return o.String()
	}

	t.Run("a junction inside the tree is reset and its target is the tree's own", func(t *testing.T) {
		dir := t.TempDir()
		inner := filepath.Join(dir, "lib")
		require.NoError(t, os.Mkdir(inner, 0755))
		link := filepath.Join(dir, "alias")
		mkJunction(link, inner)
		require.NoError(t, LockDirToAdmins(dir))
		assert.Equal(t, "S-1-5-32-544", ownerOf(link), "the junction itself is owned by Administrators")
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
		mkJunction(filepath.Join(dir, "out"), t.TempDir())
		assert.Error(t, LockDirToAdmins(dir))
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
