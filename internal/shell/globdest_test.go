package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// A glob given to cd, or as the destination of cp, mv or ln, is the one name
// it matches, as in bash. With none, bash uses the word as written; with
// several, cd is given too many words and a copy's destination is the last,
// the others sources: all unknown, never the word as written (#225). Checked
// against Git Bash 5.2: cd a* with abc the only match enters abc; with two
// matches it says "too many arguments" and stays; with a file it fails; cd *
// given a folder named -q says "invalid option"; cp x d* with d1 and d2
// copies x and d1 into d2.
func TestTargetsGlobFolderOrDestination(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"abc/sub", "b1", "b2", "dash/-d", "dash/.hid", "plus/+1", "st_old", "mix/a2", "mix/a_b", "mix/ab", "mix/B1"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"file.txt", "st.json"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	type target struct {
		path string // relative to dir
		kind Kind
	}
	rm := func(p string) target { return target{p, Remove} }
	cp := func(p string) target { return target{p, Copy} }
	tests := []struct {
		os      string // "" for every system, else "windows" or "unix"
		cwd     string // relative to dir
		command string
		want    []target
		unknown int
	}{
		// cd: the one folder.
		{command: `cd a*; rm f`, want: []target{rm("abc/f")}},
		{command: `cd a*/; rm f`, want: []target{rm("abc/f")}},
		{command: `cd a*/sub; rm f`, want: []target{rm("abc/sub/f")}},
		{command: `cd ?bc; rm f`, want: []target{rm("abc/f")}},
		{command: `cd [a]bc; rm f`, want: []target{rm("abc/f")}},
		{command: `pushd a*; rm f`, want: []target{rm("abc/f")}},
		{command: `cd -P a*; rm f`, want: []target{rm("abc/f")}},
		{command: `cd -L -- a*; rm f`, want: []target{rm("abc/f")}},
		{command: `cd a* && rm f`, want: []target{rm("abc/f")}},
		{command: `X='a*'; cd $X; rm f`, want: []target{rm("abc/f")}},
		{command: `X=a; cd $X*; rm f`, want: []target{rm("abc/f")}},
		{command: `cd a*; cd sub; rm f`, want: []target{rm("abc/sub/f")}},
		// cd: none, several, a file, or too many words: unknown.
		{command: `cd z*; rm f`, unknown: 1},
		{command: `cd b*; rm f`, unknown: 1},
		{command: `cd *; rm f`, unknown: 1},
		{command: `cd file*; rm f`, unknown: 1},
		{command: `cd a*/; cd ..; rm f`, want: []target{rm("f")}},
		{command: `cd a* b*; rm f`, unknown: 1},
		{command: `cd abc b1; rm f`, unknown: 1},
		{command: `cd a* a*; rm f`, unknown: 1},
		{command: `pushd b*; rm f`, unknown: 1},
		// A quoted wildcard is a name; so is a quoted expansion.
		{os: "unix", command: `cd "a*"; rm f`, want: []target{rm("a*/f")}},
		{os: "unix", command: `X='a*'; cd "$X"; rm f`, want: []target{rm("a*/f")}},
		{os: "windows", command: `cd "a*"; rm f`, unknown: 1},
		// A name starting with - is an option to cd.
		{cwd: "dash", command: `cd *; rm f`, unknown: 1},
		{cwd: "dash", command: `cd [-]d; rm f`, unknown: 1},
		{cwd: "dash", command: `cd ./*; rm f`, want: []target{rm("dash/-d/f")}},
		{cwd: "dash", command: `cd .*; rm f`, want: []target{rm("dash/.hid/f")}},
		// cp, mv and ln: the one name it matches, folder or file.
		{command: `cp x a*`, want: []target{cp("abc/x")}},
		{command: `mv x a*`, want: []target{rm("x"), cp("abc/x")}},
		{command: `ln -s x a*`, want: []target{cp("abc/x")}},
		{command: `cp x a*/sub`, want: []target{cp("abc/sub/x")}},
		{command: `cp x y a*`, want: []target{cp("abc/x"), cp("abc/y")}},
		{command: `cp x file*`, want: []target{cp("file.txt")}},
		{command: `mv x file*`, want: []target{rm("x"), cp("file.txt")}},
		{command: `cp -t a* x`, want: []target{cp("abc/x")}},
		{command: `cp -t a* x y`, want: []target{cp("abc/x"), cp("abc/y")}},
		{command: `mv -t a* x`, want: []target{rm("x"), cp("abc/x")}},
		{command: `X='a*'; cp x $X`, want: []target{cp("abc/x")}},
		// Several matches: bash orders them by the locale, which stele does
		// not know, so each may be the destination, the others sources, and
		// each may be a source (mv removes it): one unknown, every role
		// reported. In en_US.UTF-8 bash puts a2 after B1, C puts B1 first:
		// cp new.go [aB][12] writes B1/new.go there and a2/new.go in C, and
		// cp -t [aB][12] new.go the other way round.
		{command: `cp x b*`, want: []target{cp("b1/x"), cp("b1/b2"), cp("b2/x"), cp("b2/b1")}, unknown: 1},
		{command: `mv x b*`, want: []target{rm("x"), cp("b1/x"), rm("b2"), cp("b1/b2"), cp("b2/x"), rm("b1"), cp("b2/b1")}, unknown: 1},
		{command: `cp -t b* x`, want: []target{cp("b1/x"), cp("b1/b2"), cp("b2/x"), cp("b2/b1")}, unknown: 1},
		{command: `mv -t b* x`, want: []target{rm("x"), cp("b1/x"), rm("b2"), cp("b1/b2"), cp("b2/x"), rm("b1"), cp("b2/b1")}, unknown: 1},
		{cwd: "mix", command: `cp new.go [aB][12]`, want: []target{cp("mix/B1/new.go"), cp("mix/B1/a2"), cp("mix/a2/new.go"), cp("mix/a2/B1")}, unknown: 1},
		{cwd: "mix", command: `cp -t [aB][12] new.go`, want: []target{cp("mix/B1/new.go"), cp("mix/B1/a2"), cp("mix/a2/new.go"), cp("mix/a2/B1")}, unknown: 1},
		{cwd: "mix", command: `mv new.go a*`, want: []target{rm("mix/new.go"), cp("mix/a2/new.go"), rm("mix/a_b"), cp("mix/a2/a_b"), rm("mix/ab"), cp("mix/a2/ab"), cp("mix/a_b/new.go"), rm("mix/a2"), cp("mix/a_b/a2"), cp("mix/a_b/ab"), cp("mix/ab/new.go"), cp("mix/ab/a2"), cp("mix/ab/a_b")}, unknown: 1},
		// The last may be a file: bash fails for several sources, stele
		// reports the file, what mv removes, and each folder.
		{command: `cp x [bf]*`, want: []target{cp("b1/x"), cp("b1/b2"), cp("b1/file.txt"), cp("b2/x"), cp("b2/b1"), cp("b2/file.txt"), cp("file.txt")}, unknown: 1},
		{command: `mv x [bf]*`, want: []target{rm("x"), cp("b1/x"), rm("b2"), cp("b1/b2"), rm("file.txt"), cp("b1/file.txt"), cp("b2/x"), rm("b1"), cp("b2/b1"), cp("b2/file.txt")}, unknown: 1},
		// Past maxRoles matches the matches themselves are reported.
		{command: `cp x ?*`, want: []target{cp("abc"), cp("b1"), cp("b2"), cp("dash"), cp("file.txt"), cp("mix"), cp("plus"), cp("st.json"), cp("st_old")}, unknown: 1},
		{command: `mv x ?*`, want: []target{rm("x"), rm("abc"), rm("b1"), rm("b2"), rm("dash"), rm("file.txt"), rm("mix"), rm("plus"), rm("st.json"), rm("st_old")}, unknown: 1},
		// A file and a folder: bash runs mv x st.json st_old.
		{command: `mv x st*`, want: []target{rm("x"), rm("st_old"), cp("st.json"), cp("st_old/x"), cp("st_old/st.json")}, unknown: 1},
		{command: `ln x y st*`, want: []target{cp("st.json"), cp("st_old/x"), cp("st_old/y"), cp("st_old/st.json")}, unknown: 1},
		// A glob in --target-directory= is not expanded by bash, which looks
		// for a file of that name: unknown.
		{os: "unix", command: `cp --target-directory=a* x`, want: []target{cp("a*/x")}, unknown: 1},
		{os: "windows", command: `cp --target-directory=a* x`, unknown: 2},
		// None: the word as written, as bash passes it.
		{os: "unix", command: `cp x z*`, want: []target{cp("z*")}},
		{os: "unix", command: `mv x z*`, want: []target{rm("x"), cp("z*")}},
		{os: "windows", command: `cp x z*`, unknown: 1},
		{os: "unix", command: `cp x "a*"`, want: []target{cp("a*")}},
		// A name starting with - is an option to cp.
		{cwd: "dash", command: `cp x *`, want: []target{cp("dash/-d/x")}, unknown: 1},
		{cwd: "dash", command: `cp -t * x`, want: []target{cp("dash/-d/x")}, unknown: 1},
		{cwd: "dash", command: `mv x *`, want: []target{rm("dash/x"), cp("dash/-d/x")}, unknown: 1},
		{cwd: "dash", command: `cp x ./*`, want: []target{cp("dash/-d/x")}},
		// A .. after a glob: bash fails unless the glob matches a folder,
		// which the cleaned path has lost. The folder is unknown; a
		// destination is reported as the cleaned path reads it.
		{command: `cd z*/../x; rm f`, unknown: 1},
		{command: `cd b*/../x; rm f`, unknown: 1},
		{command: `cd a*/../b1; rm f`, unknown: 1},
		{command: `cd a*/sub/..; rm f`, unknown: 1},
		{command: `cd a/../b*; rm f`, unknown: 1},
		{command: `cp x z*/../b1`, want: []target{cp("b1")}, unknown: 1},
		{command: `mv x z*/../b1`, want: []target{rm("x"), cp("b1")}, unknown: 1},
		{command: `cp -t z*/../b1 x`, want: []target{cp("b1")}, unknown: 1},
		// shopt and GLOBIGNORE change what a glob matches: dotglob makes
		// cd * see .git too. The folder is unknown; a destination is
		// reported as matched and as written.
		{cwd: "abc", command: `cd *; rm f`, want: []target{rm("abc/sub/f")}},
		{cwd: "abc", command: `shopt -s dotglob; cd *; rm f`, unknown: 1},
		{cwd: "abc", command: `shopt -s nullglob; cd *; rm f`, unknown: 1},
		{cwd: "abc", command: `GLOBIGNORE=x; cd *; rm f`, unknown: 1},
		{cwd: "abc", command: `export GLOBIGNORE=x; cd *; rm f`, unknown: 1},
		{cwd: "abc", command: `n=GLOBIGNORE; export $n=x; cd *; rm f`, unknown: 1},
		{cwd: "abc", command: `bash -c 'shopt -s dotglob; cd *; rm f'`, unknown: 1},
		{cwd: "abc", command: `set -f; cd *; rm f`, unknown: 1},
		{cwd: "abc", command: `bash -O dotglob -c 'cd *; rm f'`, unknown: 1},
		{os: "unix", cwd: "abc", command: `shopt -s dotglob; cp x *`, want: []target{cp("abc/*"), cp("abc/sub/x")}, unknown: 1},
		{os: "unix", cwd: "abc", command: `GLOBIGNORE=x; cp -t * x`, want: []target{cp("abc/*"), cp("abc/sub/x")}, unknown: 1},
		{os: "unix", cwd: "abc", command: `shopt -s nullglob; cp x z*`, want: []target{cp("abc/z*")}, unknown: 1},
		// noglob is read from the text, so a set in a function, a trap or a
		// built word counts wherever it runs; other set options do not.
		{command: `g(){ cd a*; rm f; }; set -f; g`, unknown: 1},
		{command: `trap "set -f" DEBUG; cd a*; rm f`, unknown: 1},
		{command: `set -$(echo f); cd a*; rm f`, unknown: 1},
		{command: `set $(echo -f); cd a*; rm f`, unknown: 1},
		{command: `set -euxfo pipefail; cd a*; rm f`, unknown: 1},
		{command: `set -o noglob; cd a*; rm f`, unknown: 1},
		{command: `set -o pipefail -f; cd a*; rm f`, unknown: 1},
		{command: `set -o pipefail; cd a*; rm f`, want: []target{rm("abc/f")}},
		{command: `set -euxo pipefail; cd a*; rm f`, want: []target{rm("abc/f")}},
		{command: `set -e; cd a*; rm f`, want: []target{rm("abc/f")}},
		// nullglob drops a glob that matches nothing: cp a.go b.go z* is
		// cp a.go b.go.
		{os: "unix", command: `shopt -s nullglob; cp a.go b.go z*`, want: []target{cp("z*"), cp("b.go")}, unknown: 1},
		{os: "unix", command: `shopt -s nullglob; mv a.go b.go z*`, want: []target{cp("z*"), rm("a.go"), cp("b.go")}, unknown: 1},
		// pushd reads +N as a rotation of its stack.
		{cwd: "plus", command: `cd *; rm f`, want: []target{rm("plus/+1/f")}},
		{cwd: "plus", command: `pushd *; rm f`, unknown: 1},
		{cwd: "plus", command: `pushd ./*; rm f`, want: []target{rm("plus/+1/f")}},
		{command: `pushd +1; rm f`, unknown: 1},
		{command: `pushd +0; rm f`, unknown: 1},
		// The glob's folder is where the following relative paths go.
		{command: `cp x a*; rm f`, want: []target{cp("abc/x"), rm("f")}},
	}
	for _, tt := range tests {
		if tt.os == "windows" && runtime.GOOS != "windows" || tt.os == "unix" && runtime.GOOS == "windows" {
			continue
		}
		cwd := filepath.Join(dir, tt.cwd)
		var want []Target
		for _, w := range tt.want {
			want = append(want, Target{Path: filepath.Join(dir, filepath.FromSlash(w.path)), Kind: w.kind})
		}
		got, unknown := Targets(tt.command, cwd)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Targets(%q) in %q (-want +got):\n%s", tt.command, tt.cwd, diff)
		}
		if unknown != tt.unknown {
			t.Errorf("Targets(%q) in %q: unknown = %d, want %d", tt.command, tt.cwd, unknown, tt.unknown)
		}
	}

	// Past a budget, what a glob matches is not known.
	t.Run("over the budget", func(t *testing.T) {
		old := maxGlobEntries
		maxGlobEntries = 1
		t.Cleanup(func() { maxGlobEntries = old })
		for _, c := range []string{`cd a*; rm f`, `cp x a*`, `cp -t a* x`} {
			got, unknown := Targets(c, dir)
			if len(got) != 0 || unknown == 0 {
				t.Errorf("Targets(%q) = %v, unknown %d; want none and unknown", c, got, unknown)
			}
		}
	})
	t.Run("over the look budget", func(t *testing.T) {
		old := maxDirLooks
		maxDirLooks = 0
		t.Cleanup(func() { maxDirLooks = old })
		got, unknown := Targets(`cd a*; rm f`, dir)
		if len(got) != 0 || unknown != 1 {
			t.Errorf("%v, unknown %d; want none, 1 unknown", got, unknown)
		}
	})
}

// Each of up to maxRoles matches is tried as the destination, so the work is
// a constant times the sources: the targets stay within their cap, and the
// budget of joined directories, which a 4 KiB command can spend, ends it.
func TestTargetsGlobDestinationRolesBound(t *testing.T) {
	dir := t.TempDir()
	for i := range maxRoles {
		if err := os.Mkdir(filepath.Join(dir, fmt.Sprint("d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := "mv " + strings.Repeat("s ", 2000) + "d*"
	got, unknown := Targets(cmd, dir)
	if len(got) > maxTargets || unknown == 0 {
		t.Errorf("%d targets, unknown %d; want at most %d and some unknown", len(got), unknown, maxTargets)
	}
}
