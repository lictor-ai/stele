package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// forRoot is a folder with some files to match: x.go, y.go, z.txt, .hid.go,
// sub/p.go and c/q.go.
func forRoot(t *testing.T) string {
	t.Helper()
	realFolders(t)
	dir := t.TempDir()
	for _, f := range []string{"x.go", "y.go", "z.txt", ".hid.go", filepath.Join("sub", "p.go"), filepath.Join("c", "q.go")} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func sorted(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return s
}

// A for loop over words stele knows gives the targets and the asks of the body
// run once for each word, with that word in the variable (D125, #277).
func TestForLoopVariable(t *testing.T) {
	dir := forRoot(t)
	env(t, map[string]string{"HOME": filepath.Join(dir, "home"), "ENVL": "ea eb"})
	for _, tt := range []struct {
		name, command string
		over          bool
		unknown       int
		want          []string
	}{
		// A literal list.
		{"two words", `for f in a b; do touch $f; done`, false, 0, []string{"a", "b"}},
		{"a redirection", `for x in a b; do echo > "$x"; done`, false, 0, []string{"a", "b"}},
		{"a name joined", `for f in a b c; do touch $f.txt; done`, false, 0, []string{"a.txt", "b.txt", "c.txt"}},
		{"newlines", "for f in a b\ndo\n  touch $f\ndone", false, 0, []string{"a", "b"}},
		{"one word", `for f in a; do touch $f; done`, false, 0, []string{"a"}},
		{"a quoted word with a space", `for f in "a b" c; do touch "$f"; done`, false, 0, []string{"a b", "c"}},
		{"a copy", `for f in a b; do cp "$f" "out/$f.bak"; done`, false, 0, []string{"out/a.bak", "out/b.bak"}},
		{"a copy into a folder", `for f in a b; do cp "$f" out/; done`, false, 0, []string{"out"}},
		{"a removal", `for f in a b; do rm -f "$f"; done`, false, 0, []string{"a", "b"}},
		{"sed -i", `for f in a b; do sed -i s/x/y/ "$f"; done`, false, 0, []string{"a", "b"}},
		{"a braced list", `for f in {a,b}; do touch $f; done`, false, 0, []string{"a", "b"}},
		{"a sequence", `for i in {1..3}; do touch f$i; done`, false, 0, []string{"f1", "f2", "f3"}},
		{"known variables", `L=a; M=b; for f in $L $M; do touch $f; done`, false, 0, []string{"a", "b"}},
		{"an empty variable is no word", `E=; for f in $E a; do touch $f; done`, false, 0, []string{"a"}},
		{"the home", `for f in ~/a; do touch "$f"; done`, false, 0, []string{"home/a"}},
		{"the environment", `for f in $HOME/a b; do touch "$f"; done`, false, 0, []string{"home/a", "b"}},
		{"an empty list", `for f in; do touch a; done`, false, 0, []string{"a"}},
		{"in a subshell", `(for f in a b; do touch $f; done)`, false, 0, []string{"a", "b"}},
		{"in a group", `{ for f in a b; do touch $f; done; }`, false, 0, []string{"a", "b"}},
		{"in an if", `if c; then for f in a b; do touch $f; done; fi`, false, 0, []string{"a", "b"}},
		{"after an and", `c && for f in a b; do touch $f; done`, false, 0, []string{"a", "b"}},
		{"a pipeline", `for f in a b; do echo $f | tee $f.out; done`, false, 0, []string{"a.out", "b.out"}},
		{"a redirection of the loop", `for f in a b; do touch $f; done > log`, false, 0, []string{"a", "b", "log"}},
		{"a heredoc in the body", "for f in a b; do cat > $f <<E\nhi $f\nE\ndone", false, 0, []string{"a", "b"}},
		{"a test and a write", `for f in a b; do [ -e $f ] || touch $f; done`, false, 0, []string{"a", "b"}},
		{"a case", `for f in a b; do case $f in a) touch A;; *) touch $f;; esac; done`, false, 0, []string{"A", "a", "b"}},
		{"a value copied", `for f in a b; do X=$f; touch $X; done`, false, 0, []string{"a", "b"}},
		{"nested", `for f in a b; do for g in x y; do touch $f/$g; done; done`, false, 0, []string{"a/x", "a/y", "b/x", "b/y"}},
		{"nested, the outer's variable in a name", `for i in 1 2; do for f in a b; do touch $i$f; done; done`, false, 0, []string{"1a", "1b", "2a", "2b"}},
		{"a loop around", `while c; do for f in a b; do touch $f; done; done`, false, 0, []string{"a", "b"}},
		{"two in a row", `for f in a b; do touch $f; done; for f in c d; do touch $f; done`, false, 0, []string{"a", "b", "c", "d"}},
		{"a function defined in the body", `for f in a b; do g() { touch $f; }; g; done`, false, 0, []string{"a", "b"}},
		{"a variable passed to a function defined in the body", `for j in 1 2; do r() { echo > "$1"; }; r "$j"; done`, false, 0, []string{"1", "2"}},
		{"a function with the loop", `f() { for x in a b; do touch $x; done; }; f`, false, 0, []string{"a", "b"}},
		{"a function never called", `f() { for x in a b; do touch $x; done; }`, false, 0, []string{"a", "b"}},
		{"a function called twice", `f() { for x in a b; do touch $x; done; }; f; f`, false, 0, []string{"a", "b"}},
		{"eval", `for f in a b; do eval "touch $f"; done`, false, 0, []string{"a", "b"}},
		{"bash -c", `for f in a b; do bash -c "touch $f"; done`, false, 0, []string{"a", "b"}},
		{"bash -c with an argument", `for f in a b; do bash -c 'touch $0' $f; done`, false, 0, []string{"a", "b"}},
		{"a trap, the last wins", `for f in a b; do trap "touch $f" EXIT; done`, true, 0, []string{"b"}},
		{"an alias asks as it did", `for f in a b; do alias w="touch $f"; w; done`, true, 0, nil},

		// The arguments.
		{"set, then for with no list", `set -- a b; for x; do touch "$x"; done`, false, 0, []string{"a", "b"}},
		{"set, then $@", `set -- a b; for x in "$@"; do touch "$x"; done`, true, 0, nil},
		{"a function's arguments", `f() { for x; do touch "$x"; done; }; f a b`, false, 0, []string{"a", "b"}},
		{"a function's $@", `f() { for x in "$@"; do touch "$x"; done; }; f a b`, false, 0, []string{"a", "b"}},
		{"a function's $@, with more", `f() { for x in "$@" c; do touch "$x"; done; }; f a b`, false, 0, []string{"a", "b", "c"}},
		{"bash -c with arguments", `bash -c 'for x; do touch "$x"; done' _ a b`, false, 0, []string{"a", "b"}},
		{"arguments a loop shifts are not known", `set -- a b; for x in "$@"; do touch "$x"; shift; done`, true, 1, nil},
		{"arguments a loop sets are not known", `while c; do set -- a b; for x; do touch "$x"; done; done`, true, 1, nil},
		{"arguments of a function never called", `f() { for x; do touch "$x"; done; }`, true, 0, nil},
		{"no arguments: the loop does not run", `f() { for x; do touch "$x"; done; }; f`, false, 1, nil},

		// A glob list is expanded as a writer's glob operand is.
		{"a glob", `for f in *.go; do touch "$f"; done`, false, 0, []string{"x.go", "y.go"}},
		{"a glob, not quoted in the body", `for f in *.go; do touch $f; done`, false, 0, []string{"x.go", "y.go"}},
		{"a glob and a word", `for f in *.go z.txt; do touch "$f"; done`, false, 0, []string{"x.go", "y.go", "z.txt"}},
		{"a copy of a glob", `for f in *.go; do cp "$f" "$f.bak"; done`, false, 0, []string{"x.go.bak", "y.go.bak"}},
		{"a glob in a folder", `for f in sub/*.go; do touch "$f"; done`, false, 0, []string{"sub/p.go"}},
		{"a glob with a dot", `for f in .*.go; do touch "$f"; done`, false, 0, []string{".hid.go"}},
		{"a glob after a cd to a known folder", `cd sub; for f in *.go; do touch "$f"; done`, false, 0, []string{"sub/p.go"}},
		{"sed -i.bak over a glob", `for f in *.go; do sed -i.bak s/a/b/ "$f"; done`, false, 0, []string{"x.go", "x.go.bak", "y.go", "y.go.bak"}},
		{"a pattern with a .. is not matched as written", `for f in sub/../*.go; do touch "$f"; done`, true, 0, nil},
		{"a glob with a nullglob in the command", `shopt -s nullglob; for f in *.go; do touch "$f"; done`, true, 0, nil},
		{"a glob with GLOBIGNORE", `GLOBIGNORE=x.go; for f in *.go; do touch "$f"; done`, true, 0, nil},
		{"a glob with an IFS in effect", `IFS=:; for f in *.go; do touch "$f"; done`, true, 0, nil},

		// What stele cannot read is unknown, as the same word is as an operand. One that is
		// a command's output or what read gave also asks, as a write to a name no one
		// can know must (D127).
		{"a command substitution", `for f in $(git ls-files); do touch $f; done`, true, 1, nil},
		{"backticks", "for f in `ls`; do touch $f; done", true, 1, nil},
		{"an unknown variable", `read L; for f in $L; do touch $f; done`, true, 1, nil},
		{"an unknown word with a known one", `for f in a $(ls); do touch $f; done`, true, 1, nil},
		{"while read", `while read -r f; do touch "$f"; done < list`, true, 1, nil},
		{"a process substitution", `for f in <(ls); do touch "$f"; done`, false, 1, nil},
		{"select", `select f in a b; do touch "$f"; done`, false, 1, nil},
		{"the arguments of the command", `for f in "$@"; do touch "$f"; done`, false, 1, nil},
		{"a list a variable splits", `L="a b"; for f in $L; do touch "$f"; done`, true, 1, nil},
		{"a list the environment splits", `for f in $ENVL; do touch "$f"; done`, true, 1, nil},
		{"unknown arguments", `f() { for x in "$@"; do touch "$x"; done; }; f $(ls)`, true, 1, nil},
		{"a brace body is read once", `for f in a b; { touch $f; }`, false, 1, nil},
		{"arithmetic", `for ((i=0; i<2; i++)); do touch f$i; done`, false, 0, []string{"f0", "f1"}},

		// What follows the loop does not know the variable.
		{"after the loop", `for f in a b; do :; done; touch $f`, true, 0, nil},
		{"after a break", `for f in a b; do break; done; touch $f`, true, 0, nil},
		// A piped loop ran in a subshell, and a redirection is opened before the
		// loop: f is not set there, as before the loop (D128).
		{"after a pipeline", `for f in a b; do touch $f; done | cat; touch $f`, false, 1, []string{"a", "b"}},
		{"the redirection of the loop is not made with it", `for f in a b; do :; done > $f.log`, false, 1, nil},
		{"a variable a loop reassigns", `X=1; for X in a b; do :; done; touch $X`, true, 0, nil},

		// A shift stele cannot read as one, in a loop that reads the arguments, asks.
		{"shift as builtin \"sh\"ift", `set -- n1 n2 n3; while [ $# -gt 0 ]; do touch "$1"; builtin "sh"ift; done`, true, 0, nil},
		{"shift as $S", `S=shift; set -- n1 n2 n3; while [ $# -gt 0 ]; do touch "$1"; $S; done`, true, 0, nil},
		{"shift by eval of pieces", `set -- n1 n2 n3; until [ $# -eq 0 ]; do touch "$1"; eval "shi""ft"; done`, true, 0, nil},
		{"shift as an array", `c=(shift); set -- n1 n2 n3; while [ $# -gt 0 ]; do touch "$1"; "${c[@]}"; done`, true, 0, nil},
		{"command $X", `set -- n1 n2 n3; while [ $# -gt 0 ]; do touch "$1"; command $X; done`, true, 0, nil},
		{"shift in a DEBUG trap", `set -- n1 n2 n3; trap shift DEBUG; while [ $# -gt 0 ]; do touch "$1"; :; done`, true, 0, nil},
		{"a continuation inside $1", "set -- n1 n2; for i in $(seq 2); do touch \"$\\\n1\"; shift; done", true, 0, nil},
		{"a continuation inside ${1}", "set -- n1 n2; for i in $(seq 2); do touch \"${\\\n1}\"; shift; done", true, 0, nil},
		{"$1 hidden in a heredoc fed to a shell", "D='$'; for i in $(seq 2); do . /dev/stdin <<E\ntouch \"${D}1\"\nE\nshift; done", true, 0, nil},
		{"for ((…)) is read once", "set -- n1 n2; for ((i=0;i<2;i++)); do touch \"$1\"; shift; done", true, 0, nil},
		{"a brace body is read once", "set -- n1 n2; for i in a b; { touch \"$1\"; shift; }", true, 0, nil},
		{"a for loop that cannot read them again", `S=shift; set -- a b; for x; do touch "$x"; $S; done`, false, 0, []string{"a", "b"}},

		// The variable after the loop is the last word or not known: a write through it asks.
		{"used after the loop", `for f in n1 n2; do :; done; touch "$f.after"`, true, 0, nil},
		{"an EXIT trap before", `trap 'touch $f' EXIT; for f in n1 n2; do :; done`, true, 0, nil},
		{"an EXIT trap in the loop", `for f in n1 n2; do trap 'touch $f' EXIT; done`, true, 0, nil},
		{"a nested loop that reuses it", `for f in a b; do for f in c d; do :; done; done; touch o$f`, true, 0, nil},
		{"a list made of it", `for f in a b; do :; done; for g in $f; do touch $g; done`, true, 0, nil},
		{"copied to another variable", `for f in n1 n2; do :; done; X=$f; touch "$X"`, true, 0, nil},
		{"copied inside a string", `for f in n1 n2; do :; done; X="$f.bak"; touch "$X"`, true, 0, nil},
		{"read after the loop", `for f in a b; do :; done; echo $f`, false, 0, nil},

		// A loop that reads a name before it changes it is read again (D116).
		{"a counter", `n=0; for f in a b; do echo > f$n; n=$((n+1)); done`, true, 1, []string{"f0"}},
		{"a counter, nothing written", `n=0; for f in a b; do echo $n; n=$((n+1)); done`, false, 0, nil},
		{"the variable changed after the use", `for f in a b; do touch $f; f=z; done`, true, 1, []string{"a", "b"}},
		{"the variable changed before the use", `for f in a b; do f=z; touch $f; done`, false, 0, []string{"z"}},
		{"the variable unset", `for f in a b; do unset f; touch $f; done`, false, 2, nil},
		{"the variable read", `for f in a b; do read f; touch $f; done`, true, 2, nil},
		{"a name read before the loop sets it", `X=a; for f in 1 2; do echo > $X/$f; X=b; done`, true, 1, []string{"a/1", "b/2"}},
		{"the while counter", `n=0; while [ $n -lt 3 ]; do echo > f$n; n=$((n+1)); done`, true, 1, []string{"f0"}},
		{"the until counter", `n=0; until [ $n -ge 3 ]; do echo > f$n; n=$((n+1)); done`, true, 1, []string{"f0"}},
		{"a cd that comes back", `for d in sub c; do cd $d; make; cd ..; done`, false, 0, nil},
		{"a cd in the body asks", `for d in sub c; do cd $d; touch x; done`, true, 0, []string{"sub/x"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if r.Over != tt.over || r.Unknown != tt.unknown && !tt.over {
				t.Errorf("Over = %v, unknown = %d, want %v and %d (targets %v)", r.Over, r.Unknown, tt.over, tt.unknown, got)
			}
			if tt.want == nil && len(got) > 0 && !tt.over {
				t.Errorf("targets %v, want none", got)
			}
			if tt.want != nil && !slices.Equal(sorted(got), sorted(tt.want)) {
				t.Errorf("targets %v, want %v", got, tt.want)
			}
		})
	}
}

// A for loop gives what the body gives when it is written out once for each
// word, with the word in place of the variable: the same targets, kinds and ask
// (D125).
func TestForLoopIsTheUnrolledBody(t *testing.T) {
	dir := forRoot(t)
	for _, tt := range []struct {
		list  []string
		body  string // $v is the variable
		extra string // before the loop and the copies
	}{
		{[]string{"a", "b", "c"}, `touch "$v"`, ""},
		{[]string{"a", "b"}, `echo > "$v.log"`, ""},
		{[]string{"a", "b"}, `cp "$v" "out/$v"`, ""},
		{[]string{"a", "b"}, `cp "$v" out/`, ""},
		{[]string{"a", "b"}, `mv "$v" "$v.bak"`, ""},
		{[]string{"a", "b"}, `sed -i.bak s/a/b/ "$v"`, ""},
		{[]string{"a", "b"}, `rm "$v"`, ""},
		{[]string{"a", "b"}, `tee "$v.out" < /dev/null`, ""},
		{[]string{"a", "b"}, `mkdir -p "d/$v"; touch "d/$v/f"`, ""},
		{[]string{"a", "b"}, `touch "$v"; N=$v`, `N=q`},
		{[]string{"sub", "c"}, `(cd "$v" && touch f)`, ""},
		{[]string{"sub", "c"}, `cd "$v"; touch f; cd ..`, ""},
		{[]string{"a", "b"}, `if [ -e "$v" ]; then touch "$v.x"; else touch "$v.y"; fi`, ""},
		{[]string{"*.go"}, `touch "$v"`, ""},
		{[]string{"*.zip"}, `touch "$v"`, ""},
		{[]string{"*.zip", "a"}, `echo > "$v"`, ""},
	} {
		name := fmt.Sprintf("%v %s", tt.list, tt.body)
		t.Run(name, func(t *testing.T) {
			loop := tt.extra + "; for v in " + strings.Join(tt.list, " ") + "; do " + tt.body + "; done"
			var words []string
			for _, w := range tt.list {
				words = append(words, w)
			}
			// A glob is its matches, or itself when it matches nothing.
			var unrolled []string
			unrolled = append(unrolled, tt.extra)
			for _, w := range words {
				vals := []string{w}
				if strings.ContainsAny(w, "*?[") {
					ms, _ := filepath.Glob(filepath.Join(dir, w))
					var found []string
					for _, m := range ms {
						if b := filepath.Base(m); !strings.HasPrefix(b, ".") { // a pattern with no dot does not match one
							found = append(found, b)
						}
					}
					if len(found) > 0 {
						vals = found
					}
				}
				for _, v := range vals {
					unrolled = append(unrolled, fmt.Sprintf("v='%s'; ", v)+tt.body)
				}
			}
			want := Read(strings.Join(unrolled, "; "), dir)
			got := Read(loop, dir)
			if got.Over != want.Over || got.Unknown != want.Unknown {
				t.Errorf("Over = %v, unknown = %d; the body written out gives %v and %d\nloop:     %s\nunrolled: %s", got.Over, got.Unknown, want.Over, want.Unknown, loop, strings.Join(unrolled, "; "))
			}
			if g, w := fmt.Sprint(sorted(rels(t, got, dir))), fmt.Sprint(sorted(rels(t, want, dir))); g != w {
				t.Errorf("targets %s; the body written out gives %s\nloop:     %s\nunrolled: %s", g, w, loop, strings.Join(unrolled, "; "))
			}
			kinds := func(r Result) map[string]Kind {
				m := map[string]Kind{}
				for _, x := range r.Targets {
					m[x.Path] = x.Kind
				}
				return m
			}
			if g, w := kinds(got), kinds(want); fmt.Sprint(g) != fmt.Sprint(w) {
				t.Errorf("kinds %v; the body written out gives %v", g, w)
			}
		})
	}
}

// A glob that matches nothing is the word as written, as the same operand of a
// writer is: on Windows Git Bash names it another way (D117).
func TestForLoopUnmatchedGlob(t *testing.T) {
	dir := forRoot(t)
	loop := Read(`for f in *.zip; do touch "$f"; done`, dir)
	direct := Read(`touch '*.zip'`, dir)
	if loop.Over != direct.Over || loop.Unknown != direct.Unknown || fmt.Sprint(rels(t, loop, dir)) != fmt.Sprint(rels(t, direct, dir)) {
		t.Errorf("the loop gives %+v, the same word as an operand %+v", loop, direct)
	}
	loop = Read(`for f in *.zip; do touch $f; done`, dir)
	direct = Read(`touch *.zip`, dir)
	if loop.Over != direct.Over || loop.Unknown != direct.Unknown || fmt.Sprint(rels(t, loop, dir)) != fmt.Sprint(rels(t, direct, dir)) {
		t.Errorf("the loop, its variable not quoted, gives %+v, the same word as an operand %+v", loop, direct)
	}
}

// A write through a variable made of words stele cannot read is read as the
// same words are as an operand: the ones that ask, ask, and the others stay
// unknown without asking, as they do directly.
func TestForLoopUnknownAsDirect(t *testing.T) {
	dir := forRoot(t)
	for _, tt := range []struct{ name, loop, direct string }{
		{"a command substitution", `for f in $(git ls-files); do touch "$f"; done`, `touch $(git ls-files)`},
		{"a command substitution, a copy", `for f in $(git ls-files); do cp "$f" out/; done`, `cp $(git ls-files) out/`},
		{"a command substitution, sed", `for f in $(git ls-files); do sed -i s/a/b/ "$f"; done`, `sed -i s/a/b/ $(git ls-files)`},
		{"a command substitution, a redirection", `for f in $(git ls-files); do echo > "$f"; done`, `echo > "$(git ls-files)"`},
		{"unknown arguments", `f() { for x in "$@"; do touch "$x"; done; }; f $(ls)`, `f() { touch "$@"; }; f $(ls)`},
		{"unknown arguments, sed", `f() { for x in "$@"; do sed -i s/a/b/ "$x"; done; }; f $(ls)`, `f() { sed -i s/a/b/ "$@"; }; f $(ls)`},
		{"arguments a loop shifts", `set -- a b; while c; do shift; done; for x in "$@"; do touch "$x"; done`, `set -- a b; while c; do shift; done; touch "$@"`},
		{"arguments a loop shifts, sed", `set -- a b; while c; do shift; done; for x; do sed -i s/a/b/ "$x"; done`, `set -- a b; while c; do shift; done; sed -i s/a/b/ "$@"`},
		{"arguments not known, in a function never called", `f() { for x; do touch "$x"; done; }`, `f() { touch "$@"; }`},
		{"a list a variable splits", `L="a b"; for f in $L; do touch "$f"; done`, `L="a b"; touch $L`},
		{"a glob stele cannot match", `shopt -s nullglob; for f in *.go; do touch "$f"; done`, `shopt -s nullglob; touch *.go`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			loop, direct := Read(tt.loop, dir), Read(tt.direct, dir)
			if loop.Over != direct.Over {
				t.Errorf("the loop asks: %v; the direct command asks: %v", loop.Over, direct.Over)
			}
			if (loop.Unknown > 0) != (direct.Unknown > 0) && !loop.Over {
				t.Errorf("the loop has %d unknown, the direct command %d", loop.Unknown, direct.Unknown)
			}
		})
	}
}

// The passes of a loop are read within a budget; past it the command asks.
func TestForLoopBudget(t *testing.T) {
	dir := forRoot(t)
	words := func(n int) string {
		var w []string
		for i := range n {
			w = append(w, fmt.Sprintf("w%d", i))
		}
		return strings.Join(w, " ")
	}
	// Within it, whatever the number of words, as long as the targets are few.
	if r := Read("for f in "+words(900)+"; do echo hi; done", dir); r.Over {
		t.Errorf("900 passes of a body that writes nothing ask: %+v", r)
	}
	if r := Read("for f in "+words(40)+"; do touch $f; done", dir); r.Over || len(r.Targets) != 40 {
		t.Errorf("40 words: over %v, %d targets", r.Over, len(r.Targets))
	}
	// More targets than a command may have ask, as they do without a loop.
	if r := Read("for f in "+words(100)+"; do touch $f; done", dir); !r.Over {
		t.Errorf("100 targets do not ask: %+v", r)
	}
	// A body so long that its passes do not fit.
	body := strings.Repeat(": x;", 2000)
	if r := Read("for f in "+words(200)+"; do touch $f; "+body+" done", dir); !r.Over {
		t.Errorf("passes past the budget do not ask: %+v", r)
	}
	// Loops in loops are bounded by the same budget.
	n := "for a in " + words(100) + "; do for b in " + words(100) + "; do for c in " + words(100) + "; do echo hi; done; done; done"
	if r := Read(n, dir); !r.Over {
		t.Errorf("a million passes do not ask: %+v", r)
	}
	// And so are loops in functions called many times.
	f := "f() { for x in " + words(100) + "; do echo hi; done; }; " + strings.Repeat("f; ", 200)
	if r := Read(f, dir); !r.Over {
		t.Errorf("a function's loop, called 200 times, does not ask: %+v", r)
	}
}
