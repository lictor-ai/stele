package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A script block a job runs is not run where it is written (D107): Start-Job
// starts a new process, whose location is not the caller's, Start-ThreadJob
// a runspace whose folder is not read, and Invoke-Command -AsJob, or with a
// computer name or a session, another machine. A relative path in it is not
// placed and the hook asks, in a new process (Codex) and in a session (Claude
// Code's PowerShell tool) alike, unless the block sets its own folder.
type jobWant struct {
	want []string // placed targets: {A} is an absolute folder, {C} the command's
	over bool     // the command is not read in full: the hook asks
}

type jobCase struct {
	name, cmd string
	jobWant
	sess *jobWant // what the session reads differently (D104), when it does
}

func runJobCases(t *testing.T, cases []jobCase) {
	t.Helper()
	realFolders(t) // a cd to a folder that is not there fails (D106)
	cwd, abs := t.TempDir(), t.TempDir()
	for _, dir := range []string{cwd, abs} {
		for _, d := range []string{"sub", "internal"} {
			if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	fill := func(s string) string {
		s = strings.ReplaceAll(s, "{A}", filepath.ToSlash(abs))
		return strings.ReplaceAll(s, "{C}", filepath.ToSlash(cwd))
	}
	for _, c := range cases {
		for _, persist := range []bool{false, true} {
			name := c.name + "/codex"
			w := c.jobWant
			if persist {
				name = c.name + "/session"
				if c.sess != nil {
					w = *c.sess
				}
			}
			t.Run(name, func(t *testing.T) {
				r := ReadPowerShellIn(fill(c.cmd), cwd, !persist)
				var got, want []string
				for _, tg := range r.Targets {
					got = append(got, filepath.Clean(tg.Path))
				}
				for _, s := range w.want {
					want = append(want, filepath.Clean(filepath.FromSlash(fill(s))))
				}
				if strings.Join(got, "\n") != strings.Join(want, "\n") {
					t.Fatalf("targets = %v, want %v (unknown %d, over %v)", got, want, r.Unknown, r.Over)
				}
				if r.Over != w.over {
					t.Errorf("over = %v, want %v (unknown %d)", r.Over, w.over, r.Unknown)
				}
			})
		}
	}
}

var none = []string(nil)

// What a job does that stele reads in full asks nothing, and a path written
// out in full is placed.
func TestPowerShellJobNoAsk(t *testing.T) {
	runJobCases(t, []jobCase{
		{"Start-Job, an absolute path", `Start-Job { Set-Content {A}/a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"Start-Job -ScriptBlock, an absolute path", `Start-Job -ScriptBlock { Set-Content {A}/a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"sajb, an absolute redirection", `sajb { 'x' > {A}/a.go }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"Start-ThreadJob, an absolute path", `Start-ThreadJob { Set-Content {A}/a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"an absolute .NET path", `Start-Job { [IO.File]::WriteAllText('{A}/a.go','x') }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"assigned to a variable", `$j = Start-Job { Set-Content {A}/a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"piped on", `Start-Job { Set-Content {A}/a.go x } | Wait-Job | Receive-Job`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a job that writes nothing", `Start-Job { Get-Process }`, jobWant{none, false}, nil},
		{"a job that writes nothing, assigned", `$j = Start-Job { Get-Process }; Wait-Job $j; Receive-Job $j`, jobWant{none, false}, nil},
		{"a thread job that writes nothing", `Start-ThreadJob { Get-Process } | Receive-Job -Wait`, jobWant{none, false}, nil},
		{"Receive-Job and Wait-Job", `Receive-Job 1; Wait-Job 1; Remove-Job 1`, jobWant{none, false}, nil},
		{"Receive-Job, a variable", `Receive-Job $j -Keep`, jobWant{none, false}, nil},
		{"Get-WmiObject -AsJob", `Get-WmiObject Win32_OperatingSystem -AsJob`, jobWant{none, false}, nil},
		{"Get-CimInstance -AsJob", `$j = Get-WmiObject -Class Win32_Process -AsJob; Receive-Job $j`, jobWant{none, false}, nil},
		{"a job that reads a relative path", `Start-Job { Get-Content a.go }`, jobWant{none, false}, nil},
		{"a job that runs a program", `Start-Job { go test ./... }`, jobWant{none, false}, nil},
		{"param, nothing written by it", `Start-Job { param($p) Write-Host $p; Set-Content {A}/a.go x } -ArgumentList a.go`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		// What the caller does is its own.
		{"the caller's relative path after it", `Start-Job { Get-Process }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"the caller's variable after it", `$f = 'b.go'; Start-Job { Get-Process }; Set-Content $f x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"the job's cd does not move the caller", `Start-Job { Set-Location {A} }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"the job's cd to a relative path does not", `Start-Job { cd sub }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"the job's variable is not the caller's", `$f = 'b.go'; Start-Job { $f = 'c.go' }; Set-Content $f x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"the job's .NET folder does not move the caller's", `Start-Job { [IO.Directory]::SetCurrentDirectory('{A}') }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"the caller's cd before it", `Set-Location {A}; Start-Job { Get-Process }; Set-Content b.go x`, jobWant{[]string{"{A}/b.go"}, false}, nil},
		{"the caller's cd after an absolute job write", `Start-Job { Set-Content {A}/a.go x }; cd sub; Set-Content b.go x`, jobWant{[]string{"{A}/a.go", "{C}/sub/b.go"}, false}, nil},
		{"an absolute job write moved after by a cd", `Start-Job { Set-Content {A}/a.go x }; cd {A}; Set-Content b.go x`, jobWant{[]string{"{A}/a.go", "{A}/b.go"}, false}, nil},
		{"a local Invoke-Command is run in place", `Invoke-Command { Set-Content a.go x }`, jobWant{[]string{"{C}/a.go"}, false}, nil},
		{"a local Invoke-Command with arguments", `Invoke-Command -ScriptBlock { param($p) Set-Content a.go x } -ArgumentList 1`, jobWant{[]string{"{C}/a.go"}, false}, nil},
	})
}

// A relative path in a job, written any way, is in no folder stele knows.
func TestPowerShellJobRelative(t *testing.T) {
	asks := jobWant{none, true}
	runJobCases(t, []jobCase{
		{"Set-Content", `Start-Job { Set-Content a.go x }`, asks, nil},
		{"-ScriptBlock", `Start-Job -ScriptBlock { Set-Content a.go x }`, asks, nil},
		{"the alias", `sajb { Set-Content a.go x }`, asks, nil},
		{"module-qualified", `Microsoft.PowerShell.Core\Start-Job { Set-Content a.go x }`, asks, nil},
		{"assigned", `$j = Start-Job { Set-Content a.go x }`, asks, nil},
		{"with a name", `Start-Job -Name n -ScriptBlock { Set-Content a.go x }`, asks, nil},
		{"piped", `Start-Job { Set-Content a.go x } | Wait-Job`, asks, nil},
		{"in a group", `($j = Start-Job { Set-Content a.go x })`, asks, nil},
		{"in a group, then the caller's", `(Start-Job { cd {A} }); Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"in a group, the caller's after it in it", `(Start-Job { cd {A} }; Set-Content b.go x)`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"in a string", `Write-Host "$(Start-Job { Set-Content a.go x })"`, asks, nil},
		{"in a string, absolute", `Write-Host "$(Start-Job { Set-Content {A}/a.go x })"`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"in Invoke-Expression", `iex 'Start-Job { Set-Content a.go x }'`, asks, nil},
		{"called with &", `& Start-Job { Set-Content a.go x }`, asks, nil},
		{"assigned, called with &", `$j = & Start-Job { Set-Content a.go x }`, asks, nil},
		{"with arguments after", `Start-Job { Set-Content a.go x } -ArgumentList 1,2`, asks, nil},
		{"with arguments before", `Start-Job -ArgumentList 1,2 { Set-Content a.go x }`, asks, nil},
		{"on several lines", "Start-Job {\n  Write-Host hi\n  Set-Content a.go x\n}", asks, nil},
		{"a redirection", `Start-Job { 'x' > a.go }`, asks, nil},
		{"an append", `Start-Job { 'x' >> a.go }`, asks, nil},
		{"Out-File", `Start-Job { Get-Date | Out-File a.go }`, asks, nil},
		{"Add-Content", `Start-Job { Add-Content a.go x }`, asks, nil},
		{"New-Item", `Start-Job { New-Item a.go }`, asks, nil},
		{"mkdir", `Start-Job { mkdir d }`, asks, nil},
		{"Copy-Item, the destination", `Start-Job { Copy-Item {A}/x.txt b.go }`, asks, nil},
		{"Move-Item, the source", `Start-Job { Move-Item a.go {A}/b.go }`, jobWant{[]string{"{A}/b.go"}, true}, nil},
		{"Remove-Item", `Start-Job { Remove-Item a.go }`, asks, nil},
		{"a .NET write", `Start-Job { [IO.File]::WriteAllText('a.go','x') }`, asks, nil},
		{"a .NET stream", `Start-Job { $w = [IO.StreamWriter]::new('a.go') }`, asks, nil},
		{"New-Object", `Start-Job { New-Object IO.StreamWriter 'a.go' }`, asks, nil},
		{"a nested bash", `Start-Job { bash -c "echo x > a.go" }`, asks, nil},
		{"a nested cmd", `Start-Job { cmd /c "echo x > a.go" }`, asks, nil},
		{"a nested powershell", `Start-Job { powershell -c "Set-Content a.go x" }`, asks, nil},
		{"Invoke-Expression", `Start-Job { Invoke-Expression "Set-Content a.go x" }`, asks, nil},
		{"a relative path with a dot", `Start-Job { Set-Content ./a.go x }`, asks, nil},
		{"a relative path in a folder", `Start-Job { Set-Content sub/a.go x }`, asks, nil},
		{"a path from the folder above", `Start-Job { Set-Content ../a.go x }`, asks, nil},
		{"-Path", `Start-Job { Set-Content -Path a.go -Value x }`, asks, nil},
		{"-LiteralPath", `Start-Job { Set-Content -LiteralPath a.go -Value x }`, asks, nil},
		{"after a read", `Start-Job { Get-Content b.go | Set-Content a.go }`, asks, nil},
		{"in a nested block", `Start-Job { if ($true) { Set-Content a.go x } }`, asks, nil},
		{"in a loop", `Start-Job { foreach ($i in 1..3) { Set-Content a.go x } }`, asks, nil},
		{"in a function the job defines", `Start-Job { function f { Set-Content a.go x }; f }`, asks, nil},
		{"after an absolute one", `Start-Job { Set-Content {A}/a.go x; Set-Content b.go y }`, jobWant{[]string{"{A}/a.go"}, true}, nil},
		{"before an absolute one", `Start-Job { Set-Content b.go y; Set-Content {A}/a.go x }`, jobWant{[]string{"{A}/a.go"}, true}, nil},
		{"Start-ThreadJob", `Start-ThreadJob { Set-Content a.go x }`, asks, nil},
		{"Start-ThreadJob -ScriptBlock", `Start-ThreadJob -ScriptBlock { 'x' > a.go }`, asks, nil},
		{"Start-ThreadJob, a .NET path", `Start-ThreadJob { [IO.File]::WriteAllText('a.go','x') }`, asks, nil},
		{"a path from a variable", `Start-Job { Set-Content $f x }`, asks, nil},
		{"a path from the caller's variable", `$f = 'a.go'; Start-Job { Set-Content $using:f x }`, asks, nil},
		{"a path from $env", `Start-Job { Set-Content $env:NOPE_UNSET_X x }`, asks, nil},
		{"a path from $_", `1..3 | ForEach-Object { Start-Job { Set-Content "$_.go" x } }`, asks, nil},
		{"a path from $PWD", `Start-Job { Set-Content $PWD/a.go x }`, asks, nil},
	})
}

// The caller's folder is not the job's, however the caller got there.
func TestPowerShellJobCallersFolder(t *testing.T) {
	asks := jobWant{none, true}
	runJobCases(t, []jobCase{
		{"cd before", `cd {A}; Start-Job { Set-Content a.go x }`, asks, nil},
		{"cd after", `Start-Job { Set-Content a.go x }; cd {A}`, asks, nil},
		{"cd before and after", `cd {A}; Start-Job { Set-Content a.go x }; cd sub`, asks, nil},
		{"Push-Location before", `Push-Location {A}; Start-Job { Set-Content a.go x }`, asks, nil},
		{"the same folder, written out", `cd {A}; Start-Job { Set-Content {A}/a.go x }; cd sub`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"the .NET folder before", `[IO.Directory]::SetCurrentDirectory('{A}'); Start-Job { [IO.File]::WriteAllText('a.go','x') }`, asks, nil},
		{"the .NET folder after", `Start-Job { [IO.File]::WriteAllText('a.go','x') }; [IO.Directory]::SetCurrentDirectory('{A}')`, asks, nil},
		{"a variable block, written where it is", `$sb = { Set-Content a.go x }; Start-Job $sb`, jobWant{[]string{"{C}/a.go"}, true}, nil},
		{"a variable block, -ScriptBlock", `$sb = { Set-Content a.go x }; Start-Job -ScriptBlock $sb`, jobWant{[]string{"{C}/a.go"}, true}, nil},
		{"a variable block, absolute", `$sb = { Set-Content {A}/a.go x }; Start-Job -ScriptBlock $sb`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a variable block, nothing written", `$sb = { Get-Date }; Start-Job -ScriptBlock $sb`, jobWant{none, false}, nil},
		{"a block stele does not know", `Start-Job -ScriptBlock $sb`, asks, nil},
		{"a block made from a string", `Start-Job -ScriptBlock ([scriptblock]::Create('Set-Content a.go x'))`, asks, nil},
	})
}

// A block that sets its own location, to a folder stele can read, is placed in
// it; the .NET folder is another one (D103), set by its own call.
func TestPowerShellJobOwnFolder(t *testing.T) {
	asks := jobWant{none, true}
	runJobCases(t, []jobCase{
		{"Set-Location", `Start-Job { Set-Location {A}; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"cd", `Start-Job { cd {A}; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"sl, -Path", `Start-Job { sl -Path {A} ; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"Push-Location", `Start-Job { Push-Location {A}; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a folder in it", `Start-Job { cd {A}/sub; Set-Content a.go x }`, jobWant{[]string{"{A}/sub/a.go"}, false}, nil},
		{"on another line", "Start-Job {\n  cd {A}\n  Set-Content a.go x\n}", jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"-ScriptBlock", `Start-Job -ScriptBlock { cd {A}; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a redirection", `Start-Job { cd {A}; 'x' > a.go }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a nested bash", `Start-Job { cd {A}; bash -c "echo x > a.go" }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"Start-ThreadJob", `Start-ThreadJob { cd {A}; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a relative one after it", `Start-Job { cd {A}; cd sub; Set-Content a.go x }`, jobWant{[]string{"{A}/sub/a.go"}, false}, nil},
		{"a relative one after it, up", `Start-Job { cd {A}/sub; cd ..; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"popped", `Start-Job { cd {A}; pushd sub; popd; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a relative cd first", `Start-Job { cd sub; Set-Content a.go x }`, asks, nil},
		{"a cd to a variable first", `Start-Job { cd $d; Set-Content a.go x }`, asks, nil},
		{"a cd to a folder that is not there", `Start-Job { cd {A}/nonexist; Set-Content a.go x }`, asks, nil},
		{"a write before the cd", `Start-Job { Set-Content a.go x; cd {A} }`, asks, nil},
		{"the cd is in a nested block", `Start-Job { if ($true) { cd {A} }; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"the caller's cd is not it", `cd {A}; Start-Job { Set-Content a.go x }`, asks, nil},
		// The .NET folder is its own.
		{"the location is not the .NET folder", `Start-Job { cd {A}; [IO.File]::WriteAllText('a.go','x') }`, asks, nil},
		{"the .NET folder is not the location", `Start-Job { [IO.Directory]::SetCurrentDirectory('{A}'); Set-Content a.go x }`, asks, nil},
		{"SetCurrentDirectory", `Start-Job { [IO.Directory]::SetCurrentDirectory('{A}'); [IO.File]::WriteAllText('a.go','x') }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"CurrentDirectory =", `Start-Job { [Environment]::CurrentDirectory = '{A}'; [IO.File]::WriteAllText('a.go','x') }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"both", `Start-Job { cd {A}; [IO.Directory]::SetCurrentDirectory('{A}/sub'); Set-Content a.go x; [IO.File]::WriteAllText('b.go','x') }`, jobWant{[]string{"{A}/a.go", "{A}/sub/b.go"}, false}, nil},
		{"a .NET folder that is not there", `Start-Job { [IO.Directory]::SetCurrentDirectory('{A}/nonexist'); [IO.File]::WriteAllText('a.go','x') }`, asks, nil},
		// -WorkingDirectory is PowerShell 7's, and the folder the job starts in.
		{"-WorkingDirectory", `Start-Job -WorkingDirectory {A} { Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"-WorkingDirectory, before -ScriptBlock", `Start-Job -WorkingDirectory {A} -ScriptBlock { Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"-WorkingDirectory, a .NET path", `Start-Job -WorkingDirectory {A}/sub { [IO.File]::WriteAllText('a.go','x') }`, jobWant{[]string{"{A}/sub/a.go"}, false}, nil},
		{"-WorkingDirectory, a prefix", `Start-Job -Wo {A} { Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"-WorkingDirectory:", `Start-Job -WorkingDirectory:{A} { Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"-WorkingDirectory, quoted", `Start-Job -WorkingDirectory '{A}' { Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"-WorkingDirectory, then a cd", `Start-Job -WorkingDirectory {A} { cd sub; Set-Content a.go x }`, jobWant{[]string{"{A}/sub/a.go"}, false}, nil},
		{"-WorkingDirectory, a relative path", `Start-Job -WorkingDirectory sub { Set-Content a.go x }`, asks, nil},
		{"-WorkingDirectory, a variable", `Start-Job -WorkingDirectory $d { Set-Content a.go x }`, asks, nil},
		{"-WorkingDirectory, not there", `Start-Job -WorkingDirectory {A}/nonexist { Set-Content a.go x }`, asks, nil},
		{"-WorkingDirectory, an absolute write", `Start-Job -WorkingDirectory sub { Set-Content {A}/a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"-WorkingDirectory after the block", `Start-Job { Set-Content a.go x } -WorkingDirectory {A}`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"-WorkingDirectory, a thread job has none", `Start-ThreadJob -WorkingDirectory {A} { Set-Content a.go x }`, asks, nil},
	})
}

// Jobs inside jobs, and one after another, keep their own folders.
func TestPowerShellJobNesting(t *testing.T) {
	asks := jobWant{none, true}
	runJobCases(t, []jobCase{
		{"a job in a job", `Start-Job { Start-Job { Set-Content a.go x } }`, asks, nil},
		{"a job in a job that set its folder", `Start-Job { cd {A}; Start-Job { Set-Content a.go x } }`, asks, nil},
		{"the outer's folder after the inner", `Start-Job { Start-Job { Get-Date }; cd {A}; Set-Content b.go x }`, jobWant{[]string{"{A}/b.go"}, false}, nil},
		{"the outer's folder is not the inner's", `Start-Job { cd {A}; Start-Job { Get-Date }; Set-Content b.go x }`, jobWant{[]string{"{A}/b.go"}, false}, nil},
		{"the inner's cd is its own", `Start-Job { Start-Job { cd {A} }; Set-Content b.go x }`, asks, nil},
		{"the inner's absolute path", `Start-Job { Start-Job { Set-Content {A}/a.go x } }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"two jobs, one after the other", `Start-Job { cd {A} }; Start-Job { Set-Content a.go x }`, asks, nil},
		{"two jobs, both set", `Start-Job { cd {A}; Set-Content a.go x }; Start-Job { cd {A}/sub; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go", "{A}/sub/a.go"}, false}, nil},
		{"a job in a function", `function f { Start-Job { Set-Content a.go x } }; f`, asks, nil},
		{"a job in a function, absolute", `function f { Start-Job { Set-Content {A}/a.go x } }; f`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a job in a loop", `foreach ($i in 1..3) { Start-Job { Set-Content a.go x } }`, asks, nil},
		{"a job in an event's action", `Register-ObjectEvent $o E -Action { Start-Job { Set-Content a.go x } }`, asks, nil},
		{"the caller's own path after a job", `Start-Job { Set-Content {A}/a.go x }; Set-Content b.go y`, jobWant{[]string{"{A}/a.go", "{C}/b.go"}, false}, nil},
		{"a job after a failed one", `Start-Job { cd {A}/nonexist }; Start-Job { cd {A}; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a statement after the block, on the same line", `Start-Job { cd {A} }; Start-Job { Get-Date }; Set-Content b.go y`, jobWant{[]string{"{C}/b.go"}, false}, nil},
	})
}

// Arguments the job is given bind to its parameters (D105).
func TestPowerShellJobArguments(t *testing.T) {
	asks := jobWant{none, true}
	runJobCases(t, []jobCase{
		{"param, written", `Start-Job { param($p) Set-Content $p x } -ArgumentList a.go`, asks, nil},
		{"param, an absolute path given", `Start-Job { param($p) Set-Content $p x } -ArgumentList {A}/a.go`, asks, nil},
		{"param, before", `Start-Job -ArgumentList a.go -ScriptBlock { param($p) Set-Content $p x }`, asks, nil},
		{"param, in a group", `Start-Job { param($p) Set-Content ($p + '.go') x } -ArgumentList a`, asks, nil},
		{"param, the .NET path", `Start-Job { param($p) [IO.File]::WriteAllText($p,'x') } -ArgumentList a.go`, asks, nil},
		{"param, after a cd", `Start-Job { param($p) cd {A}; Set-Content $p x } -ArgumentList a.go`, asks, nil},
		{"param, a literal beside it", `Start-Job { param($p) Set-Content {A}/a.go $p } -ArgumentList a.go`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"param, a literal after a cd", `Start-Job { param($p) cd {A}; Set-Content a.go $p } -ArgumentList a.go`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"$args", `Start-Job { Set-Content $args[0] x } -ArgumentList a.go`, asks, nil},
		{"$args, with a folder", `Start-Job { cd {A}; Set-Content $args[0] x } -ArgumentList a.go`, asks, nil},
		{"the caller's parameter is not the job's", `function f($o) { Start-Job { Set-Content {A}/a.go x } }; f b.go`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"param with a default", `Start-Job { param($p = 'd.go') Set-Content $p x }`, asks, nil},
	})
}

// Code stele cannot read, a script or an initialization script, asks (D102).
func TestPowerShellJobUnreadable(t *testing.T) {
	asks := jobWant{none, true}
	runJobCases(t, []jobCase{
		{"-FilePath", `Start-Job -FilePath .\s.ps1`, asks, nil},
		{"-FilePath, absolute", `Start-Job -FilePath {A}/s.ps1`, asks, nil},
		{"-FilePath, a prefix", `Start-Job -Fi {A}/s.ps1 -ArgumentList 1`, asks, nil},
		{"-FilePath, with a name", `$j = Start-Job -Name n -FilePath s.ps1`, asks, nil},
		{"-FilePath, a thread job", `Start-ThreadJob -FilePath s.ps1`, asks, nil},
		{"-InitializationScript, a block", `Start-Job -InitializationScript { Set-Location {A} } -ScriptBlock { Set-Content a.go x }`, asks, nil},
		{"-InitializationScript, a block, after", `Start-Job { Set-Content {A}/a.go x } -InitializationScript { Get-Date }`, jobWant{[]string{"{A}/a.go"}, true}, nil},
		{"-InitializationScript, a variable", `Start-Job -InitializationScript $init { Set-Content {A}/a.go x }`, jobWant{[]string{"{A}/a.go"}, true}, nil},
		{"-InitializationScript, a variable, after", `Start-Job { Set-Content {A}/a.go x } -InitializationScript $init`, jobWant{[]string{"{A}/a.go"}, true}, nil},
		{"-InitializationScript, a prefix", `Start-Job -Init { Get-Date } -ScriptBlock { Get-Date }`, asks, nil},
		{"-InitializationScript, a thread job", `Start-ThreadJob -InitializationScript { Get-Date } -ScriptBlock { Get-Date }`, asks, nil},
		{"-InitializationScript writes an absolute path", `Start-Job -InitializationScript { Set-Content {A}/i.go x } -ScriptBlock { Get-Date }`, jobWant{[]string{"{A}/i.go"}, true}, nil},
		{"-DefinitionName", `Start-Job -DefinitionName nightly`, asks, nil},
		// A script the block runs is D102's: it asks when a path after it is not placed.
		{"a script run in the job", `Start-Job { .\s.ps1 }`, jobWant{none, false}, nil},
		{"a script run in the job, absolute", `Start-Job { & {A}/s.ps1 }`, jobWant{none, false}, nil},
		{"a script in the job, then an absolute path", `Start-Job { Set-Content {A}/a.go x; .\s.ps1 }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a script in the job, then a relative path", `Start-Job { .\s.ps1; Set-Content a.go x }`, asks, nil},
		{"a script in the job, the caller's path after", `Start-Job { .\s.ps1 }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		// The caller does not run it.
		{"the caller's folder, after one", `Start-Job -FilePath s.ps1; Set-Content {A}/a.go x`, jobWant{[]string{"{A}/a.go"}, true}, nil},
		{"the caller's relative path, after one", `Start-Job -FilePath s.ps1; Set-Content a.go x`, jobWant{[]string{"{C}/a.go"}, true}, nil},
	})
}

// Invoke-Command with a job, a computer name or a session runs on another
// machine, whose folders are not this one's. A path written out in full is
// placed (the name may be this machine's: localhost), a relative one never is,
// not after the block's own cd.
func TestPowerShellJobRemote(t *testing.T) {
	asks := jobWant{none, true}
	runJobCases(t, []jobCase{
		{"-ComputerName, relative", `Invoke-Command -ComputerName srv -ScriptBlock { Set-Content a.go x }`, asks, nil},
		{"-ComputerName, the block first", `Invoke-Command -ScriptBlock { Set-Content a.go x } -ComputerName srv`, asks, nil},
		{"-ComputerName, positional", `Invoke-Command srv { Set-Content a.go x }`, asks, nil},
		{"-Session", `Invoke-Command -Session $s -ScriptBlock { Set-Content a.go x }`, asks, nil},
		{"-HostName", `Invoke-Command -HostName h -ScriptBlock { Set-Content a.go x }`, asks, nil},
		{"-ConnectionUri", `Invoke-Command -ConnectionUri http://h:5985 -ScriptBlock { Set-Content a.go x }`, asks, nil},
		{"icm -cn", `icm -cn srv { 'x' > a.go }`, asks, nil},
		{"-AsJob", `Invoke-Command -Session $s -AsJob -ScriptBlock { Set-Content a.go x }`, asks, nil},
		{"-AsJob, after the block", `Invoke-Command { Set-Content a.go x } -Session $s -AsJob`, asks, nil},
		{"-AsJob, alone", `Invoke-Command -AsJob -ScriptBlock { Set-Content a.go x }`, asks, nil},
		{"-AsJob, a prefix", `Invoke-Command -As -ScriptBlock { Set-Content a.go x }`, asks, nil},
		{"-ComputerName, a .NET path", `Invoke-Command -ComputerName srv { [IO.File]::WriteAllText('a.go','x') }`, asks, nil},
		{"-ComputerName, a nested bash", `Invoke-Command -ComputerName srv { bash -c "echo x > a.go" }`, asks, nil},
		{"-ComputerName, after a cd", `Invoke-Command -ComputerName srv { cd {A}; Set-Content a.go x }`, jobWant{none, true}, nil},
		{"-ComputerName, a .NET folder", `Invoke-Command -ComputerName srv { [IO.Directory]::SetCurrentDirectory('{A}'); [IO.File]::WriteAllText('a.go','x') }`, asks, nil},
		{"-ComputerName, an absolute path", `Invoke-Command -ComputerName localhost { Set-Content {A}/a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"-AsJob, an absolute path", `Invoke-Command -Session $s -AsJob { Set-Content {A}/a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"-ComputerName, absolute and relative", `Invoke-Command -ComputerName srv { Set-Content {A}/a.go x; Set-Content b.go x }`, jobWant{[]string{"{A}/a.go"}, true}, nil},
		{"-ComputerName, writing nothing", `Invoke-Command -ComputerName srv { Get-Process }`, jobWant{none, false}, nil},
		{"-ComputerName, ~", `Invoke-Command -ComputerName srv { Set-Content ~/a.go x }`, asks, nil},
		// Code on another machine cannot move this one's folder: the caller's own paths stay placed.
		{"the caller's relative path after", `Invoke-Command -ComputerName srv { Get-Process }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"the caller's relative path after, -Session", `Invoke-Command -Session $s { Get-Process }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"the caller's relative path after, -AsJob", `Invoke-Command -ComputerName srv -AsJob -ScriptBlock { Get-Process }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"the caller's path after, a credential", `Invoke-Command -ComputerName srv -Credential $c -ScriptBlock { Get-Process }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"the caller's variable after code it cannot read", `Invoke-Command -ComputerName srv { Import-Module X }; $o = 'a.go'; Set-Content $o x`, jobWant{[]string{"{C}/a.go"}, false}, nil},
		// A block kept in a variable was placed where it was written, not where it runs.
		{"a remote block in a variable, -ScriptBlock", `$sb = { Set-Content a.go x }; Invoke-Command -ComputerName s -ScriptBlock $sb`, jobWant{[]string{"{C}/a.go"}, true}, nil},
		{"a remote block in a variable, positional", `$sb = { Set-Content a.go x }; Invoke-Command -ComputerName s $sb`, jobWant{[]string{"{C}/a.go"}, true}, nil},
		{"a remote block in a variable, -Session", `$sb = { Set-Content a.go x }; Invoke-Command -Session $s -ScriptBlock $sb`, jobWant{[]string{"{C}/a.go"}, true}, nil},
		{"a remote block in a variable, absolute", `$sb = { Set-Content {A}/a.go x }; Invoke-Command -ComputerName s -ScriptBlock $sb`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a remote block in a variable, writes nothing", `$sb = { Get-Date }; Invoke-Command -ComputerName s -ScriptBlock $sb; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"a remote block in an unknown variable", `Invoke-Command -ComputerName s -ScriptBlock $sb; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"a local block in a variable is code stele cannot read", `Invoke-Command -ScriptBlock $sb; Set-Content b.go x`, asks, nil},
		{"a local script is code stele cannot read", `Invoke-Command -FilePath s.ps1; Set-Content b.go x`, asks, nil},
		{"a local block, arguments", `Invoke-Command -ScriptBlock { Get-Date } -ArgumentList 1,2; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
	})
}

// Code stele cannot read in a job of its own process does not blind the caller
// (D102, D107): it cannot move the caller's folder or set its variables. A
// thread job runs in the caller's process, and does.
func TestPowerShellJobUnreadableCodeStaysInTheJob(t *testing.T) {
	asks := jobWant{none, true}
	runJobCases(t, []jobCase{
		{"Import-Module", `Start-Job { Import-Module X }; $o = 'a.go'; Set-Content $o x`, jobWant{[]string{"{C}/a.go"}, false}, nil},
		{"a script", `Start-Job { .\s.ps1 }; $o = 'a.go'; Set-Content $o x`, jobWant{[]string{"{C}/a.go"}, false}, nil},
		{"a script, a relative path after", `Start-Job { .\s.ps1 }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"Invoke-Expression of text", `Start-Job { iex $c }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"an alias", `Start-Job { Set-Alias x y }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"the environment", `Start-Job { $env:PATH = 'x'; Import-Module X }; $o = 'a.go'; Set-Content $o x`, jobWant{[]string{"{C}/a.go"}, false}, nil},
		{"-FilePath", `Start-Job -FilePath s.ps1; $o = 'a.go'; Set-Content $o x`, jobWant{[]string{"{C}/a.go"}, true}, nil},
		{"nested, in a job", `Start-Job { Start-Job { Import-Module X }; Set-Location {A}; Set-Content a.go x }`, jobWant{[]string{"{A}/a.go"}, false}, nil},
		{"a thread job", `Start-ThreadJob { Import-Module X }; $o = 'a.go'; Set-Content $o x`, asks, nil},
		// Its location is its own: the caller's relative cmdlet path is still placed.
		{"a thread job, a relative path after", `Start-ThreadJob { .\s.ps1 }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"a thread job, a relative .NET path after", `Start-ThreadJob { .\s.ps1 }; [IO.File]::WriteAllText('b.go','x')`, asks, nil},
	})
}

// A thread job shares the process: what it sets of the .NET folder is the
// caller's too, at a time stele does not know.
func TestPowerShellThreadJobSharesTheProcess(t *testing.T) {
	asks := jobWant{none, true}
	runJobCases(t, []jobCase{
		{"the .NET folder, set in a thread job",
			`Start-ThreadJob { [IO.Directory]::SetCurrentDirectory('{A}') }; [IO.File]::WriteAllText('b.go','x')`, asks, nil},
		{"the .NET folder, set in a job",
			`Start-Job { [IO.Directory]::SetCurrentDirectory('{A}') }; [IO.File]::WriteAllText('b.go','x')`,
			jobWant{[]string{"{C}/b.go"}, false}, &jobWant{none, true}},
		{"the location, set in a thread job", `Start-ThreadJob { cd {A} }; Set-Content b.go x`, jobWant{[]string{"{C}/b.go"}, false}, nil},
		{"nothing set", `Start-ThreadJob { Get-Date }; [IO.File]::WriteAllText('b.go','x')`, jobWant{[]string{"{C}/b.go"}, false}, &jobWant{none, true}},
		{"code it cannot read", `Start-ThreadJob -FilePath s.ps1; [IO.File]::WriteAllText('b.go','x')`, asks, nil},
	})
}
