package shell

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// readsIn runs each case from a folder that has exists, docs and exists/internal
// in it, and compares the targets, relative to it. {ROOT} is the folder.
func readsIn(t *testing.T, cases []struct {
	name, command string
	over          bool
	want          []string
}) {
	t.Helper()
	realFolders(t)
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			dir := andOrRoot(t)
			command := strings.ReplaceAll(tt.command, "{ROOT}", filepath.ToSlash(dir))
			r := Read(command, dir)
			got := rels(t, r, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v)", r.Over, tt.over, got)
			}
			if tt.over {
				return
			}
			if !slices.Equal(got, tt.want) && !(len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("targets %v, want %v", got, tt.want)
			}
		})
	}
}

// A list ended by & runs entirely in a subshell: its cd, pushd and popd, cd -,
// assignments, exports and functions are not the foreground's (D114, #257,
// #199). What it writes is placed in the folder it is in.
func TestBashBackgroundList(t *testing.T) {
	type c = struct {
		name, command string
		over          bool
		want          []string
	}
	readsIn(t, []c{
		// The inputs of the issues.
		{"or true", `cd exists || true & echo > a.go`, false, []string{"a.go"}},
		{"and true", `cd exists && true & echo > a.go`, false, []string{"a.go"}},
		{"assignment in the list", `X=a; X=b && cmd & echo > $X/f`, false, []string{"a/f"}},
		{"writes in the list", `cd docs && echo x > y & echo > z`, false, []string{"docs/y", "z"}},
		{"the last command writes", `cd exists && echo > a.go &`, false, []string{"exists/a.go"}},
		{"cd in the middle of a longer list", `cd exists && true && cd internal && echo > g & echo > z`, false, []string{"exists/internal/g", "z"}},

		// What it holds.
		{"a group in it", `cd exists && { echo > g; } & echo > z`, false, []string{"exists/g", "z"}},
		{"a subshell in it", `cd exists && (cd internal; echo > g) & echo > z`, false, []string{"exists/internal/g", "z"}},
		{"a pipeline in it", `cd exists && echo x | tee g & echo > z`, false, []string{"exists/g", "z"}},
		{"a pipeline before the &&", `echo x | cat && cd exists && echo > g & echo > z`, false, []string{"exists/g", "z"}},
		{"an if in it", `cd exists && if true; then echo > g; fi & echo > z`, false, []string{"exists/g", "z"}},
		{"a group before the &&", `{ cd exists; } && echo > g & echo > z`, false, []string{"exists/g", "z"}},
		{"a group before the &&, then the group's cd", `{ cd exists; echo > g; } && true & echo > z`, false, []string{"exists/g", "z"}},
		{"a subshell before the &&", `(cd exists) && cd docs && echo > g & echo > z`, false, []string{"docs/g", "z"}},
		{"an if before the &&", `if true; then cd exists; fi && echo > g & echo > z`, false, []string{"exists/g", "g", "z"}}, // the if may not have run
		{"nested, in a group", `{ cd exists && true & echo > z; }; echo > w`, false, []string{"z", "w"}},
		{"nested, in a subshell", `(cd exists && true & echo > z); echo > w`, false, []string{"z", "w"}},
		{"nested, in a branch", `if true; then cd exists && true & fi; echo > z`, false, []string{"z"}},
		{"nested, in a loop", `for i in 1 2; do cd exists && true & done; echo > z`, false, []string{"z"}},
		{"a group in the list, & after the group", `cd exists && { echo > g; } & echo > z`, false, []string{"exists/g", "z"}},
		{"a group after &&, with its own &", `true && { cd exists && true & echo > a; } ; echo > z`, false, []string{"a", "z"}},
		{"a substitution in it", `cd exists && echo $(touch g) & echo > z`, false, []string{"exists/g", "z"}},
		{"an eval in it", `cd exists && eval 'echo > g' & echo > z`, false, []string{"exists/g", "z"}},
		{"an eval cd in it", `eval 'cd exists && true' & echo > z`, false, []string{"z"}},
		{"bash -c in it", `cd exists && bash -c 'echo > g' & echo > z`, false, []string{"exists/g", "z"}},

		// Where the list starts: ;, a newline and & end the one before.
		{"a ; before it", `cd exists; true && cd internal & echo > f`, false, []string{"exists/f"}},
		{"a newline before it", "cd exists\ntrue && cd internal & echo > f", false, []string{"exists/f"}},
		{"a & before it", `cd exists & true && cd internal & echo > f`, false, []string{"f"}},
		{"a ; ends the list", `cd exists && echo > a; echo > b &`, false, []string{"exists/a", "exists/b"}},
		{"a newline after &&", "cd exists &&\n echo > a &\n echo > b", false, []string{"exists/a", "b"}},
		{"in the middle of a longer list", `cd exists && echo > b & cd docs && echo > d`, false, []string{"exists/b", "docs/d"}},
		{"in the middle, then ;", `cd exists && echo > b & cd docs; echo > d`, false, []string{"exists/b", "docs/d"}},
		{"two in a row", `cd exists && echo > b & cd docs && echo > c & echo > d`, false, []string{"exists/b", "docs/c", "d"}},
		{"after ||", `cd exists || cd docs & echo > z`, false, []string{"z"}},

		// Controls: what is not backgrounded still moves.
		{"cd and ;", `cd exists && echo > a; echo > c`, false, []string{"exists/a", "exists/c"}},
		{"cd, &&, ;", `cd exists && true; echo > c`, false, []string{"exists/c"}},
		{"cd ; and &", `cd exists; echo > a & echo > b`, false, []string{"exists/a", "exists/b"}},
		{"cd ; and && &", `cd exists; true && echo > a & echo > b`, false, []string{"exists/a", "exists/b"}},
		{"a cd that may not run still moves", `true && cd exists; echo > f`, false, []string{"exists/f", "f"}},
		{"cd in a pipeline", `cd exists | cat; echo > f`, false, []string{"f"}},

		// The stack, cd - and OLDPWD.
		{"pushd in it", `pushd exists && true & echo > f`, false, []string{"f"}},
		{"pushd in it, popd after", `pushd exists; pushd internal && true & popd; echo > f`, false, []string{"f"}},
		{"popd in it", `pushd exists; popd && true & echo > f`, false, []string{"exists/f"}},
		{"cd - after it", `cd exists; cd internal && true & cd -; echo > f`, false, []string{"f"}},

		// A function it defines is not defined here.
		{"function in it", `pushd exists; f() { :; } && true & f; popd; echo > h`, false, []string{"h"}},
		{"function not in it", `pushd exists; f() { :; }; f; popd; echo > h`, true, nil},

		// Assignments.
		{"export in it", `X=a; export X=b && true & echo > $X/f`, false, []string{"a/f"}},
		{"read in it", `X=a; read X && true & echo > $X/f`, false, []string{"a/f"}},
		{"unset in it", `X=a; unset X && true & echo > $X/f`, false, []string{"a/f"}},
		{"after it, set again", `X=a; X=b && true & X=c; echo > $X/f`, false, []string{"c/f"}},
		{"source in it", `X=a; source s && true & echo > "$X/f"`, false, []string{"a/f"}},
		{"a group", `X=a; { X=b; } && true & echo > $X/f`, false, []string{"a/f"}},
		{"in the foreground, as before", `X=a; X=b && true; echo > $X/f`, false, []string{"b/f"}},

		// A folder that is not there, or one stele cannot name, in the list.
		{"a cd that fails in it", `cd nonexist && echo > y & echo > z`, false, []string{"nonexist/y", "z"}},
		{"a cd that fails, or", `cd nonexist || true & echo > z`, false, []string{"z"}},
		{"a cd stele cannot name, in it", `cd $D && echo > y & echo > z`, true, nil},
		{"a cd stele cannot name, before it", `cd $D; true && echo > y & echo > z`, true, nil},
		{"a cd stele cannot name, restored", `cd "$D" && true & echo > {ROOT}/z`, false, []string{"z"}},
	})
}

// What was not known before the list is not known after it either, and what it
// set is not what a later path is built from.
func TestBashBackgroundListUnknown(t *testing.T) {
	for _, tt := range []struct {
		command string
		unknown int
		want    []Target
	}{
		{`X=$D; X=b && true & echo > $X/f`, 1, nil},
		{`X=b && true & echo > $X/f`, 1, nil},
		{`X=a; X=b && true & echo > $X/f`, 0, []Target{at("a/f", Redirect)}},
	} {
		got, unknown := Targets(tt.command, "/p")
		if unknown != tt.unknown || len(got) != len(tt.want) {
			t.Errorf("Targets(%q) = %v, unknown %d; want %v, unknown %d", tt.command, got, unknown, tt.want, tt.unknown)
		}
	}
}

// A backgrounded list is read once: the log of changes to what it set is cut as
// each top-level list starts, so many of them cost no more than their number.
func TestBashBackgroundListBounded(t *testing.T) {
	dir := cdRoot(t)
	var b strings.Builder
	b.WriteString("X=a\n")
	const n = 4000
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "X=b%d && cd exists && true & cd docs; cd ..; Y%d=1\n", i, i)
	}
	b.WriteString("echo > $X/f")
	start := time.Now()
	r := Read(b.String(), dir)
	if got := rels(t, r, dir); !slices.Equal(got, []string{"a/f"}) || r.Over {
		t.Errorf("targets %v, over %v, want [a/f]", got, r.Over)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
}

// Clearing the variables is logged by copy, and a & puts them back: past a
// budget of copies it is not, and the command asks, so a long command of many
// variables and many clears followed by & costs no more than the budget (it
// was quadratic: 6000 variables, 256 KiB of `. x &`, took over a minute).
func TestBashBackgroundClearBounded(t *testing.T) {
	dir := cdRoot(t)
	var head strings.Builder
	for i := 0; i < 6000; i++ {
		fmt.Fprintf(&head, "A%d=1;", i)
	}
	for _, form := range []string{". x & ", "unset -v $n & ", "{ . x; } & "} {
		t.Run(form, func(t *testing.T) {
			command := head.String() + strings.Repeat(form, (maxCommand-head.Len())/len(form))
			start := time.Now()
			r := readCommand(command, dir, false)
			// The work is what is bounded: the variables copied into the log; the time
			// is only a loose guard, as a loaded runner is slow.
			if r.undoWork > maxUndoWork+6000 {
				t.Errorf("copied %d variables, the budget is %d", r.undoWork, maxUndoWork)
			}
			if d := time.Since(start); d > 10*time.Second {
				t.Errorf("took %v", d)
			}
			if !r.over {
				t.Errorf("Over = false: the clears past the budget are not logged, so it asks")
			}
		})
	}
}

// env -C and sudo -D run the command in another folder (#259): what it writes is
// placed there. The line's own redirections are opened by the shell, here, and
// the folder here does not change.
func TestBashEnvChdir(t *testing.T) {
	type c = struct {
		name, command string
		over          bool
		want          []string
	}
	readsIn(t, []c{
		{"env -C", `env -C exists touch x.go`, false, []string{"exists/x.go"}},
		{"env -C attached", `env -Cexists touch x.go`, false, []string{"exists/x.go"}},
		{"env --chdir=", `env --chdir=exists touch x.go`, false, []string{"exists/x.go"}},
		{"env --chdir", `env --chdir exists touch x.go`, false, []string{"exists/x.go"}},
		{"env --chd=", `env --chd=exists touch x.go`, false, []string{"exists/x.go"}},
		{"env -iC", `env -iC exists touch x.go`, false, []string{"exists/x.go"}},
		{"env -i -C", `env -i -C exists touch x.go`, false, []string{"exists/x.go"}},
		{"env -C and a variable", `env -C exists A=1 touch x.go`, false, []string{"exists/x.go"}},
		{"env -C, the last counts", `env -C exists -C docs touch x.go`, false, []string{"docs/x.go"}},
		{"env -C, an absolute folder", `env -C {ROOT}/docs touch x.go`, false, []string{"docs/x.go"}},
		{"env -C ..", `cd exists; env -C .. touch x.go`, false, []string{"x.go"}},
		{"env -C, after a cd", `cd exists; env -C internal touch x.go`, false, []string{"exists/internal/x.go"}},
		{"env -C, rm", `env -C exists rm a.txt`, false, []string{"exists/a.txt"}},
		{"env -C, tee", `echo x | env -C exists tee out`, false, []string{"exists/out"}},
		{"env -C, sed -i", `env -C exists sed -i s/a/b/ f.txt`, false, []string{"exists/f.txt"}},
		{"env -C, cp", `env -C exists cp a b`, false, []string{"exists/b"}},
		{"env -C, bash -c", `env -C exists bash -c 'echo > g'`, false, []string{"exists/g"}},
		{"env -C, bash -c with a cd", `env -C exists bash -c 'cd internal; echo > g'`, false, []string{"exists/internal/g"}},
		{"sudo -D", `sudo -D exists touch x.go`, false, []string{"exists/x.go"}},
		{"sudo -D attached", `sudo -Dexists touch x.go`, false, []string{"exists/x.go"}},
		{"sudo --chdir=", `sudo --chdir=exists touch x.go`, false, []string{"exists/x.go"}},
		{"sudo --chdir", `sudo --chdir exists touch x.go`, false, []string{"exists/x.go"}},
		{"sudo -nD", `sudo -nD exists touch x.go`, false, []string{"exists/x.go"}},
		{"sudo -u and -D", `sudo -u root -D exists touch x.go`, false, []string{"exists/x.go"}},
		{"sudo -C is closefrom", `sudo -C 5 touch x.go`, false, []string{"x.go"}},
		{"env -C inside sudo -D", `sudo -D exists env -C internal touch x.go`, false, []string{"exists/internal/x.go"}},
		{"sudo -D inside env -C", `env -C exists sudo -D internal touch x.go`, false, []string{"exists/internal/x.go"}},
		{"env, no -C", `env A=1 touch x.go`, false, []string{"x.go"}},

		// The outer line's redirections are the shell's: here.
		{"outer redirection", `env -C exists true > f`, false, []string{"f"}},
		{"outer redirection, sudo", `sudo -D exists true > f`, false, []string{"f"}},
		{"outer redirection and inner", `env -C exists bash -c 'echo > g' > f`, false, []string{"f", "exists/g"}},
		{"outer redirection, appended", `env -C exists tee out >> log`, false, []string{"log", "exists/out"}},
		{"outer heredoc", "env -C exists tee out <<EOF > f\nx\nEOF", false, []string{"f", "exists/out"}},

		// The folder here does not change.
		{"nothing moves", `env -C exists touch x; touch y`, false, []string{"exists/x", "y"}},
		{"nothing moves, sudo", `sudo -D exists touch x; touch y`, false, []string{"exists/x", "y"}},
		{"a cd in it moves nothing", `sudo -D exists cd internal; echo > f`, false, []string{"f"}},
		{"a pushd in it moves nothing", `env -C exists pushd internal; echo > f`, false, []string{"f"}},
		{"in a list", `env -C exists touch x && touch y`, false, []string{"exists/x", "y"}},
		{"in the background", `env -C exists touch x & touch y`, false, []string{"exists/x", "y"}},
		{"in a pipeline", `env -C exists touch x | cat; touch y`, false, []string{"exists/x", "y"}},
		{"in a group", `{ env -C exists touch x; }; touch y`, false, []string{"exists/x", "y"}},
		{"in a loop", `for i in 1; do env -C exists touch x; done; touch y`, false, []string{"exists/x", "y"}},
		{"in a subshell", `(env -C exists touch x); touch y`, false, []string{"exists/x", "y"}},
		{"after a conditional cd", `true && cd exists; env -C internal touch x`, false, []string{"exists/internal/x", "internal/x"}},

		// A folder stele cannot name: a relative write in the command asks.
		{"a variable", `env -C $D touch x`, true, nil},
		{"a quoted variable", `env -C "$D" touch x`, true, nil},
		{"a substitution", `env -C "$(dirname "$f")" touch x`, true, nil},
		{"attached variable", `env --chdir=$D touch x`, true, nil},
		{"a glob", `env -C ex* touch x`, true, nil},
		{"a tilde in --chdir=", `env --chdir=~/x touch x`, true, nil},
		{"sudo, a variable", `sudo -D $D touch x`, true, nil},
		{"a variable, a path in full", `env -C $D touch {ROOT}/a.go`, false, []string{"a.go"}},
		{"a variable, no write", `env -C $D ls`, false, nil},
		{"a variable, a redirection here", `env -C $D ls > f`, false, []string{"f"}},
		{"a variable, then a full folder", `env -C $D env -C {ROOT}/docs touch x`, false, []string{"docs/x"}},
		{"a variable, then a relative folder", `env -C $D env -C docs touch x`, true, nil},
		{"after a cd that is not known", `cd $D; env -C {ROOT}/docs touch x`, false, []string{"docs/x"}},
		{"after a cd that is not known, relative", `cd $D; env -C docs touch x`, true, nil},
		{"not asked, the folder here is known", `env -C $D ls; echo > f`, false, []string{"f"}},
	})
}
