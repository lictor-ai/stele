package shell

import (
	"path/filepath"
	"strings"
	"testing"
)

// A block run by & or . that is piped to a command that stops it early may be
// left partway, as a ForEach-Object block is: what is after it is read in the
// state it began in or any it passed through, and a relative path asks (D111,
// #262). One that is not piped, or is piped to Out-Null or Out-Default as the
// next element, which never stop what feeds them, runs to its end.
func TestPowerShellCallBlockPiped(t *testing.T) {
	realFolders(t)
	cwd := stkDirs(t)
	root := filepath.ToSlash(cwd)
	for _, tt := range []struct {
		name, cmd string
		want      stkWant
	}{
		// Stopped downstream: it asks.
		{"& block, Select -First", `& { cd sub; 1; cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{". block, Select -First", `. { cd sub; 1; cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"& block, a foreach in it", `& { foreach ($d in 1,2) { cd sub; $d; cd .. } } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"& block, assigned", `$r = & { cd sub; 1; cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"& block, one cd", `& { cd sub } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"& block, Select alias", `& { cd sub; 1; cd .. } | select -first 1; Set-Content x y`, stkAsks},
		{"& block, Select on the next line", "& { cd sub; 1; cd .. } |\n  Select-Object -First 1\nSet-Content x y", stkAsks},
		{"& block, a push and pop", `& { Push-Location sub; 1; Pop-Location } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"& block, the .NET folder", `& { [IO.Directory]::SetCurrentDirectory('sub'); 1 } | Select-Object -First 1; [IO.File]::WriteAllText('x','y')`, stkAsks},
		{"& block, piped to another command", `& { cd sub; 1; cd .. } | Out-String; Set-Content x y`, stkAsks},
		{"& block, two pipes", `& { cd sub; 1; cd .. } | Write-Output | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"& block, in a block", `if ($c) { & { cd sub; 1; cd .. } | Select-Object -First 1 }; Set-Content x y`, stkAsks},
		{"& block, a write in it", `& { cd sub; Set-Content a y; 1; cd .. } | Select-Object -First 1`, stkWant{[]string{"sub/a"}, false}},

		// A redirection between the block and the | does not unpipe it.
		{"& block, 2>&1", `& { cd sub; 1; cd .. } 2>&1 | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"& block, a redirection to a file", `& { cd sub; 1; cd .. } 2> err.txt | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"% block, 2>&1", `1..3 | % { cd sub; $_; cd .. } 2>&1 | Select-Object -First 1; Set-Content x y`, stkAsks},
		// A parameter or an argument after the block does not unpipe it.
		{"Invoke-Command, -ArgumentList", `Invoke-Command { cd sub; 1; cd .. } -ArgumentList 1 | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"% block, -OutVariable", `1..3 | % { cd sub; $_; cd .. } -OutVariable o | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"& block, a splat", `& { cd sub; 1; cd .. } @args | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"& block, an argument and a group", `& { cd sub; 1; cd .. } (1) 2>&1 | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"Invoke-Command, -ArgumentList, not piped", `Invoke-Command { cd sub; 1; cd .. } -ArgumentList 1; Set-Content x y`, stkAt("x")},
		{"% block, -OutVariable, not piped", `1..3 | % { cd sub; $_; cd .. } -OutVariable o; Set-Content x y`, stkAt("x")},
		{"& block, a splat, not piped", `& { cd sub; 1; cd .. } @args; Set-Content x y`, stkAt("x")},
		{"& block, Out-Null after an argument", `Invoke-Command { cd sub; 1; cd .. } -ArgumentList 1 | Out-Null; Set-Content x y`, stkAt("x")},
		{"a block in an earlier statement", `& { cd sub; 1; cd .. }; Get-Item . | Select -First 1; Set-Content x y`, stkAt("x")},
		{"a block in an earlier line", "& { cd sub; 1; cd .. }\nGet-Item . | Select -First 1\nSet-Content x y", stkAt("x")},
		{"a block, then a pipe in a group", `& { cd sub; 1; cd .. } (Get-Item . | Select -First 1); Set-Content x y`, stkAt("x")},

		// -End runs once, unless the pipeline is stopped before it (#262).
		{"-Begin, -Process, -End, Select", `1..3 | % -Begin { cd sub } -Process { $_ } -End { cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"-Process, -Begin, -End, Select", `1..3 | % -Process { $_ } -Begin { cd sub } -End { cd .. } | Select -First 1; Set-Content x y`, stkAsks},
		{"ForEach-Object, -End, Select", `1..3 | ForEach-Object -Process { $_ } -End { cd sub } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"-End abbreviated", `1..3 | % -Begin { cd sub } -Process { $_ } -E { cd .. } | Select -First 1; Set-Content x y`, stkAsks},
		{"positional blocks, Select", `1..3 | % { cd sub } { $_ } { cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"-Begin, -Process, -End, no pipe", `1..3 | % -Begin { cd sub } -Process { $_ } -End { cd .. }; Set-Content x y`, stkAt("x")},
		{"-Begin, -Process, -End, Out-Null", `1..3 | % -Begin { cd sub } -Process { $_ } -End { cd .. } | Out-Null; Set-Content x y`, stkAt("x")},
		{"-Begin, -Process, -End, Select, Out-Null", `1..3 | % -Begin { cd sub } -Process { $_ } -End { cd .. } | Select -First 1 | Out-Null; Set-Content x y`, stkAsks},
		{"-End, a block in a later statement", `1..3 | % -Begin { cd sub } -Process { $_ } -End { cd .. }; Get-Item . | Select -First 1; Set-Content x y`, stkAt("x")},
		{"-End and a pipe in a group", `1..3 | % -Begin { cd sub } -Process { $_ } -End { cd .. } -Foo (Get-Item . | Select -First 1); Set-Content x y`, stkAt("x")},

		// PowerShell maps positional blocks by what else is named: each is a loop that may be stopped.
		{"-Begin, a positional, a positional", `1..3 | % -Begin { } { cd .. } { }; Set-Content x y`, stkAsks},
		{"-Begin, a positional", `1..3 | % -Begin { } { cd .. }; Set-Content x y`, stkAsks},
		{"-Begin, two positionals, Select", `1..3 | % -Begin { } { $_ } { cd sub } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"-End, two positionals", `1..3 | % -End { } { cd sub } { cd .. }; Set-Content x y`, stkAsks},
		{"four positionals", `1..3 | % { } { $_ } { cd sub } { }; Set-Content x y`, stkAsks},
		{"four positionals, the fourth", `1..3 | % { } { $_ } { } { cd sub } | Select -First 1; Set-Content x y`, stkAsks},
		{"positionals, a ; in a block", `1..3 | % { Write-Host a; Write-Host b } { Write-Host c; $_ } { cd sub; 1; cd .. } | Select -First 1; Set-Content x y`, stkAsks},
		{"positionals that move nothing", `1..3 | % { } { $_ } { } { }; Set-Content x y`, stkAt("x")},
		{"-Begin, a positional, that move nothing", `1..3 | % -Begin { } { $_ } { }; Set-Content x y`, stkAt("x")},
		{"a block after a new statement", "1..3 | % -Begin { } -Process { $_ }\n{ cd sub }\nSet-Content x y", stkAt("sub/x")},

		// A local Invoke-Command runs once, in place, as & does.
		{"Invoke-Command, Select -First", `Invoke-Command { cd sub; 1; cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"Invoke-Command -ScriptBlock", `Invoke-Command -ScriptBlock { cd sub; 1; cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"icm", `icm { cd sub; 1; cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"Invoke-Command, assigned", `$r = Invoke-Command { cd sub; 1; cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"Invoke-Command, not piped", `Invoke-Command { cd sub; 1; cd .. }; Set-Content x y`, stkAt("x")},
		{"Invoke-Command, Out-Null", `Invoke-Command { cd sub; 1; cd .. } | Out-Null; Set-Content x y`, stkAt("x")},
		// A remote one is another machine's, read as before, piped or not (D107).
		{"Invoke-Command -ComputerName", `Invoke-Command -ComputerName s { cd sub; 1; cd .. } | Select-Object -First 1; Set-Content x y`, stkWant{[]string{"x"}, true}},
		{"Invoke-Command, a computer name", `Invoke-Command srv { cd sub; 1; cd .. } | Select-Object -First 1; Set-Content x y`, stkAsks},
		{"Invoke-Command -Session", `Invoke-Command -Session $s { cd sub; 1; cd .. } | Select-Object -First 1; Set-Content x y`, stkWant{[]string{"x"}, true}},

		// Out-Null and Out-Default never stop their input, as the next element.
		{"% block, Out-Null, a comment", `1..3 | % { cd sub; $_; cd .. } | Out-Null # done` + "\n" + `Set-Content z y`, stkAt("z")},
		{"% block, a module's Out-Null", `1..3 | % { cd sub; $_; cd .. } | Microsoft.PowerShell.Core\Out-Null; Set-Content z y`, stkAt("z")},
		{"% block, Out-Null with a redirection: asks", `1..3 | % { cd sub; $_; cd .. } | Out-Null 2>&1; Set-Content z y`, stkAsks},
		{"& block, Out-Null", `& { cd sub; 1; cd .. } | Out-Null; Set-Content x y`, stkAt("x")},
		{"& block, Out-Default", `& { cd sub; 1; cd .. } | Out-Default; Set-Content x y`, stkAt("x")},
		{"% block, Out-Null", `Get-ChildItem -Directory | % { Push-Location $_; git pull; Pop-Location } | Out-Null; Set-Content z y`, stkAt("z")},
		{"% block, Out-Default", `Get-ChildItem -Directory | % { Push-Location $_; git pull; Pop-Location } | Out-Default; Set-Content z y`, stkAt("z")},
		{"% block, out-null in lower case", `Get-ChildItem -Directory | % { Push-Location $_; git pull; Pop-Location } | out-null; Set-Content z y`, stkAt("z")},
		{"Where-Object block, Out-Null", `1..3 | ? { cd sub; $_; cd .. } | Out-Null; Set-Content z y`, stkAt("z")},
		{"% block, Out-Null last in the command", `1..3 | % { cd sub; $_; cd .. } | Out-Null`, stkWant{}},
		{"% block, Out-Null on a new line", "1..3 | % { cd sub; $_; cd .. } | Out-Null\nSet-Content z y", stkAt("z")},
		{"% block, Out-Null in a block", `if ($c) { 1..3 | % { cd sub; $_; cd .. } | Out-Null }; Set-Content z y`, stkAt("z")},
		{"% block, Out-Null with a space", `1..3 | % { cd sub; $_; cd .. } |   Out-Null  ; Set-Content z y`, stkAt("z")},
		{"% block, Out-Null before &&", `1..3 | % { cd sub; $_; cd .. } | Out-Null && Set-Content z y`, stkAt("z")},
		// A block that ends elsewhere than it began asks, as before.
		{"% block, a cd, Out-Null", `1..3 | % { cd sub } | Out-Null; Set-Content z y`, stkAsks},

		// Out-Null is not the next element, or is not Out-Null: it asks.
		{"% block, Select, then Out-Null", `1..3 | % { cd sub; $_; cd .. } | Select-Object -First 1 | Out-Null; Set-Content z y`, stkAsks},
		{"% block, Out-Null, then Select", `1..3 | % { cd sub; $_; cd .. } | Out-Null | Select-Object -First 1; Set-Content z y`, stkAsks},
		{"% block, Out-Null with an argument", `1..3 | % { cd sub; $_; cd .. } | Out-Null -InputObject 1; Set-Content z y`, stkAsks},
		{"% block, another command", `1..3 | % { cd sub; $_; cd .. } | Out-Nullx; Set-Content z y`, stkAsks},
		{"% block, Out-String", `1..3 | % { cd sub; $_; cd .. } | Out-String | Select-Object -First 1; Set-Content z y`, stkAsks},
		{"& block, Select, then Out-Null", `& { cd sub; 1; cd .. } | Select-Object -First 1 | Out-Null; Set-Content z y`, stkAsks},
		{"& block, Out-Null, then Select", `& { cd sub; 1; cd .. } | Out-Null | Select-Object -First 1; Set-Content z y`, stkAsks},

		// Not piped, or nothing that moves: nothing new asks.
		{"& block, not piped", `& { cd sub; 1; cd .. }; Set-Content x y`, stkAt("x")},
		{". block, not piped", `. { cd sub; 1; cd .. }; Set-Content x y`, stkAt("x")},
		{"& block, one cd, not piped", `& { cd sub }; Set-Content x y`, stkAt("sub/x")},
				{"& block, no cd, Select -First", `& { Write-Host a; 1 } | Select-Object -First 1; Set-Content x y`, stkAt("x")},
		{"& block, a full path after it", `& { cd sub; 1; cd .. } | Select-Object -First 1; Set-Content {ROOT}/x y`, stkAt("x")},
		{"& block, a full path cd after it", `& { cd sub2; 1; cd .. } | Select-Object -First 1; cd {ROOT}/sub; Set-Content x y`, stkAt("sub/x")},
		{"& block, a write in it, not piped", `& { cd sub; Set-Content a y; cd .. }`, stkAt("sub/a")},
		{"& block, last in its pipeline", `1 | & { cd sub; $input; cd .. }; Set-Content x y`, stkAt("x")},
	} {
		tt.cmd = strings.ReplaceAll(tt.cmd, "{ROOT}", root)
		runStkCases(t, cwd, []stkCase{stkSame(tt.name, tt.cmd, tt.want)})
	}
}
