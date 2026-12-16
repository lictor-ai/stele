package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPowerShellTargets(t *testing.T) {
	env(t, map[string]string{}) // $env:TEMP below is unset
	cwd := t.TempDir()
	at := func(rel string) string { return filepath.Join(cwd, filepath.FromSlash(rel)) }
	type tg struct {
		rel  string
		kind Kind
	}
	tests := []struct {
		cmd     string
		want    []tg
		unknown int
	}{
		{"Set-Content -Path c.txt -Value three", []tg{{"c.txt", Redirect}}, 0},
		{"set-content c.txt three", []tg{{"c.txt", Redirect}}, 0},
		{"sc -Pa 'a b.go' -Val x", []tg{{"a b.go", Redirect}}, 0},
		{"Add-Content -LiteralPath:a[1].go -Value x", []tg{{"a[1].go", Redirect}}, 0},
		{`"x" | Out-File -FilePath out.go -Encoding utf8`, []tg{{"out.go", Redirect}}, 0},
		{"Get-Date | Tee-Object log.txt", []tg{{"log.txt", Redirect}}, 0},
		{"echo x > a.go; echo y >> b.go", []tg{{"a.go", Redirect}, {"b.go", Redirect}}, 0},
		{"go test 2>&1 *> all.log", []tg{{"all.log", Redirect}}, 0},
		{"echo x>a.go", []tg{{"a.go", Redirect}}, 0},
		{"New-Item -ItemType File -Path src/x.go -Value 'package x'", []tg{{"src/x.go", Redirect}}, 0},
		{"New-Item -ItemType Directory src", []tg{{"src", Create}}, 0},
		{"New-Item -Path src -Name .git -ItemType Directory", []tg{{"src/.git", Create}}, 0},
		{"ni -it dir -Path a, b", []tg{{"a", Create}, {"b", Create}}, 0},
		{"New-Item -ItemType File -Path src/stele.json", []tg{{"src/stele.json", Redirect}}, 0},
		{"mkdir build", []tg{{"build", Create}}, 0},
		{"md -Path src/.git -Force", []tg{{"src/.git", Create}}, 0},
		{"mkdir -Path src -Name sub", []tg{{"src/sub", Create}}, 0},
		{"mkdir $d", nil, 1},
		{"git init src", []tg{{"src/.git", Create}}, 0},
		{"git init", []tg{{".git", Create}}, 0},
		{"git -C sub init x", []tg{{"sub/x/.git", Create}}, 0},
		{"git.exe clone https://github.com/o/repo.git", []tg{{"repo/.git", Create}}, 0},
		{"git clone --depth 1 https://h/o/r.git 'src/r'", []tg{{"src/r/.git", Create}}, 0},
		{`git worktree add ..\wt`, []tg{{"../wt/.git", Create}}, 0},
		{"git submodule add https://h/o/lib vendor/lib", []tg{{"vendor/lib/.git", Create}}, 0},
		{"$r = 'repo'; git init $r", []tg{{"repo/.git", Create}}, 0},
		{"git init $unknown", nil, 1},
		{"git --git-dir=x init", nil, 1},
		{"git status; git log --oneline; git diff", nil, 0},
		{"cd sub; git init", []tg{{"sub/.git", Create}}, 0},
		{"ni -Path src -Name x.go", []tg{{"src/x.go", Redirect}}, 0},
		{"Remove-Item a.go, b.go -Force", []tg{{"a.go", Remove}, {"b.go", Remove}}, 0},
		{"del stele.md", []tg{{"stele.md", Remove}}, 0},
		{"Copy-Item src.go -Destination dst.go", []tg{{"dst.go", Copy}}, 0},
		{"Move-Item a.go b.go", []tg{{"a.go", Remove}, {"b.go", Copy}}, 0},
		{"Rename-Item -Path sub/a.go -NewName b.go", []tg{{"sub/a.go", Remove}, {"sub/b.go", Copy}}, 0},
		{"Clear-Content a.go", []tg{{"a.go", Copy}}, 0},
		{"[IO.File]::WriteAllText('a.go', 'x')", []tg{{"a.go", Redirect}}, 0},
		{"[System.IO.File]::Copy('a.go', 'b.go')", []tg{{"b.go", Copy}}, 0},
		{"[IO.File]::Delete(\"c.go\")", []tg{{"c.go", Remove}}, 0},
		{"cd sub; Set-Content a.go x", []tg{{"sub/a.go", Redirect}}, 0},
		{"Set-Location -Path sub && sc a.go x", []tg{{"sub/a.go", Redirect}}, 0},
		{"$f = 'v.go'; Set-Content $f x", []tg{{"v.go", Redirect}}, 0},
		{`$d = "src"; Set-Content "$d/w.go" x`, []tg{{"src/w.go", Redirect}}, 0},
		{"Set-Content $unknown x", nil, 1},
		{"Set-Content $env:TEMP\\x.go x", nil, 1},
		{"Set-Content $(Get-Name) x", nil, 1},
		{"Set-Content -Path env:FOO -Value 1", nil, 0},
		{"echo x > $null", nil, 0},
		{"if ($true) { Set-Content in.go x }", []tg{{"in.go", Redirect}}, 0},
		{"# Set-Content no.go x\nSet-Content yes.go x", []tg{{"yes.go", Redirect}}, 0},
		{"<# block\nSet-Content no.go #> Set-Content yes.go x", []tg{{"yes.go", Redirect}}, 0},
		{"Get-Content a.go; Select-String x b.go; go test ./...", nil, 0},
		{"& Set-Content q.go x", []tg{{"q.go", Redirect}}, 0},
		{"Set-Content `\n -Path cont.go x", []tg{{"cont.go", Redirect}}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.cmd, func(t *testing.T) {
			got, unknown := PowerShellTargets(tt.cmd, cwd)
			var want []Target
			for _, w := range tt.want {
				want = append(want, Target{Path: at(w.rel), Kind: w.kind})
			}
			if len(got) != len(want) || unknown != tt.unknown {
				t.Fatalf("got %v (unknown %d), want %v (unknown %d)", got, unknown, want, tt.unknown)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Errorf("target %d = %v, want %v", i, got[i], want[i])
				}
			}
		})
	}
}

// $env:NAME, ${env:NAME}, $HOME and $PWD expand, bare and in strings (#177):
// the name's case matters as it does to the OS, and $HOME is the user's
// profile folder on Windows, HOME elsewhere. One unset, empty, or set by the
// command is unknown.
func TestPowerShellTargetsEnv(t *testing.T) {
	cwd := t.TempDir()
	data := filepath.Join(cwd, "appdata")
	env(t, map[string]string{
		"APPDATA": data, "EMPTY": "",
		"HOME": filepath.Join(cwd, "home"), "USERPROFILE": filepath.Join(cwd, "profile"),
	})
	old := windows
	t.Cleanup(func() { windows = old })
	type tg struct {
		rel  string
		kind Kind
	}
	tests := []struct {
		os      string // "" for both, else "windows" or "unix": how names and $HOME are read
		cmd     string
		want    []tg
		unknown int
	}{
		{"", `Remove-Item -Recurse $env:APPDATA\stele`, []tg{{"appdata/stele", Remove}}, 0},
		{"", `Set-Content "$env:APPDATA\x.go" x`, []tg{{"appdata/x.go", Redirect}}, 0},
		{"", `Set-Content ${env:APPDATA}/y.go x`, []tg{{"appdata/y.go", Redirect}}, 0},
		{"", `echo 1 > "${env:APPDATA}\z.go"`, []tg{{"appdata/z.go", Redirect}}, 0},
		{"", `Set-Content $Env:APPDATA/a.go x`, []tg{{"appdata/a.go", Redirect}}, 0},
		{"", `$d = "$env:APPDATA\sub"; Set-Content $d\b.go x`, []tg{{"appdata/sub/b.go", Redirect}}, 0},
		{"", `cd $env:APPDATA; Set-Content c.go x`, []tg{{"appdata/c.go", Redirect}}, 0},
		{"", `git init $env:APPDATA\r`, []tg{{"appdata/r/.git", Create}}, 0},
		{"windows", `Set-Content $env:appdata\w.go x`, []tg{{"appdata/w.go", Redirect}}, 0},
		{"unix", `Set-Content $env:appdata\w.go x`, nil, 1},
		{"windows", `Set-Content $HOME\notes\x.go x`, []tg{{"profile/notes/x.go", Redirect}}, 0},
		{"unix", `Set-Content $HOME\notes\x.go x`, []tg{{"home/notes/x.go", Redirect}}, 0},
		{"windows", `Set-Content "$home/h.go" x; Set-Content ~/t.go x`, []tg{{"profile/h.go", Redirect}, {"profile/t.go", Redirect}}, 0},
		{"unix", `Set-Content "$home/h.go" x; Set-Content ~/t.go x`, []tg{{"home/h.go", Redirect}, {"home/t.go", Redirect}}, 0},
		{"", `cd sub; Set-Content $PWD\p.go x; Set-Content "$pwd/q.go" x`, []tg{{"sub/p.go", Redirect}, {"sub/q.go", Redirect}}, 0},
		{"", `Push-Location sub; Pop-Location; Set-Content $PWD\r.go x`, []tg{{"r.go", Redirect}}, 0},
		{"", `cd $unknown; Set-Content $PWD\x.go x`, nil, 1},
		{"", `Set-Content $env:NOPE\x.go x`, nil, 1},
		{"", `Set-Content $env:EMPTY\x.go x`, nil, 1},
		{"", `Set-Content ${env:}\x.go x`, nil, 1},
		{"", `Set-Content $PSHOME\x.go x`, nil, 1},
		{"", `Set-Content '$env:APPDATA\x.go' x`, nil, 0}, // a drive $env: that is no disk
		{"", "Set-Content \"`$env:APPDATA\\x.go\" x", nil, 0}, // a drive $env: that is no disk
		// Set by the command: unknown from then on, not read from outside.
		{"", `$env:APPDATA = 'elsewhere'; Set-Content $env:APPDATA\x.go x`, nil, 1},
		{"", `${env:APPDATA} = 'elsewhere'; Set-Content $env:APPDATA\x.go x`, nil, 1},
		{"", `Set-Content env:APPDATA x; Set-Content $env:APPDATA\x.go x`, nil, 1},
		{"", `Remove-Item Env:\APPDATA; Set-Content $env:APPDATA\x.go x`, nil, 1},
		{"", `iex '$env:APPDATA = 1'; Set-Content $env:APPDATA\x.go x`, nil, 1},
		{"", `$HOME = 'x'; Set-Content $HOME\x.go x`, nil, 1},
		{"", `$f = 'v.go'; Remove-Item variable:f; Set-Content $f x`, nil, 1},
	}
	for _, tt := range tests {
		for _, win := range []bool{false, true} {
			if (tt.os == "windows" && !win) || (tt.os == "unix" && win) {
				continue
			}
			t.Run(fmt.Sprintf("%s/windows=%v", tt.cmd, win), func(t *testing.T) {
				windows = win
				defer func() { windows = old }()
				got, unknown := PowerShellTargets(tt.cmd, cwd)
				var want []Target
				for _, w := range tt.want {
					want = append(want, Target{Path: filepath.Join(cwd, filepath.FromSlash(w.rel)), Kind: w.kind})
				}
				if len(got) != len(want) || unknown != tt.unknown {
					t.Fatalf("got %v (unknown %d), want %v (unknown %d)", got, unknown, want, tt.unknown)
				}
				for i := range want {
					if got[i] != want[i] {
						t.Errorf("target %d = %v, want %v", i, got[i], want[i])
					}
				}
			})
		}
	}
}

// A variable the command sets in a way stele does not follow is unknown from
// then on, never read from outside, and a path that is no file is no target
// (#181).
func TestPowerShellTargetsSetByCommand(t *testing.T) {
	cwd := t.TempDir()
	env(t, map[string]string{
		"APPDATA": filepath.Join(cwd, "appdata"),
		"HOME":    filepath.Join(cwd, "home"), "USERPROFILE": filepath.Join(cwd, "profile"),
	})
	old := windows
	t.Cleanup(func() { windows = old })
	type tg struct {
		rel  string
		kind Kind
	}
	use := `; Set-Content $env:APPDATA\x.go x`
	tests := []struct {
		os      string // "" for both, else "windows", "unix", or "host" for the OS the test runs on
		cmd     string
		want    []tg
		unknown int
	}{
		// Set-Item and the like on env: or variable:, any argument.
		{"", `Set-Item env:APPDATA C:\other` + use, nil, 1},
		{"", `si env:APPDATA q` + use, nil, 1},
		{"", `Set-Item -Path Env:APPDATA -Value q` + use, nil, 1},
		{"", `Set-Item -Path:Env:\APPDATA -Value q` + use, nil, 1},
		{"", `Set-Item -LiteralPath env:APPDATA q` + use, nil, 1},
		{"", `Clear-Item env:APPDATA` + use, nil, 1},
		{"", `Microsoft.PowerShell.Management\Set-Item Environment::APPDATA q` + use, nil, 1},
		{"", `Rename-Item env:FOO APPDATA` + use, nil, 1},
		{"", `Rename-Item -Path env:FOO -NewName APPDATA` + use, nil, 1},
		{"", `Copy-Item env:FOO -Destination env:APPDATA` + use, nil, 1},
		{"", `Move-Item env:FOO env:APPDATA` + use, nil, 1},
		{"", `Copy-Item env:FOO dst.go`, nil, 1},
		{"", `New-Item -Path env: -Name APPDATA -Value q` + use, nil, 1},
		{"", `Set-Item env:APPDATA, env:B q` + use, nil, 1},
		{"", `$p = 'env:APPDATA'; Set-Item $p q` + use, nil, 1},
		{"", `Set-Item env:$n q` + use, nil, 1},
		{"", `Remove-Item env:*` + use, nil, 1},
		{"", `[Environment]::SetEnvironmentVariable('APPDATA', 'q')` + use, nil, 1},
		{"", `[System.Environment]::SetEnvironmentVariable($n, 'q')` + use, nil, 1},
		{"", `$f = 'v.go'; Set-Item variable:f w.go; Set-Content $f x`, nil, 1},
		{"", `Set-Item variable:HOME q; Set-Content $HOME\x.go x`, nil, 1},
		{"", `Set-Item env:OTHER q` + use, []tg{{"appdata/x.go", Redirect}}, 0},
		{"", `Get-ChildItem env:; Get-Item env:APPDATA; Test-Path variable:x` + use, []tg{{"appdata/x.go", Redirect}}, 0},
		{"", `cd env:; cd C:\; Push-Location variable:` + use, []tg{{"appdata/x.go", Redirect}}, 0},
		{"windows", `Set-Item env:appdata q` + use, nil, 1},
		// A nested bash reads the environment this command left.
		{"host", `bash -c 'echo > $APPDATA/x.go'`, []tg{{"appdata/x.go", Redirect}}, 0},
		{"", `$env:APPDATA = 'q'; bash -c 'echo > $APPDATA/x.go'`, nil, 1},
		{"", `$env:appdata = 'q'; bash -c 'echo > $APPDATA/x.go'`, nil, 1},
		{"", `Set-Item env:APPDATA q; sh -c 'echo > "${APPDATA}/x.go"'`, nil, 1},
		{"", `Remove-Item env:*; bash -c 'echo > $APPDATA/x.go'`, nil, 1},
		{"", `$env:HOME = 'q'; bash -c 'echo > ~/x.go'`, nil, 1},
		{"", `$env:APPDATA = 'q'; bash -c 'APPDATA=w; echo > $APPDATA/x.go'`, []tg{{"w/x.go", Redirect}}, 0},
		{"", `$env:APPDATA = 'q'; bash -c 'eval "echo > \$APPDATA/x.go"'`, nil, 1},
		{"", `$env:APPDATA = 'q'; bash -c 'bash -c "echo > \$APPDATA/x.go"'`, nil, 1},
		// cmd's own variables.
		{"", `cmd /c "echo x > %APPDATA%\x.go"`, nil, 1},
		{"", `cmd /v:on /c "echo x > !APPDATA!\x.go"`, nil, 1},
		{"", `cmd /c "echo x! > y.go"`, []tg{{"y.go", Redirect}}, 0},
		// foreach sets its variable.
		{"", `foreach ($env:APPDATA in 'a', 'b') { }` + use, nil, 1},
		{"", `$f = 'v.go'; foreach ($f in 'a', 'b') { Get-Item $f }; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; foreach ($g in 'a') { }; Set-Content $f x`, []tg{{"v.go", Redirect}}, 0},
		// Set-Variable and the rest forget the variables they name.
		{"", `$f = 'v.go'; Set-Variable f w.go; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; sv -Name f -Value w.go; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; New-Variable -Name f -Value w.go -Force; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; nv f w.go; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; Clear-Variable f; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; clv -Name f; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; Remove-Variable -Name g, f; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; rv f; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; Set-Variable -Name global:f -Value w.go; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; Remove-Variable *; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; Remove-Variable $n; Set-Content $f x`, nil, 1},
		{"", `$f = 'v.go'; Set-Variable HOME q; Set-Content $HOME\x.go x`, nil, 1},
		{"", `$f = 'v.go'; Remove-Variable g; Set-Content $f x`, []tg{{"v.go", Redirect}}, 0},
		// An argument that starts with a variable and a member is an
		// expression; in a string, or after other text, it is not.
		{"", `Set-Content $env:APPDATA.bak x`, nil, 1},
		{"", `$f = 'v'; Set-Content $f.bak x`, nil, 1},
		{"", `$f = 'v'; Set-Content ${f}.bak x`, nil, 1},
		{"", `$f = 'v'; Set-Content $f[0] x`, nil, 1},
		{"", `$f = 'v'; Set-Content $f.Substring(0) x`, nil, 1},
		{"", `$f = 'v'; Set-Content "$f.bak" x`, []tg{{"v.bak", Redirect}}, 0},
		{"", `$f = 'v'; Set-Content a$f.bak x`, []tg{{"av.bak", Redirect}}, 0},
		{"", `$f = 'v'; Set-Content $f/a.go x`, []tg{{"v/a.go", Redirect}}, 0},
		{"", `Set-Content "$env:APPDATA.bak" x`, []tg{{"appdata.bak", Redirect}}, 0},
		{"", `$f = 'v'; [IO.File]::WriteAllText($f.go, 'x')`, nil, 1},
		// cd to a drive that is no disk: a relative path is no file there.
		{"", `cd env:; Set-Content APPDATA x` + use, nil, 1},
		{"", `Set-Location Env:\; Rename-Item FOO APPDATA` + use, nil, 1},
		{"", `$f = 'v.go'; Push-Location variable:; Set-Content f w.go; Pop-Location; Set-Content $f x; Set-Content a.go x`, []tg{{"a.go", Redirect}}, 1},
		{"", `cd HKLM:\Software; Set-Content a.go x`, nil, 1},
		{"", `cd function:; Set-Content a.go x`, nil, 1},
		{"", `Push-Location Cert:\; Pop-Location; Set-Content a.go x`, []tg{{"a.go", Redirect}}, 0},
	}
	for _, tt := range tests {
		for _, win := range []bool{false, true} {
			if (tt.os == "windows" && !win) || (tt.os == "unix" && win) || (tt.os == "host" && win != (runtime.GOOS == "windows")) {
				continue
			}
			t.Run(fmt.Sprintf("%s/windows=%v", tt.cmd, win), func(t *testing.T) {
				windows = win
				defer func() { windows = old }()
				got, unknown := PowerShellTargets(tt.cmd, cwd)
				var want []Target
				for _, w := range tt.want {
					want = append(want, Target{Path: filepath.Join(cwd, filepath.FromSlash(w.rel)), Kind: w.kind})
				}
				if len(got) != len(want) || unknown != tt.unknown {
					t.Fatalf("got %v (unknown %d), want %v (unknown %d)", got, unknown, want, tt.unknown)
				}
				for i := range want {
					if got[i] != want[i] {
						t.Errorf("target %d = %v, want %v", i, got[i], want[i])
					}
				}
			})
		}
	}
}

// bash's ~ is USERPROFILE on Windows when HOME is unset: unknown once the
// command sets it (#181).
func TestTargetsTildeUserProfile(t *testing.T) {
	cwd := t.TempDir()
	profile := filepath.Join(cwd, "profile")
	env(t, map[string]string{"USERPROFILE": profile})
	old := windows
	t.Cleanup(func() { windows = old })
	windows = true
	if got, unknown := Targets("echo > ~/a.go", cwd); runtime.GOOS == "windows" && (len(got) != 1 || got[0].Path != filepath.Join(profile, "a.go") || unknown != 0) {
		t.Errorf("~: %v, unknown %d", got, unknown) // elsewhere the profile's path is no Windows path
	}
	if got, unknown := Targets("USERPROFILE=/q; echo > ~/a.go", cwd); len(got) != 0 || unknown != 1 {
		t.Errorf("USERPROFILE set: %v, unknown %d", got, unknown)
	}
	if got, unknown := PowerShellTargets(`$env:USERPROFILE = 'q'; bash -c 'echo > ~/a.go'`, cwd); len(got) != 0 || unknown != 1 {
		t.Errorf("USERPROFILE set in PowerShell: %v, unknown %d", got, unknown)
	}
}

func TestPowerShellTargetsAbsoluteAndHome(t *testing.T) {
	cwd := t.TempDir()
	abs := filepath.Join(t.TempDir(), "abs.go")
	got, _ := PowerShellTargets("Set-Content -Path '"+abs+"' x", cwd)
	if len(got) != 1 || got[0].Path != abs {
		t.Errorf("absolute: %v", got)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	got, _ = PowerShellTargets("Set-Content ~/h.go x", cwd)
	if len(got) != 1 || got[0].Path != filepath.Join(home, "h.go") {
		t.Errorf("home: %v", got)
	}
	if got, unknown := PowerShellTargets("Set-Content a.go x", ""); len(got) != 0 || unknown != 1 {
		t.Errorf("no cwd: %v, %d", got, unknown)
	}
}

func TestPowerShellTargetsGlob(t *testing.T) {
	cwd := t.TempDir()
	for _, f := range []string{"a.go", "b.go", "c.md"} {
		if err := os.WriteFile(filepath.Join(cwd, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := PowerShellTargets("Remove-Item *.go", cwd)
	if len(got) != 2 || !strings.HasSuffix(got[0].Path, "a.go") || got[1].Kind != Remove {
		t.Errorf("glob: %v", got)
	}
	got, _ = PowerShellTargets("Remove-Item -LiteralPath *.go", cwd)
	if len(got) != 1 || filepath.Base(got[0].Path) != "*.go" {
		t.Errorf("a literal path is not a glob: %v", got)
	}
}

func TestPowerShellTargetsCaps(t *testing.T) {
	if got, unknown := PowerShellTargets(strings.Repeat("x", maxCommand+1), t.TempDir()); got != nil || unknown != 1 {
		t.Errorf("an over-long command: %v, %d", got, unknown)
	}
	var b strings.Builder
	for i := 0; i < maxTargets+10; i++ {
		b.WriteString("echo x > f" + strings.Repeat("a", i+1) + ".go; ")
	}
	if got, _ := PowerShellTargets(b.String(), t.TempDir()); len(got) != maxTargets {
		t.Errorf("%d targets, want the cap %d", len(got), maxTargets)
	}
	// A variable that holds itself, run four times a level, stops within the
	// budget of nested script read.
	start := time.Now()
	for _, cmd := range []string{
		"$x = 'iex $x; iex $x; iex $x; iex $x'; iex $x",
		// Across dialects: PowerShell, bash -c and eval in one fan-out.
		`$x = 'iex $x; bash -c "eval ''echo > a''; eval x"; pwsh -c "iex x"; iex $x'; iex $x`,
	} {
		r := &results{seen: map[string]int{}}
		p := &psReader{res: r, vars: map[string]string{}, dir: "/w", dirOK: true}
		p.run(cmd)
		// An iex it cannot read makes every variable unknown (#226), $x too,
		// so the fan-out may stop short of the budget: it never passes it.
		if r.unknown == 0 {
			t.Errorf("%s: unknown %d, nested %d: nothing was unknown", cmd, r.unknown, r.nested)
		}
		if limit := maxNested + readCost + len(cmd); r.nested > limit {
			t.Errorf("%s: nested %d, past the budget's bound %d", cmd, r.nested, limit)
		}
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("iex of itself took %v", d)
	}
}

// A string's variables share the bash budget of bytes expanded (#171): many
// copies of a long variable, or a chain of doublings, stop at it. Counted in
// bytes expanded and allocated, not timed (#138).
func TestPowerShellTargetsExpandBudget(t *testing.T) {
	big := strings.Repeat("a", 50<<10)
	chain := "$v0 = '" + big + "'; "
	for i := range 30 {
		chain += fmt.Sprintf("$v%d = \"$v%d$v%d\"; ", i+1, i, i)
	}
	for _, cmd := range []string{
		"$x = '" + big + "'; Set-Content -Path \"" + strings.Repeat("$x", 20000) + "\" -Value 1",
		"$x = '" + big + "'; echo 1 > \"" + strings.Repeat("${x}", 20000) + "\"",
		chain + "echo 1 > $v30",
	} {
		r := &results{seen: map[string]int{}}
		p := &psReader{res: r, vars: map[string]string{}, dir: "/w", dirOK: true}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		p.run(cmd)
		runtime.ReadMemStats(&after)
		if r.unknown == 0 || r.grown != maxExpand+1 || len(r.out) != 0 {
			t.Errorf("%.40s…: %v, unknown %d, expanded %d: the budget %d was not hit", cmd, r.out, r.unknown, r.grown, maxExpand)
		}
		if got, limit := after.TotalAlloc-before.TotalAlloc, uint64(64<<20); got > limit {
			t.Errorf("%.40s…: allocated %d MiB, limit %d MiB", cmd, got>>20, limit>>20)
		}
	}
	// $env: and $HOME share it, and the environment is read once a name,
	// on Windows whatever case the name is written in: each read there
	// copies the value.
	reads := map[string]int{}
	old, oldWindows := getenv, windows
	t.Cleanup(func() { getenv, windows = old, oldWindows })
	getenv = func(k string) string {
		reads[k]++
		return map[string]string{"HOME": "/h", "USERPROFILE": "/h", "BIG": strings.Repeat("b", 32<<10)}[k]
	}
	fakeEnviron(t, map[string]string{"HOME": "/h", "USERPROFILE": "/h", "BIG": strings.Repeat("b", 32<<10)})
	spend := "$x = '" + big + "'; echo 1 > \"" + strings.Repeat("$x", 21) + "\"; "
	for _, win := range []bool{false, true} {
		windows = win
		for _, cmd := range []string{
			"echo 1 > \"" + strings.Repeat("$env:BIG", 7000) + "\"",
			"echo 1 > \"" + strings.Repeat("${env:BIG}$Env:BIG", 3500) + "\"",
			spend + "echo 1 > \"" + strings.Repeat("$env:BIG", 7000) + "\"",
			spend + "echo 1 > \"" + strings.Repeat("$HOME", 7000) + "\"",
			spend + strings.Repeat("echo 1 > ~/x; ", 7000),
			"cd '" + big[:2000] + "'; echo 1 > \"" + strings.Repeat("$PWD", 20000) + "\"", // a directory within maxPath
		} {
			clear(reads)
			r := &results{seen: map[string]int{}}
			p := &psReader{res: r, vars: map[string]string{}, dir: "/w", dirOK: true}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			p.run(cmd)
			runtime.ReadMemStats(&after)
			if r.unknown == 0 || r.grown != maxExpand+1 {
				t.Errorf("windows=%v %.40s…: unknown %d, expanded %d: the budget %d was not hit", win, cmd, r.unknown, r.grown, maxExpand)
			}
			if got, limit := after.TotalAlloc-before.TotalAlloc, uint64(64<<20); got > limit {
				t.Errorf("windows=%v %.40s…: allocated %d MiB, limit %d MiB", win, cmd, got>>20, limit>>20)
			}
			for k, n := range reads {
				if n > 1 {
					t.Errorf("windows=%v %.40s…: %s read %d times", win, cmd, k, n)
				}
			}
		}
	}
	// $env:Big and $env:BIG are one variable on Windows, two elsewhere.
	windows = true
	clear(reads)
	PowerShellTargets(`echo 1 > "$env:big$env:Big$ENV:BIG"`, "/w")
	if len(reads) != 1 || reads["BIG"] != 1 {
		t.Errorf("windows: reads %v, want BIG once", reads)
	}
	windows = false
	clear(reads)
	PowerShellTargets(`echo 1 > "$ENV:BIG$env:Big"`, "/w")
	if len(reads) != 2 || reads["BIG"] != 1 || reads["Big"] != 1 {
		t.Errorf("unix: reads %v, want BIG and Big", reads)
	}
	getenv, windows = old, oldWindows
	cwd := t.TempDir()
	// Past the budget, a path that expands is unknown; one written out is
	// still seen.
	over := "$x = '" + big + "'; echo 1 > \"" + strings.Repeat("$x", 30) + "\"; echo 1 > b.go"
	if got, unknown := PowerShellTargets(over, cwd); len(got) != 1 || filepath.Base(got[0].Path) != "b.go" || unknown == 0 {
		t.Errorf("past the budget: %v, unknown %d; want b.go and unknown", got, unknown)
	}
	// Within it, a long value named a few times is still read: the path it
	// makes is longer than maxPath, so the one unknown is that path's.
	x := strings.Repeat("a", 100<<10)
	within := "$x = '" + x + "'; Set-Content -Path \"" + strings.Repeat("$x", 9) + ".go\" -Value 1"
	r := &results{seen: map[string]int{}}
	(&psReader{res: r, vars: map[string]string{}, set: map[string]bool{}, dir: cwd, dirOK: true}).run(within)
	if len(r.out) != 0 || r.unknown != 1 || r.grown != 9*len(x) {
		t.Errorf("within the budget: %d targets, unknown %d, expanded %d; want none, 1 and %d", len(r.out), r.unknown, r.grown, 9*len(x))
	}
}

// Copy-Item and Move-Item with a wildcard source are unknown, not a copy to
// a file named as the wildcard is; -LiteralPath takes it as written (#208).
func TestPowerShellTargetsCopyWildcard(t *testing.T) {
	g := t.TempDir()
	dst := filepath.Join(g, "dst")
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"a.go", "b.go"} {
		if err := os.WriteFile(filepath.Join(g, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	other := t.TempDir()
	for _, tt := range []struct {
		command, cwd string
		want         []Target
		unknown      int
	}{
		{"Copy-Item a.go -Destination dst", g, []Target{{filepath.Join(dst, "a.go"), Copy}}, 0},
		{"Copy-Item *.go -Destination dst", g, nil, 1},
		{"Copy-Item a?go, b.go dst", g, []Target{{filepath.Join(dst, "b.go"), Copy}}, 1},
		// The removal is Remove-Item's glob; the copy is unknown.
		{"Move-Item *.go dst", g, []Target{{filepath.Join(g, "a.go"), Remove}, {filepath.Join(g, "b.go"), Remove}}, 1},
		{"Copy-Item '" + g + "/*.go'", other, nil, 1},
		{"Copy-Item '" + g + "/a.go'", other, []Target{{filepath.Join(other, "a.go"), Copy}}, 0},
		{"Copy-Item -LiteralPath '*.go' -Destination dst", g, []Target{{filepath.Join(dst, "*.go"), Copy}}, 0},
		{"cd $x; Copy-Item *.go -Destination '" + dst + "'", g, nil, 1},
		{"cd " + strings.Repeat("a/", maxPath/2) + "; Copy-Item *.go -Destination '" + dst + "'", g, nil, 1},
	} {
		got, unknown := PowerShellTargets(tt.command, tt.cwd)
		if !slices.Equal(got, tt.want) || unknown != tt.unknown {
			t.Errorf("%.60s: %v, unknown %d; want %v, %d", tt.command, got, unknown, tt.want, tt.unknown)
		}
	}
}

// A path longer than maxPath is unknown, never cut short, as in bash: the
// directory Set-Location or Push-Location moves past it too, and Pop-Location
// goes back to the one it left (#203).
func TestPowerShellTargetsMaxPath(t *testing.T) {
	fit := strings.Repeat("a", maxPath-len(cwd)-1)
	deep := strings.Repeat("a/", (maxPath-len(cwd))/2+1)
	for _, tt := range []struct {
		command string
		want    []Target
		unknown int
	}{
		{"Set-Content " + fit + " x", []Target{at(fit, Redirect)}, 0},
		{"Set-Content " + fit + "b x", nil, 1},
		{"Set-Location " + fit + "b; Set-Content ../f x", nil, 1},
		{"Set-Location " + deep + "; Set-Content f x", nil, 1},
		{"cd " + deep + "; cd ..; cd ..; echo 1 > f", nil, 1},
		{"Push-Location " + deep + "; Set-Content f x", nil, 1},
		{"Push-Location " + deep + "; Pop-Location; Set-Content f x", []Target{at("f", Redirect)}, 0},
		{"cd " + fit[:len(fit)-2] + "; cd b/..; echo 1 > f", []Target{at(fit[:len(fit)-2]+"/f", Redirect)}, 0},
	} {
		got, unknown := PowerShellTargets(tt.command, cwd)
		if !slices.Equal(got, tt.want) || unknown != tt.unknown {
			t.Errorf("%.30s…%s: %v, unknown %d; want %v, %d", tt.command, tt.command[max(0, len(tt.command)-30):], got, unknown, tt.want, tt.unknown)
		}
	}
}

// Resolving against a deep directory cleans each path, not the directory
// again at each Set-Location and target (#203), as in bash.
func TestPowerShellTargetsDeepDirLinear(t *testing.T) {
	for _, command := range []string{
		fill("", "Set-Location a; Set-Content f x; "),
		fill("", "cd a; echo 1 > f; "),
		fill("", "Push-Location a; echo 1 > f; "),
		fill("", "cd a; "),
		fill(deepDir, "echo 1 > f; "),
		fill(deepDir, "cd ..; cd a; "),
		fill(deepDir, "Push-Location a; Pop-Location; "),
		fill(deepDir, "cd ../a; echo 1 > ../b; "),
		fill(deepDir, `echo 1 > "$PWD/f"; `),
	} {
		r := &results{seen: map[string]int{}}
		(&psReader{res: r, vars: map[string]string{}, set: map[string]bool{}, dir: cwd, dirOK: true}).run(command)
		if r.cleaned > 2*len(command)+r.grown {
			t.Errorf("%.20s…%s (%d bytes): %d bytes cleaned", command, command[len(command)-20:], len(command), r.cleaned)
		}
	}
}

func FuzzPowerShellTargets(f *testing.F) {
	f.Add("Set-Content -Path a.go -Value x; Remove-Item b.go")
	f.Add("[IO.File]::WriteAllText('a.go', \"$x\")")
	f.Add("git -C $d clone u; mkdir -Name x; ni -ItemType Directory a, b")
	f.Add(`$env:A = 1; sc "${env:HOME}\$env:A$HOME$PWD" x; Remove-Item Env:\A, variable:x; cd ~; ni ${env:}`)
	f.Add(`si -Path:env:A 1; Rename-Item env:B C; foreach ($env:A in 1) {}; sv -Name x, $y; bash -c 'echo > ~/$A'; cmd /v /c "echo > %A%!B!"`)
	f.Add(`cd env:; sc A x; pushd HKLM:\x; popd; sc $x.a[0].b(1)::c x; sc $x.'y' x; [Environment]::SetEnvironmentVariable($n)`)
	f.Fuzz(func(t *testing.T, cmd string) {
		ts, _ := PowerShellTargets(cmd, "/w")
		for _, x := range ts {
			if x.Path == "" {
				t.Fatalf("empty path from %q", cmd)
			}
		}
	})
}
