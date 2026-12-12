package shell

import (
	"path/filepath"
	"testing"
)

// A .NET call places a relative path in the process's folder, which
// Set-Location does not move; a cmdlet and a redirection place it in the
// location (#234). Each was checked against Windows PowerShell 5.1:
//
//	cd sub; [IO.File]::WriteAllText('a','x')   writes ./a
//	cd sub; 'x' > a; Set-Content b x          write sub\a and sub\b
//	[IO.Directory]::SetCurrentDirectory('..'); Set-Content a x   writes ./a, the location is where it was
//	powershell -c "[Environment]::CurrentDirectory"  prints the outer location, set or not
func TestPowerShellDotNetFolder(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	other := t.TempDir()
	in := func(dir string, names ...string) []string {
		var out []string
		for _, n := range names {
			out = append(out, filepath.Join(dir, n))
		}
		return out
	}
	sub := filepath.Join(cwd, "sub")
	cat := func(a ...[]string) []string {
		var out []string
		for _, x := range a {
			out = append(out, x...)
		}
		return out
	}
	w := `[IO.File]::WriteAllText('a.go','x')`
	for _, c := range []struct {
		name, cmd string
		want      []string
		over      bool
	}{
		// The wrong target of the issue: after a cd the .NET folder is the one
		// the command started in.
		{"cd, then .NET", `cd sub; ` + w, in(cwd, "a.go"), false},
		{"Set-Location, then .NET", `Set-Location sub; ` + w, in(cwd, "a.go"), false},
		{"Push-Location, then .NET", `Push-Location sub; ` + w, in(cwd, "a.go"), false},
		{"Push and Pop, then .NET", `Push-Location sub; Pop-Location; ` + w, in(cwd, "a.go"), false},
		{"no cd", w, in(cwd, "a.go"), false},
		{"a cd to a variable stele cannot read", `cd $d; ` + w, in(cwd, "a.go"), false},
		{"a cd to a folder stele cannot place", `cd ~; ` + w, in(cwd, "a.go"), false},
		// Cmdlets and redirections stay in the location.
		{"cd, then Set-Content", `cd sub; Set-Content a.go x`, in(sub, "a.go"), false},
		{"cd, then a redirection", `cd sub; 'x' > a.go`, in(sub, "a.go"), false},
		{"cd, then Out-File", `cd sub; 'x' | Out-File a.go`, in(sub, "a.go"), false},
		{"cd, then both", `cd sub; ` + w + `; Set-Content b.go x`, cat(in(cwd, "a.go"), in(sub, "b.go")), false},
		// The other direction: the .NET folder moves, the location does not.
		{"SetCurrentDirectory", `[IO.Directory]::SetCurrentDirectory('` + other + `'); ` + w, in(other, "a.go"), false},
		{"SetCurrentDirectory, then the location", `[IO.Directory]::SetCurrentDirectory('` + other + `'); Set-Content a.go x`, in(cwd, "a.go"), false},
		{"SetCurrentDirectory, then both", `[System.IO.Directory]::SetCurrentDirectory('` + other + `'); ` + w + `; Set-Content b.go x`, cat(in(other, "a.go"), in(cwd, "b.go")), false},
		{"CurrentDirectory =", `[Environment]::CurrentDirectory = '` + other + `'; ` + w, in(other, "a.go"), false},
		{"CurrentDirectory =, System.", `[System.Environment]::CurrentDirectory = '` + other + `'; ` + w, in(other, "a.go"), false},
		{"CurrentDirectory= with no space is not read", `[Environment]::CurrentDirectory='` + other + `'; ` + w, nil, false},
		{"CurrentDirectory =, then the location", `[Environment]::CurrentDirectory = '` + other + `'; 'x' > a.go`, in(cwd, "a.go"), false},
		{"SetCurrentDirectory, then a cd", `[IO.Directory]::SetCurrentDirectory('` + other + `'); cd sub; ` + w, in(other, "a.go"), false},
		{"a cd, then SetCurrentDirectory of a relative path", `cd sub; [IO.Directory]::SetCurrentDirectory('sub'); ` + w, in(filepath.Join(cwd, "sub"), "a.go"), false},
		{"SetCurrentDirectory twice", `[IO.Directory]::SetCurrentDirectory('` + other + `'); [IO.Directory]::SetCurrentDirectory('` + cwd + `'); ` + w, in(cwd, "a.go"), false},
		{"the same folder", `cd '` + other + `'; [IO.Directory]::SetCurrentDirectory('` + other + `'); ` + w, in(other, "a.go"), false},
		// A folder stele cannot read: unknown from then on, until one is named.
		{"SetCurrentDirectory of a variable", `[IO.Directory]::SetCurrentDirectory($d); ` + w, nil, false},
		{"SetCurrentDirectory of a command", `[IO.Directory]::SetCurrentDirectory((Get-Location).Path); ` + w, nil, false},
		{"CurrentDirectory = a variable", `[Environment]::CurrentDirectory = $d; ` + w, nil, false},
		{"CurrentDirectory +=", `[Environment]::CurrentDirectory += 'x'; ` + w, nil, false},
		{"SetCurrentDirectory, a method named by a string", `[IO.Directory]::('Set'+'CurrentDirectory')('` + other + `'); ` + w, nil, false},
		{"SetCurrentDirectory through a variable's type", `$t = [IO.Directory]; $t::SetCurrentDirectory('` + other + `'); ` + w, nil, false},
		{"CurrentDirectory through reflection", `[Environment].GetProperty('CurrentDirectory').SetValue($null, 'x'); ` + w, nil, false},
		{"CurrentDirectory set in a group", `Write-Host ([Environment]::CurrentDirectory = $d); ` + w, nil, false},
		{"unknown, then an absolute path", `[IO.Directory]::SetCurrentDirectory($d); [IO.File]::WriteAllText('` + filepath.Join(other, "b.go") + `','x')`, in(other, "b.go"), false},
		{"unknown, then one is named", `[IO.Directory]::SetCurrentDirectory($d); [IO.Directory]::SetCurrentDirectory('` + other + `'); ` + w, in(other, "a.go"), false},
		{"unknown, then the location", `[IO.Directory]::SetCurrentDirectory($d); Set-Content a.go x`, in(cwd, "a.go"), false},
		// A powershell the command starts begins in the location, with a .NET
		// folder of its own.
		{"a nested powershell, after a cd", `cd sub; powershell -c "` + w + `"`, in(sub, "a.go"), false},
		{"a nested powershell, after SetCurrentDirectory", `[IO.Directory]::SetCurrentDirectory('` + other + `'); powershell -c "` + w + `"`, in(cwd, "a.go"), false},
		{"a nested pwsh, after a cd", `cd sub; pwsh -Command "` + w + `"`, in(sub, "a.go"), false},
		{"a nested powershell sets it", `powershell -c "[IO.Directory]::SetCurrentDirectory('` + other + `'); ` + w + `"`, in(other, "a.go"), false},
		{"a nested powershell sets it, the outer one is unknown after", `powershell -c "[IO.Directory]::SetCurrentDirectory('` + other + `')"; ` + w, nil, false},
		{"a nested powershell, after a cd it cannot place", `cd $d; powershell -c "` + w + `"`, nil, false},
		{"Invoke-Expression, after a cd", `cd sub; iex "` + w + `"`, in(cwd, "a.go"), false},
		// Code stele cannot read may set it: a relative path after it asks.
		{"a script, then .NET", `./setup.ps1; ` + w, nil, true},
		{"a script, then an absolute .NET path", `./setup.ps1; [IO.File]::WriteAllText('` + filepath.Join(other, "b.go") + `','x')`, in(other, "b.go"), false},
		{"a script, then the location", `./setup.ps1; Set-Content a.go x`, nil, true},
		{"a script, then SetCurrentDirectory", `./setup.ps1; [IO.Directory]::SetCurrentDirectory('` + other + `'); ` + w, in(other, "a.go"), false},
		{"Import-Module, then .NET", `Import-Module m; ` + w, nil, true},
		{"iex of text, then .NET", `iex $s; ` + w, nil, true},
		{"a script block made from text, then .NET", `[scriptblock]::Create($s).Invoke(); ` + w, nil, true},
		{"a script, then a nested powershell", `./setup.ps1; powershell -c "` + w + `"`, nil, true},
		{"SetCurrentDirectory of a variable, no code", `[IO.Directory]::SetCurrentDirectory($d)`, nil, false},
		// Code that cannot set it keeps it.
		{"PATH and a program, then .NET", `$env:PATH += ';x'; go build; cd sub; ` + w, in(cwd, "a.go"), false},
		{"Add-Type -AssemblyName, then .NET", `Add-Type -AssemblyName System.Web; cd sub; ` + w, in(cwd, "a.go"), false},
		// A body runs when it is called.
		{"a body's .NET write", `function f { ` + w + ` }; f`, in(cwd, "a.go"), false},
		{"a body's .NET write, then a cd", `function f { ` + w + ` }; cd sub; f`, in(cwd, "a.go"), false},
		{"a body's .NET write, then SetCurrentDirectory", `function f { ` + w + ` }; [IO.Directory]::SetCurrentDirectory('` + other + `'); f`, in(cwd, "a.go"), true},
		{"a body that sets it, then .NET", `function f { [IO.Directory]::SetCurrentDirectory('` + other + `') }; f; ` + w, nil, true},
		{"a body that sets it, not called", `function f { [IO.Directory]::SetCurrentDirectory('` + other + `') }; ` + w, in(cwd, "a.go"), false},
		{"a body's .NET write after a body that sets it", `function g { [IO.Directory]::SetCurrentDirectory('` + other + `') }; function f { ` + w + ` }; f`, nil, true},
		{"an event's action", `Register-ObjectEvent $o e -Action { ` + w + ` }`, nil, true},
		// What .NET reads as a path: ~ is a folder's name, not the home.
		{"a ~ path", `[IO.File]::WriteAllText('~/a.go','x')`, in(filepath.Join(cwd, "~"), "a.go"), false},
		{"a ~ path, after a cd", `cd sub; [IO.File]::WriteAllText('~\a.go','x')`, in(filepath.Join(cwd, "~"), "a.go"), false},
		// Every .NET API stele reads as a write places the same way.
		{"WriteAllLines", `cd sub; [IO.File]::WriteAllLines('a.go',@('x'))`, in(cwd, "a.go"), false},
		{"AppendAllText", `cd sub; [System.IO.File]::AppendAllText('a.go','x')`, in(cwd, "a.go"), false},
		{"Create", `cd sub; [IO.File]::Create('a.go')`, in(cwd, "a.go"), false},
		{"WriteAllTextAsync", `cd sub; [IO.File]::WriteAllTextAsync('a.go','x')`, in(cwd, "a.go"), false},
		{"Copy", `cd sub; [IO.File]::Copy('src.go','a.go')`, in(cwd, "a.go"), false},
		{"Move", `cd sub; [IO.File]::Move('a.go','b.go')`, in(cwd, "a.go", "b.go"), false},
		{"Delete", `cd sub; [IO.File]::Delete('a.go')`, in(cwd, "a.go"), false},
		{"Replace", `cd sub; [IO.File]::Replace('a.go','b.go',$null)`, in(cwd, "a.go", "b.go"), false},
		{"StreamWriter::new", `cd sub; $w = [IO.StreamWriter]::new('a.go')`, in(cwd, "a.go"), false},
		{"New-Object StreamWriter", `cd sub; $w = New-Object IO.StreamWriter 'a.go'`, in(cwd, "a.go"), false},
		{"New-Object StreamWriter, an argument list", `cd sub; $w = New-Object System.IO.StreamWriter -ArgumentList 'a.go'`, in(cwd, "a.go"), false},
		{"New-Object FileStream", `cd sub; $w = New-Object IO.FileStream('a.go', 'Create')`, in(cwd, "a.go"), false},
		{"FileStream::new", `cd sub; $w = [IO.FileStream]::new('a.go','Create')`, in(cwd, "a.go"), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := ReadPowerShell(c.cmd, cwd)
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
				t.Errorf("over = %v, want %v (targets %v, unknown %d)", r.Over, c.over, got, r.Unknown)
			}
		})
	}
}
