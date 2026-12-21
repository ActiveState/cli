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

	t.Run("a junction to a folder owned by the account running the lock is accepted", func(t *testing.T) {
		// An elevated token's files are owned by the Administrators group on some machines and by the user account
		// on others (a CI runner), so pin the user account explicitly.
		tu, err := windows.GetCurrentProcessToken().GetTokenUser()
		require.NoError(t, err)
		target := t.TempDir()
		require.NoError(t, windows.SetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, tu.User.Sid, nil, nil, nil))
		require.Equal(t, tu.User.Sid.String(), ownerOf(target))
		dir := t.TempDir()
		mkJunction(filepath.Join(dir, "out"), target)
		assert.NoError(t, LockDirToAdmins(dir))
	})

	t.Run("a junction to an Administrators-owned folder outside the tree is accepted", func(t *testing.T) {
		dir := t.TempDir()
		mkJunction(filepath.Join(dir, "out"), t.TempDir())
		assert.NoError(t, LockDirToAdmins(dir))
	})
}
