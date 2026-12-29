package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ActiveState/cli/internal/analytics/client/blackhole"
	"github.com/ActiveState/cli/internal/config"
	"github.com/ActiveState/cli/internal/constants"
	"github.com/ActiveState/cli/internal/fileutils"
	"github.com/ActiveState/cli/internal/installation"
	"github.com/ActiveState/cli/internal/installmgr"
	"github.com/ActiveState/cli/internal/osutils"
	"github.com/ActiveState/cli/internal/testhelpers/outputhelper"
)

// isolate points a test that installs by mistake away from the real services, config and home directory.
func isolate(t *testing.T) {
	t.Setenv("CI", "true")
	t.Setenv(constants.HomeEnvVarName, t.TempDir())
	t.Setenv(constants.ConfigEnvVarName, t.TempDir())
}

func TestCommandRunsWhenOtherChannelIsInstalled(t *testing.T) {
	isolate(t)
	cfg, err := config.New()
	require.NoError(t, err)
	defer cfg.Close()

	root := t.TempDir()
	params := newParams()
	params.path = filepath.Join(root, "install")
	params.command = "echo ran> " + filepath.Join(root, "ran")
	stateExe := filepath.Join(params.path, installation.BinDirName, constants.StateCmd+osutils.ExeExtension)
	require.NoError(t, fileutils.WriteFile(stateExe, []byte("other channel")))
	require.NoError(t, fileutils.WriteFile(filepath.Join(params.path, installation.InstallDirMarker), []byte(`{"channel": "other"}`)))

	require.NoError(t, execute(outputhelper.NewCatcher(), cfg, blackhole.New(), nil, params))
	require.FileExists(t, filepath.Join(root, "ran"))
	contents, err := os.ReadFile(stateExe)
	require.NoError(t, err)
	require.Equal(t, "other channel", string(contents), "the install is left alone")
}

func TestInstallWaitsForOtherInstaller(t *testing.T) {
	isolate(t)
	params := newParams()
	params.path = t.TempDir()
	require.NoError(t, fileutils.Touch(filepath.Join(params.path, "unrelated"))) // so that it refuses to install
	unlock, err := installmgr.Lock(params.path)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		done <- detectAndInstall(outputhelper.NewCatcher(), nil, blackhole.New(), params, false)
	}()
	select {
	case err := <-done:
		t.Fatalf("it did not wait: %v", err)
	case <-time.After(500 * time.Millisecond):
	}

	// It sees what the other installer left there, which is another channel, and leaves that alone
	marker := filepath.Join(params.path, installation.InstallDirMarker)
	require.NoError(t, fileutils.WriteFile(marker, []byte(`{"channel": "other"}`)))
	unlock()
	require.NoError(t, <-done)

	start := time.Now()
	unlock, err = installmgr.Lock(params.path)
	require.NoError(t, err)
	unlock()
	require.Less(t, time.Since(start), 10*time.Second, "it released the lock")
}
