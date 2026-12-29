package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ActiveState/cli/internal/analytics/client/blackhole"
	"github.com/ActiveState/cli/internal/analytics/dimensions"
	"github.com/ActiveState/cli/internal/constants"
	"github.com/stretchr/testify/require"
)

// eventRecorder keeps the action, label and error of each analytics event.
type eventRecorder struct {
	blackhole.Client
	mu     sync.Mutex
	events []string
}

func (r *eventRecorder) EventWithLabel(_, action, label string, dims ...*dimensions.Values) {
	event := action + "/" + label
	if len(dims) > 0 && dims[0].Error != nil {
		event += ": " + *dims[0].Error
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

// archiveWithInstaller returns an update archive, in the format of the current
// platform, whose installer runs the given shell script.
func archiveWithInstaller(t *testing.T, script string) []byte {
	t.Helper()
	name := constants.LegacyToplevelInstallArchiveDir + "/" + InstallerName
	content := []byte("#!/bin/sh\n" + script + "\n")

	var buf bytes.Buffer
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&buf)
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write(content)
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		return buf.Bytes()
	}

	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(content))}))
	_, err := tw.Write(content)
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

func shaOf(b []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// updateServer serves a body and counts the requests for it.
type updateServer struct {
	gets     atomic.Int32
	body     []byte
	truncate bool
}

func serveUpdate(t *testing.T, body []byte) *updateServer {
	t.Helper()
	s := &updateServer{body: body}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.gets.Add(1)
		if s.truncate {
			w.Header().Set("Content-Length", fmt.Sprint(len(s.body)))
			_, _ = w.Write(s.body[:len(s.body)/2])
			return
		}
		_, _ = w.Write(s.body)
	}))
	t.Cleanup(srv.Close)
	t.Setenv(constants.TestUpdateURLEnvVarName, srv.URL)
	return s
}

func newTestInstaller(an *eventRecorder, version, sha string) *UpdateInstaller {
	return NewUpdateInstaller(&mockConfig{}, an, NewAvailableUpdate("release", version, "platform", "update", sha, ""))
}

// isolateDirs points config and temporary files at new directories, and
// returns the temporary one.
func isolateDirs(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, tmp)
	}
	t.Setenv(constants.ConfigEnvVarName, t.TempDir())
	return tmp
}

func unpackDirs(t *testing.T, tmp string) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(tmp, "state-update*"))
	require.NoError(t, err)
	return dirs
}
