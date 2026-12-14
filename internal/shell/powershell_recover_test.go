package shell

import (
	"path/filepath"
	"strings"
	"testing"
)

// An absolute cd to a folder that is there makes the location known again,
// whatever made it unknown (D112, #254): a path stele cannot read, a drive, code
// it cannot read, a folder that is not there, a variable an earlier call set. A
// relative cd does not, and a cd that fails does not. Every case runs as Codex
// runs a command and as Claude Code's PowerShell tool does, in a session (D104).
func TestPowerShellAbsCdRecovers(t *testing.T) {
	realFolders(t)
	cwd := stkDirs(t)
	root := filepath.ToSlash(cwd)
	for _, c := range []stkCase{
		// The input of the issue.
		stkSame("cd $v, cd abs", `cd $v; cd {ROOT}/sub; Set-Content x y`, stkAt("sub/x")),
		stkSame("Set-Location $v", `Set-Location $v; Set-Location {ROOT}/sub; Set-Content x y`, stkAt("sub/x")),
		stkSame("cd $v, cd the start", `cd $v; cd {ROOT}; Set-Content x y`, stkAt("x")),
		stkSame("cd $v, cd abs, a redirection", `cd $v; cd {ROOT}/sub; 'x' > a.go`, stkAt("sub/a.go")),
		stkSame("cd $v, cd abs, cd ..", `cd $v; cd {ROOT}/sub; cd ..; Set-Content x y`, stkAt("x")),
		stkSame("cd $v, cd abs, a push", `cd $v; cd {ROOT}/sub; Push-Location in; Set-Content x y`, stkAt("sub/in/x")),
		stkSame("a drive, cd abs", `cd env:; cd {ROOT}/sub; Set-Content x y`, stkAt("sub/x")),
		stkSame("cd a path with ::", `cd $v; cd FileSystem::{ROOT}/sub; Set-Content x y`, stkAt("sub/x")),
		stkSame("cd $v twice, cd abs", `cd $v; cd $w; cd {ROOT}/sub; Set-Content x y`, stkAt("sub/x")),
		stkSame("a variable the command sets", `$d = '{ROOT}/sub'; cd $v; cd $d; Set-Content x y`, stkAt("sub/x")),
		// Code stele cannot read (D102).
		stkSame("unreadable code, cd abs", `iex $s; cd {ROOT}/sub; Set-Content x y`, stkAt("sub/x")),
		stkSame("a script, cd abs", `. ./build.ps1; cd {ROOT}/sub; Set-Content x y`, stkAt("sub/x")),
		// A folder that is not there (D106).
		stkSame("cd missing, cd abs", `cd nonexist; cd {ROOT}/sub; Set-Content x y`, stkAt("sub/x")),
		// A block that may not run (D111).
		stkSame("an if, cd abs", `if ($c) { cd sub }; cd {ROOT}/sub2; Set-Content x y`, stkAt("sub2/x")),
		// The loop asks for its own cause (D111): its lap ended elsewhere than it began.
		stkSame("a loop, cd $v, cd abs", `foreach ($i in 1,2) { cd $v }; cd {ROOT}/sub; Set-Content x y`, stkWant{[]string{"sub/x"}, true}),

		// What a cd does not make known.
		{"cd $v, cd relative", `cd $v; cd sub; Set-Content x y`, stkAsks, stkAsks},
		{"cd $v, cd ~", `cd $v; cd ~; Set-Content x y`, stkAsks, stkAsks},
		stkSame("cd $v, cd a missing abs", `cd $v; cd {ROOT}/nonexist; Set-Content x y`, stkAsks),
		stkSame("cd $v, cd abs, cd a missing abs", `cd $v; cd {ROOT}/sub; cd {ROOT}/nonexist; Set-Content x y`, stkAsks),
		{"cd $v, cd a variable", `cd $v; cd $w; Set-Content x y`, stkAsks, stkAsks},
		{"cd $v, no cd", `cd $v; Set-Content x y`, stkAsks, stkAsks},
		stkSame("cd $v, a path in full", `cd $v; Set-Content {ROOT}/sub/x y`, stkAt("sub/x")),

		// A write between the cds is read in the folder it ran in: a session asks.
		{"a write before the abs cd", `cd $v; Set-Content x y; cd {ROOT}/sub; Set-Content z y`, stkWant{[]string{"sub/z"}, true}, stkWant{[]string{"sub/z"}, true}},
		{"a write before the abs cd, a relative cd", `cd $v; Set-Content x y; cd sub; Set-Content z y`, stkAsks, stkAsks},

		// A push keeps the cause the location was not known for, and a pop returns
		// to it: it asks, as the location before the push did (D112).
		{"a parameter, pushd abs, popd", `param($d) cd $d; pushd {ROOT}/sub; popd; Set-Content x y`, stkAsks, stkAsks},
		{"a parameter, Push-Location abs, Pop-Location", `param($d) cd $d; Push-Location {ROOT}/sub; Pop-Location; Set-Content x y`, stkAsks, stkAsks},
		{"a parameter, a named stack", `param($d) cd $d; Push-Location {ROOT}/sub -StackName s; Pop-Location -StackName s; Set-Content x y`, stkAsks, stkAsks},
		{"cd $v, pushd abs, popd", `cd $v; pushd {ROOT}/sub; popd; Set-Content x y`, stkAsks, stkAsks},
		{"cd $v, Push-Location abs, Pop-Location", `cd $v; Push-Location {ROOT}/sub; Pop-Location; Set-Content x y`, stkAsks, stkAsks},
		{"cd $v, a named stack", `cd $v; Push-Location {ROOT}/sub -StackName s; Pop-Location -StackName s; Set-Content x y`, stkAsks, stkAsks},
		{"cd $v, pushd abs, no popd", `cd $v; pushd {ROOT}/sub; Set-Content x y`, stkAt("sub/x"), stkAt("sub/x")},
		stkSame("cd abs, pushd, popd", `cd {ROOT}/sub; pushd {ROOT}/sub2; popd; Set-Content x y`, stkAt("sub/x")),

		// A cd that did not run: a function's body is read where it is called.
		{"in a function not called", `cd $v; function f { cd {ROOT}/sub }; Set-Content x y`, stkAsks, stkAsks},
	} {
		c.cmd = strings.ReplaceAll(c.cmd, "{ROOT}", root)
		runStkCases(t, cwd, []stkCase{c})
	}
}

// The .NET folder is set the same way: an absolute path stele can read makes
// it known again after one it cannot (D112, #234).
func TestPowerShellAbsSetCurrentDirectoryRecovers(t *testing.T) {
	realFolders(t)
	cwd := stkDirs(t)
	root := filepath.ToSlash(cwd)
	w := `[IO.File]::WriteAllText('x','y')`
	for _, c := range []stkCase{
		stkSame("SetCurrentDirectory $v, abs", `[IO.Directory]::SetCurrentDirectory($v); [IO.Directory]::SetCurrentDirectory('{ROOT}/sub'); `+w, stkAt("sub/x")),
		stkSame("CurrentDirectory = $v, abs", `[Environment]::CurrentDirectory = $v; [Environment]::CurrentDirectory = '{ROOT}/sub'; `+w, stkAt("sub/x")),
		stkSame("code it cannot read, abs", `iex $s; [IO.Directory]::SetCurrentDirectory('{ROOT}/sub'); `+w, stkAt("sub/x")),
		stkSame("a missing folder, abs", `[IO.Directory]::SetCurrentDirectory('{ROOT}/nonexist'); [IO.Directory]::SetCurrentDirectory('{ROOT}/sub'); `+w, stkAt("sub/x")),
		stkSame("a missing folder", `[IO.Directory]::SetCurrentDirectory('{ROOT}/nonexist'); `+w, stkAsks),
		// The location is not the .NET folder.
		{"cd abs does not set it", `[IO.Directory]::SetCurrentDirectory($v); cd {ROOT}/sub; ` + w, stkWant{}, stkAsks},
	} {
		c.cmd = strings.ReplaceAll(c.cmd, "{ROOT}", root)
		runStkCases(t, cwd, []stkCase{c})
	}
}
