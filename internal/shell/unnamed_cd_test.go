package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// withEnv makes the hook's environment exactly env, as getenv reads it.
func withEnv(t *testing.T, env map[string]string) {
	t.Helper()
	old := getenv
	getenv = func(k string) string { return env[k] }
	fakeEnviron(t, env)
	t.Cleanup(func() { getenv = old })
}

// realDir is a new folder whose path has no link and no short name in it, as
// git reads it, with the folders sub, docs and home in it.
func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"sub", "docs", "home", filepath.Join("home", "sub")} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// ucase is a command that reads the same in both dialects, up to how it is
// written: bash and ps, each "" when the dialect has no such form.
type ucase struct {
	name     string
	bash, ps string
	over     bool     // the hook asks
	want     []string // the targets placed, relative to the folder the command starts in
}

func (c ucase) run(t *testing.T, dir string) {
	t.Helper()
	sub := func(s string) string { return strings.ReplaceAll(s, "{ROOT}", filepath.ToSlash(dir)) }
	check := func(t *testing.T, dialect string, r Result) {
		t.Helper()
		if got := rels(t, r, dir); r.Over != c.over || !slices.Equal(got, c.want) {
			t.Errorf("%s: targets %v over %v (unknown %d), want %v over %v", dialect, got, r.Over, r.Unknown, c.want, c.over)
		}
	}
	if c.bash != "" {
		check(t, "bash "+sub(c.bash), Read(sub(c.bash), dir))
	}
	if c.ps != "" {
		check(t, "powershell "+sub(c.ps), ReadPowerShell(sub(c.ps), dir))
	}
}

// A relative write placed after a cd to a folder stele cannot name sets Over,
// in both dialects: an unknown target is fine only when the hook asks (D113,
// #264). A read, a path in full, a cd to a folder in full and a subshell are not.
func TestUnnamedCdAsks(t *testing.T) {
	dir := realDir(t)
	withEnv(t, map[string]string{"HOME": filepath.Join(dir, "home"), "USERPROFILE": filepath.Join(dir, "home")})
	for _, c := range []ucase{
		// The inputs of the issue.
		{"a substitution", `cd "$(dirname "$f")"; echo x > secret.go`, `$v = (Get-Item x).Parent; cd $v; Set-Content secret.go y`, true, nil},
		{"a variable", `cd $D; echo > f`, `cd $v; Set-Content f y`, true, nil},
		{"a variable, quoted", `cd "$D"; echo x > f`, `cd "$v"; Set-Content f y`, true, nil},
		{"Set-Location", ``, `Set-Location $v; Set-Content f y`, true, nil},
		{"the folder of the script", `cd "$(dirname "$0")"; echo x > f`, `cd (Split-Path $PSCommandPath); Set-Content f y`, true, nil},
		{"a new temporary folder", `cd "$(mktemp -d)"; echo x > f`, ``, true, nil},
		{"cd -, first", `cd -; echo x > f`, `cd -; Set-Content f y`, true, nil},
		{"cd with two words", `cd a b; echo x > f`, ``, true, nil},
		{"a variable that is not set", `cd "$NOT_SET_ANYWHERE"; echo x > f`, `cd $env:NOT_SET_ANYWHERE; Set-Content f y`, true, nil},
		// Every way of writing a relative path.
		{"$PWD", `cd $D; echo x > $PWD/f`, `cd $v; Set-Content "$PWD\f" y`, true, nil},
		{"a glob", `cd $D; echo x > *.go`, `cd $v; Set-Content *.go y`, true, nil},
		{"a second relative cd", `cd $D; cd sub; echo x > f`, `cd $v; cd sub; Set-Content f y`, true, nil},
		{"rm", `cd $D; rm a.go`, `cd $v; Remove-Item a.go`, true, nil},
		{"touch", `cd $D; touch a.go`, `cd $v; New-Item a.go`, true, nil},
		{"tee", `cd $D; echo x | tee a.go`, `cd $v; 'x' | Out-File a.go`, true, nil},
		{"a redirection", `cd $D; echo x > a.go`, `cd $v; 'x' > a.go`, true, nil},
		{"a write before the cd is placed", `echo x > a.go; cd $D; echo x > b.go`, `Set-Content a.go y; cd $v; Set-Content b.go y`, true, []string{"a.go"}},
		{"a push of a folder it cannot name", `pushd $D; echo x > f`, `Push-Location $v; Set-Content f y`, true, nil},
		{"in a list", `cd $D && echo x > f`, `cd $v; if ($true) { Set-Content f y }`, true, nil},
		// What does not ask.
		{"a read", `cd "$(dirname "$f")"; cat a.go`, `cd $v; Get-Content a.go`, false, nil},
		{"nothing after", `cd "$(dirname "$f")"`, `cd $v`, false, nil},
		{"a path in full", `cd $D; echo x > {ROOT}/f`, `cd $v; Set-Content {ROOT}/f y`, false, []string{"f"}},
		{"a cd in full recovers", `cd $D; cd {ROOT}/sub; echo x > f`, `cd $v; cd {ROOT}/sub; Set-Content f y`, false, []string{"sub/f"}},
		{"a known relative cd", `cd sub; echo x > f`, `cd sub; Set-Content f y`, false, []string{"sub/f"}},
		{"a cd in full", `cd {ROOT}/sub; echo x > f`, `cd {ROOT}/sub; Set-Content f y`, false, []string{"sub/f"}},
		{"no cd", `echo x > f`, `Set-Content f y`, false, []string{"f"}},
		{"a subshell does not leak", `(cd $D; true); echo x > f`, ``, false, []string{"f"}},
		{"a substitution does not leak", `echo $(cd $D; true); echo x > f`, ``, false, []string{"f"}},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(t, dir) })
	}
	// Inside the subshell the folder is not known, and a relative write asks.
	for _, c := range []ucase{
		{"in a subshell", `(cd $D; echo x > a.go); echo y > b.go`, ``, true, []string{"b.go"}},
		{"in a substitution", `echo $(cd $D; echo x > a.go); echo y > b.go`, ``, true, []string{"b.go"}},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(t, dir) })
	}
}

// What was Over or missing before keeps its message: an earlier call's
// variable is a cause of its own (D104), not this one (D113).
func TestUnnamedCdKeepsOtherCauses(t *testing.T) {
	dir := realDir(t)
	r := ReadPowerShellIn(`cd $v; Set-Content f y`, dir, false)
	if !r.Over || !r.SessionSet {
		t.Errorf("a variable an earlier call may have set: over %v, session set %v; want over, session set", r.Over, r.SessionSet)
	}
	r = ReadPowerShellIn(`$v = (Get-Item x).Parent; cd $v; Set-Content f y`, dir, false)
	if !r.Over {
		t.Errorf("a variable the call set from what it cannot read: over %v, want over", r.Over)
	}
	if r := ReadPowerShell(`param($d) cd $d; Set-Content f y`, dir); !r.Over {
		t.Error("a parameter does not ask")
	}
}

// The folders stele can name from where it is stay named, with no ask: home,
// from the environment of the hook, unless the command set it; and a variable
// of the environment that the command did not set.
func TestUnnamedCdResolved(t *testing.T) {
	dir := realDir(t)
	home := filepath.Join(dir, "home")
	withEnv(t, map[string]string{"HOME": home, "USERPROFILE": home, "TMPDIR": filepath.Join(dir, "docs"), "TEMP": filepath.Join(dir, "docs")})
	at := func(rel string) []string { return []string{rel} }
	for _, c := range []struct {
		name, bash, ps string
		want           []string // relative to dir
	}{
		{"home", `cd ~; echo x > f`, `cd ~; Set-Content f y`, at("home/f")},
		{"no word", `cd; echo x > f`, ``, at("home/f")},
		{"under home", `cd ~/sub; echo x > f`, `cd ~/sub; Set-Content f y`, at("home/sub/f")},
		{"$HOME", `cd $HOME; echo x > f`, `cd $HOME; Set-Content f y`, at("home/f")},
		{"$HOME quoted", `cd "$HOME"; echo x > f`, `cd "$HOME"; Set-Content f y`, at("home/f")},
		{"under $HOME", `cd $HOME/sub; echo x > f`, `cd $HOME/sub; Set-Content f y`, at("home/sub/f")},
		{"a temporary folder variable", `cd "$TMPDIR"; echo x > f`, `cd $env:TEMP; Set-Content f y`, at("docs/f")},
		{"the profile", `cd "$USERPROFILE"; echo x > f`, `cd $env:USERPROFILE; Set-Content f y`, at("home/f")},
	} {
		t.Run(c.name, func(t *testing.T) {
			(ucase{c.name, c.bash, c.ps, false, c.want}).run(t, dir)
		})
	}
}

// A variable the command set is not the environment's: the hook's value is
// not used for it (D113).
func TestUnnamedCdHomeSetHere(t *testing.T) {
	dir := realDir(t)
	home := filepath.Join(dir, "home")
	withEnv(t, map[string]string{"HOME": home, "USERPROFILE": home, "TMPDIR": filepath.Join(dir, "docs")})
	for _, c := range []ucase{
		{"HOME set, no word", `HOME=$X; cd; echo x > f`, ``, true, nil},
		{"HOME set, ~", `HOME=$X; cd ~; echo x > f`, `$env:USERPROFILE = $x; cd ~; Set-Content f y`, true, nil},
		{"HOME exported, ~", `export HOME=$X; cd ~; echo x > f`, `$env:HOME = $x; cd ~; Set-Content f y`, true, nil},
		{"HOME set, $HOME", `HOME=$X; cd $HOME; echo x > f`, `$env:USERPROFILE = $x; cd $env:USERPROFILE; Set-Content f y`, true, nil},
		{"TMPDIR set", `TMPDIR=$X; cd "$TMPDIR"; echo x > f`, `$env:TEMP = $x; cd $env:TEMP; Set-Content f y`, true, nil},
		{"the environment of a script", `. ./env.sh; cd "$TMPDIR"; echo x > f`, ``, true, nil},
		{"a name it does not have", `cd "$NOT_THERE"; echo x > f`, `cd $env:NOT_THERE; Set-Content f y`, true, nil},
		{"HOME set to a path", `HOME={ROOT}/sub; cd $HOME; echo x > f`, ``, false, []string{"sub/f"}},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(t, dir) })
	}
	// In a session an earlier call may have set what the environment holds.
	for _, c := range []struct {
		name, ps string
		over     bool
		sess     bool
	}{
		{"~", `cd ~; Set-Content f y`, false, false},
		{"$HOME", `cd $HOME; Set-Content f y`, false, false},
		{"$env:USERPROFILE", `cd $env:USERPROFILE; Set-Content f y`, true, true},
		{"$env:TEMP", `cd $env:TEMP; Set-Content f y`, true, true},
	} {
		r := ReadPowerShellIn(c.ps, dir, false)
		if r.Over != c.over || r.SessionSet != c.sess {
			t.Errorf("session %s: over %v, session set %v; want %v, %v", c.name, r.Over, r.SessionSet, c.over, c.sess)
		}
	}
}

// cd - goes back to where the last cd in the command came from, when that is
// known: the folder, in the same list. Otherwise it is not known, and asks.
func TestBashCdDash(t *testing.T) {
	dir := realDir(t)
	for _, c := range []ucase{
		{"back", `cd {ROOT}/sub; cd {ROOT}/docs; cd -; echo x > f`, ``, false, []string{"sub/f"}},
		{"back to the start", `cd {ROOT}/sub; cd -; echo x > f`, ``, false, []string{"f"}},
		{"relative", `cd sub; cd ../docs; cd -; echo x > f`, ``, false, []string{"sub/f"}},
		{"twice", `cd {ROOT}/sub; cd {ROOT}/docs; cd -; cd -; echo x > f`, ``, false, []string{"docs/f"}},
		{"quoted", `cd {ROOT}/sub; cd {ROOT}/docs; cd "-"; echo x > f`, ``, false, []string{"sub/f"}},
		{"-- and -P", `cd {ROOT}/sub; cd {ROOT}/docs; cd -P -; echo x > f`, ``, false, []string{"sub/f"}},
		{"pushd then cd -", `pushd {ROOT}/sub; cd {ROOT}/docs; cd -; echo x > f`, ``, false, []string{"sub/f"}},
		{"newline", "cd {ROOT}/sub\ncd {ROOT}/docs\ncd -\necho x > f", ``, false, []string{"sub/f"}},
		// Not known.
		{"first", `cd -; echo x > f`, ``, true, nil},
		{"pushd -", `cd {ROOT}/sub; cd {ROOT}/docs; pushd -; echo x > f`, ``, true, nil},
		{"OLDPWD set", `cd {ROOT}/sub; cd {ROOT}/docs; OLDPWD=$X; cd -; echo x > f`, ``, true, nil},
		{"OLDPWD set to a path", `cd {ROOT}/sub; cd {ROOT}/docs; OLDPWD={ROOT}/home; cd -; echo x > f`, ``, true, nil},
		{"after a subshell", `cd {ROOT}/sub; (cd {ROOT}/docs); cd -; echo x > f`, ``, true, nil},
		{"after a subshell that went back", `cd {ROOT}/sub; (cd {ROOT}/docs; cd {ROOT}/sub); cd -; echo x > f`, ``, true, nil},
		{"after a group", `cd {ROOT}/sub; { cd {ROOT}/docs; }; cd -; echo x > f`, ``, true, nil},
		{"in a subshell, from before", `cd {ROOT}/sub; cd {ROOT}/docs; (cd -; echo x > f)`, ``, true, nil},
		{"after a list", `cd {ROOT}/sub && cd {ROOT}/docs && cd -; echo x > f`, ``, true, nil},
		{"after ||", `cd {ROOT}/sub && cd {ROOT}/docs || cd -; echo x > f`, ``, true, nil},
		{"after a branch", `cd {ROOT}/sub; if true; then cd {ROOT}/docs; fi; cd -; echo x > f`, ``, true, nil},
		{"after a cd that fails", `cd {ROOT}/sub; cd {ROOT}/nonexist; cd -; echo x > f`, ``, true, nil},
		{"after a glob cd", `cd {ROOT}/sub; cd {ROOT}/d*; cd -; echo x > f`, ``, false, []string{"sub/f"}},
		{"in a pipeline", `cd {ROOT}/sub; cd {ROOT}/docs; cd - | cat; echo x > f`, ``, false, []string{"docs/f"}},
		{"a cd of an unknown folder between", `cd {ROOT}/sub; cd $D; cd -; echo x > f`, ``, true, nil},
		{"in eval", `cd {ROOT}/sub; eval 'cd {ROOT}/docs'; cd -; echo x > f`, ``, true, nil},
		{"in bash -c, its own", `cd {ROOT}/sub; bash -c 'cd {ROOT}/docs; cd -; echo x > f'`, ``, false, []string{"sub/f"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			realFolders(t)
			c.run(t, dir)
		})
	}
}

// After a cd to a folder stele cannot name, a path written through $PWD or
// Get-Location asks, in a session and for a parameter too, with the cause that
// it already had (D104, D105, D113).
func TestUnnamedCdPWDPowerShell(t *testing.T) {
	dir := realDir(t)
	withEnv(t, map[string]string{"TEMP": filepath.Join(dir, "docs")})
	for _, c := range []struct {
		name, cmd string
		codex     bool // asks in Codex's shell
		session   bool // asks in a session
	}{
		{"$PWD", `cd $v; Set-Content $PWD\f y`, true, true},
		{"$PWD in a string", `cd $v; Set-Content "$PWD/f" y`, true, true},
		{"Join-Path", `cd $v; Set-Content (Join-Path (Get-Location) f) y`, true, true},
		{"$env:TEMP, then $PWD", `cd $env:TEMP; Set-Content $PWD\f y`, false, true},
		{"a parameter, $PWD", `param($d) cd $d; Set-Content $PWD\f y`, true, true},
		{"New-Item -Path $PWD -Name", `cd $v; New-Item -Path $PWD -Name f`, true, true},
		{"a parameter, New-Item -Path $PWD -Name", `param($d) cd $d; New-Item -Path $PWD -Name f`, true, true},
		{"cmd /c", `cd $v; cmd /c "echo x > f"`, true, true},
		{"after an absolute cd", `cd $v; cd {ROOT}/sub; Set-Content $PWD\f y`, false, false},
	} {
		cmd := strings.ReplaceAll(c.cmd, "{ROOT}", filepath.ToSlash(dir))
		if r := ReadPowerShell(cmd, dir); r.Over != c.codex {
			t.Errorf("Codex %s: over %v, want %v (targets %v)", c.name, r.Over, c.codex, rels(t, r, dir))
		}
		if r := ReadPowerShellIn(cmd, dir, false); r.Over != c.session {
			t.Errorf("session %s: over %v, want %v (targets %v)", c.name, r.Over, c.session, rels(t, r, dir))
		}
	}
}

// pushd and popd are followed within the command: a popd returns to the folder
// its pushd left, and one that cannot be paired loses the folder, which asks.
func TestBashPopd(t *testing.T) {
	dir := realDir(t)
	for _, c := range []ucase{
		{"a pair", `pushd {ROOT}/docs; popd; echo x > a`, ``, false, []string{"a"}},
		{"a pair, in the folder", `pushd {ROOT}/docs; echo x > a; popd`, ``, false, []string{"docs/a"}},
		{"two pairs", `pushd {ROOT}/docs; pushd {ROOT}/sub; popd; echo x > a`, ``, false, []string{"docs/a"}},
		{"nested, both", `pushd {ROOT}/docs; pushd {ROOT}/sub; popd; popd; echo x > a`, ``, false, []string{"a"}},
		{"relative", `cd sub; pushd ../docs; popd; echo x > a`, ``, false, []string{"sub/a"}},
		{"after an unknown cd, back", `pushd {ROOT}/docs; cd $D; popd; echo x > a`, ``, true, nil},
		{"in a list", `pushd sub && make && popd; echo x > a`, ``, false, []string{"a", "sub/a"}},
		{"a subshell's popd", `pushd {ROOT}/docs; (popd); echo x > a`, ``, false, []string{"docs/a"}},
		{"a subshell's pair", `(pushd {ROOT}/docs; popd; echo x > a); echo y > b`, ``, false, []string{"a", "b"}},
		// Not known.
		{"no pushd", `popd; echo x > a`, ``, true, nil},
		{"too many", `pushd {ROOT}/docs; popd; popd; echo x > a`, ``, true, nil},
		{"+N", `pushd {ROOT}/docs; popd +1; echo x > a`, ``, true, nil},
		{"-n", `pushd {ROOT}/docs; popd -n; echo x > a`, ``, true, nil},
		{"dirs -c", `pushd {ROOT}/docs; dirs -c; popd; echo x > a`, ``, true, nil},
		{"a pushd in a branch", `if true; then pushd {ROOT}/docs; fi; popd; echo x > a`, ``, true, nil},
		{"a pushd after &&", `true && pushd {ROOT}/docs; popd; echo x > a`, ``, true, nil},
		{"a pushd to an unknown folder", `pushd $D; popd; echo x > a`, ``, true, nil},
		{"a pushd in a subshell", `(pushd {ROOT}/docs); popd; echo x > a`, ``, true, nil},
		{"a pushd that fails", `pushd {ROOT}/nonexist; popd; echo x > a`, ``, true, nil},
		{"after source", `pushd {ROOT}/docs; . ./x.sh; popd; echo x > a`, ``, true, nil},
		{"after eval", `pushd {ROOT}/docs; eval "$x"; popd; echo x > a`, ``, true, nil},
		{"DIRSTACK set", `pushd {ROOT}/docs; DIRSTACK[1]={ROOT}/sub; popd; echo x > a`, ``, true, nil},
		{"pushd -n does not move", `pushd -n {ROOT}/docs; echo x > a`, ``, false, []string{"a"}},
		{"pushd -n, then popd", `pushd -n {ROOT}/docs; popd; echo x > a`, ``, true, nil},
		{"a function that pops, then a popd", `f() { popd; }; pushd {ROOT}/docs; f; popd; echo x > a`, ``, true, nil},
		{"function, cd -", `f() { cd {ROOT}/home; }; cd {ROOT}/sub; cd {ROOT}/docs; f; cd -; echo x > a`, ``, true, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			realFolders(t)
			c.run(t, dir)
		})
	}
}

// Smaller forms of the same rule (D113).
func TestUnnamedCdSmall(t *testing.T) {
	dir := realDir(t)
	withEnv(t, map[string]string{"HOME": filepath.Join(dir, "home")})
	for _, c := range []ucase{
		// cd - after a script that may have set OLDPWD.
		{"cd - after source", `cd {ROOT}/sub; cd {ROOT}/docs; . ./x.sh; cd -; echo x > f`, ``, true, nil},
		{"cd - after source, eval of an unknown", `cd {ROOT}/sub; cd {ROOT}/docs; eval "$X"; cd -; echo x > f`, ``, true, nil},
		// ~+ is $PWD and ~- is $OLDPWD.
		{"~+", `cd $D; echo x > ~+/f`, ``, true, nil},
		{"~-", `cd $D; echo x > ~-/f`, ``, true, nil},
		// A path that starts with a slash does not depend on the folder.
		{"a full path, after an unknown cd", `cd $D && go test ./... > {ROOT}/out.txt 2>&1`, ``, false, []string{"out.txt"}},
		{"~+", `cd {ROOT}/sub; echo x > ~+/a`, ``, false, []string{"sub/a"}},
		{"~+ at the start", `echo x > ~+/a`, ``, false, []string{"a"}},
		{"~+ alone as a folder", `cd ~+; echo x > a`, ``, false, []string{"a"}},
		{"~- known", `cd {ROOT}/sub; cd {ROOT}/docs; echo x > ~-/a`, ``, false, []string{"sub/a"}},
		{"~- known after one cd", `cd {ROOT}/sub; echo x > ~-/a`, ``, false, []string{"a"}},
		{"~- not known, first", `echo x > ~-/a`, ``, true, nil},
		{"~- after &&", `cd {ROOT}/sub && echo x > ~-/a`, ``, true, nil},
		{"~- after OLDPWD set", `OLDPWD=/x; cd {ROOT}/sub; cd {ROOT}/docs; echo x > ~-/a`, ``, true, nil},
		{"~+ after a branch", `if x; then cd {ROOT}/sub; fi; echo x > ~+/a`, ``, true, nil},
		{"~+ after PWD set", `PWD=/x; echo x > ~+/a`, ``, true, nil},
		{"~N", `echo x > ~1/a`, ``, true, nil},
		{"~-N", `pushd {ROOT}/sub; echo x > ~-1/a`, ``, true, nil},
		{"~+N", `echo x > ~+1/a`, ``, true, nil},
		{"~- placed", `cd {ROOT}/sub; echo x > ~-/a`, ``, false, []string{"a"}},
		// A path with a unix root is not Over where it is one: on Windows /tmp is in
		// Git Bash's mount table, which stele does not know, so it asks (D117,
		// TestMountPaths).
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.want == nil && !c.over {
				// The path is a place stele may not know on this system: it is not Over.
				if r := Read(strings.ReplaceAll(c.bash, "{ROOT}", filepath.ToSlash(dir)), dir); r.Over {
					t.Errorf("over, want none (unknown %d)", r.Unknown)
				}
				return
			}
			c.run(t, dir)
		})
	}
}
