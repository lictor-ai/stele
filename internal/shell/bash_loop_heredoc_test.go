package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// loopRoot is a folder with the subfolders the tests cd to.
func loopRoot(t *testing.T) string {
	t.Helper()
	dir := andOrRoot(t)
	for _, d := range []string{"sub", "c", filepath.Join("c", "b")} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A variable changed later in a loop's body is not the value an earlier part of
// the body read on the first pass: the next pass reads the new one, so what the
// body wrote on it was not all seen, and the command asks (D116, #195). The
// targets are those of every pass a loop over a known list makes (D125).
func TestBashLoopLaterAssign(t *testing.T) {
	realFolders(t)
	env(t, map[string]string{"ENVX": "e", "HOME": filepath.Join(cwd, "home")})
	for _, tt := range []struct {
		name, command string
		over          bool
		want          []string // the targets, relative to the folder the command starts in
	}{
		// The input of the issue, in each kind of loop.
		{"for", `X=a; for i in 1 2; do echo > $X/f; X=b; done`, true, []string{"a/f", "b/f"}},
		{"while", `X=a; while c; do echo > $X/f; X=b; done`, true, []string{"a/f"}},
		{"until", `X=a; until c; do echo > $X/f; X=b; done`, true, []string{"a/f"}},
		{"select", `X=a; select i in 1 2; do echo > $X/f; X=b; done`, true, []string{"a/f"}},
		{"for ((…))", `X=a; for ((i=0; i<2; i++)); do echo > $X/f; X=b; done`, true, []string{"a/f", "b/f"}},
		{"for, braces", `X=a; for i in 1 2; { echo > $X/f; X=b; }`, true, []string{"a/f"}},
		{"newlines", "X=a\nfor i in 1 2\ndo\n  echo > $X/f\n  X=b\ndone", true, []string{"a/f", "b/f"}},
		{"braced and quoted", `X=a; for i in 1 2; do echo > "${X}/f"; X=b; done`, true, []string{"a/f", "b/f"}},
		{"part of a name", `X=a; for i in 1 2; do echo > f$X.go; X=b; done`, true, []string{"fa.go", "fb.go"}},
		{"in the condition of a while", `X=a; while echo > $X/f; do X=b; done`, true, []string{"a/f"}},
		{"in the condition of an until", `X=a; until echo > $X/f; do X=b; done`, true, []string{"a/f"}},
		{"a write by tee", `X=a; for i in 1 2; do echo | tee $X/f; X=b; done`, true, []string{"a/f", "b/f"}},
		{"a write by touch", `X=a; for i in 1 2; do touch $X/f; X=b; done`, true, []string{"a/f", "b/f"}},
		{"a write by cp", `X=a; for i in 1 2; do cp s $X/f; X=b; done`, true, []string{"a/f", "b/f"}},
		{"the environment's variable", `for i in 1 2; do echo > $ENVX/f; ENVX=b; done`, true, []string{"b/f", "e/f"}},

		// Each way a name is set.
		{"read", `X=a; for i in 1 2; do echo > $X/f; read X; done`, true, []string{"a/f"}},
		{"read -r", `X=a; for i in 1 2; do echo > $X/f; read -r Y X; done`, true, []string{"a/f"}},
		{"declare", `X=a; for i in 1 2; do echo > $X/f; declare X=b; done`, true, []string{"a/f", "b/f"}},
		{"export", `X=a; for i in 1 2; do echo > $X/f; export X=b; done`, true, []string{"a/f", "b/f"}},
		{"export, no value", `X=a; for i in 1 2; do echo > $X/f; X=b; export X; done`, true, []string{"a/f", "b/f"}},
		{"unset", `X=a; for i in 1 2; do echo > $X/f; unset X; done`, true, []string{"a/f"}},
		{"let", `X=a; for i in 1 2; do echo > $X/f; let X=b; done`, true, []string{"a/f"}},
		{"((X++))", `X=1; for i in 1 2; do echo > f$X; ((X++)); done`, true, []string{"f1"}},
		{"((X=…))", `X=1; for i in 1 2; do echo > f$X; ((X=X+1)); done`, true, []string{"f1"}},
		{"printf -v", `X=a; for i in 1 2; do echo > $X/f; printf -v X b; done`, true, []string{"a/f"}},
		{"mapfile", `X=a; for i in 1 2; do echo > $X/f; mapfile X < l; done`, true, []string{"a/f"}},
		{"readarray", `X=a; for i in 1 2; do echo > $X/f; readarray X < l; done`, true, []string{"a/f"}},
		{"for X in", `X=a; for i in 1 2; do echo > $X/f; for X in b; do :; done; done`, true, []string{"a/f"}},
		{"select X in", `X=a; for i in 1 2; do echo > $X/f; select X in b; do :; done; done`, true, []string{"a/f"}},
		{"+=", `X=a; for i in 1 2; do echo > $X/f; X+=b; done`, true, []string{"a/f"}},
		{"an expansion as the value", `X=a; for i in 1 2; do echo > $X/f; X=$((i)); done`, true, []string{"a/f"}},
		{"a command substitution as the value", `X=a; for i in 1 2; do echo > $X/f; X=$(cat d); done`, true, []string{"a/f"}},
		{"set by a name an expansion builds", `X=a; for i in 1 2; do echo > $X/f; eval "$n=b"; done`, true, nil},
		{"source", `X=a; for i in 1 2; do echo > $X/f; source env.sh; done`, true, nil},
		{"eval", `X=a; for i in 1 2; do echo > $X/f; eval X=b; done`, true, []string{"a/f", "b/f"}},
		{"in an if", `X=a; for i in 1 2; do echo > $X/f; if c; then X=b; fi; done`, true, []string{"a/f"}},
		{"in a case", `X=a; for i in 1 2; do echo > $X/f; case $i in 1) X=b;; esac; done`, true, []string{"a/f"}},
		{"in a group", `X=a; for i in 1 2; do echo > $X/f; { X=b; }; done`, true, []string{"a/f", "b/f"}},
		{"head -n counts", `i=1; while [ $i -le 3 ]; do head -n$i f; i=$((i+1)); done`, false, nil},
		{"echo -n counts", `n=1; for j in 1 2; do echo -n$n; n=$((n+1)); done`, false, nil},
		{"grep with a variable option", `O=-c; for j in 1 2; do grep $O a f; O=-v; done`, false, nil},
		{"a counter in a name", `n=1; for f in a b; do mv $f $n.txt; n=$((n+1)); done`, true, nil},
		{"a path that grows", `d=out; for i in 1 2; do echo > $d/f; d=$d/sub; done`, true, []string{"out/f", "out/sub/f"}},
		// A loop in a function that changes its own local, and one that a function it calls changes.
		{"a local declared in the body", `X=a; o() { for i in 1 2; do echo > $X/f; local X=b; done; }; o`, true, []string{"a/f", "b/f"}},
		{"a declare in the body", `X=a; o() { for i in 1 2; do echo > $X/f; declare X=b; done; }; o`, true, []string{"a/f", "b/f"}},
		{"an option that expands to nothing", `F=; for i in 1 2; do sed $F s/a/b/ f; F=-i; done`, true, nil},
		{"sort -o", `O=-c; for i in 1 2; do sort $O f; O=-o; done`, true, nil},
		{"a local, in a function", `f() { local X=a; for i in 1 2; do echo > $X/f; X=b; done; }; f`, true, []string{"a/f", "b/f"}},
		{"a local, a counter", `retry() { local n=0; while c; do make > log$n; n=$((n+1)); done; }; retry`, true, nil},
		{"a declare, in a function", `f() { declare X=a; for i in 1 2; do echo > $X/f; X=b; done; }; f`, true, []string{"a/f", "b/f"}},
		{"a local array", `f() { local -a X=(a); local Y=a; for i in 1 2; do echo > $Y/f; Y=b; done; }; f`, true, []string{"a/f", "b/f"}},
		{"a local, set by a function it calls", `g() { local X=a; for i in 1 2; do echo > $X/f; h; done; }; h() { X=b; }; g`, true, []string{"a/f", "b/f"}},
		{"a local, in a loop around the call", `f() { local X=b; for i in 1 2; do echo > $X/g; X=c; done; }; for j in 1 2; do f; done`, true, []string{"b/g", "c/g"}},
		{"a command named by a variable", `X=echo; for i in 1 2; do $X a; X=touch; done`, true, nil},
		{"an option named by a variable", `F=-n; for i in 1 2; do sed $F s/a/b/ f; F=-i; done`, true, nil},
		{"the home", `for i in 1 2; do echo > ~/f; HOME=/tmp; done`, true, nil},
		{"after an and", `X=a; for i in 1 2; do echo > $X/f; c && X=b; done`, true, []string{"a/f"}},

		// Nested loops.
		{"in the loop around", `X=a; for i in 1; do for j in 1 2; do echo > $X/f; done; X=b; done`, true, []string{"a/f"}},
		{"in the loop itself", `X=a; for i in 1; do for j in 1 2; do echo > $X/f; X=b; done; done`, true, []string{"a/f", "b/f"}},
		{"two deep", `X=a; for i in 1; do for j in 1; do for k in 1; do echo > $X/f; done; done; X=b; done`, true, []string{"a/f"}},
		{"a while in a for", `X=a; for i in 1; do while c; do echo > $X/f; done; X=b; done`, true, []string{"a/f"}},

		// A function called in the body is read there.
		{"a function that writes", `X=a; f() { echo > $X/f; }; for i in 1 2; do f; X=b; done`, true, []string{"a/f", "b/f"}},
		{"a function that sets", `X=a; f() { X=b; }; for i in 1 2; do echo > $X/f; f; done`, true, []string{"a/f", "b/f"}},
		{"a function that reads and sets", `f() { echo > $X/f; X=b; }; X=a; for i in 1 2; do f; done`, true, []string{"a/f", "b/f"}},
		{"a function that shifts the folder", `f() { cd sub; }; for i in 1 2; do echo > f; f; done`, true, []string{"f", "sub/f"}},

		// A cd later in the body was already asked about (D111).
		{"a later cd", `for i in 1 2; do echo > f; cd sub; done`, true, []string{"f", "sub/f"}},
		{"a later cd, while", `while c; do echo > f; cd sub; done`, true, []string{"f"}},
		{"a later cd, for ((…))", `for ((i=0; i<2; i++)); do echo > f; cd sub; done`, true, []string{"f", "sub/f"}},
		{"a later cd, nested", `for i in 1; do for j in 1 2; do echo > f; done; cd sub; done`, true, []string{"f"}},

		// Not a change the next pass sees, or nothing written.
		{"nothing reassigned", `X=a; for i in 1 2; do echo > $X/f; done`, false, []string{"a/f"}},
		{"nothing reassigned, while", `X=a; while c; do echo > $X/f; done`, false, []string{"a/f"}},
		{"set before it is read", `X=a; for i in 1 2; do X=b; echo > $X/f; done`, false, []string{"b/f"}},
		{"set before it is read, not known before", `for i in 1 2; do X=b; echo > $X/f; done`, false, []string{"b/f"}},
		{"another name set", `X=a; for i in 1 2; do Y=b; echo > $X/f; done`, false, []string{"a/f"}},
		{"set after the loop", `X=a; for i in 1 2; do echo > $X/f; done; X=b`, false, []string{"a/f"}},
		{"set in a loop that came before", `X=a; for i in 1 2; do X=b; done; for j in 1 2; do echo > $X/f; done`, false, nil},
		{"set in the loop after", `X=a; for i in 1 2; do echo > $X/f; done; for j in 1 2; do X=b; done`, false, []string{"a/f"}},
		{"read, set, nothing written", `X=a; for i in 1 2; do echo $X; X=b; done`, false, nil},
		{"a counter, nothing written", `n=0; for f in a b; do echo $n; n=$((n+1)); done`, false, nil},
		{"a counter, a fixed write", `n=0; for f in a b; do echo $n; n=$((n+1)); done; echo > out`, false, []string{"out"}},
		{"the name of the loop", `for f in a b; do echo > $f.o; done`, false, nil},
		{"set in the body, read in an inner loop", `for f in a b; do for x in 1 2; do n=$x; echo > $f.$n; done; done`, false, nil},
		{"a function's local", `X=a; f() { local X=b; echo > $X/g; }; for i in 1 2; do echo > $X/f; f; done`, false, []string{"a/f", "b/g"}},
		{"a cd and back", `for i in 1 2; do cd sub; echo > f; cd ..; done`, false, []string{"sub/f"}},
		{"a subshell's set", `X=a; for i in 1 2; do (X=b; echo > $X/f); done`, false, []string{"b/f"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := loopRoot(t)
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v, unknown %d)", r.Over, tt.over, got, r.Unknown)
			}
			if tt.want == nil {
				return
			}
			slices.Sort(got)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("targets %v, want %v", got, want)
			}
		})
	}
}

// A loop's later assignment makes the command unknown as well as asking, so
// the count tells it from a loop that was read in full.
func TestBashLoopLaterAssignUnknown(t *testing.T) {
	for _, c := range []struct {
		command string
		unknown bool
	}{
		{`X=a; for i in 1 2; do echo > $X/f; X=b; done`, true},
		{`X=a; for i in 1 2; do echo > $X/f; done`, false},
		{`X=a; for i in 1 2; do echo $X; X=b; done`, false},
	} {
		r := Read(c.command, cwd)
		if (r.Unknown > 0) != c.unknown {
			t.Errorf("%s: unknown = %d, want some: %v", c.command, r.Unknown, c.unknown)
		}
	}
}

// The loops an agent writes every day keep their exact targets and do not ask.
func TestBashLoopCommon(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		name, command string
		want          []string
	}{
		{"gofmt", `for f in *.go; do gofmt -w "$f"; done`, nil},
		{"gofmt, in a dir", `for f in internal/*.go; do gofmt -w "$f"; done`, nil},
		{"read lines", `while read -r l; do echo "$l"; done < file`, nil},
		{"read lines, with a write", `while read -r l; do echo "$l"; done < file > out.txt`, []string{"out.txt"}},
		{"read, a pipeline", `cat list | while read -r l; do echo "$l"; done`, nil},
		{"read, IFS", `while IFS= read -r l; do printf '%s\n' "$l"; done < file`, nil},
		{"a build in each folder", `for d in a b; do (cd $d && make); done`, nil},
		{"a fixed write", `for i in 1 2 3; do echo $i >> log.txt; done`, []string{"log.txt"}},
		{"a write named by the variable of the loop", `for f in a b; do cp x.go $f.go; done`, nil},
		{"a retry", `n=0; until make; do n=$((n+1)); [ $n -gt 3 ] && break; sleep 1; done`, nil},
		{"a counter and a fixed write", `i=0; while [ $i -lt 3 ]; do echo x >> log; i=$((i+1)); done`, []string{"log"}},
		{"a variable read and not set", `D=out; for f in a b; do echo $f > $D/x.txt; done`, []string{"out/x.txt"}},
		{"a for, a variable set in the body", `for f in a b; do o=$f.o; echo > $o; done`, nil},
		{"pandoc", `for f in *.md; do out=${f%.md}.html; pandoc "$f" -o "$out"; done`, nil},
		{"find and read, that only reads", `find . -name '*.go' | while read -r f; do wc -l "$f"; done`, nil}, // gofmt -w "$f" asks since D127
		{"seq", `for i in $(seq 1 3); do echo > "out$i.txt"; done`, nil},
		{"a path built up and kept", `d=out; for i in 1 2; do echo > $d/f; done; d=$d/sub; echo > $d/g`, []string{"out/f", "out/sub/g"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := loopRoot(t)
			r := Read(tt.command, dir)
			if r.Over {
				t.Errorf("asks (targets %v, unknown %d)", rels(t, r, dir), r.Unknown)
			}
			if tt.want == nil {
				return
			}
			got := rels(t, r, dir)
			// A write named by the variable of a for is unknown; the fixed ones are read.
			for _, w := range tt.want {
				if !slices.Contains(got, w) {
					t.Errorf("targets %v, want %v among them", got, w)
				}
			}
		})
	}
}

// A heredoc's body is expanded when its command runs, so a cd or an assignment
// after the command, in the same line, does not touch it (D116, #204). The
// folder is the one where the command began; a variable changed since asks.
func TestBashHeredocState(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		name, command string
		over          bool
		want          []string // the targets, relative to the folder the command starts in
		not           string   // a path that is not a target
	}{
		// The input of the issue.
		{"cd and a group", "cat <<E; cd c; { cd b; }\n$(echo > x)\nE", false, []string{"x"}, "c/b/x"},
		{"cd", "cat <<E; cd c; true\n$(echo > x)\nE", false, []string{"x"}, "c/x"},
		{"cd, then the group", "cat <<E; { cd b; }\n$(echo > x)\nE", false, []string{"x"}, "b/x"},
		{"backticks", "cat <<E; cd c; { cd b; }\n`echo > x`\nE", false, []string{"x"}, "c/b/x"},
		{"a second line", "cat <<E; cd c; { cd b; }\nhello\n$(echo > x)\nE", false, []string{"x"}, "c/b/x"},
		{"a cd before the command", "cd c; cat <<E; cd b; true\n$(echo > x)\nE", false, []string{"c/x"}, "c/b/x"},
		{"a cd and back", "cat <<E; cd c; cd ..; true\n$(echo > x)\nE", false, []string{"x"}, ""},
		{"the command's own redirection", "cat > f <<E; cd c; { cd b; }\n$(echo > x)\nE", false, []string{"f", "x"}, "c/b/x"},
		{"after the body", "cat <<E; cd c; { cd b; }\n$(echo > x)\nE\necho > y", false, []string{"x", "c/b/y"}, ""},
		{"in a subshell", "( cat <<E; cd c; { cd b; } )\n$(echo > x)\nE", false, []string{"x"}, "c/b/x"},
		{"in a group", "{ cat <<E; cd b; }\n$(echo > x)\nE", false, []string{"x"}, "b/x"},
		{"in a group, with a redirection", "{ cat <<E; cd b; } > o\n$(echo > x)\nE", false, []string{"o", "x"}, "b/x"},
		{"in an if", "if a; then cat <<E; cd c; true; fi\n$(echo > x)\nE", false, []string{"x"}, "c/x"},
		{"after &&", "true && cat <<E; cd c; true\n$(echo > x)\nE", false, []string{"x"}, "c/x"},
		{"a pushd", "cat <<E; pushd c; true\n$(echo > x)\nE", false, []string{"x"}, "c/x"},
		{"a cd - and a pushd", "cd c; cat <<E; cd -; true\n$(echo > x)\nE", false, []string{"c/x"}, "x"},

		// A variable changed between the command and the end of the line.
		{"an assignment", "X=a; cat <<E; X=b; true\n$(echo > $X/f)\nE", true, nil, "b/f"},
		{"an assignment, no substitution", "X=a; cat <<E; X=b; true\n$X\nE", false, []string{}, ""},
		{"an assignment, a substitution that writes nothing", "X=a; cat <<E; X=b; true\n$(date)\nE", false, []string{}, ""},
		{"an assignment of another name", "X=a; cat <<E; Y=b; true\n$(echo > $X/f)\nE", true, nil, ""},
		{"an export", "X=a; cat <<E; export X=b; true\n$(echo > $X/f)\nE", true, nil, "b/f"},
		{"an unset", "X=a; cat <<E; unset X; true\n$(echo > $X/f)\nE", true, nil, "/f"},
		{"a read", "X=a; cat <<E; read X; true\n$(echo > $X/f)\nE", true, nil, "b/f"},
		{"a function defined", "f() { echo > a; }; cat <<E; f() { echo > b; }; true\n$(f)\nE", true, nil, "b"},
		{"a function called", "f() { X=b; }; X=a; cat <<E; f; true\n$(echo > $X/f)\nE", true, nil, "b/f"},
		{"an assignment, a cd and a write", "X=a; cat <<E; X=b; cd c; true\n$(echo > $X/f)\nE", true, nil, "c/b/f"},
		{"a source", "X=a; cat <<E; source s.sh; true\n$(echo > $X/f)\nE", true, nil, ""},
		{"set before the command", "X=a; X=b; cat <<E; true\n$(echo > $X/f)\nE", false, []string{"b/f"}, "a/f"},
		{"set by the command, for itself", "X=a; cat <<E\n$(echo > $X/f)\nE", false, []string{"a/f"}, ""},
		{"a variable and a cd, none changed", "X=a; cat <<E; cd c; true\n$(echo > $X/f)\nE", false, []string{"a/f"}, "c/a/f"},

		// The delimiter.
		{"a quoted delimiter", "cat <<'E'; cd c; { cd b; }\n$(echo > x)\nE", false, []string{}, "c/b/x"},
		{"a double quoted delimiter", "cat <<\"E\"; cd c; { cd b; }\n$(echo > x)\nE", false, []string{}, "c/b/x"},
		{"a backslash delimiter", "cat <<\\E; cd c; { cd b; }\n$(echo > x)\nE", false, []string{}, "c/b/x"},
		{"<<-", "cat <<-E; cd c; { cd b; }\n\t$(echo > x)\n\tE", false, []string{"x"}, "c/b/x"},
		{"<<- and a quote", "cat <<-'E'; cd c; { cd b; }\n\t$(echo > x)\n\tE", false, []string{}, "c/b/x"},

		// More than one.
		{"two on a command", "cat <<A <<B; cd c; { cd b; }\n$(echo > x)\nA\n$(echo > y)\nB", false, []string{"x", "y"}, "c/b/x"},
		{"two commands", "cat <<A; cd c; cat <<B; cd b; true\n$(echo > x)\nA\n$(echo > y)\nB", false, []string{"x", "c/y"}, "c/b/y"},
		{"two commands, a variable", "X=a; cat <<A; X=b; cat <<B; true\n$(echo > $X/x)\nA\n$(echo > $X/y)\nB", true, []string{"b/y"}, "b/x"},
		{"one quoted, one not", "cat <<'A' <<B; cd c; { cd b; }\n$(echo > x)\nA\n$(echo > y)\nB", false, []string{"y"}, "c/b/y"},
		{"a command after the first newline", "cat <<A; cd c\n$(echo > x)\nA\necho > y", false, []string{"x", "c/y"}, ""},

		// In a loop, and in a function.
		{"a loop", "for i in 1; do cat <<E; cd c; { cd b; }\n$(echo > x)\nE\ndone", true, []string{"x"}, "c/b/x"},
		{"a loop, a variable", "for i in 1; do cat <<E; X=b; true\n$(echo > $X/f)\nE\ndone", true, nil, "b/f"},
		{"a while", "while c; do cat <<E; cd c; true\n$(echo > x)\nE\ndone", true, []string{"x"}, ""},
		{"a function", "f() { cat <<E; cd c; { cd b; }\n$(echo > x)\nE\n}; f", false, []string{"x"}, "c/b/x"},
		{"a function, a variable", "f() { cat <<E; X=b; true\n$(echo > $X/f)\nE\n}; X=a; f", true, nil, "b/f"},
		{"a function, called after a cd", "f() { cat <<E; cd b; true\n$(echo > x)\nE\n}; cd c; f", false, []string{"c/x"}, "c/b/x"},
		{"a function, called in a loop", "f() { cat <<E; cd c; true\n$(echo > x)\nE\n}; for i in 1; do f; done", true, []string{"x"}, ""},

		// Nothing that changes.
		{"no change", "cat <<E\n$(echo > x)\nE", false, []string{"x"}, ""},
		{"a change before", "cd c; cat <<E\n$(echo > x)\nE", false, []string{"c/x"}, ""},
		{"a variable", "X=a; cat <<E\n$(echo > $X/f)\nE", false, []string{"a/f"}, ""},
		{"no substitution", "cat <<E; cd c; { cd b; }\nhello $X\nE", false, []string{}, ""},
		{"a here string", "cat <<<hi; cd c; { cd b; }\necho > y", false, []string{"c/b/y"}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := loopRoot(t)
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v, unknown %d)", r.Over, tt.over, got, r.Unknown)
			}
			if tt.not != "" {
				for _, g := range got {
					if g == tt.not || tt.not == "/f" && strings.HasSuffix(g, "/f") && g != "a/f" {
						t.Errorf("target %q is wrong: %v", g, got)
					}
				}
			}
			if tt.want == nil {
				return
			}
			slices.Sort(got)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) && !(len(got) == 0 && len(want) == 0) {
				t.Errorf("targets %v, want %v", got, want)
			}
		})
	}
}

// Each loop and each heredoc costs a few steps, however many there are, nested
// or one after another: a 256 KiB command with many of both is read in time
// linear in its length. The steps are counted; the clock only guards a hang.
func TestBashLoopHeredocLinear(t *testing.T) {
	const n = 8 << 10
	for _, command := range []string{
		strings.Repeat("X=a; for i in 1; do echo > $X/f; X=b; done; ", n),
		strings.Repeat("for i in 1; do ", n) + "echo $X; " + strings.Repeat("X=b; done; ", n),
		strings.Repeat("while c; do echo $X; ", n) + strings.Repeat("X=b; done; ", n),
		strings.Repeat("while c; do echo > $X; X=b; ", n) + strings.Repeat("done; ", n),
		"echo > $X; " + strings.Repeat("for i in 1; do ", n) + strings.Repeat("X=b; done; ", n),
		strings.Repeat("cat <<E; X=b; cd c; true\n$(echo > $X/f)\nE\n", n),
		strings.Repeat("cat <<E; cd c; { cd b; }\n$(echo > x)\nE\n", n),
		strings.Repeat("for i in 1; do cat <<E; X=b; true\n$(echo > $X/f)\nE\ndone\n", n),
		strings.Repeat("cat <<A <<B <<C; X=b; true\n$(echo > $X)\nA\n$(echo > $X)\nB\n$(echo > $X)\nC\n", n/2),
		strings.Repeat("f() { cat <<E; X=b; true\n$(echo > $X)\nE\n}; for i in 1; do f; X=c; done\n", n/2),
		strings.Repeat("X=a; for i in 1; do for j in 1; do echo > $X/f; done; X=b; done; ", n/2),
		strings.Repeat("for i in 1; do { echo > $X; X=b; }; done; ", n),
		strings.Repeat("while read l; do echo $l; n=$((n+1)); done < f; ", n),
	} {
		if len(command) > maxCommand {
			command = command[:maxCommand]
		}
		start := time.Now()
		r := globRun(command, cwd)
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%.30q… (%d bytes): took %v", command, len(command), d)
		}
		if r.frames > len(command) {
			t.Errorf("%.30q… (%d bytes): %d frame steps", command, len(command), r.frames)
		}
		if r.loopWork > 8*len(command) {
			t.Errorf("%.30q… (%d bytes): %d steps looking for stale loops", command, len(command), r.loopWork)
		}
		if r.dropWork > 8*len(command) {
			t.Errorf("%.30q… (%d bytes): %d steps in heredocs read in another state", command, len(command), r.dropWork)
		}
	}
	// The work is done: the loops and the heredocs were found, not skipped.
	r := globRun(strings.Repeat("X=a; for i in 1; do echo > $X/f; X=b; done; ", 100), cwd)
	if !r.over || r.loopWork == 0 {
		t.Errorf("loops read in a pass the first did not match did not ask: over %v, work %d", r.over, r.loopWork)
	}
	r = globRun(strings.Repeat("X=a; cat <<E; X=b; true\n$(echo > $X/f)\nE\n", 100), cwd)
	if !r.over || r.dropWork == 0 {
		t.Errorf("heredocs read after a change did not ask: over %v, work %d", r.over, r.dropWork)
	}
}
