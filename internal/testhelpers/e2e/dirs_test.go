package e2e

import (
	"path/filepath"
	"testing"

	"github.com/ActiveState/cli/internal/osutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDirsAllowLockedInstall(t *testing.T) {
	dirs, err := NewDirs(t.TempDir())
	require.NoError(t, err)

	assert.DirExists(t, dirs.HomeDir)
	assert.NoError(t, osutils.CheckLockTarget(filepath.Join(dirs.Work, "installation"), dirs.HomeDir),
		"an elevated installer must be able to install into the work directory")
}
