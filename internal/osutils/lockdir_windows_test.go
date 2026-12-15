//go:build windows
// +build windows

package osutils

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
