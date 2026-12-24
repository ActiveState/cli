package cmd

import (
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/ActiveState/cli/internal/locale"
	"github.com/ActiveState/cli/internal/logging"
	"github.com/ActiveState/cli/internal/osutils"
)

type OpenKeyFn func(path string) (osutils.RegistryKey, error)

type CmdEnv struct {
	openKeyFn OpenKeyFn
	// whether this updates the system environment
	userScope bool
}

func NewCmdEnv(userScope bool) *CmdEnv {
	openKeyFn := osutils.OpenSystemKey
	if userScope {
		openKeyFn = osutils.OpenUserKey
	}
	logging.Debug("Opening registry, userScope: %v", userScope)
	return &CmdEnv{
		openKeyFn: openKeyFn,
		userScope: userScope,
	}
}

func getEnvironmentPath(userScope bool) string {
	if userScope {
		return "Environment"
	}
	return `SYSTEM\ControlSet001\Control\Session Manager\Environment`
}

// unsetUserEnv clears a state cool configured environment variable
// It only does this if the value equals the expected value (meaning if we can verify that state tool was in fact
// responsible for setting it)
func (c *CmdEnv) unset(keyName, oldValue string) error {
	envPath := getEnvironmentPath(c.userScope)
	key, err := c.openKeyFn(envPath)
	if err != nil {
		return locale.WrapError(err, "err_windows_registry")
	}
	defer key.Close()

	logging.Debug("Unsetting key %s in %s", keyName, envPath)

	v, _, err := key.GetStringValue(keyName)
	if err != nil {
		if osutils.IsNotExistError(err) {
			return nil
		}
		return locale.WrapError(err, "err_windows_registry")
	}

	// Special handling if the key is PATH
	if keyName == "PATH" {
		updatedPath := cleanPath(v, oldValue)
		return key.SetExpandStringValue(keyName, updatedPath)
	}

	// Check if we are responsible for the value and delete if so
	if v == oldValue {
		logging.Debug("Removing environment key %s", keyName)
		return key.DeleteValue(keyName)
	}

	return nil
}

func cleanPath(keyValue, oldEntry string) string {
	oldEntries := make(map[string]bool)
	for _, entry := range strings.Split(oldEntry, string(os.PathListSeparator)) {
		oldEntries[filepath.Clean(entry)] = true
	}

	var newValue []string
	for _, entry := range strings.Split(keyValue, string(os.PathListSeparator)) {
		if oldEntries[filepath.Clean(entry)] {
			logging.Debug("Dropping path entry: %s", entry)
			continue
		}
		newValue = append(newValue, entry)
	}
	return strings.Join(newValue, string(os.PathListSeparator))
}

// Set sets a variable in the user environment and saves the original as a backup
func (c *CmdEnv) Set(name, newValue string) error {
	key, err := c.openKeyFn(getEnvironmentPath(c.userScope))
	if err != nil {
		return locale.WrapError(err, "err_windows_registry")
	}
	defer key.Close()

	// Check if we're going to be overriding
	_, valType, err := key.GetStringValue(name)
	if err != nil && !osutils.IsNotExistError(err) {
		return locale.WrapError(err, "err_windows_registry")
	}

	return osutils.SetStringValue(key, name, valType, newValue)
}

// Get retrieves a variable from the user environment, this prioritizes a backup if it exists
func (c *CmdEnv) Get(name string) (string, error) {
	key, err := c.openKeyFn(getEnvironmentPath(c.userScope))
	if err != nil {
		return "", locale.WrapError(err, "err_windows_registry")
	}
	defer key.Close()

	v, _, err := key.GetStringValue(name)
	if err != nil && !osutils.IsNotExistError(err) {
		return v, locale.WrapError(err, "err_windows_registry")
	}
	return v, nil
}

// GetUnsafe is an alias for `get` intended for use by tests/integration tests, don't use for anything else!
func (c *CmdEnv) GetUnsafe(name string) string {
	r, f := c.Get(name)
	if f != nil {
		log.Fatalf("GetUnsafe failed with: %s", f.Error())
	}
	return r
}

// systemPathWith returns the system PATH value current with entries placed after the last Windows directory in it, or
// at its end when it names none. A directory placed ahead of system32 in the system PATH can shadow Windows' own
// programs for every process on the machine, including services (CWE-427), so a runtime must not go there.
// windowsRoot is the expanded Windows directory, such as C:\Windows.
func systemPathWith(current, entries, windowsRoot string) string {
	if current == "" {
		return entries
	}
	const sep = ";" // the registry PATH is always ;-separated, whatever the host
	parts := strings.Split(current, sep)
	last := -1
	for i, part := range parts {
		if isWindowsDir(part, windowsRoot) {
			last = i
		}
	}
	if last == -1 {
		return current + sep + entries
	}
	result := append([]string{}, parts[:last+1]...)
	result = append(result, entries)
	result = append(result, parts[last+1:]...)
	return strings.Join(result, sep)
}

// isWindowsDir reports whether a PATH entry is the Windows directory or lies under it, named either through
// %SystemRoot% or %windir% or by its expanded path.
func isWindowsDir(entry, windowsRoot string) bool {
	entry = strings.ToLower(strings.Trim(strings.TrimSpace(entry), `"`))
	roots := []string{"%systemroot%", "%windir%"}
	if windowsRoot != "" {
		roots = append(roots, strings.ToLower(strings.TrimRight(windowsRoot, `\/`)))
	}
	for _, root := range roots {
		if entry == root || strings.HasPrefix(entry, root+`\`) || strings.HasPrefix(entry, root+`/`) {
			return true
		}
	}
	return false
}
