package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// andOrRoot makes a folder with exists, docs and exists/internal in it.
func andOrRoot(t *testing.T) string {
	t.Helper()
	dir := cdRoot(t)
	if err := os.Mkdir(filepath.Join(dir, "exists", "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A cd that is not the first command of an && or || list may not have run when
// the list ends: what follows ; or a newline runs in the old folder or the new
// one, and a relative target is placed under each, so a rule on either applies;
// a folder that is not known, or too many of them, asks (D110, #256).
func TestBashAndOrCd(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		name, command string
		over          bool
		want          []string // the targets, relative to the folder the command starts in
	}{
		// The inputs of the issue.
		{"mkdir and cd, then ;", `mkdir -p x && cd x; echo > f`, false, []string{"x", "x/f", "f"}},
		{"mkdir and cd, then a newline", "mkdir -p build && cd build\ncmake .. > log", false, []string{"build", "build/log", "log"}},
		{"git clone and cd, then a newline", "git clone https://x.test/r.git r && cd r\necho > f", false, []string{"r/.git", "r/f", "f"}},
		{"cd and cd .., then ;", `cd exists && cd ..; echo > f`, false, []string{"f", "exists/f"}},
		{"true and cd", `true && cd exists; echo > f`, false, []string{"exists/f", "f"}},
		{"a test and cd", `[ -d exists ] && cd exists; echo > f`, false, []string{"exists/f", "f"}},
		{"cd, and cd, or exit", `cd exists && cd internal || exit; echo > x.go`, false, []string{"exists/internal/x.go", "exists/x.go"}},
		{"or cd", `false || cd exists; echo > f`, false, []string{"exists/f", "f"}},
		{"and cd, then &", `true && cd exists & echo > f`, false, []string{"f"}}, // the cd ran in the background: not here
		{"pushd", `true && pushd exists; echo > f`, false, []string{"exists/f", "f"}},
		{"pushd, a newline", "mkdir -p b && pushd b\necho > f", false, []string{"b", "b/f", "f"}},
		{"several targets", `true && cd exists; echo > f; touch g`, false, []string{"exists/f", "f", "exists/g", "g"}},
		{"a path in full", `true && cd exists; echo > {ROOT}/a.go`, false, []string{"a.go"}},
		{"cd in full after it", `true && cd exists; cd {ROOT}/docs; echo > f`, false, []string{"docs/f"}},
		{"cd .. after it", `true && cd exists; cd ..; echo > f`, false, []string{"f", "../f"}},
		{"a subshell in it", `true && (cd exists; echo > f); echo > g`, false, []string{"exists/f", "g"}},
		{"bash -c after it", `true && cd exists; bash -c 'echo > f'`, false, []string{"exists/f", "f"}},
		{"a substitution after it", `true && cd exists; echo $(touch g)`, false, []string{"exists/g", "g"}},
		{"a heredoc after it", "true && cd exists; cat <<EOF > f\nx\nEOF", false, []string{"exists/f", "f"}},
		{"a glob after it", `true && cd exists; rm *.txt`, false, []string{"exists/a.txt", "a.txt"}}, // each folder has one

		// A group's own redirection is read in each folder it began in (#256 review).
		{"group redirection", "[ -d exists ] && cd exists\n{ echo; } > internal/x.go", false, []string{"exists/internal/x.go", "internal/x.go"}},
		{"group redirection, append", "mkdir -p b && cd b\n{ echo x; } >> log", false, []string{"b", "b/log", "log"}},
		{"group redirection and body", "true && cd exists\n{ echo > internal/a.go; } > internal/x.go", false,
			[]string{"exists/internal/a.go", "internal/a.go", "exists/internal/x.go", "internal/x.go"}},
		{"group redirection, not known", "true && cd \"$D\"\n{ echo; } > x.go", true, nil},

		// A cd that failed in some folders and not others: after an exit only the
		// others go on; after ; it asks (D109).
		{"failed in one folder, or exit", "[ -d exists ] && cd exists\ncd docs || exit\necho > x.go", false, []string{"docs/x.go"}},
		{"failed in one folder, and", "[ -d exists ] && cd exists\ncd docs && echo > x.go", false, []string{"exists/docs/x.go", "docs/x.go"}},
		{"failed in one folder, ;", "[ -d exists ] && cd exists\ncd docs; echo > x.go", true, nil},
		{"failed in all folders, or exit", "[ -d exists ] && cd exists\ncd nonexist || exit\necho > x.go", false, []string{"exists/nonexist/x.go", "nonexist/x.go"}},
		{"went in all folders", "[ -d exists ] && cd exists\ncd internal || exit\necho > x.go", false, []string{"exists/internal/x.go", "internal/x.go"}},

		// Placed correctly already: no change.
		{"one line, and", `mkdir -p build && cd build && cmake .. > log`, false, []string{"build", "build/log"}},
		{"cd first, and", `cd exists && echo > f`, false, []string{"exists/f"}},
		{"cd first, then ;", `cd exists; echo > f`, false, []string{"exists/f"}},
		{"cd first, and, a newline", "cd exists && echo > a\necho > b", false, []string{"exists/a", "exists/b"}},
		{"nothing moved", `true && echo > f; echo > g`, false, []string{"f", "g"}},
		{"a subshell does not leak", `true && (cd exists); echo > f`, false, []string{"f"}},
		{"a function does not move it", `f() { true && cd exists; }; echo > f`, false, []string{"f"}},
		{"a cd to the same folder", `true && cd .; echo > f`, false, []string{"f"}},

		// The folders it multiplies, and the cap (maxCands, 4).
		{"two conditional cds", `true && cd exists; true && cd ..; echo > f`, false, []string{"f", "../f", "exists/f"}},
		{"three, four folders", `true && cd exists; true && cd internal; true && cd ..; echo > f`, true, nil},
		{"past the cap", `true && cd exists; true && cd ..; true && cd exists; echo > f`, true, nil},
		{"past the cap, in a loop of lines", "true && cd exists\ntrue && cd ..\ntrue && cd exists\necho > f", true, nil},
		{"past the cap, a full path after it", `true && cd exists; true && cd ..; true && cd exists; echo > {ROOT}/a.go`, false, []string{"a.go"}},

		// A folder that is not known asks, never unknown alone.
		{"cd to a variable", `true && cd "$D"; echo > f`, true, nil},
		{"cd to a variable, a newline", "true && cd $D\necho > f", true, nil},
		{"cd to a substitution", `true && cd $(cat d); echo > f`, true, nil},
		{"cd -", `true && cd -; echo > f`, true, nil},
		{"after a cd to a variable", `cd exists && cd "$D"; echo > f`, true, nil},
		{"after a glob that is not one folder", `true && cd nomatch*; echo > f`, true, nil},
		{"no relative target after it", `true && cd "$D"; echo hi`, false, []string{}},
		{"a full path after it", `true && cd "$D"; echo > {ROOT}/a.go`, false, []string{"a.go"}},
		{"popd after it", `true && cd exists; popd; echo > f`, true, nil},
		{"$PWD", `true && cd exists; echo > $PWD/f`, true, nil},
		{"$PWD, no write", `true && cd exists; echo $PWD`, true, nil},

		// A cd to a folder that is not there failed (D109).
		{"missing, then ;", `true && cd nonexist; echo > f`, true, nil},
		{"missing, a newline", "true && cd nonexist\necho > f", true, nil},
		{"missing, then &&", `true && cd nonexist && echo > f`, false, []string{"nonexist/f"}},
		{"made first", `mkdir -p nonexist && cd nonexist; echo > f`, false, []string{"nonexist", "nonexist/f", "f"}},
		{"after a missing one", `true && cd exists; cd nonexist; echo > f`, true, nil},
		{"missing, or exit", `true && cd nonexist || exit; echo > f`, false, []string{"nonexist/f"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := andOrRoot(t)
			for _, f := range []string{filepath.Join("exists", "a.txt"), "a.txt"} {
				if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			command := strings.ReplaceAll(tt.command, "{ROOT}", filepath.ToSlash(dir))
			r := Read(command, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v, unknown %d)", r.Over, tt.over, rels(t, r, dir), r.Unknown)
			}
			got := rels(t, r, dir)
			if tt.over {
				for _, g := range got {
					if g == "f" || strings.HasSuffix(g, "/f") {
						t.Errorf("an ask placed a target in a folder that is not known: %v", got)
					}
				}
				return
			}
			if !slices.Equal(got, tt.want) && !(len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("targets %v, want %v", got, tt.want)
			}
		})
	}
}

// The candidate folders are bounded: a command of many conditional cds in a row
// reads each later command in at most maxCands folders, then asks.
func TestBashAndOrCdBounded(t *testing.T) {
	realFolders(t)
	dir := andOrRoot(t)
	var b strings.Builder
	for range 200 {
		b.WriteString("true && cd exists; true && cd ..\n")
	}
	b.WriteString("echo > f\n")
	r := Read(b.String(), dir)
	if !r.Over {
		t.Errorf("Over is not set after many conditional cds: %v", rels(t, r, dir))
	}
	if len(r.Targets) > maxCands {
		t.Errorf("%d targets, the cap on folders is %d", len(r.Targets), maxCands)
	}
}

// Each relative write is a target for each folder, so half as many fit in
// maxTargets as without a conditional cd.
func TestBashAndOrCdTargetsDouble(t *testing.T) {
	realFolders(t)
	dir := andOrRoot(t)
	for _, tt := range []struct {
		n    int
		over bool
	}{{31, false}, {40, true}} {
		var b strings.Builder
		b.WriteString("true && cd exists\n")
		for i := range tt.n {
			b.WriteString("echo > f" + strings.Repeat("x", i) + "\n")
		}
		if r := Read(b.String(), dir); r.Over != tt.over {
			t.Errorf("%d writes: Over = %v, want %v (%d targets)", tt.n, r.Over, tt.over, len(r.Targets))
		}
	}
}
