package shell

import (
	"path/filepath"
	"runtime"
	"testing"
)

// Claude Code's PowerShell tool keeps one session between calls (D104): an
// earlier call may have moved the .NET folder, set any $env: variable or made
// a drive. ReadPowerShellIn with netKnown false assumes none of it: a path
// stele cannot place for that is not read in full (over), so the hook asks.
func TestPowerShellSession(t *testing.T) {
	cwd := t.TempDir()
	other := t.TempDir()
	sub := filepath.Join(cwd, "sub")
	env(t, map[string]string{"TEMP": other})
	w := `[IO.File]::WriteAllText('a.go','x')`
	for _, c := range []struct {
		name, cmd string
		want      []string // placed targets
		over      bool
	}{
		// A relative .NET path is not placed, in every form that places one.
		{"a relative .NET path", w, nil, true},
		{"a relative .NET path, after a cd", `cd sub; ` + w, nil, true},
		{"a function body", `function f { ` + w + ` }; f`, nil, true},
		{"iex", `iex "` + w + `"`, nil, true},
		{"StreamWriter::new", `$w = [IO.StreamWriter]::new('a.go')`, nil, true},
		{"New-Object FileStream", `$w = New-Object IO.FileStream('a.go', 'Create')`, nil, true},
		{"a Copy destination", `[IO.File]::Copy('s.go','a.go')`, nil, true},
		{"a Move destination", `[IO.File]::Move('s.go','a.go')`, nil, true},
		{"a $( ) path", `[IO.File]::WriteAllText($('a.go'),'x')`, nil, true},
		{"SetCurrentDirectory of a relative path", `[IO.Directory]::SetCurrentDirectory('sub'); ` + w, nil, true},
		// An absolute path is placed, and so is one after the folder is set.
		{"an absolute .NET path", `[IO.File]::WriteAllText('` + filepath.Join(other, "b.go") + `','x')`, []string{filepath.Join(other, "b.go")}, false},
		{"CurrentDirectory =, an absolute path", `[Environment]::CurrentDirectory = '` + other + `'; ` + w, []string{filepath.Join(other, "a.go")}, false},
		{"SetCurrentDirectory, an absolute path", `[IO.Directory]::SetCurrentDirectory('` + other + `'); ` + w, []string{filepath.Join(other, "a.go")}, false},
		// The location is the payload's cwd: known, as for Bash.
		{"a cmdlet", `Set-Content a.go x`, []string{filepath.Join(cwd, "a.go")}, false},
		{"a cmdlet, after a cd", `cd sub; Set-Content a.go x`, []string{filepath.Join(sub, "a.go")}, false},
		{"a redirection", `'x' > a.go`, []string{filepath.Join(cwd, "a.go")}, false},
		// A powershell the command starts is a new process, in the location.
		{"a nested pwsh", `pwsh -c "` + w + `"`, []string{filepath.Join(cwd, "a.go")}, false},
		{"a nested pwsh, after a cd", `cd sub; pwsh -c "` + w + `"`, []string{filepath.Join(sub, "a.go")}, false},
		// An environment variable an earlier call set is not known.
		{"an $env: path", `Set-Content $env:TEMP\a.go x`, nil, true},
		{"an $env: path in a string", `Set-Content "$env:TEMP\a.go" x`, nil, true},
		// A drive an earlier call made is not known: src:, and a letter
		// with no volume.
		{"a drive made by New-PSDrive", `Set-Content src:a.go x`, nil, true},
		{"a drive with a path", `Set-Content src:\a.go x`, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := ReadPowerShellIn(c.cmd, cwd, false)
			var got []string
			for _, tg := range r.Targets {
				got = append(got, tg.Path)
			}
			if len(got) != len(c.want) {
				t.Fatalf("targets = %v, want %v (unknown %d, over %v)", got, c.want, r.Unknown, r.Over)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("targets = %v, want %v", got, c.want)
				}
			}
			if r.Over != c.over {
				t.Errorf("over = %v, want %v (unknown %d)", r.Over, c.over, r.Unknown)
			}
		})
	}
}

// Codex's shell is a new process for each command: the same $env: path and
// drive are read as they were, and nothing asks.
func TestPowerShellNewProcessUnchanged(t *testing.T) {
	cwd := t.TempDir()
	other := t.TempDir()
	env(t, map[string]string{"TEMP": other})
	r := ReadPowerShell(`Set-Content $env:TEMP\a.go x`, cwd)
	if len(r.Targets) != 1 || r.Targets[0].Path != filepath.Join(other, "a.go") || r.Over {
		t.Errorf("an $env: path: %+v", r)
	}
	r = ReadPowerShell(`Set-Content src:a.go x`, cwd)
	if len(r.Targets) != 0 || r.Over {
		t.Errorf("a drive: %+v", r)
	}
	r = ReadPowerShell(`[IO.File]::WriteAllText('a.go','x')`, cwd)
	if len(r.Targets) != 1 || r.Over || r.NetFolder {
		t.Errorf("a relative .NET path: %+v", r)
	}
}

// A drive letter of this machine is real: PowerShell cannot make a drive of a
// name a volume has. One that is not there may be a folder an earlier call
// chose.
func TestPowerShellSessionDriveLetters(t *testing.T) {
	oldWin, oldExists := windows, driveExists
	t.Cleanup(func() { windows, driveExists = oldWin, oldExists })
	windows = true
	driveExists = func(c byte) bool { return c == 'C' || c == 'c' }
	cwd := t.TempDir()
	r := ReadPowerShellIn(`Set-Content Q:\a.go x`, cwd, false)
	if len(r.Targets) != 0 || !r.Over {
		t.Errorf("a letter with no volume: %+v", r)
	}
	r = ReadPowerShell(`Set-Content Q:\a.go x`, cwd)
	if r.Over {
		t.Errorf("a new process: %+v", r)
	}
	if runtime.GOOS != "windows" {
		return // C:\ is no absolute path here
	}
	r = ReadPowerShellIn(`Set-Content C:\a.go x`, cwd, false)
	if len(r.Targets) != 1 || r.Over {
		t.Errorf("a letter that is there: %+v", r)
	}
}
