package updater

import (
	"github.com/ActiveState/cli/internal/errs"
	"github.com/ActiveState/cli/internal/installation"
	"github.com/ActiveState/cli/internal/logging"
	"github.com/ActiveState/cli/internal/osutils"
	"golang.org/x/sys/windows"
)

func checkAdmin() error {
	installContext, err := installation.GetContext()
	if err != nil {
		return errs.Wrap(err, "Could not get initial installation context")
	}

	isAdmin, err := osutils.IsAdmin()
	if err != nil {
		return errs.Wrap(err, "Could not determine if current user is admin")
	}

	if installContext.InstalledAsAdmin && !isAdmin {
		return errPrivilegeMistmatch
	}

	return nil
}

// isElevated reports true if it cannot tell.
func isElevated() bool {
	isAdmin, err := osutils.IsAdmin()
	if err != nil {
		logging.Warning("Could not determine if current user is admin: %v", err)
	}
	return isAdmin || err != nil
}

// freeSpace returns the number of bytes in dir that are available to the current user.
func freeSpace(dir string) (uint64, error) {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var available uint64
	err = windows.GetDiskFreeSpaceEx(path, &available, nil, nil)
	return available, err
}
