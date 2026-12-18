package osutils

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCheckLockTarget(t *testing.T) {
	root := filepath.VolumeName(filepath.Join(t.TempDir())) + string(filepath.Separator)
	home := filepath.Join(root, "Users", "me")

	assert.Error(t, CheckLockTarget(root, home), "a filesystem root")
	assert.Error(t, CheckLockTarget(filepath.Join(root, "Users"), home), "an ancestor of home")
	assert.Error(t, CheckLockTarget(home, home), "home itself")
	assert.Error(t, CheckLockTarget(filepath.Join(root, "USERS", "ME"), home), "case-insensitive")
	assert.Error(t, CheckLockTarget(home+string(filepath.Separator), home), "trailing separator")

	assert.NoError(t, CheckLockTarget(filepath.Join(root, "Perl64"), home))
	assert.NoError(t, CheckLockTarget(filepath.Join(home, "AppData", "x"), home), "below home is not refused here")
	assert.NoError(t, CheckLockTarget(filepath.Join(root, "Users2"), home), "a sibling sharing a prefix")
	assert.NoError(t, CheckLockTarget(filepath.Join(root, "Perl64"), ""))
}
