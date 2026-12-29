package updater

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ActiveState/cli/internal/constants"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useCache makes updates use a new cache directory as an ordinary user with
// plenty of disk space.
func useCache(t *testing.T) *archiveCache {
	t.Helper()
	c := &archiveCache{
		dir:       filepath.Join(t.TempDir(), "cache", "updates"),
		freeSpace: func(string) (uint64, error) { return 1 << 40, nil },
		write:     writeFile,
	}
	original := openArchiveCache
	openArchiveCache = func() *archiveCache { return c }
	t.Cleanup(func() { openArchiveCache = original })
	return c
}

func putFile(t *testing.T, path string, b []byte, age time.Duration) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.WriteFile(path, b, 0600))
	modTime := time.Now().Add(-age)
	require.NoError(t, os.Chtimes(path, modTime, modTime))
}

func TestRetryAfterFailedInstallReusesArchive(t *testing.T) {
	skipWithoutShell(t)
	isolateDirs(t)
	cache := useCache(t)
	marker := filepath.Join(t.TempDir(), "succeed")
	body := archiveWithInstaller(t, "test -e '"+marker+"' && "+installPayload)
	srv := serveUpdate(t, body)
	an := &eventRecorder{}

	require.Error(t, newTestInstaller(an, "1.0.0", shaOf(body)).InstallBlocking(t.TempDir()))
	assert.Equal(t, shaOf(body)+archiveExt, fileNames(cache.dir))
	require.EqualValues(t, 1, srv.gets.Load())

	require.Error(t, newTestInstaller(an, "1.0.0", shaOf(body)).InstallBlocking(t.TempDir()))
	putFile(t, marker, nil, 0)
	require.NoError(t, newTestInstaller(an, "1.0.0", shaOf(body)).InstallBlocking(t.TempDir()))
	assert.EqualValues(t, 1, srv.gets.Load(), "a retry must not download again")
	assert.Empty(t, fileNames(cache.dir), "a successful install must empty the cache")

	failed := "install/failure: Could not install update"
	assert.Equal(t, []string{"download/success", failed, "download/success", failed, "download/success", "install/success"}, an.events)
}

func TestArchiveKeptUntilUpdateTakesEffect(t *testing.T) {
	skipWithoutShell(t)

	tests := []struct {
		name     string
		script   string
		version  string
		channel  string
		timeout  time.Duration
		wantKept bool
	}{
		{name: "installed", script: installPayload},
		{name: "nothing installed", script: "exit 0", wantKept: true},
		{name: "only the marker installed", script: `cp "$(dirname "$0")/.state_install_root" "$1"`, wantKept: true},
		{name: "archive holds another version", script: installPayload, version: "1.0.1", wantKept: true},
		{name: "archive holds another channel", script: installPayload, channel: "beta", wantKept: true},
		{name: "empty marker", script: installPayload + ` && : > "$1/.state_install_root"`, wantKept: true},
		{name: "no marker", script: installPayload + ` && rm "$1/.state_install_root"`, wantKept: true},
		{name: "no executable", script: installPayload + ` && rm "$1/bin/state"`, wantKept: true},
		{
			name:     "check hangs",
			script:   installPayload + ` && rm "$1/.state_install_root" && mkfifo "$1/.state_install_root"`,
			timeout:  50 * time.Millisecond,
			wantKept: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateDirs(t)
			cache := useCache(t)
			if tt.timeout != 0 {
				original := installedCheckTimeout
				installedCheckTimeout = tt.timeout
				t.Cleanup(func() { installedCheckTimeout = original })
			}
			body := archiveWithInstaller(t, tt.script)
			srv := serveUpdate(t, body)
			an := &eventRecorder{}

			for i := 0; i < 2; i++ {
				target := t.TempDir()
				putFile(t, filepath.Join(target, ".state_install_root"), []byte(`{"channel":"release","version":"0.9.0"}`), 0)
				putFile(t, filepath.Join(target, "bin", "state"), []byte("state 0.9.0"), 0)
				up := newTestInstaller(an, "1.0.0", shaOf(body))
				if tt.version != "" {
					up.AvailableUpdate.Version = tt.version
				}
				if tt.channel != "" {
					up.AvailableUpdate.Channel = tt.channel
				}
				require.NoError(t, up.InstallBlocking(target))
			}

			if tt.wantKept {
				assert.Equal(t, shaOf(body)+archiveExt, fileNames(cache.dir))
				assert.EqualValues(t, 1, srv.gets.Load())
			} else {
				assert.Empty(t, fileNames(cache.dir))
				assert.EqualValues(t, 2, srv.gets.Load())
			}
			assert.Equal(t, []string{"download/success", "install/success", "download/success", "install/success"}, an.events)
		})
	}
}

func TestArchiveRemovedAfterUpdateOfDefaultPath(t *testing.T) {
	skipWithoutShell(t)
	isolateDirs(t)
	cache := useCache(t)
	target := t.TempDir()
	t.Setenv(constants.OverwriteDefaultInstallationPathEnvVarName, target)
	body := archiveWithInstaller(t, installPayload)
	serveUpdate(t, body)

	require.NoError(t, newTestInstaller(&eventRecorder{}, "1.0.0", shaOf(body)).InstallBlocking(""))
	assert.FileExists(t, filepath.Join(target, "bin", "state"))
	assert.Empty(t, fileNames(cache.dir))
}

func TestFetchWithCache(t *testing.T) {
	good := archiveWithInstaller(t, "exit 0")
	entry := shaOf(good) + archiveExt
	superseded := shaOf([]byte("superseded")) + archiveExt
	active := shaOf(good) + ".active" + partialExt

	tests := []struct {
		name      string
		setup     func(t *testing.T, c *archiveCache, s *updateServer)
		sha       string // defaults to that of the served archive
		wantErr   string
		wantGets  int32
		wantFiles string
	}{
		{
			name:      "empty cache",
			wantGets:  1,
			wantFiles: entry,
		},
		{
			name:      "cached",
			setup:     func(t *testing.T, c *archiveCache, _ *updateServer) { putFile(t, c.path(shaOf(good)), good, time.Hour) },
			wantFiles: entry,
		},
		{
			name: "corrupted entry",
			setup: func(t *testing.T, c *archiveCache, _ *updateServer) {
				putFile(t, c.path(shaOf(good)), []byte("corrupted"), 0)
			},
			wantGets:  1,
			wantFiles: entry,
		},
		{
			name: "corrupted entry and failed download",
			setup: func(t *testing.T, c *archiveCache, s *updateServer) {
				putFile(t, c.path(shaOf(good)), []byte("corrupted"), 0)
				s.truncate = true
			},
			wantErr:  "Could not read response body",
			wantGets: 1,
		},
		{
			name: "entry is not a regular file",
			setup: func(t *testing.T, c *archiveCache, _ *updateServer) {
				target := filepath.Join(t.TempDir(), "target")
				putFile(t, target, good, 0)
				require.NoError(t, os.MkdirAll(c.dir, 0755))
				if err := os.Symlink(target, c.path(shaOf(good))); err != nil {
					t.Skipf("Cannot create symlinks: %v", err)
				}
			},
			wantGets:  1,
			wantFiles: entry,
		},
		{
			name:     "truncated download",
			setup:    func(_ *testing.T, _ *archiveCache, s *updateServer) { s.truncate = true },
			wantErr:  "Could not read response body",
			wantGets: 1,
		},
		{
			name:     "sha mismatch",
			sha:      shaOf([]byte("other")),
			wantErr:  "Could not verify sha256",
			wantGets: 1,
		},
		{
			name:     "malformed sha",
			sha:      "../../" + shaOf(good),
			wantErr:  "Could not verify sha256",
			wantGets: 1,
		},
		{
			name: "unwritable cache",
			setup: func(t *testing.T, c *archiveCache, _ *updateServer) {
				putFile(t, filepath.Dir(c.dir), nil, 0)
			},
			wantGets: 1,
		},
		{
			name: "disk fills up while caching",
			setup: func(_ *testing.T, c *archiveCache, _ *updateServer) {
				c.write = func(f *os.File, b []byte) error {
					assert.Equal(t, partialExt, filepath.Ext(f.Name()))
					_, _ = f.Write(b[:len(b)/2])
					return errors.New("no space left on device")
				}
			},
			wantGets: 1,
		},
		{
			name: "just enough disk space",
			setup: func(_ *testing.T, c *archiveCache, _ *updateServer) {
				c.freeSpace = func(string) (uint64, error) { return uint64(len(good)) * 10, nil }
			},
			wantGets:  1,
			wantFiles: entry,
		},
		{
			name: "little disk space",
			setup: func(_ *testing.T, c *archiveCache, _ *updateServer) {
				c.freeSpace = func(string) (uint64, error) { return uint64(len(good))*10 - 1, nil }
			},
			wantGets: 1,
		},
		{
			name: "unknown disk space",
			setup: func(_ *testing.T, c *archiveCache, _ *updateServer) {
				c.freeSpace = func(string) (uint64, error) { return 0, errors.New("unavailable") }
			},
			wantGets: 1,
		},
		{
			name: "cached with little disk space",
			setup: func(t *testing.T, c *archiveCache, _ *updateServer) {
				putFile(t, c.path(shaOf(good)), good, 0)
				c.freeSpace = func(string) (uint64, error) { return uint64(len(good)) * 2, nil }
			},
		},
		{
			name: "superseded, expired and abandoned files",
			setup: func(t *testing.T, c *archiveCache, _ *updateServer) {
				putFile(t, filepath.Join(c.dir, superseded), []byte("superseded"), 0)
				putFile(t, c.path(shaOf(good)), good, 8*24*time.Hour)
				putFile(t, filepath.Join(c.dir, shaOf(good)+".old"+partialExt), nil, 25*time.Hour)
				putFile(t, filepath.Join(c.dir, active), nil, time.Hour)
				putFile(t, filepath.Join(c.dir, "other"+archiveExt), nil, 8*24*time.Hour)
				putFile(t, filepath.Join(c.dir, "other"+partialExt), nil, 8*24*time.Hour)
			},
			wantGets:  1,
			wantFiles: strings.Join([]string{entry, active, "other" + archiveExt, "other" + partialExt}, " "),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := useCache(t)
			srv := serveUpdate(t, good)
			if tt.setup != nil {
				tt.setup(t, c, srv)
			}
			sha := tt.sha
			if sha == "" {
				sha = shaOf(good)
			}
			an := &eventRecorder{}
			up := newTestInstaller(an, "1.0.0", sha)
			up.cache = c
			target := t.TempDir()

			err := NewFetcher(an).Fetch(up, target)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Equal(t, []string{"download/failure: " + tt.wantErr}, an.events)
				assert.Empty(t, fileNames(target))
			} else {
				require.NoError(t, err)
				assert.Empty(t, an.events)
				assert.NotEmpty(t, fileNames(target))
			}
			assert.Equal(t, tt.wantGets, srv.gets.Load())
			assert.ElementsMatch(t, strings.Fields(tt.wantFiles), strings.Fields(fileNames(c.dir)))
		})
	}
}

func TestCacheIgnoresMalformedSha(t *testing.T) {
	c := useCache(t)
	putFile(t, filepath.Join(c.dir, "x"+archiveExt), nil, 0)
	const sha = "../victim"
	putFile(t, c.path(sha), []byte("untouched"), 0)

	assert.Nil(t, c.load(sha))
	c.store(sha, []byte("overwritten"))
	c.store("abc", nil)

	b, err := os.ReadFile(c.path(sha))
	require.NoError(t, err)
	assert.Equal(t, "untouched", string(b))
	assert.Equal(t, "x"+archiveExt, fileNames(c.dir))
}

func TestConcurrentFetches(t *testing.T) {
	c := useCache(t)
	body := archiveWithInstaller(t, "exit 0")
	serveUpdate(t, body)

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		up := newTestInstaller(&eventRecorder{}, "1.0.0", shaOf(body))
		up.cache = c
		target := t.TempDir()
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NoError(t, NewFetcher(up.an).Fetch(up, target))
		}()
	}
	wg.Wait()
	assert.Equal(t, shaOf(body)+archiveExt, fileNames(c.dir))
	assert.Equal(t, body, c.load(shaOf(body)))
}

func TestElevatedProcessHasNoCache(t *testing.T) {
	skipWithoutShell(t)
	isolateDirs(t)
	original := elevated
	t.Cleanup(func() { elevated = original })
	elevated = func() bool { return false }
	assert.NotNil(t, openArchiveCache())
	elevated = func() bool { return true }
	assert.Nil(t, openArchiveCache())

	body := archiveWithInstaller(t, installPayload)
	serveUpdate(t, body)
	require.NoError(t, newTestInstaller(&eventRecorder{}, "1.0.0", shaOf(body)).InstallBlocking(t.TempDir()))
}

func TestFreeSpace(t *testing.T) {
	free, err := freeSpace(t.TempDir())
	require.NoError(t, err)
	assert.NotZero(t, free)
	_, err = freeSpace(filepath.Join(t.TempDir(), "missing"))
	assert.Error(t, err)
}
