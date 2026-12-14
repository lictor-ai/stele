package shell

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// cdRoot makes a folder with exists, docs and internal in it.
func cdRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"exists", "docs", "internal"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// rels are the targets of r, relative to dir, in order.
func rels(t *testing.T, r Result, dir string) []string {
	t.Helper()
	var out []string
	for _, tg := range r.Targets {
		rel, err := filepath.Rel(dir, tg.Path)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return out
}

// A cd to a folder that is not there fails and the folder stays (D109, #246):
// where what follows it runs depends on how it is joined. After && it does not
// run, after ; a newline or & it runs in the old folder, which is not known,
// and a relative path then asks (Result.Over); after || it runs there too, but
// for an exit, which ends the command or the function.
func TestBashFailedCd(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		name, command string
		over          bool     // the hook asks
		want          []string // the targets placed, relative to the folder
	}{
		// The failed cd, and what follows it.
		{"semicolon", `cd nonexist; echo x > internal/x.go`, true, nil},
		{"newline", "cd nonexist\necho x > internal/x.go", true, nil},
		{"and then", `cd nonexist && echo x > internal/x.go`, false, []string{"nonexist/internal/x.go"}},
		{"and then, a newline after", "cd nonexist &&\n echo x > internal/x.go", false, []string{"nonexist/internal/x.go"}},
		{"nothing after", `cd nonexist`, false, nil},
		{"pushd", `pushd nonexist; echo x > a.go`, true, nil},
		{"pushd and", `pushd nonexist && echo x > a.go`, false, []string{"nonexist/a.go"}},
		{"cd -P --", `cd -P -- nonexist; echo x > a.go`, true, nil},
		{"a path two folders deep", `cd nonexist/deeper; echo x > a.go`, true, nil},
		{"cd .. out of it", `cd nonexist; cd ..; echo x > a.go`, true, nil},
		{"the folder is there", `cd exists; echo x > a.go`, false, []string{"exists/a.go"}},
		{"the folder is there, and", `cd exists && echo x > a.go`, false, []string{"exists/a.go"}},
		{"a relative folder is there", `cd exists; cd ..; echo x > a.go`, false, []string{"a.go"}},
		{"a file, not a folder", `cd a.txt; echo x > a.go`, true, nil},
		// ||: it runs after a failure, but for an exit.
		{"or exit", `cd nonexist || exit; echo x > a.go`, false, []string{"nonexist/a.go"}},
		{"or exit 1", `cd nonexist || exit 1; echo x > a.go`, false, []string{"nonexist/a.go"}},
		{"or exit, a newline", "cd nonexist || exit\necho x > a.go", false, []string{"nonexist/a.go"}},
		{"or exit, and after", `cd nonexist || exit && echo x > a.go`, false, []string{"nonexist/a.go"}},
		{"and cmd or exit", `cd nonexist && make || exit; echo x > a.go`, false, []string{"nonexist/a.go"}},
		{"or a group that exits", `cd nonexist || { echo no; exit 1; }; echo x > a.go`, false, []string{"nonexist/a.go"}},
		{"or a group that exits, lines", "cd nonexist || {\n echo no\n exit 1\n}\necho x > a.go", false, []string{"nonexist/a.go"}},
		{"or a group that exits, alone", `cd nonexist || { exit; }; echo x > a.go`, false, []string{"nonexist/a.go"}},
		{"or return, in a function", `f() { cd nonexist || return; echo x > a.go; }; f`, false, []string{"nonexist/a.go"}},
		{"or a group that returns, in a function", `f() { cd nonexist || { echo no; return 1; }; echo x > a.go; }; f`, false, []string{"nonexist/a.go"}},
		{"or return, no function: it goes on", `cd nonexist || return; echo x > a.go`, true, nil},
		{"or a group that does not exit", `cd nonexist || { echo no; }; echo x > a.go`, true, nil},
		{"or echo", `cd nonexist || echo no; echo x > a.go`, true, nil},
		{"or true", `cd nonexist || true; echo x > a.go`, true, nil},
		{"or a command, then exit", `cd nonexist || echo no; exit; echo x > a.go`, true, nil},
		{"or a command or exit", `cd nonexist || false || exit; echo x > a.go`, true, nil},
		{"or a command and exit", `cd nonexist || false && exit; echo x > a.go`, true, nil},
		{"or an exit that may not run", `cd nonexist || { if x; then exit; fi; }; echo x > a.go`, true, nil},
		{"or an exit after and", `cd nonexist || { x && exit; }; echo x > a.go`, true, nil},
		{"or an exit in a pipe", `cd nonexist || exit | cat; echo x > a.go`, true, nil},
		{"and cmd or echo, the right side runs", `cd nonexist && make || echo x > a.go`, true, nil},
		{"and cd", `cd nonexist && cd exists; echo x > a.go`, true, nil},
		{"there, and cd, or exit", `cd exists && cd nonexist || exit; echo x > a.go`, false, []string{"exists/nonexist/a.go"}}, // what follows ran only after the cd went, as after cd x || exit
		{"and in a group", `{ cd nonexist && echo x > a.go; }`, false, []string{"nonexist/a.go"}},
		{"in a group, semicolon", `{ cd nonexist; echo x > a.go; }`, true, nil},
		{"in a group, then after", `{ cd nonexist; true; }; echo x > a.go`, true, nil},
		{"cd after and, the list ends", `true && cd nonexist; echo x > a.go`, true, nil},
		{"cd after and, there, the list ends", `true && cd exists; echo x > a.go`, false, []string{"exists/a.go", "a.go"}},
		// set -e is not followed: a failed cd that ends the command asks, as it does after ;.
		{"errexit", `set -e; cd nonexist; echo x > a.go`, true, nil},
		// A folder the command makes is there by the time the cd runs.
		{"mkdir and cd", `mkdir -p nonexist && cd nonexist; echo x > a.go`, false, []string{"nonexist", "nonexist/a.go", "a.go"}}, // the cd may not have run (D110)
		{"mkdir; cd", `mkdir nonexist; cd nonexist; echo x > a.go`, false, []string{"nonexist", "nonexist/a.go"}},
		{"mkdir a deeper folder", `mkdir -p a/b/c; cd a/b/c; echo x > a.go`, false, []string{"a/b/c", "a/b/c/a.go"}},
		{"mkdir above", `mkdir -p a/b; cd a/b/c; echo x > a.go`, false, []string{"a/b", "a/b/c/a.go"}}, // a folder above may make it
		{"git clone", `git clone https://x.test/r.git r; cd r; echo x > a.go`, false, []string{"r/.git", "r/a.go"}},
		{"git clone, the name", `git clone https://x.test/r.git; cd r; echo x > a.go`, false, []string{"r/.git", "r/a.go"}},
		{"cp -r into it", `cp -r docs dest; cd dest; echo x > a.go`, false, []string{"dest", "dest/a.go"}},
		{"mv into it", `mv docs dest; cd dest; echo x > a.go`, false, []string{"docs", "dest", "dest/a.go"}},
		{"a redirect into it", `echo y > out/b.txt; cd out; echo x > a.go`, false, []string{"out/b.txt", "out/a.go"}},
		{"touch in it", `touch out/b.txt; cd out; echo x > a.go`, false, []string{"out/b.txt", "out/a.go"}},
		{"removed after", `mkdir out; rm -r out; cd out; echo x > a.go`, true, []string{"out"}},
		{"removed, a folder above", `mkdir -p out/in; rm -r out; cd out/in; echo x > a.go`, true, []string{"out/in", "out"}},
		{"removed and made again", `rm -r out; mkdir out; cd out; echo x > a.go`, false, []string{"out", "out/a.go"}},
		{"mv away", `mv exists gone; cd exists; echo x > a.go`, true, []string{"exists", "gone"}},
		// A program stele does not read may make it, and the folder is not there when the hook looks: it asks.
		{"cargo new", `cargo new r; cd r; echo x > a.go`, true, nil},
		{"tar -C", `tar -xf a.tgz -C out; cd out; echo x > a.go`, true, nil},
		{"unzip -d", `unzip a.zip -d out; cd out; echo x > a.go`, true, nil},
		{"cargo new and", `cargo new r && cd r && echo x > a.go`, false, []string{"r/a.go"}},
		// A target that was not placed, or code it cannot read, does not stop the look: asks (#246).
		{"an unplaced target before", `echo x > $UNSET/f; cd nonexist; echo y > internal/x.go`, true, nil},
		{"an unplaced path before", `npm test > $LOG 2>&1; cd nonexist; echo y > internal/x.go`, true, nil},
		{"source before", `source ./env.sh; cd nonexist; echo y > internal/x.go`, true, nil},
		{"dot before", `. ./venv/bin/activate; cd nonexist; echo y > internal/x.go`, true, nil},
		{"eval of an unknown", `eval "$CMD"; cd nonexist; echo y > internal/x.go`, true, nil},
		{"an unplaced target before, and", `echo x > $UNSET/f; cd nonexist && echo y > a.go`, false, []string{"nonexist/a.go"}},
		{"an unplaced target before, the folder is there", `echo x > $UNSET/f; cd exists; echo y > a.go`, false, []string{"exists/a.go"}},
		// A cd to a folder stele cannot name asks too (D113); a cd to home is placed.
		{"no argument", `cd; echo x > a.go`, false, nil},
		{"home", `cd ~; echo x > a.go`, false, nil},
		{"dash", `cd -; echo x > a.go`, true, nil},
		{"a variable", `cd $UNSET_DIR; echo x > a.go`, true, nil},
		{"a variable that is known", `D=nonexist; cd $D; echo x > a.go`, true, nil},
		{"two words", `cd a b; echo x > a.go`, true, nil},
		{"pushd rotates", `pushd +1; echo x > a.go`, true, nil},
		{"a pipeline", `cd nonexist | cat; echo x > a.go`, false, []string{"a.go"}},
		{"in the background", `cd nonexist & echo x > a.go`, false, []string{"a.go"}},
		// A full path names the folder again.
		{"then a full path cd", `cd nonexist; cd {ROOT}/docs; echo x > a.go`, false, []string{"docs/a.go"}},
		{"then a full path cd that is not there", `cd nonexist; cd {ROOT}/nonexist2; echo x > a.go`, true, nil},
		{"then a variable cd", `cd nonexist; cd $UNSET_DIR; echo x > a.go`, true, nil},
		{"$PWD after it", `cd nonexist; echo x > $PWD/a.go`, true, nil},
		{"a glob after it", `cd nonexist; echo x > *.go`, true, nil},
		{"tee after it", `cd nonexist; echo x | tee a.go`, true, nil},
		{"sed -i after it", `cd nonexist; sed -i s/a/b/ a.go`, true, nil},
		{"rm after it", `cd nonexist; rm a.go`, true, nil},
		// The command is read from the folder it is in.
		{"if", `if cd nonexist; then echo x > a.go; fi`, true, nil},
		{"a function body", `f() { cd nonexist; echo x > a.go; }; f`, true, nil},
		{"a function body, and", `f() { cd nonexist && echo x > a.go; }; f`, false, []string{"nonexist/a.go"}},
		{"a function body leaves the folder", `f() { cd nonexist; true; }; f; echo x > a.go`, true, nil}, // as a group does (D115)
		{"a case branch", "case x in\n x) cd nonexist;; esac; echo y > a.go", true, nil},
		{"eval", `eval "cd nonexist; echo x > a.go"`, true, nil},
		{"eval, and", `eval "cd nonexist && echo x > a.go"`, false, []string{"nonexist/a.go"}},
		{"eval, then", `eval "cd nonexist"; echo x > a.go`, true, nil},
		{"eval, then, and", `eval "cd nonexist" && echo x > a.go`, false, []string{"nonexist/a.go"}},
		// A nested shell and a subshell: their folder is their own.
		{"bash -c", `bash -c 'cd nonexist; echo x > a.go'`, true, nil},
		{"sh -c, and", `sh -c 'cd nonexist && echo x > a.go'`, false, []string{"nonexist/a.go"}},
		{"bash -c, or exit", `bash -c 'cd nonexist || exit; echo x > a.go'`, false, []string{"nonexist/a.go"}},
		{"bash -c does not leak", `bash -c 'cd nonexist && true'; echo x > a.go`, false, []string{"a.go"}},
		{"bash -c after a failed cd", `cd nonexist; bash -c 'echo x > a.go'`, true, nil},
		{"bash -c after a failed cd, and", `cd nonexist && bash -c 'echo x > a.go'`, false, []string{"nonexist/a.go"}},
		{"nested twice", `bash -c "bash -c 'cd nonexist; echo x > a.go'"`, true, nil},
		{"subshell", `(cd nonexist; echo x > a.go)`, true, nil},
		{"subshell, and", `(cd nonexist && echo x > a.go)`, false, []string{"nonexist/a.go"}},
		{"subshell, or exit", `(cd nonexist || exit; echo x > a.go)`, false, []string{"nonexist/a.go"}},
		{"subshell does not leak", `(cd nonexist; true); echo x > a.go`, false, []string{"a.go"}},
		{"subshell, and, does not leak", `(cd nonexist && true); echo x > a.go`, false, []string{"a.go"}},
		{"substitution does not leak", `echo $(cd nonexist; true); echo x > a.go`, false, []string{"a.go"}},
		{"substitution", `echo $(cd nonexist; echo x > a.go)`, true, nil},
		{"backticks", "echo `cd nonexist; echo x > a.go`", true, nil},
		{"a failed cd before a subshell", `cd nonexist; (echo x > a.go)`, true, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := cdRoot(t)
			command := strings.ReplaceAll(tt.command, "{ROOT}", filepath.ToSlash(dir))
			r := Read(command, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v, unknown %d)", r.Over, tt.over, rels(t, r, dir), r.Unknown)
			}
			if tt.want != nil {
				if got := rels(t, r, dir); !slices.Equal(got, tt.want) {
					t.Errorf("targets %v, want %v", got, tt.want)
				}
			} else if tt.over && len(r.Targets) > 0 {
				t.Errorf("an ask placed targets in a folder that is not known: %v", rels(t, r, dir))
			}
		})
	}
}

// A path after a failed cd is placed nowhere, so no rule is checked against a
// wrong file: the folder the hook would name is the one the cd tried.
func TestBashFailedCdPlacesNothingWrong(t *testing.T) {
	realFolders(t)
	dir := cdRoot(t)
	r := Read(`cd nonexist; echo x > internal/x.go; echo y > b.go`, dir)
	if !r.Over {
		t.Fatalf("Over is not set: %+v", r)
	}
	if len(r.Targets) != 0 || r.Unknown != 2 {
		t.Errorf("targets %v, unknown %d; want none placed, 2 unknown", r.Targets, r.Unknown)
	}
	// A full path in it is placed as it is.
	full := filepath.Join(dir, "internal", "x.go")
	r = Read(`cd nonexist; echo x > `+filepath.ToSlash(full), dir)
	if r.Over || !reflect.DeepEqual(r.Targets, []Target{{full, Redirect}}) {
		t.Errorf("a full path after a failed cd: %+v", r)
	}
}

// CDPATH may find a relative folder somewhere else, so where a cd that fails
// here goes is not known: it asks, and is not taken to succeed (D109, #246).
func TestBashFailedCdCDPATH(t *testing.T) {
	realFolders(t)
	dir := cdRoot(t)
	for _, tt := range []struct{ name, command, env string }{
		{"assigned", `CDPATH=/x; cd nonexist; echo x > a.go`, ""},
		{"exported", `export CDPATH=/x; cd nonexist; echo x > a.go`, ""},
		{"in the environment", `cd nonexist; echo x > a.go`, "/x"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			old := getenv
			getenv = func(k string) string {
				if k == "CDPATH" {
					return tt.env
				}
				return old(k)
			}
			t.Cleanup(func() { getenv = old })
			r := Read(strings.Replace(tt.command, "a.go", "internal/x.go", 1), dir)
			if !r.Over || len(r.Targets) > 0 {
				t.Errorf("want an ask with no target placed: %+v", r)
			}
			r = Read(strings.Replace(tt.command, "; echo", " && echo", 1), dir)
			if r.Over || !slices.Equal(rels(t, r, dir), []string{"nonexist/a.go"}) {
				t.Errorf("after &&: %+v", r)
			}
		})
	}
}

// A look at the disk that gives up, by a stall, the total time or the budget,
// is not known: the folder is taken as missing and asks, and no look after it
// is made (D106, D109).
func TestBashFailedCdLookGivesUp(t *testing.T) {
	realFolders(t)
	dir := cdRoot(t)
	command := `cd exists; echo x > a.go`

	t.Run("a stall", func(t *testing.T) {
		stuck := make(chan struct{})
		oldE, oldL := folderExists, lookLimit
		folderExists = func(string) bool { <-stuck; return true }
		lookLimit = 20 * time.Millisecond
		t.Cleanup(func() { close(stuck); folderExists, lookLimit = oldE, oldL })
		start := time.Now()
		r := Read(command, dir)
		if !r.Over {
			t.Errorf("a stalled look did not ask: %+v", r)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("the read waited %v for a look that was stuck", d)
		}
	})
	t.Run("the total time", func(t *testing.T) {
		old := lookTotal
		lookTotal = 0
		t.Cleanup(func() { lookTotal = old })
		if r := Read(command, dir); !r.Over {
			t.Errorf("no time to look did not ask: %+v", r)
		}
	})
	t.Run("the budget", func(t *testing.T) {
		old := maxDirLooks
		maxDirLooks = 1
		t.Cleanup(func() { maxDirLooks = old })
		if r := Read(`cd exists; cd ..; cd docs; echo x > a.go`, dir); !r.Over {
			t.Errorf("a spent budget did not ask: %+v", r)
		}
		if r := Read(command, dir); r.Over { // one look is within it
			t.Errorf("a look within the budget asked: %+v", r)
		}
	})
	t.Run("after a copy that gave up", func(t *testing.T) {
		old := maxDirLooks
		maxDirLooks = 1
		t.Cleanup(func() { maxDirLooks = old })
		if r := Read(`cp a b c d1; cp a b c d2; cd exists; echo x > a.go`, dir); !r.Over {
			t.Errorf("a look after one that gave up did not ask: %+v", r)
		}
	})
	t.Run("and keeps the success of a cd that is then followed", func(t *testing.T) {
		old := lookTotal
		lookTotal = 0
		t.Cleanup(func() { lookTotal = old })
		r := Read(`cd exists && echo x > a.go`, dir)
		if r.Over || !slices.Equal(rels(t, r, dir), []string{"exists/a.go"}) {
			t.Errorf("after &&: %+v", r)
		}
	})
}

// A look is made once for a folder however often it is named, and the command
// still costs what the budget says.
func TestBashFailedCdLooksBounded(t *testing.T) {
	realFolders(t)
	dir := cdRoot(t)
	r := readCommand(strings.Repeat("cd exists; cd ..; ", 5000), dir, false)
	if r.looked != 2 { // exists, and the folder above it
		t.Errorf("looked %d times at two folders, want 2", r.looked)
	}
	if r.over {
		t.Errorf("a folder that is there asked")
	}
}
