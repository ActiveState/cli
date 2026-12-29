package installmgr

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ActiveState/cli/internal/constants"
	"github.com/ActiveState/cli/internal/fileutils"
	"github.com/ActiveState/cli/internal/installation/storage"
	"github.com/ActiveState/cli/internal/locale"
)

const contended = 300 * time.Millisecond

// lockFiles returns the lock files in dir.
func lockFiles(t *testing.T, dir string) []string {
	files, err := filepath.Glob(filepath.Join(dir, "*.lock"))
	require.NoError(t, err)
	return files
}

func TestLockDir(t *testing.T) {
	t.Setenv(constants.ConfigEnvVarName, "") // restores it after the test
	require.NoError(t, os.Unsetenv(constants.ConfigEnvVarName))
	assert.Equal(t, filepath.Dir(storage.AppDataPath()), lockDir(), "all channels share it")

	custom := t.TempDir()
	t.Setenv(constants.ConfigEnvVarName, custom)
	assert.Equal(t, custom, lockDir())
}

func TestLockInstallPath(t *testing.T) {
	lockDir, root := t.TempDir(), t.TempDir()
	path := filepath.Join(root, "not", "there", "yet")

	unlock, err := lockInstallPath(lockDir, path, time.Minute, false)
	require.NoError(t, err)

	start := time.Now()
	_, err = lockInstallPath(lockDir, path, contended, false)
	require.ErrorContains(t, err, path)
	assert.True(t, locale.IsInputError(err))
	assert.GreaterOrEqual(t, time.Since(start), contended, "it waits before giving up")

	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Empty(t, entries, "locking leaves the install path and its parents alone")

	unlockOther, err := lockInstallPath(lockDir, path+"-2", 0, false)
	require.NoError(t, err, "another install path is not held up")
	unlockOther()

	time.AfterFunc(contended, unlock)
	unlockSecond, err := lockInstallPath(lockDir, path, time.Minute, false)
	require.NoError(t, err, "a waiting installer goes ahead once the first is done")
	unlockSecond()
}

func TestLockInstallPathSpellings(t *testing.T) {
	lockDir, root := t.TempDir(), t.TempDir()
	t.Chdir(root)
	path := filepath.Join(root, "Release")
	spellings := map[string]string{
		"relative":       "Release",
		"dotted":         filepath.Join(".", "x") + "/../Release",
		"trailing slash": path + string(filepath.Separator),
		"case":           filepath.Join(root, "rELEASE"),
	}
	if runtime.GOOS != "windows" { // creating links needs a privilege there
		link := filepath.Join(t.TempDir(), "link")
		require.NoError(t, os.Symlink(root, link))
		spellings["link"] = filepath.Join(link, "Release")
	}

	unlock, err := lockInstallPath(lockDir, path, 0, false)
	require.NoError(t, err)
	defer unlock()
	for name, spelling := range spellings {
		_, err := lockInstallPath(lockDir, spelling, 0, false)
		assert.Error(t, err, name)
	}
	assert.Len(t, lockFiles(t, lockDir), 1)
}

func TestLockElevatedIsNotBlockedByUser(t *testing.T) {
	lockDir, path := t.TempDir(), t.TempDir()
	unlock, err := lockInstallPath(lockDir, path, 0, false)
	require.NoError(t, err)
	defer unlock()

	start := time.Now()
	_, err = lockInstallPath(lockDir, path, contended, true)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(start), contended, "it still gives the other installer time to finish")
}

func TestLockLeftByElevated(t *testing.T) {
	lockDir, path := t.TempDir(), t.TempDir()
	unlock, err := lockInstallPath(lockDir, path, 0, true)
	require.NoError(t, err)
	_, err = lockInstallPath(lockDir, path, 0, false)
	require.Error(t, err, "both use the same lock")
	unlock()

	files := lockFiles(t, lockDir)
	require.Len(t, files, 1)
	info, err := os.Stat(files[0])
	require.NoError(t, err)
	assert.NotZero(t, info.Mode().Perm()&0004, "other users can open it")

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		require.NoError(t, os.Chmod(files[0], 0))
		_, err = lockInstallPath(lockDir, path, 0, false)
		require.NoError(t, err, "a lock file that cannot be opened does not block the install")
	}
}

func TestLockIsNotRedirected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating links needs a privilege on Windows")
	}
	path, elsewhere := t.TempDir(), t.TempDir()

	// The lock directory itself is a link
	lockDir := filepath.Join(t.TempDir(), "locks")
	require.NoError(t, os.Symlink(elsewhere, lockDir))
	_, err := lockInstallPath(lockDir, path, 0, true)
	require.NoError(t, err)
	assert.Empty(t, lockFiles(t, elsewhere), "an elevated installer creates nothing behind the link")

	// The lock file is a link
	unlock, err := lockInstallPath(lockDir, path, 0, false)
	require.NoError(t, err)
	unlock()
	files := lockFiles(t, elsewhere)
	require.Len(t, files, 1, "users may link their own directory")
	lockDir = t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.Symlink(target, filepath.Join(lockDir, filepath.Base(files[0]))))
	_, err = lockInstallPath(lockDir, path, 0, true)
	require.NoError(t, err)
	assert.NoFileExists(t, target)
}

// TestHoldLock is not a test: TestLockReleasedOnCrash runs it as a separate process.
func TestHoldLock(t *testing.T) {
	lockDir := os.Getenv("INSTALLER_TEST_LOCK_DIR")
	if lockDir == "" {
		t.Skip("only runs as a helper process")
	}
	unlock, err := lockInstallPath(lockDir, os.Getenv("INSTALLER_TEST_PATH"), 0, false)
	require.NoError(t, err)
	defer unlock()
	require.NoError(t, fileutils.Touch(filepath.Join(lockDir, "held")))
	time.Sleep(time.Minute)
}

func TestLockReleasedOnCrash(t *testing.T) {
	lockDir, path := t.TempDir(), t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHoldLock$")
	cmd.Env = append(os.Environ(), "INSTALLER_TEST_LOCK_DIR="+lockDir, "INSTALLER_TEST_PATH="+path)
	require.NoError(t, cmd.Start())
	defer func() { _ = cmd.Process.Kill() }()
	require.Eventually(t, func() bool { return fileutils.FileExists(filepath.Join(lockDir, "held")) }, 30*time.Second, 10*time.Millisecond)

	_, err := lockInstallPath(lockDir, path, 0, false)
	require.Error(t, err, "the other process holds the lock")

	require.NoError(t, cmd.Process.Kill())
	_ = cmd.Wait()
	unlock, err := lockInstallPath(lockDir, path, 5*time.Second, false)
	require.NoError(t, err)
	unlock()
}
