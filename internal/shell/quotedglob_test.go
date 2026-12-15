package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

// In bash a quoted * ? [ or ], or one after a backslash, is a character, not
// a wildcard; a word whose only glob characters are quoted is no glob. The
// value of an unquoted expansion is globbed, of a quoted one not (#211).
// Checked against Git Bash 5.2.
func TestTargetsQuotedGlob(t *testing.T) {
	dir := t.TempDir()
	files := []string{"ab", "axb", "ayb", "a[b", "a]b", "[ab]x", "[abc", "!x", "-x", "cx", "]", "]x"}
	if runtime.GOOS != "windows" {
		// Names Windows forbids, which Git Bash writes under another name.
		files = append(files, "a?b", "a*b", `a\bc`)
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		os      string // "" for every system, else "windows" or "unix"
		command string
		want    []string // relative to dir
		unknown int
	}{
		// The issue: the quoted ? matches only a ?.
		{os: "unix", command: `rm "a?"b*`, want: []string{"a?b"}},
		{os: "unix", command: `rm 'a?'b*`, want: []string{"a?b"}},
		{os: "unix", command: `rm a\?b*`, want: []string{"a?b"}},
		{os: "unix", command: `rm $'a?'b*`, want: []string{"a?b"}},
		{os: "unix", command: `rm 'a*'*`, want: []string{"a*b"}},
		{os: "unix", command: `rm a"*"b`, want: []string{"a*b"}},
		// On Windows the ? is a character Git Bash writes under another
		// name: unknown, never axb (#207).
		{os: "windows", command: `rm "a?"b*`, unknown: 1},
		{os: "windows", command: `rm a\?b*`, unknown: 1},
		{os: "windows", command: `rm 'a*'*`, unknown: 1},
		// A quoted [ opens no set.
		{command: `rm a"["b*`, want: []string{"a[b"}},
		{command: `rm a\[b*`, want: []string{"a[b"}},
		{command: `rm "["ab]x`, want: []string{"[ab]x"}},
		// A [ with no closing ] is a character, and the word still a glob.
		{command: `rm [ab*`, want: []string{"[ab]x", "[abc"}},
		{command: `rm [ab"]"*`, want: []string{"[ab]x"}},
		// In a set, a quoted ] closes nothing, a quoted ! negates nothing and
		// a quoted - makes no range.
		{os: "unix", command: `rm [a"]"]x`, want: []string{"]x"}},
		{os: "unix", command: `rm ["]"]*`, want: []string{"]", "]x"}},
		{os: "unix", command: `rm [a"-"c]x`, want: []string{"-x", "cx"}},
		{os: "unix", command: `rm a["?"]b`, want: []string{"a?b"}},
		{command: `rm ["!"a]x`, want: []string{"!x"}},
		{command: `rm [\!a]x`, want: []string{"!x"}},
		// Windows' matcher has no escape: a ] or - in a set is unknown there.
		{os: "windows", command: `rm [a"]"]x`, unknown: 1},
		{os: "windows", command: `rm [a"-"c]x`, unknown: 1},
		{os: "windows", command: `rm a["?"]b`, unknown: 1},
		// A quoted backslash is a character, never an escape.
		{os: "unix", command: `rm "a\b"*`, want: []string{`a\bc`}},
		{os: "windows", command: `rm "a\b"*`, unknown: 1},
		// Only quoted glob characters: no glob, the word as written.
		{os: "unix", command: `rm a"?"b`, want: []string{"a?b"}},
		{command: `rm "a[b"`, want: []string{"a[b"}},
		{command: `rm "[a-c]x"`, want: []string{"[a-c]x"}},
		// An unquoted expansion is globbed, a quoted one not.
		{command: `X='c*'; rm $X`, want: []string{"cx"}},
		{command: `X='c*'; rm ${X}`, want: []string{"cx"}},
		{command: `X='[!a]x'; rm $X`, want: []string{"!x", "-x", "]x", "cx"}},
		{os: "unix", command: `X='c*'; rm "$X"`, want: []string{"c*"}},
		{os: "windows", command: `X='c*'; rm "$X"`, want: []string{"c\uf02a"}},
		{command: `X='[ab]'; rm "$X"x`, want: []string{"[ab]x"}},
		{command: `X='[ab]'; rm "$X"*`, want: []string{"[ab]x"}},
		// bash reads a backslash an unquoted expansion wrote in a glob as an
		// escape: stele does not follow it, unknown.
		{command: `X='a\b'; rm $X*`, unknown: 1},
		// bash's classes in a set, which filepath.Match does not know.
		{command: `rm [[:alpha:]]*`, unknown: 1},
		{command: `rm [[.a.]]*`, unknown: 1},
		{command: `rm [[=a=]]*`, unknown: 1},
		{command: `rm [![:digit:]]x`, unknown: 1},
	}
	for _, tt := range tests {
		if tt.os == "windows" && runtime.GOOS != "windows" || tt.os == "unix" && runtime.GOOS == "windows" {
			continue
		}
		var want []Target
		for _, f := range tt.want {
			want = append(want, Target{Path: filepath.Join(dir, f), Kind: Remove})
		}
		got, unknown := Targets(tt.command, dir)
		if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != tt.unknown {
			t.Errorf("Targets(%q): unknown = %d, want %d", tt.command, unknown, tt.unknown)
		}
	}
}

// The glob characters of the directory a command runs in, of a home and of a
// quoted $PWD are characters: only those the command wrote unquoted, or an
// unquoted expansion, match names (#211).
func TestTargetsGlobInDirectory(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"d[1]/a.go", "d1/b.go", "h[1]/xa", "h1/xb"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env(t, map[string]string{"HOME": filepath.Join(root, "h[1]")})
	cwd := filepath.Join(root, "d[1]")
	tests := []struct {
		command string
		want    []string // relative to root
	}{
		{"rm *.go", []string{"d[1]/a.go"}},
		{`rm "$PWD"/*.go`, []string{"d[1]/a.go"}},
		{"rm ~/x*", []string{"h[1]/xa"}},
		{`rm "$HOME"/x*`, []string{"h[1]/xa"}},
		// Unquoted, bash globs the value's [1] too.
		{"rm $PWD/*.go", []string{"d1/b.go"}},
		{"rm $HOME/x*", []string{"h1/xb"}},
	}
	for _, tt := range tests {
		var want []Target
		for _, f := range tt.want {
			want = append(want, Target{Path: filepath.Join(root, filepath.FromSlash(f)), Kind: Remove})
		}
		got, unknown := Targets(tt.command, cwd)
		if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != 0 {
			t.Errorf("Targets(%q): unknown = %d", tt.command, unknown)
		}
	}
}

// bash splits an unquoted expansion on IFS: a value holding a space, tab or
// newline, or any unquoted expansion once the command names IFS, is unknown
// as a path, never the value whole (#224). Checked against Git Bash 5.2.
func TestTargetsSplitExpansion(t *testing.T) {
	dir := t.TempDir()
	env(t, map[string]string{"HOME": filepath.Join(dir, "a")})
	for _, f := range []string{"a", "b", "a b", "a bc", "bb", "bx"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		command string
		want    []string // relative to dir
		unknown int
	}{
		{command: `X='a b'; rm $X`, unknown: 1},
		{command: `X='a b*'; rm $X`, unknown: 1},
		{command: `X=' '; rm a$X*`, unknown: 1},
		{command: `X='a  b'; rm $X`, unknown: 1},
		{command: "X='a\tb'; rm $X; X='a\nb'; rm $X", unknown: 2},
		{command: "X=$'a\tb'; rm $X", unknown: 1},
		{command: `IFS=x; X=axb; rm $X`, unknown: 1},
		// IFS is followed as a variable is (D120): a value with none of its
		// characters is not split, and what is set in another shell or after
		// the use does not reach it.
		{command: `X=a; IFS=x; rm $X`, want: []string{"a"}},
		{command: `X=a; bash -c 'IFS=x'; rm $X`, want: []string{"a"}},
		{command: `X=a; rm $X; IFS=x`, want: []string{"a"}},
		// IFS named across a line continuation, or by a name an expansion
		// builds: bash still splits on x.
		{command: "I\\\nFS=x; Y=axb; rm $Y", unknown: 1},
		{command: "declare I\\\nFS=x; Y=axb; rm $Y", unknown: 1},
		{command: `X=IF; declare ${X}S=x; Y=axb; rm $Y`, unknown: 1},
		{command: `X=IF; export ${X}S=x; Y=axb; rm $Y`, unknown: 1},
		{command: `X=IF; readonly ${X}S=x; Y=axb; rm $Y`, unknown: 1},
		{command: `X=IF; typeset ${X}S=x; Y=axb; rm $Y`, unknown: 1},
		{command: `f() { X=IF; local ${X}S=x; Y=axb; rm $Y; }`, unknown: 1},
		{command: `X='S=x'; declare IF$X; Y=axb; rm $Y`, unknown: 1},
		{command: `X=IF; printf -v ${X}S x; Y=axb; rm $Y`, unknown: 1},
		{command: `X=IF; declare -n R=${X}S; R=x; Y=axb; rm $Y`, unknown: 1},
		{command: `X=IF; let ${X}S=1; Y=a1b; rm $Y`, unknown: 1},
		{command: `X=IF; (( ${X}S=1 )); Y=a1b; rm $Y`, unknown: 1},
		{command: `X=IF; read ${X}S; Y=axb; rm $Y`, unknown: 1},
		{command: `X=IF; mapfile -t ${X}S; Y=axb; rm $Y`, unknown: 1},
		{command: `X=IF; readarray ${X}S; Y=axb; rm $Y`, unknown: 1},
		{command: `X=IF; getopts a: ${X}S; Y=axb; rm $Y`, unknown: 1},
		// IFS set later in the text but before the expansion runs: in a
		// loop's next turn, or by a function called first.
		// The first pass is read exactly and the loop asks: the next pass splits (D116, D120).
		{command: `for i in 1 2; do Y=axb; rm $Y; X=IF; declare ${X}S=x; done`, want: []string{"axb"}, unknown: 1},
		{command: `while true; do Y=axb; rm $Y; X=IF; declare ${X}S=x; done`, want: []string{"axb"}, unknown: 1},
		{command: `g() { Y=axb; rm $Y; }; f() { declare -g ${X}S=x; }; X=IF; f; g`, unknown: 1},
		{command: `Y=axb; bash -c 'rm $0' $Y; X=IF; read ${X}S`, want: []string{"axb"}}, // $0 is read, and the shell it runs in has its own IFS
		// A trap's action runs later, as eval does.
		{command: `X=IF; trap "${X}S=x" DEBUG; Y=axb; rm $Y`, unknown: 1},
		{command: "X=IF; trap `echo ${X}S=x` DEBUG; Y=axb; rm $Y", unknown: 1},
		// A bash -c sources BASH_ENV first, which may set IFS.
		{command: `BASH_ENV=./e.sh bash -c 'Y=axb; rm $Y'`, unknown: 1},
		{command: `export BASH_ENV=./e.sh; bash -c 'Y=axb; rm $Y'`, unknown: 1},
		{command: `env BASH_ENV=./e.sh bash -c 'Y=axb; rm $Y'`, unknown: 1},
		{command: `X=./e.sh; export BASH_ENV=$X; bash -c 'Y=axb; rm $Y'`, unknown: 1},
		{command: "export BASH_\\\nENV=./e.sh; bash -c 'Y=axb; rm $Y'", unknown: 1},
		// A sourced script may set IFS.
		{command: `source f; Y=axb; rm $Y`, unknown: 1},
		{command: `. ./f; Y=axb; rm $Y`, unknown: 1},
		{command: `source f; Y=axb; rm "$Y"`, want: []string{"axb"}},
		// Through command or builtin, bash 5.2 splits NAME=$X of export.
		{command: `X='a b'; command export Y=$X; rm "$Y"`, unknown: 1},
		{command: `X='a b'; builtin export Y=$X; rm "$Y"`, unknown: 1},
		{command: `X='a b'; export Y=$X; rm "$Y"`, want: []string{"a b"}},
		{command: `X='a b'; echo > $X`, unknown: 1},
		{command: `X='a b'; cd $X; rm b`, unknown: 1},
		{command: `X='a b'; cp a $X`, unknown: 1},
		// Quoted, or as an assignment, the value is not split.
		{command: `X='a b'; rm "$X"`, want: []string{"a b"}},
		{command: `X='a b'; rm "$X"*`, want: []string{"a b", "a bc"}},
		{command: `X='a b'; Y=$X; rm "$Y"`, want: []string{"a b"}},
		{command: `X='a b'; rm Y=$X`, unknown: 1},
		{command: `X=a; rm $X`, want: []string{"a"}},
	}
	for _, tt := range tests {
		var want []Target
		for _, f := range tt.want {
			want = append(want, Target{Path: filepath.Join(dir, f), Kind: Remove})
		}
		got, unknown := Targets(tt.command, dir)
		if tt.command == `X='a b'; cp a $X` {
			want, got = nil, nil // cp's targets aside: only the unknown counts
		}
		if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != tt.unknown {
			t.Errorf("Targets(%q): unknown = %d, want %d", tt.command, unknown, tt.unknown)
		}
	}
}

// A directory holding a byte that is a mark makes a relative glob unknown:
// its marks would read as quoted glob characters.
func TestTargetsGlobMarkInDirectory(t *testing.T) {
	cwd := filepath.Join(t.TempDir(), "a\x01b")
	if got, unknown := Targets("rm *", cwd); len(got) != 0 || unknown != 1 {
		t.Errorf("Targets(rm *) in %q = %v, unknown %d; want none, unknown 1", cwd, got, unknown)
	}
}

// A bash script PowerShell runs is read again with IFS set from the start
// when it notes IFS as set midway (#224).
func TestPowerShellBashLateIFS(t *testing.T) {
	dir := t.TempDir()
	command := `bash -c 'for i in 1 2; do Y=axb; rm $Y; X=IF; declare ${X}S=x; done'`
	if got, unknown := PowerShellTargets(command, dir); len(got) != 1 || unknown != 1 { // the first pass, exact: the loop asks
		t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want none, unknown 1", command, got, unknown)
	}
}

// A BASH_ENV in stele's own environment is sourced first by the agent's
// bash -c and by a bash -c in the command: stele does not read it, so every
// unquoted expansion is unknown, a quoted one still known (#224).
func TestTargetsBashEnvFromEnvironment(t *testing.T) {
	dir := t.TempDir()
	env(t, map[string]string{"BASH_ENV": filepath.Join(dir, "e.sh")})
	for _, command := range []string{`Y=axb; rm $Y`, `bash -c 'Y=axb; rm $Y'`} {
		if got, unknown := Targets(command, dir); len(got) != 0 || unknown != 1 {
			t.Errorf("Targets(%q) = %v, unknown %d; want none, unknown 1", command, got, unknown)
		}
	}
	if got, unknown := PowerShellTargets(`bash -c 'Y=axb; rm $Y'`, dir); len(got) != 0 || unknown != 1 {
		t.Errorf("PowerShellTargets = %v, unknown %d; want none, unknown 1", got, unknown)
	}
	want := []Target{{Path: filepath.Join(dir, "axb"), Kind: Remove}}
	if got, unknown := Targets(`Y=axb; rm "$Y"`, dir); !cmp.Equal(got, want) || unknown != 0 {
		t.Errorf("quoted: %v, unknown %d; want %v", got, unknown, want)
	}
}

// A PowerShell command that sets BASH_ENV for a bash -c in it (#224).
func TestPowerShellBashEnvSet(t *testing.T) {
	dir := t.TempDir()
	command := `$env:BASH_ENV = 'e.sh'; bash -c 'Y=axb; rm $Y'`
	if got, unknown := PowerShellTargets(command, dir); len(got) != 0 || unknown != 1 {
		t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want none, unknown 1", command, got, unknown)
	}
}

// A PowerShell command that sets an environment variable it names only by
// an expression may set BASH_ENV for a bash -c in it (#224).
func TestPowerShellBashEnvComputed(t *testing.T) {
	dir := t.TempDir()
	for _, command := range []string{
		`$n='BASH'+'_ENV'; Set-Item "env:$n" './e.sh'; bash -c 'Y=axb; rm $Y'`,
		`$n='BASH'+'_ENV'; [Environment]::SetEnvironmentVariable($n, './e.sh'); bash -c 'Y=axb; rm $Y'`,
		`Set-Item "env:$n" './e.sh'; bash -c 'Y=axb; rm $Y'`,
		`$n='bash_env'; Set-Item "env:$n" './e.sh'; bash -c 'Y=axb; rm $Y'`,
	} {
		if got, unknown := PowerShellTargets(command, dir); len(got) != 0 || unknown != 1 {
			t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want none, unknown 1", command, got, unknown)
		}
	}
	// A variable it names, not BASH_ENV, leaves the script's expansions known.
	command := `$env:FOO = 'x'; bash -c 'Y=axb; rm $Y'`
	want := []Target{{Path: filepath.Join(dir, "axb"), Kind: Remove}}
	if got, unknown := PowerShellTargets(command, dir); !cmp.Equal(got, want) || unknown != 0 {
		t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want %v", command, got, unknown, want)
	}
}
