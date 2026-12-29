package installmgr

import (
	"runtime"
	"slices"
	"time"

	"github.com/shirou/gopsutil/v3/process"

	"github.com/ActiveState/cli/internal/errs"
	"github.com/ActiveState/cli/internal/locale"
	"github.com/ActiveState/cli/internal/logging"
	"github.com/ActiveState/cli/internal/osutils"
)

const (
	pollInterval = 50 * time.Millisecond

	// exitTimeout bounds the wait for a service that accepted a stop request. It closes its socket first and can then
	// spend about 5 seconds sending its last events.
	exitTimeout = 10 * time.Second

	// killTimeout bounds the wait after a kill.
	killTimeout = 2 * time.Second
)

type stoppable interface {
	running() bool
	kill() error
}

// stopProcess gives p the grace period to exit by itself, then kills it. What counts is whether p is gone, not what
// the kill returns: killing a process that is exiting fails with a different error on each OS.
func stopProcess(p stoppable, grace, killWait time.Duration) error {
	if waitForExit(p, grace) {
		return nil
	}

	err := p.kill()
	if waitForExit(p, killWait) {
		return nil
	}
	if osutils.IsAccessDeniedError(err) {
		return locale.WrapExternalError(err, "err_insufficient_permissions")
	}
	if err != nil {
		return errs.Wrap(err, "Could not kill process")
	}
	return errs.New("Process is still running after it was killed")
}

// waitForExit reports whether p is gone, checking at least once.
func waitForExit(p stoppable, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for p.running() {
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(pollInterval)
	}
	return true
}

type osProcess struct {
	*process.Process
}

// running reports whether the process still exists, or may exist. A process that reuses its PID does not count.
func (p *osProcess) running() bool {
	running, err := p.IsRunning()
	if err != nil {
		exists, err := process.PidExists(p.Pid)
		return exists || err != nil
	}
	if running && runtime.GOOS != "windows" {
		// A process stays behind as a zombie until its parent collects it, which may be never in a container
		if status, err := p.Status(); err == nil && slices.Contains(status, process.Zombie) {
			return false
		}
	}
	return running
}

func (p *osProcess) kill() error {
	children, err := p.Children()
	if err != nil {
		logging.Debug("Could not get child processes: %v", err)
	}
	for _, c := range children {
		if err := c.Kill(); err != nil && (&osProcess{c}).running() {
			return errs.Wrap(err, "Could not kill child process %d", c.Pid)
		}
	}
	return p.Kill()
}
