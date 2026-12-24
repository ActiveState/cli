package cmd

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/ActiveState/cli/internal/osutils"
	"github.com/stretchr/testify/assert"
	"github.com/thoas/go-funk"
)

type RegistryKeyMock struct {
	getCalls       []string
	setCalls       []string
	setExpandCalls []string
	delCalls       []string

	getResults map[string]RegistryValue
	setResults map[string]error
	delResults map[string]error
}

type RegistryValue struct {
	Value string
	Error error
}

func (r *RegistryKeyMock) GetStringValue(name string) (string, uint32, error) {
	r.getCalls = append(r.getCalls, name)
	if v, ok := r.getResults[name]; ok {
		return v.Value, 0, v.Error
	}
	return "", 0, osutils.NotExistError()
}

func (r *RegistryKeyMock) SetStringValue(name, value string) error {
	r.setCalls = append(r.setCalls, name+"="+value)
	if v, ok := r.setResults[name]; ok {
		return v
	}
	return nil
}

func (r *RegistryKeyMock) SetExpandStringValue(name, value string) error {
	r.setExpandCalls = append(r.setExpandCalls, name+"="+value)
	if v, ok := r.setResults[name]; ok {
		return v
	}
	return nil
}

func (r *RegistryKeyMock) DeleteValue(name string) error {
	r.delCalls = append(r.getCalls, name)
	if v, ok := r.delResults[name]; ok {
		return v
	}
	return nil
}

func (r *RegistryKeyMock) Close() error {
	return nil
}

func openKeyMock(path string) (osutils.RegistryKey, error) {
	return &RegistryKeyMock{}, nil
}

func TestCmdEnv_unset(t *testing.T) {
	type fields struct {
		registryMock *RegistryKeyMock
		openKeyErr   error
	}
	type args struct {
		name          string
		ifValueEquals string
	}
	type want struct {
		returnValue      error
		registryGetCalls *[]string // nil means it should have no calls
		registrySetCalls *[]string
		registryDelCalls *[]string
	}
	tests := []struct {
		name   string
		fields fields
		args   args
		want   want
	}{
		{
			"unset, value not equals",
			fields{&RegistryKeyMock{}, nil},
			args{
				"key",
				"value_not_equal",
			},
			want{
				nil,
				&[]string{},
				nil,
				nil,
			},
		},
		{
			"unset, value equals",
			fields{&RegistryKeyMock{
				getResults: map[string]RegistryValue{
					"key": RegistryValue{"value_equals", nil},
				},
			}, nil},
			args{
				"key",
				"value_equals",
			},
			want{
				nil,
				&[]string{},
				nil,
				&[]string{"key"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &CmdEnv{
				openKeyFn: func(path string) (osutils.RegistryKey, error) {
					return tt.fields.registryMock, tt.fields.openKeyErr
				},
			}
			if got := c.unset(tt.args.name, tt.args.ifValueEquals); !reflect.DeepEqual(got, tt.want.returnValue) {
				t.Errorf("unset() = %v, want %v", got, tt.want)
			}
			rm := tt.fields.registryMock

			registryValidator(t, rm.getCalls, tt.want.registryGetCalls, "GET")
			registryValidator(t, rm.setCalls, tt.want.registrySetCalls, "SET")
			registryValidator(t, rm.setExpandCalls, &[]string{}, "EXPAND")
			registryValidator(t, rm.delCalls, tt.want.registryDelCalls, "DEL")
		})
	}
}

func TestCmdEnv_set(t *testing.T) {
	type fields struct {
		registryMock *RegistryKeyMock
		openKeyErr   error
	}
	type args struct {
		name  string
		value string
	}
	type want struct {
		returnValue      error
		registryGetCalls *[]string // nil means it should have no calls
		registrySetCalls *[]string
	}
	tests := []struct {
		name   string
		fields fields
		args   args
		want   want
	}{
		{
			"set",
			fields{&RegistryKeyMock{}, nil},
			args{
				"key",
				"value",
			},
			want{
				nil,
				&[]string{},
				&[]string{"key=value", "!key_original"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &CmdEnv{
				openKeyFn: func(path string) (osutils.RegistryKey, error) {
					return tt.fields.registryMock, tt.fields.openKeyErr
				},
			}
			if got := c.Set(tt.args.name, tt.args.value); !reflect.DeepEqual(got, tt.want.returnValue) {
				t.Errorf("set() = %v, want %v", got, tt.want)
			}
			rm := tt.fields.registryMock

			registryValidator(t, rm.getCalls, tt.want.registryGetCalls, "GET")
			registryValidator(t, rm.setCalls, tt.want.registrySetCalls, "SET")
		})
	}
}

func TestCmdEnv_get(t *testing.T) {
	type fields struct {
		registryMock *RegistryKeyMock
		openKeyErr   error
	}
	type args struct {
		name string
	}
	type want struct {
		returnValue      string
		returnFailure    error
		registryGetCalls *[]string // nil means it should have no calls
	}
	tests := []struct {
		name   string
		fields fields
		args   args
		want   want
	}{
		{
			"get nonexist",
			fields{&RegistryKeyMock{}, nil},
			args{
				"key",
			},
			want{
				"",
				nil,
				&[]string{"key"},
			},
		},
		{
			"get existing",
			fields{&RegistryKeyMock{
				getResults: map[string]RegistryValue{
					"key": RegistryValue{"value", nil},
				},
			}, nil},
			args{
				"key",
			},
			want{
				"value",
				nil,
				&[]string{"key"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &CmdEnv{
				openKeyFn: func(path string) (osutils.RegistryKey, error) {
					return tt.fields.registryMock, tt.fields.openKeyErr
				},
			}
			got, gotFail := c.Get(tt.args.name)
			if !reflect.DeepEqual(got, tt.want.returnValue) {
				t.Errorf("get() = %v, want %v", got, tt.want)
			}
			if !reflect.DeepEqual(gotFail, tt.want.returnFailure) {
				t.Errorf("get() err = %v, want %v", gotFail, tt.want)
			}

			rm := tt.fields.registryMock
			registryValidator(t, rm.getCalls, tt.want.registryGetCalls, "GET")
		})
	}
}

func registryValidator(t *testing.T, got []string, want *[]string, name string) {
	if want == nil && len(got) > 0 {
		t.Errorf("%s: registry should have no calls but got: %v", name, got)
		t.FailNow()
	}

	if want != nil {
		for _, v := range *want {
			exclude := strings.HasPrefix(v, "!")
			if exclude {
				v = strings.TrimPrefix(v, "!")
			}
			contains := funk.Contains(got, v)
			if exclude && contains {
				t.Errorf("%s: should not contain: %s, calls: %v", name, v, got)
			}
			if !exclude && !contains {
				t.Errorf("%s: should have contained: %s, calls: %v", name, v, got)
			}
		}
	}
}

func TestCleanPath(t *testing.T) {
	paths := []string{"foo", "bar", "baz/quux"}
	path := strings.Join(paths, string(os.PathListSeparator))

	cleaned := cleanPath(path, "bar")
	assert.Equal(t, cleaned, strings.Join([]string{"foo", "baz/quux"}, string(os.PathListSeparator)))

	cleaned = cleanPath(path, strings.Join([]string{"bar", "baz/quux"}, string(os.PathListSeparator)))
	assert.Equal(t, cleaned, "foo")
}

func TestSystemPathWith(t *testing.T) {
	const sep = ";"
	join := func(entries ...string) string { return strings.Join(entries, sep) }
	const root = `C:\Windows`

	tests := []struct {
		name    string
		current string
		entries string
		want    string
	}{
		{
			name:    "goes after the Windows directories, ahead of later entries",
			current: join(`%SystemRoot%\system32`, `%SystemRoot%`, `%SYSTEMROOT%\System32\Wbem`, `C:\Program Files\Git\cmd`),
			entries: join(`C:\Perl64\bin`, `C:\Perl64\site\bin`),
			want:    join(`%SystemRoot%\system32`, `%SystemRoot%`, `%SYSTEMROOT%\System32\Wbem`, `C:\Perl64\bin`, `C:\Perl64\site\bin`, `C:\Program Files\Git\cmd`),
		},
		{
			name:    "an entry ahead of the Windows directories stays ahead of them",
			current: join(`C:\ProgramData\Oracle\Java\javapath`, `C:\Windows\system32`, `C:\Windows`, `C:\Tools`),
			entries: `C:\Perl64\bin`,
			want:    join(`C:\ProgramData\Oracle\Java\javapath`, `C:\Windows\system32`, `C:\Windows`, `C:\Perl64\bin`, `C:\Tools`),
		},
		{
			name:    "a quoted Windows directory entry is recognised",
			current: join(`C:\Windows`, `"C:\Windows\System32"`, `C:\Tools`),
			entries: `C:\Perl64\bin`,
			want:    join(`C:\Windows`, `"C:\Windows\System32"`, `C:\Perl64\bin`, `C:\Tools`),
		},
		{
			name:    "matches the expanded root and %windir% without regard to case",
			current: join(`c:\windows\System32`, `%windir%\System32\WindowsPowerShell\v1.0\`, `D:\Other`),
			entries: `C:\Perl64\bin`,
			want:    join(`c:\windows\System32`, `%windir%\System32\WindowsPowerShell\v1.0\`, `C:\Perl64\bin`, `D:\Other`),
		},
		{
			name:    "a sibling of the Windows directory is not a Windows directory",
			current: join(`C:\Windows\system32`, `C:\WindowsApps`, `C:\Windows.old\bin`),
			entries: `C:\Perl64\bin`,
			want:    join(`C:\Windows\system32`, `C:\Perl64\bin`, `C:\WindowsApps`, `C:\Windows.old\bin`),
		},
		{
			name:    "with no Windows directory the entries go last",
			current: join(`C:\Tools`, `D:\Other`),
			entries: `C:\Perl64\bin`,
			want:    join(`C:\Tools`, `D:\Other`, `C:\Perl64\bin`),
		},
		{
			name:    "an empty PATH becomes the entries",
			current: "",
			entries: `C:\Perl64\bin`,
			want:    `C:\Perl64\bin`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, systemPathWith(tt.current, tt.entries, root))
		})
	}
}
