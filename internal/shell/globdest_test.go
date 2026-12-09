package shell

import (
	"os"
	"path/filepath"
	"runtime"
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
	for _, d := range []string{"abc/sub", "b1", "b2", "dash/-d", "dash/.hid"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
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
		// Several matches: the last is the destination and the others are
		// sources; stele takes the destination as unknown.
		{command: `cp x b*`, unknown: 1},
		{command: `mv x b*`, want: []target{rm("x")}, unknown: 1},
		{command: `cp -t b* x`, unknown: 1},
		{command: `mv -t b* x`, want: []target{rm("x")}, unknown: 1},
		{command: `cp x *`, unknown: 1},
		// A glob in --target-directory= is not expanded by bash, which looks
		// for a file of that name: unknown.
		{command: `cp --target-directory=a* x`, unknown: 1},
		// None: the word as written, as bash passes it.
		{os: "unix", command: `cp x z*`, want: []target{cp("z*")}},
		{os: "unix", command: `mv x z*`, want: []target{rm("x"), cp("z*")}},
		{os: "windows", command: `cp x z*`, unknown: 1},
		{os: "unix", command: `cp x "a*"`, want: []target{cp("a*")}},
		// A name starting with - is an option to cp.
		{cwd: "dash", command: `cp x *`, unknown: 1},
		{cwd: "dash", command: `cp x ./*`, want: []target{cp("dash/-d/x")}},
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
