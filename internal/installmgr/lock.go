package installmgr

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ActiveState/cli/internal/constants"
	"github.com/ActiveState/cli/internal/errs"
	"github.com/ActiveState/cli/internal/installation/storage"
	"github.com/ActiveState/cli/internal/locale"
	"github.com/ActiveState/cli/internal/multilog"
	"github.com/ActiveState/cli/internal/osutils"
)

// lockTimeout is how long an installer waits for another one that is installing to the same path.
const lockTimeout = 30 * time.Second

// lockDir returns the directory for install locks. It is the same for every channel, because installers of different
// channels can target the same path. Setting up the config creates it.
func lockDir() string {
	if os.Getenv(constants.ConfigEnvVarName) != "" {
		return storage.AppDataPath()
	}
	return filepath.Dir(storage.AppDataPath())
}

// Lock makes this the only installer of the current user that works on installPath, and returns the function that ends
// that. The operating system releases the lock if the process dies.
//
// It fails only if another installer keeps the lock. An installer that cannot lock at all, for example because the lock
// file belongs to someone else, goes ahead without. So does an elevated one that has waited long enough: the lock lies
// where an ordinary user can hold it, and must not let that user block an elevated install.
func Lock(installPath string) (unlock func(), err error) {
	dir := lockDir()
	return lockInstallPath(dir, installPath, lockTimeout, isElevatedOver(dir))
}

func lockInstallPath(dir, installPath string, timeout time.Duration, elevated bool) (unlock func(), err error) {
	f, err := openLockFile(dir, installPath, elevated)
	if err != nil {
		multilog.Error("Installing without a lock: %s", errs.JoinMessage(err))
		return func() {}, nil
	}

	for deadline := time.Now().Add(timeout); ; time.Sleep(100 * time.Millisecond) {
		locked, err := tryLock(f)
		if locked {
			return func() { f.Close() }, nil // closing the file releases the lock
		}
		if err == nil && time.Now().Before(deadline) {
			continue
		}
		f.Close()
		if err == nil && !elevated {
			return nil, locale.NewInputError("err_install_in_progress",
				"Another State Tool installation or update to [NOTICE]{{.V0}}[/RESET] is still running, so nothing was installed. Please wait for it to finish and try again.", installPath)
		}
		multilog.Error("Installing without a lock, elevated: %v, error: %v", elevated, err)
		return func() {}, nil
	}
}

// openLockFile opens the lock file for installPath, creating it if needed.
//
// The file lies in dir, not at installPath, which may not exist yet, may not be writable, and must be empty for a new
// install. It is not the updater's lock, which is held while the updater runs this installer. The file is empty and
// stays behind: removing it would let two installers lock different files of the same name.
func openLockFile(dir, installPath string, elevated bool) (*os.File, error) {
	canonical, err := osutils.CanonicalPath(installPath)
	if err != nil {
		return nil, errs.Wrap(err, "Could not resolve install path")
	}
	key := sha256.Sum256([]byte(strings.ToLower(canonical)))
	name := fmt.Sprintf("installer-%x.lock", key[:8])
	if elevated {
		// The user can replace dir with a link. Opening through its parent refuses one that leads elsewhere.
		dir, name = filepath.Dir(dir), filepath.Join(filepath.Base(dir), name)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errs.Wrap(err, "Could not open directory for install lock")
	}
	defer root.Close()
	// Everyone may read it, so a file left behind by an elevated installer can still be locked without elevation
	f, err := root.OpenFile(name, lockFileFlags, 0644)
	if err != nil {
		return nil, errs.Wrap(err, "Could not open install lock")
	}
	return f, nil
}
