package shell

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// A variable or environment variable the command writes in a way stele does
// not follow is unknown from then on, never the value it had (#228). Each
// form was checked against Windows PowerShell 5.1: the comment on each group
// says what it does to $n.
func TestPowerShellHiddenVarWrites(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	// $n is 'a'; the write; then Set-Content $n x: the file is a or b if
	// stele is wrong, or unknown.
	for _, write := range []string{
		// Multiple assignment (#226 reads it): $n is b.
		`$x, $n = 'c','b'`,
		`$n, $x = 'b','c'`,
		// The common parameters bind a variable to the output: $n is the
		// date, an empty list for -ev, a string for Tee-Object (checked).
		`'b' | Tee-Object -Variable n`,
		`'b' | tee -Variable n`,
		`'b' | Tee-Object -Var n`,
		`Get-Date -OutVariable n`,
		`Get-Date -OutVariable:n`,
		`Get-Date -OutVariable +n`,
		`Get-Date -OutVar n`,
		`Get-Date -Out n`,
		`Get-Date -ov n`,
		`Get-Date -ov:n`,
		`Get-Date -ErrorVariable n`,
		`Get-Date -ErrorVar n`,
		`Get-Date -ev n`,
		`Get-Date -WarningVariable n`,
		`Get-Date -wv n`,
		`Get-Date -InformationVariable n`,
		`Get-Date -iv n`,
		`Get-Date -PipelineVariable n`,
		`1,2 | % -pv n { 1 }`,
		`1,2 | ForEach-Object -PipelineVariable n { 1 }`,
		`Get-Date –ov n`, // an en dash
		`Invoke-WebRequest x -SessionVariable n`,
		`Invoke-WebRequest x -sv n`,
		`Get-Date -ov 'n'`,
		`$m='n'; Get-Date -ov $m`,
		`Set-Content f.txt x -ov n`,
		`Get-Date -ov $u`, // a name stele cannot read: any variable
		`Get-Date -ov (Get-Name)`,
		`Get-Date @params`, // a splat may carry -OutVariable
		// A variable given back as an object: its Value, Options and Attributes.
		`(Get-Variable n).Value = 'b'`,
		`(gv n).Value = 'b'`,
		`(Get-Variable -Name n).Value = 'b'`,
		`(Get-Variable n -Scope Global).Value = 'b'`,
		`$p = Get-Variable n; $p.Value = 'b'`,
		`(Get-Variable n).Options = 'ReadOnly'; $n = 'b'`,
		`(gv n).Options = 'ReadOnly'; $n = 'bb'`,
		`$p = Get-Variable n; $p.Options = 'ReadOnly'; $n = 'b'`,
		`(Get-Variable n).Attributes.Add((New-Object Management.Automation.ValidateLengthAttribute 1,1)); $n = 'bb'`,
		`(gi variable:n).Options = 'ReadOnly'; $n = 'b'`,
		`(Get-Item variable:n).Options = 'ReadOnly'; $n = 'b'`,
		`(Get-Item -Path variable:n).Options = 'ReadOnly'; $n = 'b'`,
		`(Get-ChildItem variable:n).Options = 'ReadOnly'; $n = 'b'`,
		`(Get-ChildItem variable:).Where({ $_.Name -eq 'n' }) | % { $_.Options = 'ReadOnly' }; $n = 'b'`,
		`(Get-Variable *).Where({ $_.Name -eq 'n' }) | % { $_.Options = 'ReadOnly' }; $n = 'b'`,
		`Get-Variable | % { $_.Options = 'ReadOnly' }; $n = 'b'`,
		`(Get-Variable $u).Options = 'ReadOnly'; $n = 'b'`,
		`cd variable:; (Get-Item n).Options = 'ReadOnly'; $n = 'b'`,
		// The session's own state: $n is b.
		`$ExecutionContext.SessionState.PSVariable.Set('n','b')`,
		`$ExecutionContext.SessionState.PSVariable.Set($u,'b')`,
		`$ExecutionContext.SessionState.PSVariable.Remove('n')`,
		`$ExecutionContext.InvokeProvider.Item.Set('variable:n','b')`,
		`$ExecutionContext.SessionState.InvokeProvider.Item.Set('variable:n','b')`,
		`$Host.Runspace.SessionStateProxy.SetVariable('n','b')`,
		`[Runspace]::DefaultRunspace.SessionStateProxy.SetVariable('n','b')`,
		`$PSCmdlet.SessionState.PSVariable.Set('n','b')`,
		// A scope in front writes the variable, anywhere in the command: $n is b.
		`$script:n = 'b'`,
		`$global:n = 'b'`,
		`$local:n = 'b'`,
		`$private:n = 'b'`,
		`${script:n} = 'b'`,
		`${global:n} = 'b'`,
		`$SCRIPT:N = 'b'`,
		`'b' | % { $script:n = $_ }`,
		`'b' | % { $global:n = $_ }`,
		`'b' | ForEach-Object { $script:n = $_ }`,
		`1 | % { 2 | % { $script:n = 'b' } }`,
		`& { $global:n = 'b' }`,
		`if ($true) { $script:n = 'b' }`,
		`function f { $global:n = 'b' }; f`,
		`function f { $global:n = 'b' }`,
		`$s = { $global:n = 'b' }; & $s`,
		`$n -= 1; $global:n = 'b'`,
		`${variable:n} = 'b'`,
		`${Variable:N} = 'b'`,
		// A block that runs in this scope: $n is b.
		`. { $n = 'b' }`,
		`& { $n = 'b' }`, // a child scope in PowerShell: still unknown, as before
		`1 | ForEach-Object -Process { $n = 'b' }`,
		`Invoke-Command -ScriptBlock { $global:n = 'b' }`,
		`icm { $global:n = 'b' }`,
		// An assignment inside an argument, a method call or a string: $n is b.
		`[IO.File]::WriteAllText(($n='b'),'x')`,
		`[IO.File]::WriteAllText(($n = 'b'), 'x')`,
		`[IO.File]::Copy('s', ($n='b'))`,
		`Write-Output ($n='b')`,
		`echo ($n = 'b')`,
		`echo $($n='b')`,
		`echo "$($n='b')"`,
		`echo "x$($n = 'b')y"`,
		"echo @\"\n$($n='b')\n\"@",
		"echo @\"\nx $($n = 'b') y\n\"@",
		`$x, $script:n = 'c', 'b'`,
		`$x, ${global:n} = 'c', 'b'`,
		`(Get-Date -ov n)`,
		`echo (Get-Date -ov n)`,
		`$x = (Get-Date -OutVariable n)`,
		`$x = Get-Date -OutVariable n`,
		`echo "$("$($n='b')")"`,
		`Get-Content -Path ($n='b')`,
		`Get-Item ($n='b')`,
		`$o = @{ k = ($n = 'b') }`,
		`$a = @(($n='b'))`,
		`$a = @(1, ($n='b'))`,
		`$x = $($n = 'b')`,
		`$x = ($n = 'b') + 'c'`,
		`if ($n='b') { }`,
		`while ($n='b') { break }`,
		`for ($n='b'; $false; ) { }`,
		`for ($i=0; $i -lt 1; $i++) { $n='b' }`,
		`switch (($n='b')) { default { } }`,
		`$true -and ($n = 'b')`,
		`$false -and ($n = 'b')`,
		`$false -or ($n = 'b')`,
		`($false) -and ($n = 'b')`,
		`($true) -and ($n = 'b')`,
		`$o.Set(($n='b'))`,
		`$o.Set(1, ($n='b'))`,
		`$o.Items[($n='b')]`,
		`$o.Set("$($n='b')")`,
		`Set-Content -Path:($n='b') x`,
		`Set-Content -Value ($n='b') f.txt`,
		`1,2 | % { ($n='b') }`,
		`echo x > ($n='b')`,
		`echo x > $($n='b')`,
		`echo x 2> ($n='b')`,
		// Values that deep nesting leaves unread are unknown.
		`echo ` + strings.Repeat(`$(`, 9) + `$n='b'` + strings.Repeat(`)`, 9),
		`$o.A(` + strings.Repeat(`$o.A(`, 9) + `($n='b')` + strings.Repeat(`)`, 10),
		// Code stele cannot read, run in this session: it may set any variable.
		`$ExecutionContext.InvokeCommand.InvokeScript($s)`,
		`[scriptblock]::Create($s).Invoke()`,
		`& ([scriptblock]::Create($s))`,
		`. ([scriptblock]::Create($s))`,
		`$sb = [scriptblock]::Create($s); . $sb`,
		`$sb = [ScriptBlock]::Create($s); $sb.Invoke()`,
		`$sb = { $global:n = 'b' }; $sb.InvokeReturnAsIs()`,
		`[System.Management.Automation.ScriptBlock]::Create($s)`,
		`$sb = { $n = 'b' }; $n = 'c'; . $sb`,
		`$sb = { $n = 'b' }; $n = 'c'; & $sb`,
		`$sb = { $n = 'b' }; $n = 'c'; Invoke-Command $sb`,
		`$sb = { $n = 'b' }; $n = 'c'; icm -ScriptBlock $sb`,
		`$sb = { $n = 'b' }; 1 | % $sb`,
		`$sb = { $n = 'b' }; $sb.Invoke()`,
		`$sb = { $n = 'b' }; $h = @{ k = $sb }; & $h.k`,
		`function f { $global:n = 'b' }; $n = 'c'; f`,
		`function f { $global:n = 'b' }; $n = 'c'; & f`,
		`function f { $global:n = 'b' }; $n = 'c'; . f`,
		`filter F { $global:n = 'b' }; $n = 'c'; 1 | F`,
		`function global:f { $global:n = 'b' }; $n = 'c'; F`,
		`Invoke-Command -FilePath x.ps1`,
		`Invoke-Command $sb`,
		`Invoke-Command -ScriptBlock $sb`,
		`icm -Session $s -ScriptBlock { 1 }`,
		`./setup.ps1`,
		`.\setup.ps1`,
		`.\setup`,
		`./setup`,
		`./sub/setup`,
		`C:\x\setup.ps1`,
		`setup.ps1`,
		`setup.ps1 -Name x`,
		`. ./setup.ps1`,
		`. .\setup.ps1`,
		`& ./setup.ps1`,
		`& 'C:\x\setup.ps1'`,
		`& "C:\x\setup.ps1"`,
		`. $q`,
		`& $q`,
		`. $PROFILE`,
		`& $q a`,
		`& $q -Name x`,
		`& (Join-Path $PSScriptRoot x.ps1)`,
		`. (Join-Path $PSScriptRoot x.ps1)`,
		`& "$PSScriptRoot\x.ps1"`,
		`& $env:X`,
		`& $cmd 1`,
		`$f = 'Set-Variable'; & $f n b`,
		`& (Get-Command Set-Variable) n b`,
		`Import-Module m`,
		`Import-Module ./m.psm1`,
		`Import-Module -Name $m`,
		`ipmo m`,
		`Import-PSSession $s`,
		`Add-PSSnapin x`,
		`Add-Type -TypeDefinition $c`,
		`Add-Type 'class X {}'`,
		`using module m`,
		`Set-Alias q Set-Variable; q n b`,
		`New-Alias q Set-Variable; q n b`,
		`sal q sv; q n b`,
		`Set-Item alias:q Set-Variable; q n b`,
		`Set-Item function:q 'Set-Variable n b'; q`,
		`${function:q} = { Set-Variable n b }; q`,
		`${alias:q} = 'Set-Variable'; q n b`,
		`Invoke-Expression $s`,
		`iex $s`,
		// A drive on variables: $n is b.
		`New-PSDrive -Name VV -PSProvider Variable -Root \ | Out-Null; Set-Item VV:\n b`,
		`New-PSDrive -Name VV -PSProvider Variable -Root \ | Out-Null; ${VV:n} = 'b'`,
		`ndr VV Variable \ | Out-Null; Set-Item VV:n b`,
		`ndr V Variable \ | Out-Null; Set-Item V:n b`,
		`mount VV Variable \ | Out-Null; cd VV:; Set-Item n b`,
		`ndr VV Variable \ | Out-Null; Remove-Item VV:n`,
		`ndr VV Variable \ | Out-Null; Rename-Item VV:q n`,
		`ndr VV Variable \ | Out-Null; New-Item VV:n -Value b -Force`,
		// By reference: [ref]$n is set through.
		`$r = [ref]$n; $r.Value = 'b'`,
		`f -x ([ref]$n)`,
		`f -x [ref]$n`,
		`f [ref] $n`,
		`$r = [ref] $n; $r.Value = 'b'`,
		`([ref]$n).Value = 'b'`,
		`[System.Management.Automation.PSReference]$n`,
		// A member named by a variable or a string may be Invoke.
		`$m = 'Invoke'; $sb = { 1 }; $sb.$m()`,
		`$sb = { 1 }; $sb.'Invoke'()`,
		`$sb = { 1 }; $sb."Invoke"()`,
		`$sb = { 1 }; $sb.('Inv'+'oke')()`,
		// Defaults that bind a variable for every command after them.
		`$PSDefaultParameterValues = @{ '*:OutVariable' = 'n' }; Get-Date`,
		`$PSDefaultParameterValues['*:OutVariable'] = 'n'; Get-Date`,
		`$PSDefaultParameterValues.Add('*:ov', 'n'); Get-Date`,
		// A command found by a path or a module that was changed may be a
		// script that sets a variable.
		`$env:PATH = "$PWD\bin;" + $env:PATH; go build`,
		`$env:Path += ';bin'; setup`,
		`$env:PSModulePath = 'x'; Get-Foo`,
		`Set-Item $u v; setup`,
		`[Environment]::SetEnvironmentVariable('PATH', 'x'); setup`,
		// An event's action runs when it fires: what it reads is not known.
		`Register-ObjectEvent $o x -Action { Set-Content $n x }`,
		`Register-EngineEvent PowerShell.Exiting -Action { $global:n = 'b' }`,
		// An operator on the variable: $n -= 1 makes an int of a string.
		`$n -= 1`,
		// Implicit variables: set by PowerShell, not by an assignment.
		`$_ = 'a'; 'b' | % { Set-Content $_ y }`,
	} {
		// Some set $n to 'a' themselves: they are about what follows.
		pre, use := `$n='a'; `, `; Set-Content $n x`
		command := pre + write + use
		got, unknown := PowerShellTargets(command, cwd)
		for _, g := range got {
			if g.Path == filepath.Join(cwd, "a") || g.Path == filepath.Join(cwd, "b") || g.Path == filepath.Join(cwd, "bb") || g.Path == filepath.Join(cwd, "5") || g.Path == filepath.Join(cwd, "6") {
				t.Errorf("PowerShellTargets(%q) = %v, unknown %d; $n is not known", command, got, unknown)
			}
		}
		if unknown == 0 {
			t.Errorf("PowerShellTargets(%q) = %v, unknown 0; want unknown", command, got)
		}
	}
	// The variable stays known where nothing writes it: $n is still a.
	want := []Target{{Path: filepath.Join(cwd, "a"), Kind: Redirect}}
	for _, write := range []string{
		`Get-Date`,
		`Get-Date | Out-Null`,
		`Get-Date -Format yyyy`,
		`Get-Date -ErrorAction Stop`,
		`Get-Date -Verbose`,
		`Get-Date -Format 'o'`,
		`$env:FOO = 'x'; go build`,
		`$env:GOFLAGS = '-mod=mod'; go test ./...`,
		`$x = Get-Item .`,
		`$o.Items.Add(1)`,
		`Get-Variable n -ValueOnly`,
		`Get-Variable -ValueOnly n`,
		`Get-Variable n -ValueOnly -Scope Global`,
		`(Get-Variable n -Va).Length`,
		`Get-Item variable:m`, // nothing
		`Get-Item $u`,
		`Get-ChildItem $dir`,
		`Get-ChildItem .`,
		`Get-ChildItem env:`,
		`Get-Item env:PATH`,
		`ls`,
		`$m = 'z'`,
		`$m, $o = 'z', 'y'`,
		`$script:m = 'z'`,
		`${variable:m} = 'z'`,
		`${function:g} = 1`, // sets alias state, nothing else
		`$m = 5; $m++`,
		`$n++`,
		`++$n`,
		`$n--`,
		`$x = $n`,
		`$x = "$n"`,
		`$x = "$($m = 'z')"`,
		`Write-Output $n`,
		`echo ($n)`,
		`echo $n`,
		`echo "$n"`,
		`echo ($m = 'z')`,
		`[void]($m = 'z')`,
		`$s = { 1 }`,
		`$s = { 1 }; $t = 2`,
		`function f { 1 }`,
		`function f { Set-Content other.txt x }`,
		`if ($true) { $m = 'z' }`,
		`'x' | Out-Null`,
		`1,2 | % { $_ + 1 }`,
		`1,2 | % -Process { $_ + 1 }`,
		`1,2 | Where-Object { $_ -gt 1 }`,
		`& git status`,
		`git status`,
		`go build ./...`,
		`dotnet build -v n`,
		`npm test -ev x`,
		`.\tool.exe`,
		`./run.cmd`,
		`./build.bat`,
		`C:\Windows\System32\whoami.exe`,
		`& 'C:\Program Files\Git\bin\git.exe' status`,
		`Microsoft.PowerShell.Utility\Get-Date`,
		`Microsoft.PowerShell.Management\Get-Item x`,
		`& Get-Date`,
		`. Get-Date`,
		`Write-Host -ForegroundColor Red hi`,
		`$ErrorActionPreference = 'Stop'`,
		`Set-StrictMode -Version Latest`,
		`Get-Command Set-Variable`,
		`Get-Help about_Variables`,
		`Get-Module`,
		`Get-Alias`,
		`[Math]::Max(1, 2)`,
		`[IO.Path]::Combine('x', 'y')`,
		`[string]::Join(',', 1, 2)`,
		`$o.Items[0]`,
		`$o.Items[$i]`,
		`$o.Foo('x')`,
		`'a b' -split ' '`,
		`'x' -match 'x'`,
		`ForEach ($i in 1,2) { }`,
		`foreach ($i in 1..2) { $m = $i }`,
		`New-Item -ItemType Directory other`,
		`Set-Content other.txt x`,
		`$env:FOO = 'x'`,
		`cd .`,
		`Push-Location .; Pop-Location`,
		`Start-Process notepad`,
		`Start-Sleep 1`,
		`Test-Path x`,
		`Select-String -Pattern x -Path y`,
		`Get-Content x -Wait`,
		`New-Variable m 'z'`,
		`Set-Variable m 'z'`,
		`Remove-Variable m`,
		`Clear-Variable m`,
		`Out-File other.txt -Append`,
		`Invoke-RestMethod http://x`,
		`Invoke-WebRequest http://x -OutFile other.txt`,
		`Invoke-Command { 1 }`,
		`icm -ScriptBlock { 1 }`,
		`Invoke-Command -ScriptBlock { 1 } -ArgumentList 1,2`,
		`Invoke-Command { 1 } -ArgumentList $n`,
		`Invoke-Expression 'Get-Date'`,
		`Import-Csv x.csv`,
		`Import-Clixml x.xml`,
	} {
		command := `$n='a'; ` + write + `; Set-Content $n x`
		got, unknown := PowerShellTargets(command, cwd)
		var last []Target
		for _, g := range got {
			if g == want[0] {
				last = append(last, g)
			}
		}
		if !cmp.Equal(last, want) {
			t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want %v", command, got, unknown, want)
		}
	}
}

// A variable that was typed, made read-only or constrained keeps its value
// when a later assignment fails: it is never known (#226, #228).
func TestPowerShellHiddenImplicit(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	// $_, $args and the others are set by PowerShell. Checked: $_ = 'a' ; 'b' | % { $_ } is b.
	for _, command := range []string{
		`$_ = 'a'; 'b' | % { Set-Content $_ y }`,
		`$PSItem = 'a'; 'b' | % { Set-Content $PSItem y }`,
		`$args = 'a'; Set-Content $args y`,
		`$input = 'a'; Set-Content $input y`,
		`$matches = 'a'; 'b' -match 'b'; Set-Content $matches y`,
		`$PID = 'a'; Set-Content $PID y`,
		`$PSScriptRoot = 'a'; Set-Content $PSScriptRoot y`,
		`$Error = 'a'; Set-Content $Error y`,
	} {
		got, unknown := PowerShellTargets(command, cwd)
		for _, g := range got {
			if g.Path == filepath.Join(cwd, "a") {
				t.Errorf("PowerShellTargets(%q) = %v, unknown %d; the variable is not known", command, got, unknown)
			}
		}
		if unknown == 0 {
			t.Errorf("PowerShellTargets(%q) = %v, unknown 0; want unknown", command, got)
		}
	}
	// An ordinary name stays known.
	got, unknown := PowerShellTargets(`$arg = 'a'; Set-Content $arg y`, cwd)
	if want := []Target{{Path: filepath.Join(cwd, "a"), Kind: Redirect}}; !cmp.Equal(got, want) || unknown != 0 {
		t.Errorf("$arg: %v, unknown %d; want %v", got, unknown, want)
	}
}

// A function's body, or a script block kept in a variable, runs when it is
// called. What it reads is not what is known where it is written, and the
// directory it changes is not changed there (#228).
func TestPowerShellDeferredBlocks(t *testing.T) {
	env(t, map[string]string{"FOO": "from-env"})
	cwd := t.TempDir()
	for _, command := range []string{
		// Checked: the file written is b, in the folder called into.
		`$n='a'; function f { Set-Content $n x }; $n='b'; f`,
		`$n='a'; filter f { Set-Content $n x }; $n='b'; 1 | f`,
		`$n='a'; $s = { Set-Content $n x }; $n='b'; & $s`,
		`$n='a'; $s = { Set-Content $n x }; $n='b'; . $s`,
		`$n='a'; function f { Set-Content "$n.txt" x }; f`,
		`function f { Set-Content $env:FOO x }; $env:FOO = 'y'; f`,
		`function f { Set-Content $env:FOO x }; f`,
		`function f { Set-Content ~/x x }; f`,
		`function f { Set-Content $PWD x }; f`,
		`function f { Set-Content (Join-Path $PWD x) y }; f`,
	} {
		got, unknown := PowerShellTargets(command, cwd)
		for _, g := range got {
			if strings.Contains(g.Path, "from-env") || g.Path == filepath.Join(cwd, "a") || g.Path == filepath.Join(cwd, "a.txt") {
				t.Errorf("PowerShellTargets(%q) = %v, unknown %d; a value read in the body is not known", command, got, unknown)
			}
		}
		if unknown == 0 {
			t.Errorf("PowerShellTargets(%q) = %v, unknown 0; want unknown", command, got)
		}
	}
	// A cd in the body is made when it is called: the folder after it is not
	// the body's.
	for _, command := range []string{
		`function f { cd sub }; Set-Content a.txt x; f`,
		`function f { Set-Location sub }; Set-Content a.txt x`,
		`$s = { cd sub }; Set-Content a.txt x`,
		`function f { cd sub }; f; Set-Content a.txt x`,
		`function f { Set-Content a.txt x }; cd sub; f`,
		`function f { Set-Content a.txt x }; f`,
		`function f { 1 }; $s = { 1 }; . ./x.ps1; Set-Content a.txt x`,
	} {
		got, unknown := PowerShellTargets(command, cwd)
		for _, g := range got {
			if g.Path == filepath.Join(cwd, "sub", "a.txt") || (strings.HasSuffix(command, "Set-Content a.txt x") && strings.Contains(command, "x.ps1") && g.Path == filepath.Join(cwd, "a.txt")) {
				t.Errorf("PowerShellTargets(%q) = %v, unknown %d; the folder is not known", command, got, unknown)
			}
		}
	}
	abs := filepath.Join(cwd, "abs.txt")
	// Its own writes by a path that is written out are targets, and what is
	// written after it is read as before.
	for _, tc := range []struct {
		cmd  string
		want []string
	}{
		{`function f { Set-Content ` + abs + ` x }; Set-Content a.txt y`, []string{"abs.txt", "a.txt"}},
		{`$s = { Set-Content ` + abs + ` x }; Set-Content a.txt y`, []string{"abs.txt", "a.txt"}},
		{`function f { Set-Content ` + abs + ` x }; $n='a'; Set-Content $n y`, []string{"abs.txt", "a"}},
		{`$n='a'; if ($true) { Set-Content $n x }`, []string{"a"}},
		{`$n='a'; 1 | % { Set-Content $n x }`, []string{"a"}},
		{`$n='a'; & { Set-Content $n x }`, []string{"a"}},
		{`$n='a'; Invoke-Command { Set-Content $n x }`, []string{"a"}},
		{`$n='a'; $h = @{ k = 1 }; Set-Content $n x`, []string{"a"}},
		{`$n='a'; foreach ($i in 1,2) { Set-Content $n x }`, []string{"a"}},
	} {
		got, _ := PowerShellTargets(tc.cmd, cwd)
		var want []Target
		for _, w := range tc.want {
			want = append(want, Target{Path: filepath.Join(cwd, w), Kind: Redirect})
		}
		if !cmp.Equal(got, want) {
			t.Errorf("PowerShellTargets(%q) = %v; want %v", tc.cmd, got, want)
		}
	}
}

// An environment variable the command writes in a way stele cannot follow, by
// code it cannot read, is unknown, BASH_ENV included: a bash -c in the
// command sources it first, and it may set IFS or a glob option (#223, #226,
// #228). The bash script is read with IFS unknown, so its unquoted expansion
// is not seen as a path.
func TestPowerShellHiddenEnvWrites(t *testing.T) {
	env(t, map[string]string{})
	dir := t.TempDir()
	const use = `; bash -c 'Y=axb; rm $Y'`
	for _, command := range []string{
		`$ExecutionContext.InvokeProvider.Item.Set('env:BASH_ENV','./e.sh')` + use,
		`$ExecutionContext.InvokeProvider.Item.Set($n,'./e.sh')` + use,
		`$ExecutionContext.SessionState.InvokeProvider.Item.Set('env:BASH_ENV','./e.sh')` + use,
		`$ExecutionContext.InvokeCommand.InvokeScript($s)` + use,
		`$ExecutionContext.InvokeCommand.InvokeScript('$env:BASH_ENV = "x"')` + use,
		`[scriptblock]::Create($s).Invoke()` + use,
		`[scriptblock]::Create('$env:BASH_ENV = "x"').Invoke()` + use,
		`& ([scriptblock]::Create($s))` + use,
		`. ([scriptblock]::Create($s))` + use,
		`$sb = [scriptblock]::Create($s); & $sb` + use,
		`$sb = { $env:BASH_ENV = 'x' }; & $sb` + use,
		`$sb = { $env:BASH_ENV = 'x' }; & $sb` + use,
		`$sb = { $env:BASH_ENV = 'x' }; . $sb` + use,
		`$sb = { 1 }; $sb.Invoke()` + use,
		`$sb = { 1 }; Invoke-Command $sb` + use,
		`$sb = { 1 }; Invoke-Command -ScriptBlock $sb` + use,
		`$sb = { 1 }; icm $sb` + use,
		`Invoke-Command -FilePath ./x.ps1` + use,
		`./setup.ps1` + use,
		`.\setup.ps1` + use,
		`. ./setup.ps1` + use,
		`. .\setup.ps1` + use,
		`& ./setup.ps1` + use,
		`& .\setup.ps1` + use,
		`& 'C:\x\setup.ps1'` + use,
		`C:\x\setup.ps1` + use,
		`./setup` + use,
		`.\setup` + use,
		`setup.ps1` + use,
		`. $q` + use,
		`& $q` + use,
		`& $q a b` + use,
		`. $PROFILE` + use,
		`& (Get-Command x)` + use,
		`& "$dir\setup.ps1"` + use,
		`Import-Module m` + use,
		`Import-Module ./m.psm1` + use,
		`Import-Module -Name $m -Force` + use,
		`ipmo m` + use,
		`Import-PSSession $s` + use,
		`Add-Type -TypeDefinition $c` + use,
		`Add-Type -TypeDefinition 'public class X { public static void S() { System.Environment.SetEnvironmentVariable("BASH_ENV","x"); } }'; [X]::S()` + use,
		`Add-PSSnapin x` + use,
		`using module m` + use,
		`New-Object -ComObject WScript.Shell` + use,
		`$sh = New-Object -ComObject WScript.Shell; $sh.Environment('Process').Item('BASH_ENV') = 'x'` + use,
		`$Host.Runspace.SessionStateProxy.InvokeCommand.InvokeScript($s)` + use,
		`[Runspace]::DefaultRunspace.SessionStateProxy.PSVariable.Set('x','y')` + use,
		`[powershell]::Create().AddScript($s).Invoke()` + use,
		`[System.Management.Automation.PowerShell]::Create()` + use,
		`[Reflection.Assembly]::LoadFrom($p)` + use,
		`[System.Reflection.Assembly]::Load($b)` + use,
		`[Activator]::CreateInstance($t)` + use,
		`$f = 'Set-Item'; & $f ('env:'+'BASH_ENV') x` + use,
		`function f { $env:BASH_ENV = 'x' }; f` + use,
		`function f { $env:BASH_ENV = 'x' }; f` + use,
		`function F { $env:BASH_ENV = 'x' }; f` + use,
		`function global:f { $env:BASH_ENV = 'x' }; f` + use,
		`Set-Alias q Set-Item; q env:BASH_ENV x` + use,
		`sal q Set-Item; q env:BASH_ENV x` + use,
		`sal q Set-Item; q` + use,
		`New-Alias q Set-Item; q a b` + use,
		`Set-Item alias:q Set-Item; q a b` + use,
		`${alias:q} = 'Set-Item'; q a b` + use,
		`Invoke-Expression $s` + use,
		// A drive on the environment, by any name.
		`New-PSDrive -Name EV -PSProvider Environment -Root \ | Out-Null; Set-Item EV:BASH_ENV ./e.sh` + use,
		`New-PSDrive -Name EV -PSProvider Environment -Root \ | Out-Null; Set-Item EV:\BASH_ENV ./e.sh` + use,
		`ndr E Environment \ | Out-Null; Set-Item E:BASH_ENV x` + use,
		`ndr EV Environment \ | Out-Null; cd EV:; Set-Item BASH_ENV x` + use,
		`mount EV Environment \ | Out-Null; ${EV:BASH_ENV} = 'x'` + use,
		`ndr EV Environment \ | Out-Null; Remove-Item EV:BASH_ENV` + use,
		`ndr EV Environment \ | Out-Null; New-Item EV:BASH_ENV -Value x` + use,
		`ndr EV Environment \ | Out-Null; Set-Content EV:BASH_ENV x` + use,
		// The variable and the output names the environment.
		`$env:BASH_ENV, $x = 'a', 'b'` + use,
		`${env:BASH_ENV}, $x = 'a', 'b'` + use,
		`($env:BASH_ENV) = 'a'` + use,
		// A write in an argument.
		`echo ($env:BASH_ENV = './e.sh')` + use,
		`echo $($env:BASH_ENV = './e.sh')` + use,
		`echo "$($env:BASH_ENV = './e.sh')"` + use,
		`[IO.File]::WriteAllText(($env:BASH_ENV='./e.sh'),'x')` + use,
		`$o.Set(($env:BASH_ENV = 'x'))` + use,
		`if ($env:BASH_ENV = 'x') { }` + use,
		`$true -and ($env:BASH_ENV = 'x')` + use,
		`'a' | % { $env:BASH_ENV = 'x' }` + use,
		`$n = 'BASH_ENV'; Set-Item "env:$($n)" x` + use,
		`Set-Item "env:$($u)" x` + use,
		`Set-Item ("env:" + "$($u)") x` + use,
		`Set-Item env:$(Get-Name) x` + use,
	} {
		got, unknown := PowerShellTargets(command, dir)
		for _, g := range got {
			if g.Path == filepath.Join(dir, "axb") {
				t.Errorf("PowerShellTargets(%q) = %v, unknown %d; $Y is not known", command, got, unknown)
			}
		}
		if unknown == 0 {
			t.Errorf("PowerShellTargets(%q) = %v, unknown 0; want unknown", command, got)
		}
	}
	// Others leave the script's expansions known.
	want := []Target{{Path: filepath.Join(dir, "axb"), Kind: Remove}}
	for _, command := range []string{
		`Get-Date` + use,
		`$env:FOO = 'x'` + use,
		`echo ($env:FOO = 'x')` + use,
		`echo $($env:FOO = 'x')` + use,
		`function f { 1 }` + use,
		`function f { 1 }; f` + use,
		`$sb = { 1 }; & $sb` + use,
		`function f { $env:FOO = 'x' }` + use,
		`$sb = { 1 }` + use,
		`$sb = { $env:FOO = 'x' }` + use,
		`Invoke-Command { 1 }` + use,
		`icm -ScriptBlock { $env:FOO = 'x' }` + use,
		`./tool.exe` + use,
		`.\tool.cmd` + use,
		`.\tool.bat` + use,
		`& git status` + use,
		`git status` + use,
		`go build` + use,
		`Microsoft.PowerShell.Utility\Get-Date` + use,
		`Get-Variable n -ValueOnly` + use,
		`ndr EV Environment \ | Out-Null; Set-Item ('env:'+'FOO') x` + use,
		`ndr EV Environment \ | Out-Null; Get-Item EV:FOO` + use,
		`New-Object -TypeName System.Text.StringBuilder` + use,
		`Get-Date -OutVariable n` + use,
		`Get-Date -ov n` + use,
		`[Math]::Max(1, 2)` + use,
		`[Environment]::GetEnvironmentVariable('FOO')` + use,
		`Import-Csv x.csv` + use,
	} {
		got, unknown := PowerShellTargets(command, dir)
		var extra []Target
		for _, g := range got {
			if g.Path == want[0].Path {
				extra = append(extra, g)
			}
		}
		if !cmp.Equal(extra, want) {
			t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want %v", command, got, unknown, want)
		}
	}
}

// Code stele cannot read, run in this session, may change the directory too:
// a relative path after it is not known.
func TestPowerShellOpaqueDirectory(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	for _, command := range []string{
		`./setup.ps1; Set-Content a.txt x`,
		`. $q; Set-Content a.txt x`,
		`Import-Module m; Set-Content a.txt x`,
		`$ExecutionContext.SessionState.Path.SetLocation($d); Set-Content a.txt x`,
		`Invoke-Expression $s; Set-Content a.txt x`,
		`Push-Location sub; ./setup.ps1; Pop-Location; Set-Content a.txt x`,
	} {
		got, unknown := PowerShellTargets(command, cwd)
		if len(got) != 0 || unknown == 0 {
			t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want none, unknown", command, got, unknown)
		}
	}
	// An absolute path is still read; a command that is not code stays known.
	abs := filepath.Join(cwd, "abs.txt")
	if got, _ := PowerShellTargets(`./setup.ps1; Set-Content `+abs+` x`, cwd); len(got) != 1 || got[0].Path != abs {
		t.Errorf("absolute after a script: %v", got)
	}
	if got, unknown := PowerShellTargets(`git status; Set-Content a.txt x`, cwd); len(got) != 1 || unknown != 0 {
		t.Errorf("after git: %v, unknown %d", got, unknown)
	}
}

// A file written as a variable of the drive of a disk: ${C:\x} = 'a' is a
// Set-Content (#228).
func TestPowerShellFileVariable(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	path := filepath.Join(cwd, "x.txt")
	for _, command := range []string{
		"${" + path + "} = 'a'",
		"${" + path + "} += 'a'",
		"${" + path + "} = 'a'; $n = 1",
	} {
		got, unknown := PowerShellTargets(command, cwd)
		if want := []Target{{Path: path, Kind: Redirect}}; !cmp.Equal(got, want) || unknown != 0 {
			t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want %v", command, got, unknown, want)
		}
	}
	for _, command := range []string{
		`${env:FOO} = 'a'`,
		`${variable:n} = 'a'`,
		`${function:f} = { 1 }`,
		`${global:n} = 'a'`,
		`${x.txt} = 'a'`,
		`$n = 'a'`,
	} {
		if got, _ := PowerShellTargets(command, cwd); len(got) != 0 {
			t.Errorf("PowerShellTargets(%q) = %v; want none", command, got)
		}
	}
}

// Reading a statement's words for hidden writes costs the length of the
// command, however it is nested: $(...) and method arguments inside one
// another, groups in groups, and many statements that forget everything.
func TestPowerShellHiddenWork(t *testing.T) {
	env(t, map[string]string{})
	n := 40000
	for name, command := range map[string]string{
		"sub-expressions":     "echo " + strings.Repeat("$(", n) + "1" + strings.Repeat(")", n),
		"method arguments":    "$o." + strings.Repeat("A($o.", n/2) + "B(1" + strings.Repeat(")", n/2+1),
		"groups":              "echo " + strings.Repeat("(", n) + "1" + strings.Repeat(")", n),
		"groups in strings":   strings.Repeat(`echo "$(`, n/8) + "1" + strings.Repeat(`)"`, n/8),
		"assignments":         strings.Repeat("$a = ($a = ($a = ($a = 1)))\n", n/30),
		"head groups":         strings.Repeat("(", n) + "$n = 1" + strings.Repeat(")", n),
		"statements groups":   strings.Repeat("echo (1) $(2) ($(3));", n/20),
		"opaque":              strings.Repeat("$ExecutionContext.x; ./a.ps1; Import-Module m; & $q;", n/50),
		"variables forgotten": strings.Repeat("$a1 = 'x'; Get-Date -ov a1; ", n/30),
		"params":              strings.Repeat("Get-Date -ov a -ev b -wv c -iv d -pv e -sv f;", n/50),
		"functions":           strings.Repeat("function f { 1 }; f;", n/20),
		"blocks":              strings.Repeat("$s = { 1 }; & $s;", n/20),
		"blocks nested":       strings.Repeat("$s = { ", n/8) + "1" + strings.Repeat(" }", n/8),
		"drives":              strings.Repeat("ndr V Variable \\; Set-Item V:n 1;", n/40),
		"get-variable":        strings.Repeat("(Get-Variable n).Value = 1;", n/30),
	} {
		start := time.Now()
		PowerShellTargets(command, "/w")
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("%s (%d bytes): took %v", name, len(command), d)
		}
	}
	_ = fmt.Sprint
}

// cd .. is no member call: it moves, and what is known stays known.
func TestPowerShellParentDirectoryIsNotOpaque(t *testing.T) {
	env(t, map[string]string{})
	cwd := filepath.Join(t.TempDir(), "sub")
	got, unknown := PowerShellTargets(`$n='a'; cd ..; Set-Content $n x`, cwd)
	if want := []Target{{Path: filepath.Join(filepath.Dir(cwd), "a"), Kind: Redirect}}; !cmp.Equal(got, want) || unknown != 0 {
		t.Errorf("%v, unknown %d; want %v", got, unknown, want)
	}
}

// Code stele cannot read keeps the folder when it cannot move it, and when it
// can, a relative path written after it is Over, not dropped unseen (D102).
func TestPowerShellFolderAfterOpaqueCode(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	a := filepath.Join(cwd, "a.go")
	abs := filepath.Join(cwd, "abs.txt")
	for _, c := range []struct {
		name, cmd string
		kept      bool // the folder is known: a.go is the target
		over      bool
	}{
		// Code that cannot move the folder.
		{"PATH idiom", `$env:PATH += ';x'; go build; Set-Content a.go x`, true, false},
		{"PATH rebuilt", `$env:Path = [System.Environment]::GetEnvironmentVariable('Path','Machine') + ';' + [System.Environment]::GetEnvironmentVariable('Path','User'); npm test; Set-Content a.go x`, true, false},
		{"PATH, an exe", `$env:PATH += ';x'; tool.exe; Set-Content a.go x`, true, false},
		{"PSModulePath, a program", `$env:PSModulePath = 'x'; git status; Set-Content a.go x`, true, false},
		{"a cmdlet of PowerShell", `$env:PATH += ';x'; Get-Date; Set-Content a.go x`, true, false},
		{"$ExecutionContext named", `Write-Host $ExecutionContext; Set-Content a.go x`, true, false},
		{"an Automation type named", `$p = [System.Management.Automation.PSCredential]::Empty; Set-Content a.go x`, true, false},
		{"Add-Type", `Add-Type -AssemblyName System.Web; Set-Content a.go x`, true, false},
		{"a function that moves nothing", `function f { 'x' }; f; Set-Content a.go x`, true, false},
		{"a block that moves nothing", `$sb = { go vet }; & $sb; Set-Content a.go x`, true, false},
		{"a function that calls one", `function g { 1 }; function f { g }; f; Set-Content a.go x`, true, false},
		// Code that may move it.
		{"PATH, a name that may be a script", `$env:PATH += ';x'; build; Set-Content a.go x`, false, true},
		{"PSModulePath, a cmdlet that loads", `$env:PSModulePath = 'x'; Get-Foo; Set-Content a.go x`, false, true},
		{"a script", `./build.ps1; Set-Content a.go x`, false, true},
		{"a script, dot-sourced", `. ./env.ps1; Set-Content a.go x`, false, true},
		{"Import-Module", `Import-Module foo; Set-Content a.go x`, false, true},
		{"iex of text", `iex $s; Set-Content a.go x`, false, true},
		{"& a variable", `& $q; Set-Content a.go x`, false, true},
		{"a script block made from text", `[scriptblock]::Create($s).Invoke(); Set-Content a.go x`, false, true},
		{"a member of $ExecutionContext", `$ExecutionContext.SessionState.Path.SetLocation($d); Set-Content a.go x`, false, true},
		{"a function that moves", `function f { cd sub }; f; Set-Content a.go x`, false, true},
		{"a function that calls a script", `function f { ./x.ps1 }; f; Set-Content a.go x`, false, true},
		{"a block that moves", `$sb = { Set-Location sub }; & $sb; Set-Content a.go x`, false, true},
		{"deeper than stele reads", `Write-Host ` + strings.Repeat("$(", 9) + `1` + strings.Repeat(")", 9) + `; Set-Content a.go x`, false, true},
		// A relative path in a body is placed where it is written, while the
		// folder is known and no body moves it; moving it after asks.
		{"a relative write in a body", `function f { Set-Content a.go x }; f`, true, false},
		{"a body's write, then a cd", `function f { Set-Content a.go x }; cd sub; f`, true, true},
		{"a body's write, then Push-Location", `function f { Set-Content a.go x }; Push-Location sub; f`, true, true},
		{"a body's write, then a body that moves", `function f { Set-Content a.go x }; function g { cd sub }; g`, true, true},
		{"a body's write, then a script", `function f { Set-Content a.go x }; ./x.ps1`, true, true},
		{"a body that moves, then a body's write", `function g { cd sub }; function f { Set-Content a.go x }; f`, false, true},
		{"an event's action", `Register-ObjectEvent $o e -Action { Set-Content a.go x }`, false, true},
		// Variables assigned after code stele cannot read are known.
		{"a script, then a variable", `. ./env.ps1; $f='a.go'; Set-Content $f x`, false, true},
		{"a script, then $PWD", `. ./env.ps1; Set-Content $PWD/a.go x`, false, true},
		{"PATH, a program, then a variable", `$env:PATH += ';x'; go build; $f='a.go'; Set-Content $f x`, true, false},
		{"a variable, PATH, a program", `$f='a.go'; $env:PATH += ';x'; go build; Set-Content $f x`, true, false},
		{"PATH, a program, then $PWD", `$env:PATH += ';x'; go build; Set-Content $PWD/a.go x`, true, false},
		{"Add-Type -AssemblyName, then a variable", `Add-Type -AssemblyName System.Web; $f='a.go'; Set-Content $f x`, true, false},
		{"Add-Type code, then a variable", `Add-Type -TypeDefinition $c; $f='a.go'; Set-Content $f x`, false, true},
		{"a script, then a variable of a full path", `. ./env.ps1; $f='` + abs + `'; Set-Content $f y`, false, true},
		{"Import-Module, then a variable of a full path", `Import-Module foo; $f='` + abs + `'; Set-Content $f y`, false, true},
		{"Add-Type code, then a variable of a full path", `Add-Type -TypeDefinition $c; $f='` + abs + `'; Set-Content $f y`, false, true},
		{"a function, then a variable of a full path", `function f {'x'}; f; $f='` + abs + `'; Set-Content $f y`, false, false},
		{"Add-Type code, then an unknown variable", `Add-Type -TypeDefinition $c; Set-Content $f x`, false, true},
		{"a function, then a variable", `function f {'x'}; f; $f='a.go'; Set-Content $f x`, true, false},
		{"a function that sets a variable, then a variable", `function f { $g = 1 }; f; $f='a.go'; Set-Content $f x`, true, false},
		{"a function that sets a variable, a known one", `$f='a.go'; function g { $f = 'b' }; g; Set-Content $f x`, false, true},
		// Code that was lost to, then the folder.
		{"Pop-Location after a script", `. ./env.ps1; Push-Location ` + cwd + `; Pop-Location; Set-Content a.go x`, false, true},
		{"a cd to a variable, then a relative path", `cd $u; Set-Content a.go x`, false, true}, // D113
		{"a nested bash after a script", `. ./env.ps1; bash -c 'echo x > a.go'`, false, true},
		{"a nested cmd after a script", `. ./env.ps1; cmd /c "echo x > a.go"`, false, true},
		{"a nested powershell after a script", `. ./env.ps1; powershell -c "Set-Content a.go x"`, false, true},
		{"iex of a literal after a script", `. ./env.ps1; iex "Set-Content a.go x"`, false, true},
	} {
		res := ReadPowerShell(c.cmd, cwd)
		var found bool
		for _, g := range res.Targets {
			if g.Path == a {
				found = true
			}
		}
		if found != c.kept || res.Over != c.over {
			t.Errorf("%s: %q: targets %v, over %v; want a.go %v, over %v", c.name, c.cmd, res.Targets, res.Over, c.kept, c.over)
		}
	}
	// No relative path afterwards, nothing to ask for; an absolute one is read.
	for _, c := range []struct {
		name, cmd string
		targets   int
	}{
		{"a script, nothing after", `./build.ps1`, 0},
		{"a script, then an absolute path", `./build.ps1; Set-Content ` + abs + ` x`, 1},
		{"PATH, nothing written", `$env:PATH += ';x'; go build`, 0},
		{"PATH, an unknown name, nothing written", `$env:PATH += ';x'; build`, 0},
		{"a script, then a read", `./build.ps1; Get-Content a.go`, 0},
		{"Import-Module, then an absolute path", `Import-Module m; Remove-Item ` + abs, 1},
	} {
		res := ReadPowerShell(c.cmd, cwd)
		if res.Over || len(res.Targets) != c.targets {
			t.Errorf("%s: %q: targets %v, over %v; want %d targets, not over", c.name, c.cmd, res.Targets, res.Over, c.targets)
		}
	}
	// The folder is known again after a cd to an absolute path.
	if res := ReadPowerShell(`./build.ps1; cd `+cwd+`; Set-Content a.go x`, cwd); res.Over || len(res.Targets) != 1 || res.Targets[0].Path != a {
		t.Errorf("after cd to an absolute path: %v, over %v", res.Targets, res.Over)
	}
}
