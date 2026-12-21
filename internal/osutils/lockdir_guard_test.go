package osutils

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckLockTarget(t *testing.T) {
	root := filepath.VolumeName(filepath.Join(t.TempDir())) + string(filepath.Separator)
	home := filepath.Join(root, "Users", "me")

	assert.Error(t, CheckLockTarget(root, home), "a filesystem root")
	assert.Error(t, CheckLockTarget(root, ""), "a filesystem root, whatever home is")
	assert.Error(t, CheckLockTarget(filepath.Join(root, "Users"), home), "an ancestor of home")
	assert.Error(t, CheckLockTarget(home, home), "home itself")
	assert.Error(t, CheckLockTarget(filepath.Join(root, "USERS", "ME"), home), "case-insensitive")
	assert.Error(t, CheckLockTarget(home+string(filepath.Separator), home), "trailing separator")
	assert.Error(t, CheckLockTarget(filepath.Join(root, "Users", "other"), home), "another profile")
	assert.Error(t, CheckLockTarget(filepath.Join(root, "Users", "other", "Perl64"), home), "anything in another profile")

	assert.NoError(t, CheckLockTarget(filepath.Join(root, "Perl64"), home))
	assert.NoError(t, CheckLockTarget(filepath.Join(home, "AppData", "x"), home), "below home is not refused here")
	assert.NoError(t, CheckLockTarget(filepath.Join(root, "Users2"), home), "a sibling sharing a prefix")
	assert.NoError(t, CheckLockTarget(filepath.Join(root, "Perl64"), ""))
	assert.NoError(t, CheckLockTarget(filepath.Join(root, "Perl64"), filepath.Join(root, "me")), "home directly under a root")
}

func TestCheckLockTargetProtected(t *testing.T) {
	root := filepath.VolumeName(filepath.Join(t.TempDir())) + string(filepath.Separator)
	home := filepath.Join(root, "Users", "me")
	programFiles := filepath.Join(root, "Program Files")
	programData := filepath.Join(root, "ProgramData")

	assert.Error(t, CheckLockTarget(programFiles, home, programFiles, programData), "a system folder")
	assert.Error(t, CheckLockTarget(filepath.Join(root, "PROGRAM FILES"), home, programFiles), "case-insensitive")
	assert.Error(t, CheckLockTarget(programData, home, programFiles, programData))
	assert.NoError(t, CheckLockTarget(filepath.Join(programFiles, "Perl64"), home, programFiles), "below a system folder is allowed")
	assert.NoError(t, CheckLockTarget(programFiles, home), "only the folders the caller names")
}

func TestCheckLockTargetRelative(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "proj")
	require.NoError(t, os.Mkdir(proj, 0755))
	t.Chdir(proj)

	assert.Error(t, CheckLockTarget("..", home), "'..' from a dir under home is home itself")
	assert.Error(t, CheckLockTarget(filepath.Join("..", ".."), home), "an ancestor of home")
	assert.NoError(t, CheckLockTarget(".", home), "'.' is not a filesystem root")
	assert.NoError(t, CheckLockTarget("bin", home))
}

func TestCheckLockTargetLinks(t *testing.T) {
	base := t.TempDir()
	users := filepath.Join(base, "Users")
	home := filepath.Join(users, "me")
	require.NoError(t, os.MkdirAll(home, 0755))
	alias := filepath.Join(base, "Alias")
	if err := os.Symlink(users, alias); err != nil {
		t.Skipf("cannot create a link: %v", err)
	}

	assert.Error(t, CheckLockTarget(alias, home), "a link to the directory that contains home")
	assert.Error(t, CheckLockTarget(filepath.Join(alias, "me"), home), "a link ancestor of home")
	assert.Error(t, CheckLockTarget(filepath.Join(alias, "other"), home), "another profile through the link, not created yet")
	assert.NoError(t, CheckLockTarget(filepath.Join(alias, "me", "Perl64"), home), "below home through the link is still allowed")
}
