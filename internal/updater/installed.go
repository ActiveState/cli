package updater

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/ActiveState/cli/internal/constants"
	"github.com/ActiveState/cli/internal/errs"
	"github.com/ActiveState/cli/internal/fileutils"
	"github.com/ActiveState/cli/internal/installation"
	"github.com/ActiveState/cli/internal/osutils"
)

// installedCheckTimeout bounds how long checkInstalled waits for reads that can
// hang, such as from a network drive; a read that hangs keeps running after it.
var installedCheckTimeout = 10 * time.Second

// checkInstalled returns an error unless the State Tool in installPath is
// known to be the offered one. The update must still be unpacked.
func (u *UpdateInstaller) checkInstalled(installPath string) error {
	offered, payloadPath := u.AvailableUpdate, u.payloadPath
	result := make(chan error, 1)
	go func() { result <- compareInstalled(offered, payloadPath, installPath) }()
	select {
	case err := <-result:
		return err
	case <-time.After(installedCheckTimeout):
		return errs.New("timed out reading the installed State Tool")
	}
}

func compareInstalled(offered *AvailableUpdate, payloadPath, installPath string) error {
	b, err := os.ReadFile(filepath.Join(installPath, installation.InstallDirMarker))
	if err != nil {
		return errs.Wrap(err, "Could not read install marker")
	}
	var marker installation.InstallMarkerMeta
	if err := json.Unmarshal(b, &marker); err != nil {
		return errs.Wrap(err, "Could not parse install marker")
	}
	if !offered.Equals(&Origin{Channel: marker.Channel, Version: marker.Version}) {
		return errs.New("installed version is %s (%s)", marker.Version, marker.Channel)
	}

	// The installer copies the marker before the executables, so an install that
	// stopped halfway can leave a marker that is newer than the State Tool.
	exe := filepath.Join(installation.BinDirName, constants.StateCmd+osutils.ExeExtension)
	want, err := fileutils.Sha256Hash(filepath.Join(payloadPath, exe))
	if err != nil {
		return errs.Wrap(err, "Could not hash State Tool in update")
	}
	got, err := fileutils.Sha256Hash(filepath.Join(installPath, exe))
	if err != nil {
		return errs.Wrap(err, "Could not hash installed State Tool")
	}
	if got != want {
		return errs.New("installed State Tool differs from the one in the update")
	}
	return nil
}
