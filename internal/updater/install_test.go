package updater

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func skipWithoutShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The fake installer is a shell script")
	}
}

func TestInstallBlockingRemovesUnpackedUpdate(t *testing.T) {
	skipWithoutShell(t)

	tests := []struct {
		name    string
		script  string
		sha     string
		wantErr bool
	}{
		{name: "installer succeeds", script: "exit 0"},
		{name: "installer fails", script: "exit 1", wantErr: true},
		{name: "download does not verify", script: "exit 0", sha: shaOf(nil), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := isolateDirs(t)
			body := archiveWithInstaller(t, tt.script)
			serveUpdate(t, body)
			if tt.sha == "" {
				tt.sha = shaOf(body)
			}
			up := newTestInstaller(&eventRecorder{}, "1.0.0", tt.sha)

			// The second run must not depend on the directory that the first one removed.
			for i := 0; i < 2; i++ {
				err := up.InstallBlocking(t.TempDir())
				require.Equal(t, tt.wantErr, err != nil, "%v", err)
				assert.Empty(t, unpackDirs(t, tmp))
			}
		})
	}
}

func TestDownloadAndUnpackRemovesFailedUpdate(t *testing.T) {
	tmp := isolateDirs(t)
	serveUpdate(t, archiveWithInstaller(t, "exit 0"))

	_, err := newTestInstaller(&eventRecorder{}, "1.0.0", shaOf(nil)).DownloadAndUnpack()
	require.Error(t, err)
	assert.Empty(t, unpackDirs(t, tmp))
}
