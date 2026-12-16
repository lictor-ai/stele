package shell

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Git Bash compares variable names exactly, and MSYS2 upper-cases only the
// few names the Cygwin runtime owns: $tmp is not %TMP%, $ProgramFiles is not
// %ProgramFiles%, while $TMP, $PROGRAMFILES and $ProgramData are (D123). A name
// bash does not have is unknown, never the Windows variable of another case.
// PowerShell's $env:tmp is %TMP%.
func TestBashEnvCaseOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("reads Windows paths with the host's filepath")
	}
	oldWin, oldGet := windows, getenv
	windows = true
	t.Cleanup(func() { windows, getenv = oldWin, oldGet })
	vars := map[string]string{
		"TMP": `C:\Users\u\AppData\Local\Temp`, "Path": `C:\bin`,
		"ProgramFiles": `C:\Program Files`, "ProgramData": `C:\PD`,
		"SystemRoot": `C:\Windows`, "windir": `C:\Windows`,
		"myVar": `C:\mine`, "UserProfile": `C:\Users\u`,
	}
	fakeEnviron(t, vars)
	getenv = func(k string) string { // Windows' own lookup ignores case
		for n, v := range vars {
			if strings.EqualFold(n, k) {
				return v
			}
		}
		return ""
	}
	const cwd = `C:\Users\u\AppData\Local\Temp\x\y`
	const tmp = "C:/Users/u/AppData/Local/Temp"
	for _, tt := range []struct {
		name, cmd string
		ps        bool
		want      []string
		unknown   int
	}{
		{"$TMP is %TMP%", `echo x > $TMP/f`, false, []string{tmp + "/f"}, 0},
		{"$tmp is not %TMP%", `rm -r $tmp`, false, nil, 1},
		{"mv $tmp $out has no target", `mv "$tmp" "$out"`, false, nil, 2},
		{"$ProgramData as Windows spells it", `echo x > $ProgramData/f`, false, []string{"C:/PD/f"}, 0},
		{"$PROGRAMDATA is not set", `echo x > $PROGRAMDATA/f`, false, nil, 1},
		{"$ProgramFiles was renamed", `echo x > $ProgramFiles/f`, false, nil, 1},
		{"$PROGRAMFILES", `echo x > "$PROGRAMFILES/f"`, false, []string{"C:/Program Files/f"}, 0},
		{"$SYSTEMROOT", `echo x > $SYSTEMROOT/f`, false, []string{"C:/Windows/f"}, 0},
		{"$SystemRoot was renamed", `echo x > $SystemRoot/f`, false, nil, 1},
		{"$WINDIR", `echo x > $WINDIR/f`, false, []string{"C:/Windows/f"}, 0},
		{"$windir was renamed", `echo x > $windir/f`, false, nil, 1},
		{"a name of any other case", `echo x > $myVar/f`, false, []string{"C:/mine/f"}, 0},
		{"$MYVAR is not $myVar", `echo x > $MYVAR/f`, false, nil, 1},
		{"$userprofile", `echo x > $userprofile/f`, false, nil, 1},
		{"$USERPROFILE is not upper-cased", `echo x > $USERPROFILE/f`, false, nil, 1},
		{"~ is not UserProfile", `echo x > ~/f`, false, nil, 1},
		{"a variable the command sets", `tmp=C:/z; echo x > $tmp/f`, false, []string{"C:/z/f"}, 0},
		{"PowerShell $env:tmp ignores case", `"x" > $env:tmp\f`, true, []string{tmp + "/f"}, 0},
		{"PowerShell $env:programfiles", `"x" > $env:programfiles\f`, true, []string{"C:/Program Files/f"}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			read := Read
			if tt.ps {
				read = ReadPowerShell
			}
			r := read(tt.cmd, cwd)
			var got []string
			for _, x := range r.Targets {
				got = append(got, filepath.ToSlash(x.Path))
			}
			if strings.Join(got, "|") != strings.Join(tt.want, "|") || r.Unknown != tt.unknown {
				t.Errorf("%s: targets %v unknown %d, want %v unknown %d", tt.cmd, got, r.Unknown, tt.want, tt.unknown)
			}
		})
	}
}

// Off Windows a name is exact in bash and PowerShell alike, as it was.
func TestBashEnvCaseOffWindows(t *testing.T) {
	old := windows
	windows = false
	t.Cleanup(func() { windows = old })
	d := t.TempDir()
	env(t, map[string]string{"TMP": d})
	for cmd, n := range map[string]int{"echo x > $TMP/f": 0, "echo x > $tmp/f": 1} {
		if r := Read(cmd, d); len(r.Targets) != 1-n || r.Unknown != n {
			t.Errorf("%s: %+v", cmd, r)
		}
	}
}
