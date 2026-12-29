//go:build !windows

package installmgr

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsElevatedOver(t *testing.T) {
	dir := t.TempDir()
	assert.False(t, isElevatedOver(dir), "the directory is our own")
	assert.False(t, isElevatedOver(filepath.Join(dir, "missing")))
	if os.Geteuid() != 0 {
		assert.False(t, isElevatedOver("/"), "we are not root")
		t.Skip("the rest needs root")
	}
	require.NoError(t, os.Chown(dir, 1, 1))
	assert.True(t, isElevatedOver(dir))
}

func TestLockDoesNotHangOnPipe(t *testing.T) {
	lockDir, path := t.TempDir(), t.TempDir()
	unlock, err := lockInstallPath(lockDir, path, 0, false)
	require.NoError(t, err)
	unlock()
	name := lockFiles(t, lockDir)[0]

	pipeDir := t.TempDir()
	require.NoError(t, syscall.Mkfifo(filepath.Join(pipeDir, filepath.Base(name)), 0644))
	done := make(chan error, 1)
	go func() {
		_, err := lockInstallPath(pipeDir, path, 0, true)
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the installer hangs")
	}
}
