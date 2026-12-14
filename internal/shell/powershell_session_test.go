package shell

import (
	"path/filepath"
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
	env(t, map[string]string{"TEMP": other, "STELE_T": other})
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
		// A variable the command never assigns may have been set by an earlier call.
		{"a variable no command assigns", `Set-Content $out x`, nil, true},
		{"a variable in a string", `Set-Content "$out\a.go" x`, nil, true},
		{"an $env: value this command sets", `$env:X = 'e'; Set-Content $env:X x`, nil, false},
		// A nested bash reads no environment variable of the hook's.
		{"bash -c, an environment variable", `bash -c 'echo x > $STELE_T/a.go'`, nil, true},
		{"bash -c, quoted", `bash -c 'echo x > "$STELE_T/a.go"'`, nil, true},
		{"wsl bash -c", `wsl bash -c 'echo x > $STELE_T/a.go'`, nil, true},
		{"bash -c, no variable", `bash -c 'echo x > a.go'`, []string{filepath.Join(cwd, "a.go")}, false},
		// A value an earlier call set asks only when it is a path written.
		{"if on $env:", `if ($env:CI) { Write-Host ci }`, nil, false},
		{"$IsWindows", `if ($IsWindows) {'w'}`, nil, false},
		{"a variable assigned from one", `$x = $o; Write-Host hi`, nil, false},
		{"git commit -m", `git commit -m $msg`, nil, false},
		{"Get-ChildItem", `Get-ChildItem $dir`, nil, false},
		{"cd to one, no write", `cd $dir`, nil, false},
		{"Set-Location, then git", `Set-Location $root; git status`, nil, false},
		{"cd to one, then a relative write", `cd $dir; Set-Content a.go x`, nil, true},
		{"cd to one, then a .NET write", `cd $dir; ` + w, nil, true},
		{"a variable assigned from one, written", `$x = $o; Set-Content $x y`, nil, true},
		{"a splat", `Set-Content @p -Value x`, nil, true},
		{"a member", `Set-Content $o.FullName x`, nil, true},
		{"an index", `Set-Content $o[0] x`, nil, true},
		{"a cast", `Set-Content ([string]$o) x`, nil, true},
		{"a cast, -Path", `Set-Content -Path ([string]$o) -Value x`, nil, true},
		{"a subexpression in a string", `Set-Content "$($o)\a.go" x`, nil, true},
		{"+=", `$o += '\sub'; Set-Content $o y`, nil, true},
		{"a function body, called", `function f { Set-Content $o x }; f`, nil, true},
		// A parameter is no earlier call's variable, but the path it gives is
		// not the one written: it asks for its own cause (D105).
		{"a function with a parameter", `function f($p) { Set-Content $p x }; f a`, nil, true},
		{"a parameter, inside the body", `function f { param($p); Set-Content $p x }; f a`, nil, true},
		{"a parameter, not written", `function f($p) { Write-Host $p }; f a`, nil, false},
		{"a parameter is not the outer variable", `function f($o) { Write-Host $o }; Set-Content $o x`, nil, true},
		{"a param() is not the outer variable", `function f { param($o); Write-Host $o }; Set-Content $o x`, nil, true},
		{"a parameter, after its body", `function f($p) { Write-Host $p }; Set-Content $p x`, nil, true},
		{"cmd /c with an interpolated variable", `cmd /c "echo x > $o"`, nil, true},
		{"Set-Item variable:", `Set-Item variable:f 'a'; Set-Content $f x`, nil, false},
		{"New-Item variable:", `New-Item variable:f -Value 'a'; Set-Content $f x`, nil, false},
		{"a script block, called", `& { Set-Content $o x }`, nil, true},
		{"cmd /c %VAR%", `cmd /c "echo x > %VAR%\a.go"`, nil, true},
		{"New-Item with a name", `New-Item -Path $o -Name n -Force`, nil, true},
		// A gap: an empty loop leaves the old value of its variable.
		{"foreach over nothing, then written", `foreach ($o in @()) {}; Set-Content $o x`, nil, false},
		// What asks only for its own cause: none of these does.
		{"a variable made of the location", `$d = Join-Path $PWD build; New-Item -ItemType Directory $d`, nil, false},
		{"a variable set from a command", `$d = (Get-Item .).FullName; Set-Content $d x`, nil, false},
		{"foreach over a glob", `foreach ($f in Get-ChildItem *.txt) { Set-Content $f x }`, nil, false},
		{"Tee-Object after a program", `npm test | Tee-Object -FilePath log.txt`, []string{filepath.Join(cwd, "log.txt")}, false},
		{"Out-File after a program", `go test 2>&1 | Out-File log.txt`, []string{filepath.Join(cwd, "log.txt")}, false},
		{"a program, then a cmdlet", `npm install; Set-Content x.txt y`, []string{filepath.Join(cwd, "x.txt")}, false},
		{"a variable set to a literal", `$f = 'out.txt'; Set-Content $f x`, []string{filepath.Join(cwd, "out.txt")}, false},
		{"$HOME", `Set-Content $HOME\a.go x`, nil, false},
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

// The same commands, run as Codex runs them in a new process: what the
// session adds asks nothing there, and every path is read as it was.
func TestPowerShellNewProcessSame(t *testing.T) {
	cwd := t.TempDir()
	other := t.TempDir()
	env(t, map[string]string{"STELE_T": other})
	for _, cmd := range []string{
		`bash -c 'echo x > $STELE_T/a.go'`, `Set-Content $out x`, `Set-Content src:a.go x`, `[IO.File]::WriteAllText('a.go','x')`,
		`npm install; Set-Content x.txt y`,
	} {
		if r := ReadPowerShell(cmd, cwd); r.Over || r.NetFolder {
			t.Errorf("%s: %+v", cmd, r)
		}
	}
	r := ReadPowerShell(`bash -c 'echo x > $STELE_T/a.go'`, cwd)
	if len(r.Targets) != 1 || r.Targets[0].Path != filepath.Join(other, "a.go") {
		t.Errorf("a nested bash in a new process: %+v", r)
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

// A drive letter is read as written, as for a new process: a drive an earlier
// call remapped (Remove-PSDrive, subst, net use) is a documented gap (D104).
func TestPowerShellSessionDriveLetter(t *testing.T) {
	cwd := t.TempDir()
	if r := ReadPowerShellIn(`Set-Content C:\a.go x`, cwd, false); r.Over {
		t.Errorf("a drive letter asks: %+v", r)
	}
	if r := ReadPowerShellIn(`Set-Content Q:\a.go x`, cwd, false); r.Over {
		t.Errorf("a drive letter asks: %+v", r)
	}
}
