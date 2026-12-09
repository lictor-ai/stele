package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/go-cmp/cmp"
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
		{os: "windows", command: `X='c*'; rm "$X"`, unknown: 1},
		{command: `X='[ab]'; rm "$X"x`, want: []string{"[ab]x"}},
		{command: `X='[ab]'; rm "$X"*`, want: []string{"[ab]x"}},
		// bash reads a backslash an unquoted expansion wrote in a glob as an
		// escape: stele does not follow it, unknown.
		{command: `X='a\b'; rm $X*`, unknown: 1},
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
		if diff := cmp.Diff(want, got); diff != "" {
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
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != 0 {
			t.Errorf("Targets(%q): unknown = %d", tt.command, unknown)
		}
	}
}
