package shell

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeInfo struct{ dir bool }

func (fakeInfo) Name() string       { return "" }
func (fakeInfo) Size() int64        { return 0 }
func (fakeInfo) Mode() fs.FileMode  { return 0 }
func (fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool      { return f.dir }
func (fakeInfo) Sys() any           { return nil }

// homeWorld is a Windows where the environment is vars (looked up as Windows
// does, ignoring case) and the folders are dirs; files and denied name what
// stat finds that is no folder, and what it may not look at.
func homeWorld(t *testing.T, vars map[string]string, dirs, files, denied []string) {
	t.Helper()
	oldWin, oldGet, oldStat := windows, getenv, statHome
	windows = true
	getenv = func(k string) string {
		for n, v := range vars {
			if strings.EqualFold(n, k) {
				return v
			}
		}
		return ""
	}
	statHome = func(p string) (os.FileInfo, error) {
		has := func(l []string) bool {
			for _, d := range l {
				if strings.EqualFold(d, p) {
					return true
				}
			}
			return false
		}
		switch {
		case has(dirs):
			return fakeInfo{true}, nil
		case has(files):
			return fakeInfo{}, nil
		case has(denied):
			return nil, fs.ErrPermission
		}
		return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
	}
	fakeEnviron(t, vars)
	t.Cleanup(func() { windows, getenv, statHome = oldWin, oldGet, oldStat })
}

// What Git Bash makes of HOME when the Windows environment has none was read
// off bin\bash.exe and usr\bin\bash.exe started with exactly this environment
// (D124). Where the two differ, or the answer is the account's, it is unknown.
func TestBashHomeWhereHomeIsUnset(t *testing.T) {
	const up = `C:\Users\u`
	const hd, hp = "C:", `\Users\h`
	for _, tt := range []struct {
		name  string
		vars  map[string]string
		dirs  []string
		files []string
		deny  []string
		want  string // "" is not known
	}{
		{"only USERPROFILE", map[string]string{"USERPROFILE": up}, nil, nil, nil, up},
		{"nothing at all: the account's folder", map[string]string{}, nil, nil, nil, ""},
		{"HOMEDRIVE+HOMEPATH, a folder", map[string]string{"USERPROFILE": up, "HOMEDRIVE": hd, "HOMEPATH": hp}, []string{`C:\Users\h`}, nil, nil, `C:\Users\h`},
		{"HOMEDRIVE+HOMEPATH in the profile's place", map[string]string{"USERPROFILE": up, "HOMEDRIVE": hd, "HOMEPATH": `\Users\u`}, []string{up}, nil, nil, up},
		{"HOMEDRIVE+HOMEPATH, no folder: the launcher takes USERPROFILE, the runtime the pair", map[string]string{"USERPROFILE": up, "HOMEDRIVE": hd, "HOMEPATH": hp}, nil, nil, nil, ""},
		{"HOMEDRIVE+HOMEPATH, no folder, no USERPROFILE: both take the pair", map[string]string{"HOMEDRIVE": hd, "HOMEPATH": hp}, nil, nil, nil, `C:\Users\h`},
		{"HOMEDRIVE+HOMEPATH, a file: the launcher takes USERPROFILE", map[string]string{"USERPROFILE": up, "HOMEDRIVE": hd, "HOMEPATH": hp}, nil, []string{`C:\Users\h`}, nil, ""},
		{"HOMEDRIVE+HOMEPATH, a folder stat is denied", map[string]string{"USERPROFILE": up, "HOMEDRIVE": hd, "HOMEPATH": hp}, nil, nil, []string{`C:\Users\h`}, ""},
		{"HOMEPATH alone: the drive is the process's", map[string]string{"USERPROFILE": up, "HOMEPATH": hp}, []string{`C:\Users\h`}, nil, nil, ""},
		{"HOMEDRIVE alone", map[string]string{"USERPROFILE": up, "HOMEDRIVE": hd}, nil, nil, nil, up},
		{"HOMEPATH with a slash", map[string]string{"USERPROFILE": up, "HOMEDRIVE": hd, "HOMEPATH": `\Users/h`}, []string{`C:\Users\h`}, nil, nil, ""},
		{"HOMEPATH not absolute", map[string]string{"USERPROFILE": up, "HOMEDRIVE": hd, "HOMEPATH": `Users\h`}, nil, nil, nil, ""},
		{"HOMEDRIVE a share", map[string]string{"USERPROFILE": up, "HOMEDRIVE": `\\srv\share`, "HOMEPATH": hp}, nil, nil, nil, ""},
		{"HOMESHARE, a folder pair", map[string]string{"USERPROFILE": up, "HOMESHARE": `\\srv\share\u`, "HOMEDRIVE": hd, "HOMEPATH": hp}, []string{`C:\Users\h`}, nil, nil, `C:\Users\h`},
		{"HOMESHARE and the profile: the account may have a home on the share", map[string]string{"HOMESHARE": `\\srv\share\u`, "USERPROFILE": up}, nil, nil, nil, ""},
		{"a trailing backslash is no part of the folder", map[string]string{"USERPROFILE": up, "HOMEDRIVE": hd, "HOMEPATH": `\Users\h\`}, []string{`C:\Users\h`}, nil, nil, `C:\Users\h`},
		{"the root", map[string]string{"HOMEDRIVE": hd, "HOMEPATH": `\`}, []string{`C:\`}, nil, nil, `C:\`},
		{"HOMEDRIVE in another case: the launcher sees it, the runtime does not", map[string]string{"USERPROFILE": up, "HomeDrive": hd, "HomePath": hp}, []string{`C:\Users\h`}, nil, nil, ""},
		{"UserProfile in another case: the launcher sees it, the runtime does not", map[string]string{"UserProfile": up}, nil, nil, nil, ""},
		{"Home in another case", map[string]string{"Home": `C:\h`, "USERPROFILE": up}, nil, nil, nil, ""},
		{"HOME there and empty", map[string]string{"HOME": "", "USERPROFILE": up}, nil, nil, nil, ""},
		{"HOME there", map[string]string{"HOME": `C:\h`, "USERPROFILE": up, "HOMEDRIVE": hd, "HOMEPATH": hp}, []string{`C:\Users\h`}, nil, nil, `C:\h`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			homeWorld(t, tt.vars, tt.dirs, tt.files, tt.deny)
			for _, cmd := range []string{"echo x > ~/f", "echo x > $HOME/f", `echo x > "$HOME/f"`, "cd; echo x > f"} {
				r := Read(cmd, `C:\work`)
				known := r.Unknown == 0 && len(r.Targets) == 1
				if known != (tt.want != "") {
					t.Errorf("%s: targets %v unknown %d, want known=%v", cmd, r.Targets, r.Unknown, tt.want != "")
				}
				if known && tt.want != "" && !strings.HasPrefix(strings.ToLower(r.Targets[0].Path), strings.ToLower(strings.TrimRight(tt.want, `\`))) {
					t.Errorf("%s: target %q, want it under %q", cmd, r.Targets[0].Path, tt.want)
				}
			}
			res := &results{}
			if got := (&parser{res: res}).homeEnv(); got != tt.want {
				t.Errorf("homeEnv = %q, want %q", got, tt.want)
			}
		})
	}
}

// ~ and $HOME agree where HOME is unset, and a command or a PowerShell command
// around it that sets a variable the home is made of makes both unknown.
func TestBashHomeSetByTheCommand(t *testing.T) {
	homeWorld(t, map[string]string{"USERPROFILE": `C:\Users\u`}, nil, nil, nil)
	for cmd, unknown := range map[string]int{
		"echo x > ~/f":                     0,
		"echo x > $HOME/f":                 0,
		"HOMEPATH=/q; echo x > ~/f":        1,
		"HOMEDRIVE=Z:; echo x > $HOME/f":   1,
		"HOMESHARE=/q; echo x > ~/f":       1,
		"USERPROFILE=/q; echo x > $HOME/f": 1,
		"HOME=/q; echo x > ~/f":            1,
	} {
		if r := Read(cmd, `C:\work`); r.Unknown != unknown {
			t.Errorf("%s: unknown %d, want %d (%v)", cmd, r.Unknown, unknown, r.Targets)
		}
	}
	for _, v := range []string{"HOMEDRIVE", "HOMEPATH", "HOMESHARE", "USERPROFILE"} {
		if r := ReadPowerShell(`$env:`+v+` = 'q'; bash -c 'echo x > ~/f'`, `C:\work`); r.Unknown != 1 {
			t.Errorf("$env:%s set in PowerShell: unknown %d (%v)", v, r.Unknown, r.Targets)
		}
	}
}

// The folder is looked at once a command, whatever the number of ~ and $HOME.
func TestBashHomeLooksOnce(t *testing.T) {
	homeWorld(t, map[string]string{"USERPROFILE": `C:\Users\u`, "HOMEDRIVE": "C:", "HOMEPATH": `\Users\h`}, []string{`C:\Users\h`}, nil, nil)
	n := 0
	stat := statHome
	statHome = func(p string) (os.FileInfo, error) { n++; return stat(p) }
	Read(strings.Repeat("echo x > ~/f; echo y > $HOME/g; ", 8), `C:\work`)
	if n != 1 {
		t.Errorf("stat called %d times, want 1", n)
	}
}

// Off Windows HOME is what it was, and nothing is looked at.
func TestBashHomeOffWindows(t *testing.T) {
	old, oldStat := windows, statHome
	windows = false
	statHome = func(string) (os.FileInfo, error) { t.Error("stat called"); return nil, fs.ErrNotExist }
	t.Cleanup(func() { windows, statHome = old, oldStat })
	env(t, map[string]string{"USERPROFILE": "/u", "HOMEDRIVE": "C:", "HOMEPATH": "/h"})
	for _, cmd := range []string{"echo x > ~/f", "echo x > $HOME/f"} {
		if r := Read(cmd, "/w"); r.Unknown != 1 || len(r.Targets) != 0 {
			t.Errorf("%s: %+v", cmd, r)
		}
	}
	env(t, map[string]string{"HOME": "/h", "USERPROFILE": "/u"})
	for _, cmd := range []string{"echo x > ~/f", "echo x > $HOME/f"} {
		if r := Read(cmd, "/w"); r.Unknown != 0 || len(r.Targets) != 1 || filepath.ToSlash(r.Targets[0].Path) != "/h/f" {
			t.Errorf("%s: %+v", cmd, r)
		}
	}
}
