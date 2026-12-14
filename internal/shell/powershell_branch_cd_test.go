package shell

import (
	"path/filepath"
	"strings"
	"testing"
)

// A change of folder in a block that may not run leaves the location, the .NET
// folder and the location stacks as the join of what the blocks may do; where
// they differ a relative path asks (D111, #253). A block that moves nothing
// asks about nothing. Every case runs as Codex runs a command and as Claude
// Code's PowerShell tool does, in a session (D104).
func TestPowerShellBranchCd(t *testing.T) {
	realFolders(t)
	cwd := stkDirs(t)
	root := filepath.ToSlash(cwd)
	for _, tt := range []struct {
		name, cmd string
		want      stkWant
	}{
		// The inputs of the issue.
		{"if, cd", `if ($c) { cd sub }; Set-Content x.go y`, stkAsks},
		{"cd, then if, cd ..", `cd sub; if ($c) { cd .. }; Set-Content x.go y`, stkAsks},
		{"if, Set-Location", `if ($c) { Set-Location sub }; Set-Content x.go y`, stkAsks},
		{"if, else, both cd", `if ($c) { cd sub } else { cd sub2 }; Set-Content x.go y`, stkAsks},
		{"if, else, one cd", `if ($c) { cd sub } else { Write-Host no }; Set-Content x.go y`, stkAsks},
		{"if, else, one cd, the other first", `if ($c) { Write-Host no } else { cd sub }; Set-Content x.go y`, stkAsks},
		{"if, elseif", `if ($a) { cd sub } elseif ($b) { cd sub2 }; Set-Content x.go y`, stkAsks},
		{"elseif, else, one cd", `if ($a) { Write-Host a } elseif ($b) { Write-Host b } else { cd sub }; Set-Content x.go y`, stkAsks},
		{"nested if", `if ($a) { if ($b) { cd sub } }; Set-Content x.go y`, stkAsks},
		{"newlines", "if ($c) {\n  cd sub\n}\nSet-Content x.go y", stkAsks},
		{"else on a new line", "if ($c) { cd sub }\nelse { cd sub }\nSet-Content x.go y", stkAt("sub/x.go")},
		{"a push", `if ($c) { Push-Location sub }; Set-Content x.go y`, stkAsks},
		{"a pop", `Push-Location sub; if ($c) { Pop-Location }; Set-Content x.go y`, stkAsks},
		{"a push, a pop after", `if ($c) { Push-Location sub }; Pop-Location; Set-Content x.go y`, stkAsks},
		{"a cd to a variable", `if ($c) { cd $d }; Set-Content x.go y`, stkAsks},
		{"a cd to a missing folder", `if ($c) { cd nonexist }; Set-Content x.go y`, stkAsks},
		{"a cd to a drive", `if ($c) { cd env: }; Set-Content x.go y`, stkAsks},
		{"the .NET folder", `if ($c) { [IO.Directory]::SetCurrentDirectory('sub') }; [IO.File]::WriteAllText('x.go','y')`, stkAsks},
		{"the .NET folder, a cmdlet after it", `if ($c) { [IO.Directory]::SetCurrentDirectory('sub') }; Set-Content x.go y`, stkAt("x.go")},

		// The branches end in the same place: known.
		{"both the same", `if ($c) { cd sub } else { cd sub }; Set-Content x.go y`, stkAt("sub/x.go")},
		{"both a full path", `if ($c) { cd {ROOT}/sub } else { cd {ROOT}/sub }; Set-Content x.go y`, stkAt("sub/x.go")},
		{"there and back", `if ($c) { cd sub; cd .. }; Set-Content x.go y`, stkAt("x.go")},
		{"push and pop", `if ($c) { Push-Location sub; Pop-Location }; Set-Content x.go y`, stkAt("x.go")},
		{"a cd to the same folder", `if ($c) { cd . }; Set-Content x.go y`, stkAt("x.go")},
		{"all of elseif", `if ($a) { cd sub } elseif ($b) { cd sub } else { cd sub }; Set-Content x.go y`, stkAt("sub/x.go")},
		{"a write in the branch", `if ($c) { cd sub; Set-Content a.go y }; Set-Content x.go y`, stkWant{[]string{"sub/a.go"}, true}},

		// switch.
		{"switch", `switch ($x) { 1 { cd sub } 2 { Write-Host two } }; Set-Content x.go y`, stkWant{nil, true}},
		{"switch, default", `switch ($x) { 1 { Write-Host one } default { cd sub } }; Set-Content x.go y`, stkWant{nil, true}},
		{"switch, no cd", `switch ($x) { 1 { Write-Host one } default { Write-Host d } }; Set-Content x.go y`, stkAt("x.go")},

		// Loops: zero or more times.
		{"foreach", `foreach ($i in 1..3) { cd sub }; Set-Content x.go y`, stkAsks},
		{"foreach, a full path", `foreach ($i in 1..3) { cd {ROOT}/sub }; Set-Content x.go y`, stkAsks},
		{"for", `for ($i = 0; $i -lt 3; $i++) { cd sub }; Set-Content x.go y`, stkAsks},
		{"while", `while ($c) { cd sub }; Set-Content x.go y`, stkAsks},
		{"do while", `do { cd sub } while ($c); Set-Content x.go y`, stkAsks},
		{"do until", `do { cd sub } until ($c); Set-Content x.go y`, stkAsks},
		{"ForEach-Object", `1..3 | ForEach-Object { cd sub }; Set-Content x.go y`, stkAsks},
		{"alias %", `1..3 | % { cd sub }; Set-Content x.go y`, stkAsks},
		{"Where-Object", `1..3 | Where-Object { cd sub; $true }; Set-Content x.go y`, stkAsks},
		{"alias ?", `1..3 | ? { cd sub; $true }; Set-Content x.go y`, stkAsks},
		{"ForEach-Object -Process", `1..3 | ForEach-Object -Begin { Write-Host b } -Process { cd sub }; Set-Content x.go y`, stkAsks},
		{"a loop, there and back", `foreach ($i in 1..3) { cd sub; cd .. }; Set-Content x.go y`, stkAt("x.go")},
		{"a loop, push and pop", `foreach ($d in 'sub','sub2') { Push-Location $d; npm test; Pop-Location }; Set-Content z y`, stkAt("z")},
		{"a loop, push and pop, a literal", `foreach ($i in 1..2) { Push-Location sub; npm test; Pop-Location }; Set-Content z y`, stkAt("z")},
		{"ForEach-Object, push and pop", `Get-ChildItem -Directory | % { Push-Location $_; git pull; Pop-Location }; Set-Content z y`, stkAt("z")},
		{"a loop, a write in it, there and back", `foreach ($i in 1..2) { Set-Content a y; cd sub; cd .. }`, stkAt("a")},
		{"a loop, break after a cd", `foreach ($i in 1,2) { cd sub; break }; Set-Content x.go y`, stkAsks},
		{"a loop, continue after a cd", `foreach ($i in 1,2) { cd sub; continue; cd .. }; Set-Content x.go y`, stkWant{[]string{"x.go"}, true}},
		{"a loop, return after a cd", `function f { foreach ($i in 1,2) { cd sub; return } }; Set-Content x.go y`, stkAt("x.go")},
		{"a loop, break before a cd", `foreach ($i in 1,2) { if ($i) { break }; cd sub; cd .. }; Set-Content x.go y`, stkAt("x.go")},
		// A body that may be left partway: the states it passes through go on after it.
		{"a break in a function it calls", `function f { break }; foreach ($d in 1,2) { cd sub; f; cd .. }; Set-Content x y`, stkAsks},
		{"a break in a script block it calls", `$sb = { break }; foreach ($d in 1,2) { cd sub; & $sb; cd .. }; Set-Content x y`, stkAsks},
		{"a script block dot-sourced", `$sb = { break }; foreach ($d in 1,2) { cd sub; . $sb; cd .. }; Set-Content x y`, stkAsks},
		{"a continue in a function it calls", `function f { continue }; foreach ($d in 1,2) { cd sub; f; cd .. }; Set-Content x y`, stkAsks},
		{"stopped downstream", `1..3 | % { cd sub; $_; cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"Where-Object, stopped downstream", `1..3 | ? { cd sub; $_; cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"a script it runs", `foreach ($d in 1,2) { cd sub; ./build.ps1; cd .. }; Set-Content x y`, stkAsks},
		{"a function it calls that moves nothing, no cd", `function f { Write-Host a }; foreach ($d in 1,2) { f }; Set-Content x y`, stkAt("x")},
		{"a function it calls, a push and pop in the body", `function f { Write-Host a }; foreach ($d in 1,2) { f; Push-Location sub; Pop-Location }; Set-Content x y`, stkAsks},
		{"last in its pipeline", `1..3 | % { cd sub; $_; cd .. }; Set-Content x y`, stkAt("x")},
		{"-Begin runs once", `1..3 | ForEach-Object -Begin { cd sub } -Process { Write-Host 1 }; Set-Content x.go y`, stkAt("sub/x.go")},
		{"-End runs once", `1..3 | ForEach-Object -Process { Write-Host 1 } -End { cd sub }; Set-Content x.go y`, stkAt("sub/x.go")},
		{"-Process is a loop", `1..3 | ForEach-Object -Begin { Write-Host b } -Process { cd sub }; Set-Content x.go y`, stkAsks},
		{"-Begin and -Process", `1..3 | ForEach-Object -Begin { cd sub } -Process { cd sub2 }; Set-Content x.go y`, stkAsks},

		// A label before a loop.
		{"a label, foreach", `:outer foreach ($i in 1,2) { cd sub }; Set-Content x.go y`, stkAsks},
		{"a label, while", `:l while ($c) { cd sub }; Set-Content x.go y`, stkAsks},
		{"a label, for", `:l for ($i = 0; $i -lt 2; $i++) { cd sub }; Set-Content x.go y`, stkAsks},
		{"a label, do", `:l do { cd sub } while ($c); Set-Content x.go y`, stkAsks},
		{"a label, switch", `:l switch ($x) { 1 { cd sub } }; Set-Content x.go y`, stkAsks},
		{"a label, no cd", `:l foreach ($i in 1,2) { Write-Host a }; Set-Content x.go y`, stkAt("x.go")},

		// A block in a substitution, a group or an argument of a method.
		{"in $( )", `$(if ($c) { cd sub }); Set-Content x.go y`, stkAsks},
		{"in $( ), assigned", `$r = $(if ($c) { cd sub }); Set-Content x.go y`, stkAsks},
		{"in a group", `Write-Output (& { if ($c) { cd sub } }); Set-Content x.go y`, stkAsks},
		{"in ( ) a ForEach method", `(1,2).ForEach({ cd sub }); Set-Content x.go y`, stkAsks},
		{"in a variable's ForEach method", `$a.ForEach({ cd sub }); Set-Content x.go y`, stkAsks},
		{"in a Where method", `(1,2).Where({ cd sub; $true }); Set-Content x.go y`, stkAsks},
		{"in $( ), no cd", `$(if ($c) { Write-Host a }); Set-Content x.go y`, stkAt("x.go")},
		{"in a ForEach method, no cd", `(1,2).ForEach({ Write-Host $_ }); Set-Content x.go y`, stkAt("x.go")},
		{"in $( ), both the same", `$(if ($c) { cd sub } else { cd sub }); Set-Content x.go y`, stkAt("sub/x.go")},
		{"a loop, a write in it", `foreach ($i in 1..3) { cd sub; Set-Content a.go y }`, stkWant{[]string{"sub/a.go"}, true}},

		// try.
		{"try", `try { cd sub } catch { Write-Host no }; Set-Content x.go y`, stkAsks},
		{"try, there and back", `try { cd sub; Get-Item x; cd .. } catch { Write-Host no }; Set-Content x.go y`, stkAsks},
		{"catch", `try { Get-Item x } catch { cd sub }; Set-Content x.go y`, stkAsks},
		{"finally", `try { Get-Item x } finally { cd sub }; Set-Content x.go y`, stkAsks},
		{"catch with a type", `try { Get-Item x } catch [System.IO.IOException] { cd sub }; Set-Content x.go y`, stkAsks},
		{"the catch after the try", `try { cd sub } catch { Set-Content x.go y }`, stkAsks},
		{"trap", `trap { cd sub }; Set-Content x.go y`, stkAsks},

		// No change of folder: nothing asks.
		{"if, no cd", `if ($c) { Write-Host hi }; Set-Content x.go y`, stkAt("x.go")},
		{"if, else, no cd", `if ($c) { Write-Host a } else { Write-Host b }; Set-Content x.go y`, stkAt("x.go")},
		{"a write in an if", `if ($c) { Set-Content a.go y } else { Set-Content b.go y }; Set-Content x.go y`, stkAt("a.go", "b.go", "x.go")},
		{"foreach, no cd", `foreach ($i in 1..3) { Write-Host $i }; Set-Content x.go y`, stkAt("x.go")},
		{"while, no cd", `while ($c) { Write-Host a }; Set-Content x.go y`, stkAt("x.go")},
		{"switch, no cd", `switch ($x) { 1 { Write-Host a } }; Set-Content x.go y`, stkAt("x.go")},
		{"try, no cd", `try { Write-Host a } catch { Write-Host b } finally { Write-Host c }; Set-Content x.go y`, stkAt("x.go")},
		{"ForEach-Object, no cd", `1..3 | ForEach-Object { Write-Host $_ }; Set-Content x.go y`, stkAt("x.go")},
		{"after a cd before the if", `cd sub; if ($c) { Write-Host hi }; Set-Content x.go y`, stkAt("sub/x.go")},
		{"a cd after the if", `if ($c) { Write-Host hi }; cd sub; Set-Content x.go y`, stkAt("sub/x.go")},
		{"a full path cd after it", `if ($c) { cd sub2 }; cd {ROOT}/sub; Set-Content x.go y`, stkAt("sub/x.go")},
		{"a relative cd after it", `if ($c) { cd sub2 }; cd sub; Set-Content x.go y`, stkAsks},
		{"a full path after it", `if ($c) { cd sub }; Set-Content {ROOT}/x.go y`, stkAt("x.go")},
		{"a script block called once", `& { cd sub }; Set-Content x.go y`, stkAt("sub/x.go")},
		{"a function that is not called", `function f { cd sub }; Set-Content x.go y`, stkAt("x.go")},
		{"an Invoke-Command block", `Invoke-Command -ScriptBlock { cd sub }; Set-Content x.go y`, stkAt("sub/x.go")},
		{"a cd in a nested block, not run", `function f { if ($c) { cd sub } }; Set-Content x.go y`, stkAt("x.go")},
	} {
		cmd := strings.ReplaceAll(tt.cmd, "{ROOT}", root)
		runStkCases(t, cwd, []stkCase{stkSame(tt.name, cmd, tt.want)})
	}
}

// The .NET folder is the process's, which a cd does not move: after a block
// that only moves the location, a .NET path is placed as before (D111, #234).
// In a session an earlier call may have moved it, and it asks (D104).
func TestPowerShellBranchCdNet(t *testing.T) {
	realFolders(t)
	cwd := stkDirs(t)
	cmd := `if ($c) { cd sub }; [IO.File]::WriteAllText('x.go','y')`
	if r := ReadPowerShell(cmd, cwd); r.Over || len(r.Targets) != 1 {
		t.Errorf("a new process: targets %v over %v, want x.go and no ask", r.Targets, r.Over)
	}
	if r := ReadPowerShellIn(cmd, cwd, false); !r.Over {
		t.Errorf("a session: targets %v over %v, want an ask", r.Targets, r.Over)
	}
}
