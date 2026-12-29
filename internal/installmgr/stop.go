package installmgr

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/ActiveState/cli/internal/condition"
	"github.com/ActiveState/cli/internal/config"
	"github.com/ActiveState/cli/internal/constants"
	"github.com/ActiveState/cli/internal/errs"
	"github.com/ActiveState/cli/internal/fileutils"
	"github.com/ActiveState/cli/internal/installation"
	"github.com/ActiveState/cli/internal/locale"
	"github.com/ActiveState/cli/internal/logging"
	"github.com/ActiveState/cli/internal/multilog"
	"github.com/ActiveState/cli/internal/osutils"
	"github.com/ActiveState/cli/internal/rtutils"
	"github.com/shirou/gopsutil/v3/process"
)

func StopRunning(installPath string) (rerr error) {
	cfg, err := config.New()
	if err != nil {
		return errs.Wrap(err, "Could not get config")
	}
	defer rtutils.Closer(cfg.Close, &rerr)

	err = stopSvc(installPath)
	if err != nil {
		multilog.Critical("Could not stop running service, error: %v", errs.JoinMessage(err))
		return locale.WrapError(err, "err_stop_svc", "Unable to stop state-svc process. Please manually kill any running processes with name [NOTICE]state-svc[/RESET] and try again")
	}

	return nil
}

func stopSvc(installPath string) error {
	svcExec, err := installation.ServiceExecFromDir(installPath)
	if err != nil && !errors.Is(err, fileutils.ErrorFileNotFound) {
		return locale.WrapError(err, "err_service_exec_dir", "", installPath)
	}

	grace := askToStop(svcExec)

	if condition.OnCI() { // prevent killing valid parallel instances while on CI
		return nil
	}

	procs, err := svcProcesses()
	if err != nil {
		return errs.Wrap(err, "Could not find service processes")
	}
	return stopProcesses(procs, svcExec, grace)
}

// stopProcesses stops the given service processes. Those that run askedExec, which sent the stop request, share the
// grace period. The others are killed right away.
func stopProcesses(procs []*process.Process, askedExec string, grace time.Duration) error {
	deadline := time.Now().Add(grace)
	for _, p := range procs {
		var wait time.Duration
		if exe, err := p.Exe(); err == nil && isSameFile(exe, askedExec) {
			wait = time.Until(deadline)
		}
		if err := stopProcess(&osProcess{p}, wait, killTimeout); err != nil {
			return errs.Wrap(err, "Could not stop %s process %d", constants.ServiceCommandName, p.Pid)
		}
	}
	return nil
}

// isSameFile compares the files rather than their paths, which can differ in case, links or Windows short names.
func isSameFile(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// askToStop has the service executable stop the running service. It returns how long to wait for the service process to
// exit, which is not at all if that failed.
func askToStop(svcExec string) time.Duration {
	if !fileutils.FileExists(svcExec) {
		return 0
	}
	if _, _, err := osutils.Execute(svcExec, []string{"stop"}, nil); err != nil {
		// We don't return these errors because we want to fall back on killing the process
		multilog.Error("Stopping %s returned error: %s", constants.SvcAppName, errs.JoinMessage(err))
		return 0
	}
	return exitTimeout
}

// svcProcesses returns the running state-svc processes.
func svcProcesses() ([]*process.Process, error) {
	procs, err := process.Processes()
	if err != nil {
		return nil, errs.Wrap(err, "Could not get list of running processes")
	}

	var found []*process.Process
	for _, p := range procs {
		n, err := p.Name()
		if err != nil {
			logging.Debug("Could not get process name: %v", err) // maybe we don't have permission
			continue
		}
		if n != constants.ServiceCommandName+osutils.ExeExtension {
			continue
		}

		exe, err := p.Exe()
		if err != nil {
			if runtime.GOOS == "darwin" && strings.Contains(err.Error(), "bad call to lsof") {
				// There's nothing we can do about this, so just debug log it.
				logging.Debug("Could not get executable path for state-svc process, error: %v", err)
				continue
			}
			multilog.Error("Could not get executable path for state-svc process, error: %v", err)
			continue
		}

		if !strings.Contains(strings.ToLower(exe), "activestate") {
			multilog.Error("Found state-svc process in unexpected directory: %s", exe)
			continue
		}

		logging.Debug("Found running state-svc process with PID %d, at %s", p.Pid, exe)
		found = append(found, p)
	}

	return found, nil
}
