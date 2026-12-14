package shell

import (
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// exp is what a read is expected to give.
type exp struct {
	want []string
	over bool
}

// runBoth reads cmd as Codex's new process does and as Claude Code's session
// does (D104), and compares each with what it is expected to give.
func runBoth(t *testing.T, cmd, cwd string, codex, sess exp) {
	t.Helper()
	for _, m := range []struct {
		name string
		r    Result
		e    exp
	}{
		{"codex", ReadPowerShell(cmd, cwd), codex},
		{"session", ReadPowerShellIn(cmd, cwd, false), sess},
	} {
		var got []string
		for _, tg := range m.r.Targets {
			got = append(got, tg.Path)
		}
		if !slices.Equal(got, m.e.want) || m.r.Over != m.e.over {
			t.Errorf("%s: %s\n targets = %v over = %v, want %v over = %v (unknown %d)", m.name, cmd, got, m.r.Over, m.e.want, m.e.over, m.r.Unknown)
		}
	}
}

func under(dir string, names ...string) []string {
	var out []string
	for _, n := range names {
		out = append(out, filepath.Join(dir, n))
	}
	return out
}

// A nested shell in a function body runs when the body is called, in the
// folder it is called from: PowerShell 5.1 writes sub\a.go for
// `function f { cmd /c "echo x > a.go" }; cd sub; f`. Its relative targets are
// placed as the body's own are, where it is written, and flagged: moving the
// folder after it asks (D106, #239).
func TestPowerShellNestedInBody(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	other := t.TempDir()
	here := func(names ...string) exp { return exp{under(cwd, names...), false} }
	ask := func(names ...string) exp { return exp{under(cwd, names...), true} }
	for _, c := range []struct {
		name, cmd string
		codex     exp
		sess      *exp // when it is not the same
	}{
		{"cmd, then a cd", `function f { cmd /c "echo x > a.go" }; cd sub; f`, ask("a.go"), nil},
		{"cmd, no cd", `function f { cmd /c "echo x > a.go" }; f`, here("a.go"), nil},
		{"cmd, a cd before the function", `cd sub; function f { cmd /c "echo x > a.go" }; f`, exp{under(filepath.Join(cwd, "sub"), "a.go"), false}, nil},
		{"cmd, a cd back", `function f { cmd /c "echo x > a.go" }; cd sub; cd ..; f`, ask("a.go"), nil},
		{"cmd, Pop-Location", `function f { cmd /c "echo x > a.go" }; Push-Location sub; Pop-Location; f`, ask("a.go"), nil},
		{"cmd, an absolute path", `function f { cmd /c "echo x > ` + filepath.ToSlash(filepath.Join(other, "b.go")) + `" }; cd sub; f`, exp{under(other, "b.go"), true}, nil}, // any write asks: stele does not tell the folder it is in from the one it names
		{"powershell -c", `function f { powershell -c "Set-Content a.go x" }; cd sub; f`, ask("a.go"), nil},
		{"pwsh -Command", `function f { pwsh -Command "Set-Content a.go x" }; cd sub; f`, ask("a.go"), nil},
		{"bash -c", `function f { bash -c 'echo x > a.go' }; cd sub; f`, ask("a.go"), nil},
		{"wsl bash -c", `function f { wsl bash -c 'echo x > a.go' }; cd sub; f`, ask("a.go"), nil},
		{"a nested .NET write", `function f { powershell -c "[IO.File]::WriteAllText('a.go','x')" }; cd sub; f`, ask("a.go"), nil},
		{"a nested .NET write, no cd", `function f { powershell -c "[IO.File]::WriteAllText('a.go','x')" }; f`, here("a.go"), nil},
		{"iex of a literal", `function f { iex "Set-Content a.go x" }; cd sub; f`, ask("a.go"), nil},
		{"a script block in a variable", `$sb = { cmd /c "echo x > a.go" }; cd sub; & $sb`, ask("a.go"), nil},
		{"a script block, no cd", `$sb = { cmd /c "echo x > a.go" }; & $sb`, here("a.go"), nil},
		{"a script block, a nested powershell", `$sb = { powershell -c "Set-Content a.go x" }; cd sub; & $sb`, ask("a.go"), nil},
		{"a filter", `filter f { cmd /c "echo x > a.go" }; cd sub; 1 | f`, ask("a.go"), nil},
		// A path that is the folder it is written in, $PWD, is placed as written.
		{"bash -c, $PWD", `function f { bash -c 'echo x > "$PWD/a.go"' }; cd sub; f`, ask("a.go"), nil},
		{"powershell -c, $PWD", `function f { powershell -c 'Set-Content $PWD\a.go x' }; cd sub; f`, ask("a.go"), nil},
		// A nested script that moves and writes nothing is no write to ask about.
		{"bash -c, a cd and no write", `function f { bash -c 'cd sub2 && make' }; cd sub; f`, exp{nil, false}, nil},
		{"cmd, a read", `function f { cmd /c "type a.go" }; cd sub; f`, exp{nil, false}, nil},
		// The body's own target is flagged the same.
		{"the body's own target", `function f { Set-Content a.go x }; cd sub; f`, ask("a.go"), nil},
		// A body that moves the folder: the nested script is placed in neither.
		{"a body that moves the folder", `function f { cd sub; cmd /c "echo x > a.go" }; f`, exp{nil, true}, nil},
		{"a body that moves the folder, bash", `function f { cd sub; bash -c 'echo x > a.go' }; f`, exp{nil, true}, nil},
		// A script that writes no relative path does not ask.
		{"a nested script, no path", `function f { cmd /c "echo x" }; cd sub; f`, exp{nil, false}, nil},
		// Not in a body: read where it runs, in the folder as it is.
		{"cmd, not in a body", `cd sub; cmd /c "echo x > a.go"`, exp{under(filepath.Join(cwd, "sub"), "a.go"), false}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := c.codex
			if c.sess != nil {
				s = *c.sess
			}
			runBoth(t, c.cmd, cwd, c.codex, s)
		})
	}
}

// [void] and any [type] in front of a .NET call do not hide it (D106, #239).
func TestPowerShellCastedDotNet(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	abs := filepath.Join(cwd, "sub", "b.go")
	for _, c := range []struct {
		name, cmd string
		codex     exp
		sess      exp // a relative .NET path is not placed in a session
	}{
		{"plain", `[IO.File]::Create('a.go')`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"[void]", `[void][IO.File]::Create('a.go')`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"[void], a space", `[void] [IO.File]::Create('a.go')`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"[void], a group", `[void]([IO.File]::Create('a.go'))`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"[void], WriteAllText", `[void][System.IO.File]::WriteAllText('a.go','x')`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"chained casts", `[void][object][IO.File]::Create('a.go')`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"a cast of another type", `[IDisposable][IO.File]::Create('a.go')`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"[void], an absolute path", `[void][IO.File]::Create('` + abs + `')`, exp{[]string{abs}, false}, exp{[]string{abs}, false}},
		{"[void], Move", `[void][IO.File]::Move('a.go','b.go')`, exp{under(cwd, "a.go", "b.go"), false}, exp{nil, true}},
		{"[void], StreamWriter::new", `[void][IO.StreamWriter]::new('a.go')`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"[void], New-Object", `[void]New-Object IO.StreamWriter 'a.go'`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"[void], New-Object, a space", `[void] New-Object IO.StreamWriter 'a.go'`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"[void], New-Object FileStream", `[void](New-Object IO.FileStream('a.go', 'Create'))`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"$null =", `$null = [IO.File]::Create('a.go')`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"| Out-Null", `[IO.File]::Create('a.go') | Out-Null`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"[void], a cd", `cd sub; [void][IO.File]::Create('a.go')`, exp{under(cwd, "a.go"), false}, exp{nil, true}},
		{"[void], SetCurrentDirectory", `[void][IO.Directory]::SetCurrentDirectory('` + filepath.Join(cwd, "sub") + `'); [IO.File]::Create('a.go')`, exp{under(filepath.Join(cwd, "sub"), "a.go"), false}, exp{under(filepath.Join(cwd, "sub"), "a.go"), false}},
		// What is no .NET call is not one.
		{"[void] and a cmdlet", `[void](Get-Item a.go)`, exp{nil, false}, exp{nil, false}},
		{"[void], Set-Content", `[void]Set-Content a.go x`, exp{under(cwd, "a.go"), false}, exp{under(cwd, "a.go"), false}},
	} {
		t.Run(c.name, func(t *testing.T) { runBoth(t, c.cmd, cwd, c.codex, c.sess) })
	}
}

// A change of folder to a folder that is not there fails and the folder stays:
// a relative path after it is placed in neither, and the hook asks (D106,
// #239). One the command could have made, and any code stele cannot read, keep
// the change as it was.
func TestPowerShellMissingFolder(t *testing.T) {
	realFolders(t)
	env(t, map[string]string{})
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "file.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"existing", "internal", "sub", "A", "rmme", "rmme/sub"} {
		if err := os.MkdirAll(filepath.Join(cwd, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	existing := filepath.Join(cwd, "existing")
	gone := filepath.Join(cwd, "nonexist")
	none := exp{nil, true}
	for _, c := range []struct {
		name, cmd string
		codex     exp
		sess      *exp // when it is not the same
	}{
		// The issue's example, under a rule on internal/**.
		{"cd, a missing folder", `cd nonexist; Set-Content internal\x.go y`, none, nil},
		{"Set-Location", `Set-Location nonexist; Set-Content a.go y`, none, nil},
		{"Push-Location", `Push-Location nonexist; Set-Content a.go y`, none, nil},
		{"pushd", `pushd nonexist; Set-Content a.go y`, none, nil},
		{"-Path", `Set-Location -Path nonexist; Set-Content a.go y`, none, nil},
		{"-LiteralPath", `Set-Location -LiteralPath nonexist; Set-Content a.go y`, none, nil},
		{"cd, a missing folder, a redirection", `cd nonexist; 'x' > a.go`, none, nil},
		{"cd, an absolute missing folder", `cd '` + gone + `'; Set-Content a.go y`, none, nil},
		{"cd, a missing folder in a missing folder", `cd nonexist\deeper; Set-Content a.go y`, none, nil},
		{"cd, a file", `cd file.txt; Set-Content a.go y`, none, nil},
		{"cd, no write", `cd nonexist`, exp{nil, false}, nil},
		{"cd, then an absolute path", `cd nonexist; Set-Content '` + filepath.Join(existing, "a.go") + `' y`, exp{under(existing, "a.go"), false}, nil},
		{"cd, then a cmdlet that is no write", `cd nonexist; Get-ChildItem; git status`, exp{nil, false}, nil},
		{"cd, then a nested powershell", `cd nonexist; powershell -c "Set-Content a.go y"`, none, nil},
		{"cd, then a nested bash", `cd nonexist; bash -c 'echo x > a.go'`, none, nil},
		{"cd, then cmd", `cd nonexist; cmd /c "echo x > a.go"`, none, nil},
		{"cd, then iex", `cd nonexist; iex "Set-Content a.go y"`, none, nil},
		// The folder stays, but is not read as it: after a failed change a relative
		// .NET path is the process's, and the location's cmdlets are not placed.
		{"a missing folder, then .NET", `cd nonexist; [IO.File]::WriteAllText('a.go','x')`, exp{under(cwd, "a.go"), false}, &exp{nil, true}},
		// A folder the command makes, by a call stele reads.
		{"CreateDirectory", `[IO.Directory]::CreateDirectory('newd'); cd newd; Set-Content a x`, exp{[]string{filepath.Join(cwd, "newd"), filepath.Join(cwd, "newd", "a")}, false}, &exp{nil, true}}, // the folder it makes is not placed: asks, as for any missing one (#246)
		{"CreateDirectory, System.", `[System.IO.Directory]::CreateDirectory('newd'); Set-Location newd; Set-Content a x`, exp{[]string{filepath.Join(cwd, "newd"), filepath.Join(cwd, "newd", "a")}, false}, &exp{nil, true}}, // the folder it makes is not placed: asks, as for any missing one (#246)
		{"Expand-Archive", `Expand-Archive -Path a.zip -DestinationPath out; cd out; Set-Content a x`, exp{[]string{filepath.Join(cwd, "out"), filepath.Join(cwd, "out", "a")}, false}, nil},
		{"Expand-Archive, positional", `Expand-Archive a.zip out; cd out; Set-Content a x`, exp{[]string{filepath.Join(cwd, "out"), filepath.Join(cwd, "out", "a")}, false}, nil},
		// Scaffolding stele does not read asks: the folder is not there when it looks.
		{"cargo new", `cargo new r; cd r; Set-Content a.go x`, none, nil},
		{"tar", `tar -xf a.tar; cd d; Set-Content a.go x`, none, nil},
		{"Expand-Archive, no destination", `Expand-Archive z.zip; cd z; Set-Content a x`, exp{[]string{filepath.Join(cwd, "z"), filepath.Join(cwd, "z", "a")}, false}, nil},
		{"Expand-Archive, -Path only", `Expand-Archive -Path d\z.zip; cd z; Set-Content a x`, exp{[]string{filepath.Join(cwd, "z"), filepath.Join(cwd, "z", "a")}, false}, nil},
		// A folder the command removed is not there when it changes into it.
		{"Remove-Item, then cd", `Remove-Item rmme -Recurse; cd rmme; Set-Content a.go x`, exp{[]string{filepath.Join(cwd, "rmme")}, true}, nil},
		{"Remove-Item above, then cd", `Remove-Item rmme -Recurse; cd rmme\sub; Set-Content a.go x`, exp{[]string{filepath.Join(cwd, "rmme")}, true}, nil},
		{"Remove-Item, made again", `Remove-Item rmme -Recurse; mkdir rmme; cd rmme; Set-Content a x`, exp{[]string{filepath.Join(cwd, "rmme"), filepath.Join(cwd, "rmme", "a")}, false}, nil},
		{"Remove-Item below, then cd", `Remove-Item rmme\sub -Recurse; cd rmme; Set-Content a x`, exp{[]string{filepath.Join(cwd, "rmme", "sub"), filepath.Join(cwd, "rmme", "a")}, false}, nil},
		{"made, then removed, then cd", `mkdir rmme; Remove-Item rmme; cd rmme; Set-Content a x`, exp{[]string{filepath.Join(cwd, "rmme")}, true}, nil},
		// A later cd to a folder that is there names the folder again.
		{"a missing folder, then an absolute cd", `cd nonexist; cd '` + existing + `'; Set-Content a.go y`, exp{under(existing, "a.go"), false}, nil},
		{"a missing folder, then a relative cd", `cd nonexist; cd existing; Set-Content a.go y`, none, nil},
		{"a missing folder, then Pop-Location", `Push-Location existing; Push-Location nonexist; Pop-Location; Set-Content a.go y`, none, nil}, // the look may be wrong: it pops to one of two folders
		{"a missing folder, then Pop-Location twice", `Push-Location existing; Push-Location nonexist; Pop-Location; Pop-Location; Set-Content a.go y`, none, nil},
		{"a pushd that was made by the command", `pushd 'A'; cargo new r; pushd r; popd; Set-Content x.go 1`, none, nil},
		{"a pushd that is there", `pushd existing; pushd ..; popd; Set-Content x.go 1`, exp{under(existing, "x.go"), false}, nil},
		{"Push-Location, a missing folder, then Pop-Location of nothing", `Push-Location nonexist; Pop-Location; Set-Content a.go y`, none, nil},
		// .NET: SetCurrentDirectory and CurrentDirectory = throw and the folder stays.
		{"SetCurrentDirectory", `[IO.Directory]::SetCurrentDirectory('nonexist'); [IO.File]::WriteAllText('a.go','x')`, none, nil},
		{"SetCurrentDirectory, an absolute path", `[IO.Directory]::SetCurrentDirectory('` + gone + `'); [IO.File]::WriteAllText('a.go','x')`, none, nil},
		{"SetCurrentDirectory, System.", `[System.IO.Directory]::SetCurrentDirectory('nonexist'); [IO.File]::WriteAllText('a.go','x')`, none, nil},
		{"CurrentDirectory =", `[Environment]::CurrentDirectory = 'nonexist'; [IO.File]::WriteAllText('a.go','x')`, none, nil},
		{"SetCurrentDirectory, then the location", `[IO.Directory]::SetCurrentDirectory('nonexist'); Set-Content a.go x`, exp{under(cwd, "a.go"), false}, nil},
		{"SetCurrentDirectory, then a cd", `[IO.Directory]::SetCurrentDirectory('nonexist'); cd existing; [IO.File]::WriteAllText('a.go','x')`, none, nil},
		{"SetCurrentDirectory, then a folder that is there", `[IO.Directory]::SetCurrentDirectory('nonexist'); [IO.Directory]::SetCurrentDirectory('` + existing + `'); [IO.File]::WriteAllText('a.go','x')`, exp{under(existing, "a.go"), false}, nil},
		{"SetCurrentDirectory, an absolute .NET path", `[IO.Directory]::SetCurrentDirectory('nonexist'); [IO.File]::WriteAllText('` + filepath.Join(existing, "a.go") + `','x')`, exp{under(existing, "a.go"), false}, nil},
		{"SetCurrentDirectory, no write", `[IO.Directory]::SetCurrentDirectory('nonexist')`, exp{nil, false}, nil},
		// No ask: the folder is there.
		{"a folder that is there", `cd existing; Set-Content a x`, exp{under(existing, "a"), false}, nil},
		{"Set-Location, a folder that is there", `Set-Location existing; Set-Content a x`, exp{under(existing, "a"), false}, nil},
		{"an absolute folder that is there", `cd '` + existing + `'; Set-Content a x`, exp{under(existing, "a"), false}, nil},
		{"a folder, then a rule's path", `cd internal; Set-Content x.go y`, exp{under(filepath.Join(cwd, "internal"), "x.go"), false}, nil},
		{"..", `cd existing; cd ..; Set-Content a x`, exp{under(cwd, "a"), false}, nil},
		{"a path with ..", `cd existing\..\sub; Set-Content a x`, exp{under(filepath.Join(cwd, "sub"), "a"), false}, nil},
		{"SetCurrentDirectory, a folder that is there", `[IO.Directory]::SetCurrentDirectory('existing'); [IO.File]::WriteAllText('a.go','x')`, exp{under(existing, "a.go"), false}, &exp{nil, true}},
		// No ask: the command may have made it.
		{"mkdir, then cd", `mkdir build; cd build; Set-Content a x`, exp{[]string{filepath.Join(cwd, "build"), filepath.Join(cwd, "build", "a")}, false}, nil},
		{"New-Item -ItemType Directory", `New-Item -ItemType Directory d; Set-Location d; Set-Content a x`, exp{[]string{filepath.Join(cwd, "d"), filepath.Join(cwd, "d", "a")}, false}, nil},
		{"md -Force", `md build -Force; cd build; Set-Content a x`, exp{[]string{filepath.Join(cwd, "build"), filepath.Join(cwd, "build", "a")}, false}, nil},
		{"a folder above", `mkdir a\b; cd a; Set-Content x y`, exp{[]string{filepath.Join(cwd, "a", "b"), filepath.Join(cwd, "a", "x")}, false}, nil},
		{"a file in it", `New-Item -Force out\f.txt; cd out; Set-Content x y`, exp{[]string{filepath.Join(cwd, "out", "f.txt"), filepath.Join(cwd, "out", "x")}, false}, nil},
		{"a copy into it", `Copy-Item existing build -Recurse; cd build; Set-Content a x`, exp{[]string{filepath.Join(cwd, "build"), filepath.Join(cwd, "build", "a")}, false}, nil},
		{"git clone", `git clone u.git repo; cd repo; Set-Content a x`, exp{[]string{filepath.Join(cwd, "repo", ".git"), filepath.Join(cwd, "repo", "a")}, false}, nil},
		{"mkdir, then SetCurrentDirectory", `mkdir build; [IO.Directory]::SetCurrentDirectory('build'); [IO.File]::WriteAllText('a','x')`, exp{[]string{filepath.Join(cwd, "build"), filepath.Join(cwd, "build", "a")}, false}, &exp{[]string{filepath.Join(cwd, "build")}, true}},
		{"mkdir in a nested cmd", `cmd /c "mkdir build"; cd build; Set-Content a x`, exp{[]string{filepath.Join(cwd, "build"), filepath.Join(cwd, "build", "a")}, false}, nil},
		{"mkdir in a function", `function f { mkdir build }; f; cd build; Set-Content a x`, exp{[]string{filepath.Join(cwd, "build"), filepath.Join(cwd, "build", "a")}, true}, nil}, // the body's path was placed before the move
		// No ask: a target stele could not place, or code it cannot read, may have made it.
		{"an unknown target before", `Set-Content (Get-Item x) y; cd nonexist; Set-Content a.go y`, exp{nil, true}, nil},
		{"a script before", `./setup.ps1; cd '` + gone + `'; Set-Content '` + filepath.Join(gone, "a.go") + `' y`, exp{under(gone, "a.go"), false}, nil},
		// Elsewhere than the folder: another drive's is not a folder.
		{"cd env:", `cd env:; Set-Content a x`, exp{nil, false}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := c.codex
			if c.sess != nil {
				s = *c.sess
			}
			runBoth(t, c.cmd, cwd, c.codex, s)
		})
	}
}

// The looks at the disk are bounded, and a network folder is not looked at.
func TestPowerShellMissingFolderBudget(t *testing.T) {
	realFolders(t)
	env(t, map[string]string{})
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Run("past the budget it asks", func(t *testing.T) {
		old := maxDirLooks
		maxDirLooks = 1
		t.Cleanup(func() { maxDirLooks = old })
		runBoth(t, `cd sub; cd .; cd .; Set-Content a x`, cwd, exp{under(filepath.Join(cwd, "sub"), "a"), false}, exp{under(filepath.Join(cwd, "sub"), "a"), false})
		runBoth(t, `cd sub; cd ..; cd sub; Set-Content a x`, cwd, exp{nil, true}, exp{nil, true})
	})
	t.Run("one folder is looked at once", func(t *testing.T) {
		old := folderExists
		n := 0
		folderExists = func(p string) bool { n++; return old(p) }
		t.Cleanup(func() { folderExists = old })
		ReadPowerShell(`cd sub; cd ..; cd sub; cd ..; cd sub; cd ..`, cwd)
		if n != 2 { // sub, and cwd
			t.Errorf("looked at the disk %d times, want 2", n)
		}
	})
	t.Run("a network folder is not looked at", func(t *testing.T) {
		if !windows {
			t.Skip("a UNC path is Windows'")
		}
		old := folderExists
		folderExists = func(p string) bool { t.Errorf("looked at %s", p); return false }
		t.Cleanup(func() { folderExists = old })
		unc := `\\server\share\x`
		runBoth(t, `cd '`+unc+`'; Set-Content a x`, cwd, exp{[]string{unc + `\a`}, false}, exp{[]string{unc + `\a`}, false})
		runBoth(t, `[IO.Directory]::SetCurrentDirectory('`+unc+`'); [IO.File]::WriteAllText('a','x')`, cwd, exp{[]string{unc + `\a`}, false}, exp{[]string{unc + `\a`}, false})
	})
}

// A look at the disk that stalls, on a network or a mapped drive, does not hold
// the hook: it is not known, so a relative write after it asks, and it is the
// last (D106).
func TestPowerShellMissingFolderStalls(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	release := make(chan struct{})
	old, oldLimit := folderExists, lookLimit
	var n atomic.Int32
	folderExists = func(string) bool { n.Add(1); <-release; return true }
	lookLimit = 20 * time.Millisecond
	t.Cleanup(func() { close(release); folderExists, lookLimit = old, oldLimit })
	runBoth(t, `cd a; Set-Content a.go y`, cwd, exp{nil, true}, exp{nil, true})
	n.Store(0)
	runBoth(t, `cd a; cd b; cd c; Set-Content a.go y`, cwd, exp{nil, true}, exp{nil, true})
	if n.Load() != 2 { // one look a read, the first and only
		t.Errorf("looked %d times for two reads, want 2", n.Load())
	}
}

// On Windows the looks are kept without regard to case.
func TestPowerShellMissingFolderCase(t *testing.T) {
	if !windows {
		t.Skip("file names are case-sensitive here")
	}
	env(t, map[string]string{})
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, "existing"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := folderExists
	n := 0
	folderExists = func(p string) bool { n++; return old(p) }
	t.Cleanup(func() { folderExists = old })
	ReadPowerShell(`cd existing; cd ..; cd EXISTING; cd ..`, cwd)
	if n != 2 {
		t.Errorf("looked %d times, want 2", n)
	}
}

// A look that gives up, by a stall, the total time or the budget, is not a
// look that found the folder: a cd after a copy that gave up the same way asks
// (D106).
func TestPowerShellMissingFolderGaveUp(t *testing.T) {
	realFolders(t)
	env(t, map[string]string{})
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, "A"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Run("a stall, after a copy", func(t *testing.T) {
		old := lookLimit
		lookLimit = 0
		t.Cleanup(func() { lookLimit = old })
		cmd := `Copy-Item x.txt sub; cd nonexist; Set-Content a.go x`
		for _, r := range []Result{ReadPowerShell(cmd, cwd), ReadPowerShellIn(cmd, cwd, false)} {
			if !r.Over {
				t.Errorf("want an ask, got %v", r.Targets)
			}
			for _, tg := range r.Targets {
				if filepath.Base(filepath.Dir(tg.Path)) == "nonexist" {
					t.Errorf("a target under nonexist: %v", r.Targets)
				}
			}
		}
	})
	t.Run("the budget, after copies", func(t *testing.T) {
		old := maxDirLooks
		maxDirLooks = 1
		t.Cleanup(func() { maxDirLooks = old })
		cmd := `Copy-Item x.txt sub; Copy-Item y.txt A; cd nonexist; Set-Content a.go x`
		for _, r := range []Result{ReadPowerShell(cmd, cwd), ReadPowerShellIn(cmd, cwd, false)} {
			if !r.Over {
				t.Errorf("want an ask, got %v", r.Targets)
			}
			for _, tg := range r.Targets {
				if filepath.Base(filepath.Dir(tg.Path)) == "nonexist" {
					t.Errorf("a target under nonexist: %v", r.Targets)
				}
			}
		}
	})
	t.Run("the total time, by slow looks", func(t *testing.T) {
		old, oldLimit, oldTotal := folderExists, lookLimit, lookTotal
		folderExists = func(string) bool { time.Sleep(60 * time.Millisecond); return true }
		lookLimit, lookTotal = time.Second, 100*time.Millisecond
		t.Cleanup(func() { folderExists, lookLimit, lookTotal = old, oldLimit, oldTotal })
		var n atomic.Int32
		inner := folderExists
		folderExists = func(p string) bool { n.Add(1); return inner(p) }
		// Each look is under the limit; the third finds the time spent.
		runBoth(t, `cd A; cd ..; cd A; cd ..; cd A; cd ..; Set-Content a.go y`, cwd, exp{nil, true}, exp{nil, true})
		if got := n.Load(); got > 6 { // two reads, at most three looks each
			t.Errorf("looked %d times, want at most 6", got)
		}
	})
}
