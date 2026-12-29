package updater

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ActiveState/cli/internal/errs"
	"github.com/ActiveState/cli/internal/installation/storage"
	"github.com/ActiveState/cli/internal/logging"
)

const (
	archiveExt = ".archive"
	partialExt = ".partial"

	archiveMaxAge = 7 * 24 * time.Hour
	// partialMaxAge leaves files alone that another process may still be writing.
	partialMaxAge = 24 * time.Hour

	// spaceFactor is how many times the size of an archive must be free for it
	// to be cached, so that room is left for unpacking and installing the update.
	spaceFactor = 10
)

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// archiveCache keeps a verified update archive between attempts to install it.
// It does not return its errors, because an update can do without it. On a nil
// archiveCache, load finds nothing and store does nothing.
type archiveCache struct {
	dir       string
	freeSpace func(dir string) (uint64, error)
	write     func(f *os.File, b []byte) error
}

var elevated = isElevated

// openArchiveCache returns nil for an elevated process, which must not read,
// write or delete through a path that an ordinary user controls.
var openArchiveCache = func() *archiveCache {
	if elevated() {
		return nil
	}
	return &archiveCache{
		dir:       filepath.Join(storage.CachePath(), "updates"),
		freeSpace: freeSpace,
		write:     writeFile,
	}
}

func (c *archiveCache) path(sha string) string {
	return filepath.Join(c.dir, sha+archiveExt)
}

// load returns the cached archive with the given sha256, or nil. The caller
// must use the returned bytes, as the file can change after it was verified.
func (c *archiveCache) load(sha string) []byte {
	if c == nil || !sha256Re.MatchString(sha) {
		return nil
	}
	c.prune(sha)

	path := c.path(sha)
	info, err := os.Lstat(path)
	if err != nil {
		if !os.IsNotExist(err) {
			logging.Warning("Could not access cached update: %v", err)
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		logging.Warning("Cached update is not a regular file: %s", path)
		return nil
	}
	b, err := os.ReadFile(path)
	if err == nil {
		err = verifySha(b, sha)
	}
	if err != nil {
		logging.Warning("Could not use cached update: %v", err)
		c.remove(path)
		return nil
	}
	if !c.hasRoomFor(b) {
		c.remove(path)
	}
	return b
}

// store caches an archive that was verified against the given sha256.
func (c *archiveCache) store(sha string, b []byte) {
	if c == nil || !sha256Re.MatchString(sha) {
		return
	}
	if err := os.MkdirAll(c.dir, 0755); err != nil {
		logging.Warning("Could not create update cache: %v", err)
		return
	}
	if !c.hasRoomFor(b) {
		return
	}
	partial, err := os.CreateTemp(c.dir, sha+".*"+partialExt)
	if err != nil {
		logging.Warning("Could not create file in update cache: %v", err)
		return
	}
	err = errs.Pack(c.write(partial, b), partial.Close())
	if err == nil {
		err = os.Rename(partial.Name(), c.path(sha))
	}
	if err != nil {
		logging.Warning("Could not cache update: %v", err)
		c.remove(partial.Name())
	}
}

// prune removes expired files and every archive other than the one with the
// given sha256. It only removes entries named <sha256>.archive, or starting
// with <sha256>. and ending in .partial, where <sha256> is lowercase hex.
func (c *archiveCache) prune(keepSha string) {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return // nothing has been cached, or load and store will report why
	}
	for _, entry := range entries {
		sha, _, _ := strings.Cut(entry.Name(), ".")
		if !sha256Re.MatchString(sha) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		age := time.Since(info.ModTime())
		isArchive := entry.Name() == sha+archiveExt
		isPartial := strings.HasSuffix(entry.Name(), partialExt)
		if isArchive && (sha != keepSha || age > archiveMaxAge) || isPartial && age > partialMaxAge {
			c.remove(filepath.Join(c.dir, entry.Name()))
		}
	}
}

func (c *archiveCache) hasRoomFor(b []byte) bool {
	free, err := c.freeSpace(c.dir)
	if err != nil {
		logging.Warning("Could not determine free space for update cache: %v", err)
		return false
	}
	return free >= spaceFactor*uint64(len(b))
}

func (c *archiveCache) remove(path string) {
	if err := os.Remove(path); err != nil {
		logging.Warning("Could not remove file from update cache: %v", err)
	}
}

func writeFile(f *os.File, b []byte) error {
	_, err := f.Write(b)
	return err
}
