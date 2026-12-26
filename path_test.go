package windows

import (
	"slices"
	"testing"
)

func TestPathIsReadAsWindowsDoes(t *testing.T) {
	for path, want := range map[string]string{
		`C:\`:                      "/wine/drive_c",
		`c:`:                       "/wine/drive_c",
		`C:\Program Files\a.exe`:   "/wine/drive_c/Program Files/a.exe",
		`W:/dir\sub//file`:         "/wine/dosdevices/w:/dir/sub/file",
		`W:\a\..\b\.\c`:            "/wine/dosdevices/w:/b/c",
		`W:\..\..\etc`:             "/wine/dosdevices/w:/etc",
		`Z:\tmp`:                   "/wine/dosdevices/z:/tmp",
		`D:\日本語`:                   "/wine/dosdevices/d:/日本語",
		`D:\names with ..dots\..a`: "/wine/dosdevices/d:/names with ..dots/..a",
	} {
		p, err := parsePath(path)
		if err != nil || p.guest() != want {
			t.Errorf("%s is %s, %v, want %s", path, p.guest(), err, want)
		}
	}
	for _, path := range []string{"", "a", `\a`, "/a", `C:a`, `\\server\share`, `\\?\C:\a`, `1:\a`, `C:\a:b`, `C:\a*`, "C:\\a\x00"} {
		if p, err := parsePath(path); err == nil {
			t.Errorf("%q is %s, want an error", path, p)
		}
	}
}

func TestEnvironmentReachesWindowsPrograms(t *testing.T) {
	got, err := wineEnv([]string{"FOO=a=b", "Path=C:\\tools", "xdg_x=1", "EMPTY="})
	want := []string{"FOO=a=b", "WINEPATH=C:\\tools", "WINEXDG_X=1", "EMPTY="}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
	for _, entry := range []string{"FOO", "=C:=C:\\", "", "Temp=x", "TMP=x"} {
		if _, err := wineEnv([]string{entry}); err == nil {
			t.Errorf("%q: no error", entry)
		}
	}
}
