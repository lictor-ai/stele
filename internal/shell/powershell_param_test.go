package shell

import (
	"path/filepath"
	"testing"
)

// A write whose target a parameter gives is not the one written (D105): the
// statements after param(…) are read, a script block's body is read as a
// function's is, and a target that depends on a parameter asks, in a new
// process (Codex) and in a session (Claude Code's PowerShell tool) alike.
type paramCase struct {
	name, cmd string
	want      []string // placed targets, relative to the folder
	over      bool     // the command is not read in full: the hook asks
}

func runParamCases(t *testing.T, cases []paramCase) {
	t.Helper()
	cwd := t.TempDir()
	for _, c := range cases {
		for _, mode := range []struct {
			name    string
			netKnow bool
		}{{"codex", true}, {"session", false}} {
			t.Run(c.name+"/"+mode.name, func(t *testing.T) {
				r := ReadPowerShellIn(c.cmd, cwd, mode.netKnow)
				var got []string
				for _, tg := range r.Targets {
					got = append(got, tg.Path)
				}
				var want []string
				for _, w := range c.want {
					want = append(want, filepath.Join(cwd, w))
				}
				if len(got) != len(want) {
					t.Fatalf("targets = %v, want %v (unknown %d, over %v)", got, want, r.Unknown, r.Over)
				}
				for i := range got {
					if got[i] != want[i] {
						t.Fatalf("targets = %v, want %v", got, want)
					}
				}
				if r.Over != c.over {
					t.Errorf("over = %v, want %v (unknown %d)", r.Over, c.over, r.Unknown)
				}
			})
		}
	}
}

// param(…) as a command's first statement: the command is run with nothing
// passed, so a parameter is its default, or $null (Windows PowerShell 5.1).
func TestPowerShellTopLevelParam(t *testing.T) {
	runParamCases(t, []paramCase{
		// Every statement after param(…) is read, however it is written.
		{"same line", `param($o) Set-Content $o x`, nil, true},
		{"semicolon", `param($o); Set-Content $o x`, nil, true},
		{"newline", "param($o)\nSet-Content $o x", nil, true},
		{"newline, crlf", "param($o)\r\nSet-Content $o x", nil, true},
		{"literal, same line", `param($o) Set-Content secret.go x`, []string{"secret.go"}, false},
		{"literal, semicolon", `param($o); Set-Content secret.go x`, []string{"secret.go"}, false},
		{"literal, newline", "param($o)\nSet-Content secret.go x", []string{"secret.go"}, false},
		{"a literal after a parameter written", `param($o) Set-Content secret.go $o`, []string{"secret.go"}, false},
		{"a redirection", `param($o) 'x' > $o`, nil, true},
		{"a literal redirection", `param($o) 'x' > secret.go`, []string{"secret.go"}, false},
		{"several statements", `param($o); Set-Content a.go x; Set-Content $o y`, []string{"a.go"}, true},
		// A default that is a string is the value; any other is not placed.
		{"a default string", `param($o = 'd.go') Set-Content $o x`, []string{"d.go"}, false},
		{"a default string, double quoted", `param($o = "d.go"); Set-Content $o x`, []string{"d.go"}, false},
		{"a default string, several lines", "param(\n  $a,\n  $o = 'd.go'\n)\nSet-Content $o x", []string{"d.go"}, false},
		{"two defaults", `param($o = 'a.go', $p = 'b.go') Set-Content $p x`, []string{"b.go"}, false},
		{"one with no default", `param($o = 'a.go', $p) Set-Content $p x`, nil, true},
		{"the other has one", `param($o = 'a.go', $p) Set-Content $o x`, []string{"a.go"}, false},
		{"a default that is a variable", `param($o = $env:TEMP) Set-Content $o x`, nil, true},
		{"a default that is a command", `param($o = (Get-Date)) Set-Content $o x`, nil, true},
		{"a typed one", `param([string]$o = 'd.go') Set-Content $o x`, nil, true},
		{"an array default", `param($o = 'a.go', 'b.go') Set-Content $o x`, nil, true},
		{"a string joined", `param($o = 'a' + '.go') Set-Content $o x`, nil, true},
		{"set after, to a string", `param($o); $o = 'e.go'; Set-Content $o x`, []string{"e.go"}, false},
		{"set after, from a parameter", `param($o); $d = $o; Set-Content $d x`, nil, true},
		{"a member", `param($o) Set-Content $o.FullName x`, nil, true},
		{"a string", `param($o) Set-Content "$o.go" x`, nil, true},
		{"a group", `param($o) Set-Content ($o + '.go') x`, nil, true},
		{"-LiteralPath", `param($o) Set-Content -LiteralPath $o -Value x`, nil, true},
		{"Remove-Item", `param($o) Remove-Item $o`, nil, true},
		{"Copy-Item, the destination", `param($o) Copy-Item a.go $o`, []string{}, true},
		{"New-Item -Name", `param($o) New-Item -Path . -Name $o`, nil, true},
		{"a .NET path", `param($o) [IO.File]::WriteAllText($o,'x')`, nil, true},
		{"a nested bash", `param($o) bash -c "echo x > $o"`, nil, true},
		{"a nested cmd", `param($o) cmd /c "echo x > $o"`, nil, true},
		{"a nested powershell", `pwsh -c 'param($o) Set-Content $o x'`, nil, true},
		{"a nested powershell, a default", `pwsh -c 'param($o = "n.go") Set-Content $o x'`, []string{"n.go"}, false},
		{"a cd to one, then a relative path", `param($d) cd $d; Set-Content a.go x`, nil, true},
		{"a cd to a default, then a relative path", `param($d = 'sub') cd $d; Set-Content a.go x`, []string{filepath.Join("sub", "a.go")}, false},
		// A parameter that is read, not written, asks nothing.
		{"a parameter as the value", `param($o) Set-Content out.txt $o`, []string{"out.txt"}, false},
		{"a parameter read", `param($o) Write-Host $o`, nil, false},
		{"a parameter piped", `param($o); $o | Set-Content out.txt`, []string{"out.txt"}, false},
		{"param alone", `param($o)`, nil, false},
		{"param, a program", `param($o); go test ./...`, nil, false},
		// Attributes before it.
		{"an attribute, same line", `[CmdletBinding()]param($o) Set-Content $o x`, nil, true},
		{"an attribute, its own line", "[CmdletBinding()]\nparam($o)\nSet-Content $o x", nil, true},
		{"an attribute, its own line, a default", "[CmdletBinding()]\nparam($o = 'd.go')\nSet-Content $o x", []string{"d.go"}, false},
		{"an attribute, a space, a literal", `[CmdletBinding()] param($o) Set-Content secret.go x`, []string{"secret.go"}, false},
		{"an attribute, a space", `[CmdletBinding()] param($o) Set-Content $o x`, nil, true},
		{"an alias attribute, a literal", `[Alias('x')] param() Set-Content secret.go x`, []string{"secret.go"}, false},
		{"two attributes, a space", `[CmdletBinding()][OutputType([string])] param($o) Set-Content secret.go x`, []string{"secret.go"}, false},
		{"an attribute, a space, a default", `[CmdletBinding()] param($o = 'd.go') Set-Content $o x`, []string{"d.go"}, false},
		{"in a function, an attribute, a space", `function f { [CmdletBinding()] param($o) Set-Content secret.go x }; f`, []string{"secret.go"}, false},
		{"in a function, an OutputType", `function f { [OutputType([string])] param($o) Set-Content $o x }; f a`, nil, true},
		{"run in place, an attribute, a space", `& { [CmdletBinding()] param() Set-Content secret.go x }`, []string{"secret.go"}, false},
		{"kept, an attribute, a space", `$sb = { [CmdletBinding()] param($o) Set-Content $o x }; & $sb a.go`, nil, true},
		{"kept, an attribute, a space, a literal", `$sb = { [CmdletBinding()] param($o) Set-Content secret.go x }; & $sb a.go`, []string{"secret.go"}, false},
		{"an attribute, a literal",`[CmdletBinding()]param($o) Set-Content secret.go x`, []string{"secret.go"}, false},
		// Not the first statement: param is no command, and the variable keeps its value.
		// stele does not follow the value across it: a target made of it asks.
		{"not first, an earlier value", `$o = 'b.go'; param($o = 'd.go'); Set-Content $o x`, nil, true},
		{"not first, the default is not used", `$x = 1; param($o = 'd.go') Set-Content $o x`, nil, true},
		{"not first, a literal", `$x = 1; param($o); Set-Content secret.go x`, []string{"secret.go"}, false},
	})
}

// A script block that starts with param(…) is read as a function's body is:
// where it is written, its relative paths placed there and flagged, and a
// target a parameter gives not placed.
func TestPowerShellParamScriptBlock(t *testing.T) {
	runParamCases(t, []paramCase{
		{"kept, called", `$sb = { param($o) Set-Content $o x }; & $sb a.go`, nil, true},
		{"kept, a literal", `$sb = { param($o) Set-Content secret.go x }; & $sb a.go`, []string{"secret.go"}, false},
		{"kept, a literal, then the folder moves", `$sb = { param($o) Set-Content secret.go x }; cd sub; & $sb`, []string{"secret.go"}, true},
		{"kept, the folder moves after", `$sb = { param($o) Set-Content secret.go x }; & $sb; cd sub`, []string{"secret.go"}, true},
		{"kept, .Invoke()", `$sb = { param($o) Set-Content $o x }; $sb.Invoke('a.go')`, nil, true},
		// .Invoke() is code stele cannot read (D102): a relative path the body
		// wrote is placed where it is written, and the folder it runs in may differ.
		{"kept, .Invoke(), a literal", `$sb = { param($o) Set-Content secret.go x }; $sb.Invoke('a.go')`, []string{"secret.go"}, true},
		{"kept, dot-sourced", `$sb = { param($o) Set-Content $o x }; . $sb a.go`, nil, true},
		{"kept, several lines", "$sb = {\n  param($o)\n  Set-Content $o x\n}\n& $sb a.go", nil, true},
		{"kept, several lines, a literal", "$sb = {\n  param($o)\n  Set-Content secret.go x\n}\n& $sb a.go", []string{"secret.go"}, false},
		{"kept, an attribute", `$sb = { [CmdletBinding()]param($o) Set-Content $o x }; & $sb a.go`, nil, true},
		{"kept, two parameters", `$sb = { param($a, $b) Set-Content $b x }; & $sb a.go b.go`, nil, true},
		{"kept, the first only", `$sb = { param($a, $b) Set-Content out.txt $a }; & $sb a.go b.go`, []string{"out.txt"}, false},
		{"kept, a default", `$sb = { param($o = 'd.go') Set-Content $o x }; & $sb`, nil, true},
		{"kept, not the outer variable", `$o = 'b.go'; $sb = { param($o) Set-Content $o x }; & $sb a.go`, nil, true},
		{"kept, $args", `$sb = { Set-Content $args[0] x }; & $sb a.go`, nil, true},
		{"kept, no parameter written", `$sb = { param($o) Write-Host $o }; & $sb a.go`, nil, false},
		{"kept, no parameter, a literal", `$sb = { Set-Content secret.go x }; & $sb a.go`, []string{"secret.go"}, false},
		{"kept, a parameter in the value", `$sb = { param($o) Set-Content out.txt $o }; & $sb a.go`, []string{"out.txt"}, false},
		{"run in place", `& { param($o) Set-Content $o x } a.go`, nil, true},
		{"run in place, a literal", `& { param($o) Set-Content secret.go x } a.go`, []string{"secret.go"}, false},
		{"run in place, not the outer variable", `$o = 'b.go'; & { param($o) Set-Content $o x } a.go`, nil, true},
		{"run in place, the outer variable after it", `& { param($o) Write-Host $o }; $o = 'b.go'; Set-Content $o x`, []string{"b.go"}, false},
		{"run in place, a dot", `. { param($o) Set-Content $o x } a.go`, nil, true},
		{"Invoke-Command -ScriptBlock", `Invoke-Command -ScriptBlock { param($p) Set-Content $p x } -ArgumentList a.go`, nil, true},
		{"Invoke-Command -ScriptBlock, a literal", `Invoke-Command -ScriptBlock { param($p) Set-Content secret.go x } -ArgumentList a.go`, []string{"secret.go"}, false},
		{"Invoke-Command, a block", `Invoke-Command { param($p) Set-Content $p x } -ArgumentList a.go`, nil, true},
		{"Invoke-Command, a block, a literal", `Invoke-Command { param($p) Set-Content secret.go x } -ArgumentList a.go`, []string{"secret.go"}, false},
		{"icm", `icm { param($p) Set-Content $p x } -ArgumentList a.go`, nil, true},
		{"ForEach-Object", `'a.go' | ForEach-Object { param($p) Set-Content $p x }`, nil, true},
		{"ForEach-Object, a literal", `'a.go' | ForEach-Object { param($p) Set-Content secret.go x }`, []string{"secret.go"}, false},
		{"ForEach-Object, no parameter written", `Get-ChildItem | ForEach-Object { param($f) Set-Content out.txt $f }`, []string{"out.txt"}, false},
		{"%", `'a.go' | % { param($p) Set-Content $p x }`, nil, true},
		{"nested blocks", `$sb = { param($o) & { param($p) Set-Content $p x } $o }; & $sb a.go`, nil, true},
		{"a block in a block, the inner one's literal", `$sb = { param($o) & { Set-Content secret.go x } }; & $sb a.go`, []string{"secret.go"}, false},
		{"after the block, no longer a parameter", `& { param($o) Write-Host $o }; Set-Content out.txt x`, []string{"out.txt"}, false},
	})
}

// A function's parameter is no variable of the outer name, and a target made
// of one asks, whatever the call passes.
func TestPowerShellFunctionParam(t *testing.T) {
	runParamCases(t, []paramCase{
		{"a parameter, called", `function f($o) { Set-Content $o x }; f a.go`, nil, true},
		{"a parameter, never called", `function f($o) { Set-Content $o x }`, nil, true},
		{"a param() in the body", `function f { param($o) Set-Content $o x }; f a.go`, nil, true},
		{"a param() in the body, semicolon", `function f { param($o); Set-Content $o x }; f a.go`, nil, true},
		{"a param() in the body, lines", "function f {\n  param($o)\n  Set-Content $o x\n}\nf a.go", nil, true},
		{"a literal", `function f($o) { Set-Content secret.go x }; f a.go`, []string{"secret.go"}, false},
		{"a literal with a param()", `function f { param($o) Set-Content secret.go x }; f a.go`, []string{"secret.go"}, false},
		{"a literal, the folder moves", `function f($o) { Set-Content secret.go x }; cd sub; f a.go`, []string{"secret.go"}, true},
		{"nothing written", `function f($o) { Write-Host $o }; f a.go`, nil, false},
		{"nothing parameter-dependent", `function Write-Log($m) { Add-Content log.txt $m }; Write-Log hi`, []string{"log.txt"}, false},
		{"a parameter piped", `function f($o) { Get-Content $o | Set-Content out.txt }; f a.go`, []string{"out.txt"}, false},
		{"a parameter as the value", `function f($o) { Set-Content out.txt $o }; f a.go`, []string{"out.txt"}, false},
		{"the second of two", `function f($a, $b) { Set-Content $b x }; f a.go b.go`, nil, true},
		{"the first of two, as a value", `function f($a, $b) { Set-Content out.txt $a }; f a.go b.go`, []string{"out.txt"}, false},
		{"filter", `filter f($o) { Set-Content $o x }; 'a.go' | f`, nil, true},
		{"not the outer variable", `$o = 'b.go'; function f($o) { Set-Content $o x }; f a.go`, nil, true},
		{"the outer variable after the body", `function f($o) { Write-Host $o }; $o = 'b.go'; Set-Content $o x`, []string{"b.go"}, false},
		{"$args", `function f { Set-Content $args[0] x }; f a.go`, nil, true},
		{"$args, a literal", `function f { Set-Content secret.go $args[0] }; f a.go`, []string{"secret.go"}, false},
		{"a variable set from a parameter", `function f($o) { $d = $o; Set-Content $d x }; f a`, nil, true},
		{"a variable set from a parameter, +=", `function f($o) { $o += '.go'; Set-Content $o x }; f a`, nil, true},
		{"a string", `function f($o) { Set-Content "$o.go" x }; f a`, nil, true},
		{"a group", `function f($o) { Set-Content ($o + '.go') x }; f a`, nil, true},
		{"a member", `function f($o) { Set-Content $o.Name x }; f a`, nil, true},
		{"a splat", `function f($o) { Set-Content @o }; f a`, nil, true},
		{"a redirection", `function f($o) { 'x' > $o }; f a`, nil, true},
		{"-LiteralPath", `function f($o) { Set-Content -LiteralPath $o x }; f a`, nil, true},
		{"-Path", `function f($o) { Set-Content -Path $o -Value x }; f a`, nil, true},
		{"Out-File", `function f($o) { 'x' | Out-File $o }; f a`, nil, true},
		{"Add-Content", `function f($o) { Add-Content $o x }; f a`, nil, true},
		{"Remove-Item", `function f($o) { Remove-Item $o }; f a`, nil, true},
		{"Copy-Item, the destination", `function f($o) { Copy-Item a.go $o }; f a`, nil, true},
		{"Move-Item, the destination", `function f($o) { Move-Item a.go $o }; f a`, []string{"a.go"}, true},
		{"Rename-Item, the new name", `function f($o) { Rename-Item a.go $o }; f a`, []string{"a.go"}, true},
		{"New-Item -Name", `function f($o) { New-Item -Path . -Name $o }; f a`, nil, true},
		{"New-Item", `function f($o) { New-Item $o }; f a`, nil, true},
		{"a .NET path", `function f($o) { [IO.File]::WriteAllText($o,'x') }; f a`, nil, true},
		{"a nested bash", `function f($o) { bash -c "echo x > $o" }; f a`, nil, true},
		{"a nested cmd", `function f($o) { cmd /c "echo x > $o" }; f a`, nil, true},
		{"a nested powershell", `function f($o) { powershell -c "Set-Content $o x" }; f a`, nil, true},
		{"a second function", `function f($o) { Set-Content $o x }; function g($o) { Write-Host $o }; g a`, nil, true},
	})
}

// What asks for a session only, not for a new process: a variable no command
// assigns, which an earlier call may have set (D104). A parameter is no such
// variable in either, but a write of it asks in both.
func TestPowerShellParamSessionDiffers(t *testing.T) {
	cwd := t.TempDir()
	for _, c := range []struct {
		name, cmd string
		codex     bool // over in a new process
	}{
		{"an unassigned variable", `Set-Content $o x`, false},
		{"a parameter, after its body", `function f($o) { Write-Host $o }; Set-Content $o x`, false},
		{"a script block, no param", `$sb = { Set-Content $o x }; & $sb a.go`, false},
		{"a function, no parameter", `function f { Set-Content $o x }; f a.go`, false},
		{"a parameter, written", `function f($o) { Set-Content $o x }; f a.go`, true},
		{"param() first", `param($o) Set-Content $o x`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if r := ReadPowerShellIn(c.cmd, cwd, true); r.Over != c.codex {
				t.Errorf("a new process: over = %v, want %v", r.Over, c.codex)
			}
			if r := ReadPowerShellIn(c.cmd, cwd, false); !r.Over {
				t.Errorf("a session: over = false, want true")
			}
		})
	}
}
