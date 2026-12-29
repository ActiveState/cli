package installmgr

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v3/process"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ActiveState/cli/internal/constants"
	"github.com/ActiveState/cli/internal/fileutils"
	"github.com/ActiveState/cli/internal/locale"
	"github.com/ActiveState/cli/internal/osutils"
)

const forever = 1 << 30

// fakeProcess reports that it is running for a number of polls.
type fakeProcess struct {
	polls          int // polls left before it exits by itself
	pollsAfterKill int // polls left once killed
	killErr        error
	killed         bool
}

func (f *fakeProcess) running() bool {
	f.polls--
	return f.polls >= 0
}

func (f *fakeProcess) kill() error {
	f.killed = true
	f.polls = f.pollsAfterKill
	return f.killErr
}

func accessDenied() error {
	if runtime.GOOS == "windows" {
		return syscall.Errno(5) // ERROR_ACCESS_DENIED
	}
	return syscall.EPERM
}

func TestStopProcess(t *testing.T) {
	tests := []struct {
		name       string
		proc       fakeProcess
		grace      time.Duration
		wantKilled bool
		wantErr    string
	}{
		{"already gone, without a grace period", fakeProcess{polls: 0}, 0, false, ""},
		{"exits promptly", fakeProcess{polls: 1}, time.Minute, false, ""},
		{"exits a while after its socket closed", fakeProcess{polls: 4}, time.Minute, false, ""},
		{"outlives the grace period", fakeProcess{polls: forever}, pollInterval, true, ""},
		{"exits between the last check and the kill", fakeProcess{polls: 1, killErr: errors.New("invalid parameter")}, 0, true, ""},
		{"is still exiting when the kill is refused", fakeProcess{polls: 1, killErr: accessDenied(), pollsAfterKill: 1}, 0, true, ""},
		{"may not be killed", fakeProcess{polls: forever, killErr: accessDenied(), pollsAfterKill: forever}, 0, true, "err_insufficient_permissions"},
		{"cannot be killed", fakeProcess{polls: forever, killErr: errors.New("boom"), pollsAfterKill: forever}, 0, true, "boom"},
		{"never exits", fakeProcess{polls: forever, pollsAfterKill: forever}, 0, true, "still running"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := stopProcess(&tt.proc, tt.grace, 3*pollInterval)
			assert.Equal(t, tt.wantKilled, tt.proc.killed)
			switch tt.wantErr {
			case "":
				require.NoError(t, err)
			case "err_insufficient_permissions":
				require.ErrorContains(t, err, locale.T(tt.wantErr))
			default:
				require.ErrorContains(t, errors.Join(unwrapAll(err)...), tt.wantErr)
			}
		})
	}
}

func unwrapAll(err error) (all []error) {
	for ; err != nil; err = errors.Unwrap(err) {
		all = append(all, err)
	}
	return all
}

func TestAskToStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix commands")
	}
	for name, want := range map[string]time.Duration{"true": exitTimeout, "false": 0, "sh-missing": 0} {
		exe, err := exec.LookPath(name)
		if err != nil {
			exe = filepath.Join(t.TempDir(), name)
		}
		assert.Equal(t, want, askToStop(exe), name)
	}
}

// TestHelperProcess is not a test: the tests below run it as a separate process.
func TestHelperProcess(t *testing.T) {
	lifetime, err := time.ParseDuration(os.Getenv("INSTALLMGR_HELPER"))
	if err != nil {
		t.Skip("only runs as a helper process")
	}
	if os.Getenv("INSTALLMGR_HELPER_CHILD") != "" {
		child := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		child.Env = append(os.Environ(), "INSTALLMGR_HELPER_CHILD=")
		require.NoError(t, child.Start())
	}
	stopFile := os.Getenv("INSTALLMGR_HELPER_STOP_FILE")
	for deadline := time.Now().Add(lifetime); time.Now().Before(deadline); time.Sleep(pollInterval) {
		if stopFile != "" && fileutils.FileExists(stopFile) {
			return
		}
	}
}

func startHelper(t *testing.T, exe string, lifetime time.Duration, env ...string) (*exec.Cmd, *osProcess) {
	cmd := exec.Command(exe, "-test.run=^TestHelperProcess$")
	cmd.Env = append(append(os.Environ(), "INSTALLMGR_HELPER="+lifetime.String()), env...)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	p, err := process.NewProcess(int32(cmd.Process.Pid))
	require.NoError(t, err)
	return cmd, &osProcess{p}
}

func TestStopRealProcess(t *testing.T) {
	cmd, p := startHelper(t, os.Args[0], time.Minute)
	require.True(t, p.running())

	// The helper is not waited for, so except on Windows it stays behind as a zombie, which counts as gone
	require.NoError(t, stopProcess(p, 0, 5*time.Second))
	assert.False(t, p.running())

	_ = cmd.Wait()
	assert.False(t, p.running())
	if runtime.GOOS != "windows" {
		assert.Equal(t, "signal: killed", cmd.ProcessState.String())
	}
	require.NoError(t, stopProcess(p, 0, 0), "a process that is already gone counts as stopped")
}

func TestStopKillsChildren(t *testing.T) {
	_, p := startHelper(t, os.Args[0], 30*time.Second, "INSTALLMGR_HELPER_CHILD=1")
	var children []*process.Process
	require.Eventually(t, func() bool {
		children, _ = p.Children()
		return len(children) > 0
	}, 20*time.Second, pollInterval)

	require.NoError(t, stopProcess(p, 0, 5*time.Second))
	for _, c := range children {
		assert.True(t, waitForExit(&osProcess{c}, 5*time.Second), "child %d is gone", c.Pid)
	}
}

func TestRunningWhenStatusIsUnknown(t *testing.T) {
	cmd, p := startHelper(t, os.Args[0], time.Minute)
	pid := p.Pid
	if runtime.GOOS == "linux" {
		t.Setenv("HOST_PROC", t.TempDir()) // hides the details of every process
		unknown := &osProcess{&process.Process{Pid: pid}}
		_, err := unknown.IsRunning()
		require.Error(t, err)
		assert.True(t, unknown.running(), "it exists")
	}

	require.NoError(t, cmd.Process.Kill())
	_ = cmd.Wait()
	gone := &osProcess{&process.Process{Pid: pid}}
	_, err := gone.IsRunning()
	require.Error(t, err)
	assert.False(t, gone.running(), "it is gone")

	assert.True(t, (&osProcess{&process.Process{Pid: -1}}).running(), "it may exist if even that cannot be checked")
}

// installService puts a copy of this test binary in place of the service executable of an install.
func installService(t *testing.T, installPath string) string {
	exe := filepath.Join(installPath, "bin", constants.ServiceCommandName+osutils.ExeExtension)
	require.NoError(t, os.MkdirAll(filepath.Dir(exe), 0755))
	require.NoError(t, fileutils.CopyFile(os.Args[0], exe))
	require.NoError(t, os.Chmod(exe, 0755))
	return exe
}

func TestStopServicesOfAllInstalls(t *testing.T) {
	root := t.TempDir()
	ownExe := installService(t, filepath.Join(root, "ActiveState", "new"))
	otherExe := installService(t, filepath.Join(root, "ActiveState", "old"))
	unrelatedExe := installService(t, filepath.Join(root, "unrelated"))
	otherTool := filepath.Join(filepath.Dir(ownExe), "not-the-service"+osutils.ExeExtension)
	require.NoError(t, fileutils.CopyFile(ownExe, otherTool))
	require.NoError(t, os.Chmod(otherTool, 0755))
	stopFile := filepath.Join(root, "stop")
	const lifetime = 5 * time.Minute
	own, ownProc := startHelper(t, ownExe, lifetime, "INSTALLMGR_HELPER_STOP_FILE="+stopFile)
	_, otherProc := startHelper(t, otherExe, lifetime)
	_, unrelatedProc := startHelper(t, unrelatedExe, lifetime)
	_, otherToolProc := startHelper(t, otherTool, lifetime)

	// Only look at the processes of this test: the machine may run real services
	var procs []*process.Process
	found, err := svcProcesses()
	require.NoError(t, err)
	for _, p := range found {
		assert.NotEqual(t, unrelatedProc.Pid, p.Pid)
		assert.NotEqual(t, otherToolProc.Pid, p.Pid)
		if p.Pid == ownProc.Pid || p.Pid == otherProc.Pid {
			procs = append(procs, p)
		}
	}
	require.Len(t, procs, 2)

	time.AfterFunc(time.Second, func() { _ = fileutils.Touch(stopFile) })
	start := time.Now()
	require.NoError(t, stopProcesses(procs, ownExe, 2*time.Minute))
	// The limit is high because looking up an executable can take seconds on macOS
	assert.Less(t, time.Since(start), time.Minute, "a service that was not asked to stop gets no grace period")
	assert.False(t, otherProc.running())
	_ = own.Wait()
	assert.True(t, own.ProcessState.Success(), "a service that was asked to stop exits by itself: %s", own.ProcessState)
}
