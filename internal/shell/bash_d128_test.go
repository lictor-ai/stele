package shell

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// d128Case is a command, what it writes, and whether it asks. input is set when
// it asks because a command's output or input names a file written.
type d128Case struct {
	name, command string
	over, input   bool
	want          []string
}

// d128 runs the cases in a folder of forRoot's files. Every expectation was
// checked against Git Bash 5.2.37.
func d128(t *testing.T, cases []d128Case) {
	t.Helper()
	dir := forRoot(t)
	env(t, map[string]string{"HOME": filepath.Join(dir, "home")})
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			r := Read(tt.command, dir)
			got := sorted(rels(t, r, dir))
			if r.Over != tt.over || r.Input != tt.input {
				t.Errorf("%q: Over = %v, Input = %v, want %v, %v (targets %v)", tt.command, r.Over, r.Input, tt.over, tt.input, got)
			}
			if !slices.Equal(got, sorted(tt.want)) {
				t.Errorf("%q: targets %v, want %v", tt.command, got, sorted(tt.want))
			}
		})
	}
}

// A dynamic -i word to sed or perl is still -i: the files are edited, and the
// backup, whose name stele cannot write, asks (D128, #297).
func TestDynamicInPlace(t *testing.T) {
	d128(t, []d128Case{
		{"a suffix from date", `sed -i.$(date +%s) s/a/b/ f`, true, false, []string{"f"}},
		{"a quoted unknown variable", `sed -i"$S" s/a/b/ f`, true, false, []string{"f"}},
		{"a substitution", `sed -i$(echo .bak) s/a/b/ f`, true, false, []string{"f"}},
		{"a cluster", `sed -Ei"$S" s/a/b/ f`, true, false, []string{"f"}},
		{"in a quoted word", `sed "-i$S" s/a/b/ f`, true, false, []string{"f"}},
		{"long", `sed --in-place="$S" s/a/b/ f`, true, false, []string{"f"}},
		{"long, the = from the expansion", `sed --in-place$(echo =.bak) s/a/b/ f`, true, false, []string{"f"}},
		{"perl", `perl -i$(echo .bak) -pe s/a/b/ f`, true, false, []string{"f"}},
		{"perl in a cluster", `perl -pi.$(date +%F) -e s/a/b/ f`, true, false, []string{"f"}},
		{"a script in a variable after -i", `sed -i "$SCRIPT" f`, false, false, []string{"f"}},
		{"a script attached to -e", `sed -i -e"$SCRIPT" f`, false, false, []string{"f"}},
		{"a known suffix stays exact", `S=.bak; sed -i"$S" s/a/b/ f`, false, false, []string{"f", "f.bak"}},
		{"a script with a variable", `sed -i "s/$A/$B/" f`, false, false, []string{"f"}},
		{"not in place", `sed -n"$S" s/a/b/p f`, false, false, nil},
	})
}

// A C-style for loop whose header is plain arithmetic on known values is read
// once for each value; another asks when it writes through its variable.
func TestCStyleFor(t *testing.T) {
	d128(t, []d128Case{
		{"two laps", `for ((i=0;i<2;i++)); do touch c$i; done`, false, false, []string{"c0", "c1"}},
		{"spaces and a step", `for (( i = 0 ; i < 3 ; i += 2 )); do touch c$i; done`, false, false, []string{"c0", "c2"}},
		{"down", `for ((i=2;i>0;i--)); do touch c$i; done`, false, false, []string{"c1", "c2"}},
		{"down to zero", `for ((i=2;i>=0;--i)); do touch c$i; done`, false, false, []string{"c0", "c1", "c2"}},
		{"a known bound", `n=2; for ((i=1;i<=n;++i)); do touch c$i; done`, false, false, []string{"c1", "c2"}},
		{"a bound with a $", `n=2; for ((i=0;i<$n;i++)); do touch c$i; done`, false, false, []string{"c0", "c1"}},
		{"an array's size", `A=(a b c); for ((i=0;i<${#A[@]};i++)); do touch "${A[$i]}.c"; done`, false, false, []string{"a.c", "b.c", "c.c"}},
		{"an unknown bound", `for ((i=0;i<n;i++)); do touch c$i; done`, true, false, nil},
		{"two variables", `for ((i=0,j=0;i<2;i++)); do touch c$i; done`, true, false, nil},
		{"the body sets the variable", `for ((i=0;i<9;i++)); do touch c$i; i=$((i+4)); done`, true, false, []string{"c0"}},
		{"the body sets it in a branch", `for ((i=0;i<3;i++)); do touch c$i; if x; then i=7; fi; done`, true, false, []string{"c0"}},
		{"the body counts it", `for ((i=0;i<3;i++)); do ((i++)); touch c$i; done`, true, false, nil},
		{"the body sets the bound", `n=3; for ((i=0;i<n;i++)); do touch c$i; n=1; done`, true, false, []string{"c0"}},
		{"too many laps", `for ((i=0;i<100000;i++)); do touch c$i; done`, true, false, nil},
		{"a braced body", `for ((i=0;i<1;i++)) { touch c$i; }`, true, false, nil},
		{"after the loop", `for ((i=0;i<1;i++)); do :; done; touch a$i`, true, false, nil},
		{"after it, set in a branch", `for ((i=0;i<1;i++)); do :; done; [ x ] && i=1; touch a$i`, true, false, nil},
		{"after it, set again", `for ((i=0;i<1;i++)); do :; done; i=9; touch a$i`, false, false, []string{"a9"}},
		{"no write through it", `for ((i=0;i<n;i++)); do python run.py $i; done`, false, false, nil},
		{"the variable unused by the write", `for ((i=0;i<n;i++)); do echo $i >> log; done`, false, false, []string{"log"}},
		{"the body sets it and writes nothing", `for ((i=0;i<9;i++)); do i=$((i+4)); echo $i; done`, false, false, nil},
	})
}

// What bash expands in the word of ${X:-…} runs, so what it writes is seen.
func TestDefaultWithSubstitution(t *testing.T) {
	d128(t, []d128Case{
		{"a substitution", `touch ${X:-$(touch q)}`, true, true, []string{"q"}},
		{"not a writer's operand", `echo ${X:-$(touch q)}`, false, false, []string{"q"}},
		{"quoted", `echo "${X:-$(touch q)}"`, false, false, []string{"q"}},
		{"a brace before the substitution", `echo ${X:-{n1,<(touch q)}}`, false, false, []string{"q"}},
		{"a process substitution", `echo ${X:->(cat > o)}`, false, false, []string{"o"}},
		{"backticks", "echo ${X:-`touch q`}", false, false, []string{"q"}},
		{"nested", `echo ${X:-${Y:-$(touch q)}}`, false, false, []string{"q"}},
		{"a brace inside the substitution", `echo ${X:-$(echo }; touch q)}; touch r`, false, false, []string{"q", "r"}},
		{"set when unset", `echo ${X:=$(touch q)}`, false, false, []string{"q"}},
		{"the error word", `echo ${X:?$(touch q)}`, false, false, []string{"q"}},
		{"a pattern", `X=abc; echo ${X#$(touch q)}`, false, false, []string{"q"}},
		{"an alternative of a set variable", `X=a; echo ${X:+$(touch q)}`, false, false, []string{"q"}},
		{"a set variable takes no default", `X=a; echo ${X:-$(touch q)}; touch $X`, false, false, []string{"a"}},
		{"a set variable's value is kept", `X=a; touch ${X:-$(cat n)}`, false, false, []string{"a"}},
		{"quoted, a process substitution is text", `echo "${X:->(cat > o)}"`, false, false, nil},
		{"single quotes are text", `echo ${X:-'$(touch q)'}`, false, false, nil},
		{"single quotes in double quotes are not", `echo "${X:-'$(touch q)'}"`, false, false, []string{"q"}},
		{"an escaped $", `echo ${X:-\$(touch q)}`, false, false, nil},
		{"the word after it", `echo ${X:-$(date)}; touch r`, false, false, []string{"r"}},
	})
}

// A compound's redirection is expanded before its body runs.
func TestCompoundRedirectionStartState(t *testing.T) {
	d128(t, []d128Case{
		{"for", `X=out; for f in n1 n2; do X=$f; done 2> $X.err`, false, false, []string{"out.err"}},
		{"while", `X=out; while false; do X=n1; done 2> $X.err`, false, false, []string{"out.err"}},
		{"until", `X=out; until true; do X=n1; done > $X.err`, false, false, []string{"out.err"}},
		{"if", `X=out; if true; then X=n1; fi 2> $X.err`, false, false, []string{"out.err"}},
		{"group", `X=out; { X=n1; } 2> $X.err`, false, false, []string{"out.err"}},
		{"case", `X=out; case a in a) X=n1;; esac 2> $X.err`, false, false, []string{"out.err"}},
		{"C-style for", `X=out; for ((i=0;i<1;i++)); do X=n1; done > $X.err`, false, false, []string{"out.err"}},
		{"the loop's own variable", `X=out; for X in n1; do :; done > $X.err`, false, false, []string{"out.err"}},
		{"the condition sets it", `X=out; if X=n1; then :; fi > $X.err`, false, false, []string{"out.err"}},
		{"after it the body's value is unknown", `X=a; if c; then X=b; fi > $X.log; touch $X.t`, false, false, []string{"a.log"}},
		{"a group's after it is the body's", `X=a; { X=b; } > $X.log; touch $X.t`, false, false, []string{"a.log", "b.t"}},
		{"two redirections", `X=out; { X=n1; } > $X.log 2> $X.err; touch $X`, false, false, []string{"out.log", "out.err", "n1"}},
		{"nested", `X=a; if true; then X=b; if true; then X=c; fi > $X.in; fi > $X.out`, false, false, []string{"b.in", "a.out"}},
	})
}

// A compound in a pipeline runs in a subshell: what it sets and where it goes
// stay there.
func TestPipedCompound(t *testing.T) {
	d128(t, []d128Case{
		{"for", `X=x1; for f in n1 n2; do X=$f; done | cat; touch $X`, false, false, []string{"x1"}},
		{"while read", `X=x1; while read f; do X=$f; done | cat; touch $X`, false, false, []string{"x1"}},
		{"fed by a pipe", `X=x1; echo | for f in n1; do X=$f; done; touch $X`, false, false, []string{"x1"}},
		{"if", `X=x1; if true; then X=n2; fi | cat; touch $X`, false, false, []string{"x1"}},
		{"if fed by a pipe", `X=x1; echo | if true; then X=n2; fi; touch $X`, false, false, []string{"x1"}},
		{"case", `X=x1; case a in a) X=n2;; esac | cat; touch $X`, false, false, []string{"x1"}},
		{"both streams", `X=x1; while true; do X=n2; break; done |& cat; touch $X`, false, false, []string{"x1"}},
		{"a redirection then a pipe", `X=x1; for f in n1; do X=$f; done > o | cat; touch $X`, false, false, []string{"o", "x1"}},
		{"a redirection of the start state", `X=x1; for f in n1; do X=$f; done > $X.log | cat; touch $X`, false, false, []string{"x1.log", "x1"}},
		{"the loop's variable", `X=x1; for X in n1; do :; done | cat; touch $X`, false, false, []string{"x1"}},
		{"then an and", `X=x1; for f in n1; do X=$f; done | cat && touch $X`, false, false, []string{"x1"}},
		{"a group around it", `X=x1; { for f in n1; do X=$f; done; } | cat; touch $X`, false, false, []string{"x1"}},
		{"a group", `X=x1; { X=b; } | cat; touch $X`, false, false, []string{"x1"}},
		{"a cd", `if true; then cd sub; fi | cat; touch X`, false, false, []string{"X"}},
		{"a cd in an if fed by a pipe", `echo | if true; then cd sub; fi; touch X`, false, false, []string{"X"}},
		{"not piped", `X=x1; for f in n1; do X=$f; done; touch $X`, false, false, nil},
		{"lastpipe keeps it in this shell", `X=x1; shopt -s lastpipe; echo | for f in n1; do X=$f; done; touch $X`, false, false, nil},
	})
}

// Arrays made of literals are read; what stele does not model asks.
func TestArrays(t *testing.T) {
	d128(t, []d128Case{
		{"all, quoted", `A=(n1 "n 2"); touch "${A[@]}"`, false, false, []string{"n1", "n 2"}},
		{"all, unquoted, is split", `A=(n1 "n 2"); touch ${A[@]}`, false, false, []string{"n1", "n", "2"}},
		{"joined", `A=(n1 "n 2"); touch "${A[*]}"`, false, false, []string{"n1 n 2"}},
		{"joined by IFS", `IFS=,; A=(n1 n2); touch "${A[*]}"`, false, false, []string{"n1,n2"}},
		{"an index", `A=(n1 n2); touch "${A[1]}" "${A[-1]}.x" $A`, false, false, []string{"n2", "n2.x", "n1"}},
		{"an index in a variable", `A=(a b); n=1; touch "${A[n]}" "${A[$n-1]}.m"`, false, false, []string{"b", "a.m"}},
		{"the size", `A=(n1 n2); touch "${#A[@]}" ${#A[*]}x`, false, false, []string{"2", "2x"}},
		{"a longer word", `A=(n1); touch "p/${A[@]}"`, false, false, []string{"p/n1"}},
		{"for", `A=(n1 "n 2"); for f in "${A[@]}"; do touch "$f"; done`, false, false, []string{"n1", "n 2"}},
		{"for, with other words", `A=(n1); for f in a "${A[@]}" b; do touch "$f"; done`, false, false, []string{"a", "n1", "b"}},
		{"for over the indices", `A=(a b); for i in "${!A[@]}"; do touch "i$i-${A[$i]}"; done`, false, false, []string{"i0-a", "i1-b"}},
		{"appended", `A=(n1); A+=(n2 n3); touch "${A[@]}"`, false, false, []string{"n1", "n2", "n3"}},
		{"appended to the first", `A=(n1); A+=x; touch "${A[@]}"`, true, false, nil},
		{"appended to a scalar", `A=n1; A+=(n2); touch "${A[@]}"`, false, false, []string{"n1", "n2"}},
		{"set by index", `A=(n1 n2); A[1]=m; A[2]=o; touch "${A[@]}"`, false, false, []string{"n1", "m", "o"}},
		{"made by index", `A[0]=n1; touch "${A[0]}"`, false, false, []string{"n1"}},
		{"a hole", `A=(n1); A[5]=m; touch "${A[@]}"`, true, false, nil},
		{"a scalar sets the first", `A=(n1 n2); A=z; touch "${A[@]}"`, false, false, []string{"z", "n2"}},
		{"declared", `declare -a A=(n1); A+=(n2); touch "${A[@]}"`, false, false, []string{"n1", "n2"}},
		{"declared empty", `declare -a A; A+=(q); touch "${A[@]}"`, false, false, []string{"q"}},
		{"a split element", `x="a b"; A=($x); touch "${A[@]}"`, false, false, []string{"a", "b"}},
		{"a quoted element", `x="a b"; A=("$x"); touch "${A[@]}"`, false, false, []string{"a b"}},
		{"a glob element", `A=(*.go); touch "${A[@]}"`, false, false, []string{"x.go", "y.go"}},
		{"another array", `B=(a b); A=("${B[@]}" c); touch "${A[@]}"`, false, false, []string{"a", "b", "c"}},
		{"braces", `A=({a,b}.c); touch "${A[@]}"`, false, false, []string{"a.c", "b.c"}},
		{"newlines", "A=(\n  a # one\n  b\n)\ntouch \"${A[@]}\"", false, false, []string{"a", "b"}},
		{"empty", `A=(); touch "${A[@]}" z`, false, false, []string{"z"}},
		{"a redirection", `A=(x); echo > "${A[@]}"`, false, false, []string{"x"}},
		{"a command", `W=(touch w); "${W[@]}"`, false, false, []string{"w"}},
		{"a wrapper", `W=(sudo touch); "${W[@]}" w`, false, false, []string{"w"}},
		{"sed over one", `A=(f g); sed -i s/a/b/ "${A[@]}"`, false, false, []string{"f", "g"}},
		{"in a subshell", `A=(x); (A=(y)); touch "${A[0]}"`, false, false, []string{"x"}},
		{"in a pipeline", `A=(x); if true; then A=(y); fi | cat; touch "${A[0]}"`, false, false, []string{"x"}},
		{"a local", `A=(x); f() { local A=(y); touch "${A[0]}"; }; f; touch "${A[0]}.after"`, false, false, []string{"y", "x.after"}},
		{"inside the branch", `if c; then A=(y); touch "${A[0]}"; fi`, false, false, []string{"y"}},

		// Lost: a write through it asks.
		{"set in a branch", `A=(x); if c; then A=(y); fi; touch "${A[0]}"`, true, false, nil},
		{"set after an and", `A=(x); c && A=(y); touch "${A[@]}"`, true, false, nil},
		{"appended in a branch", `A=(x); if c; then A+=(y); fi; touch "${A[@]}"`, true, false, nil},
		{"the first set in a branch", `if c; then A=(y); fi; touch "${A[0]}"`, true, false, nil},
		{"lost, then set in a branch", `A=(x); c && A=(y); c && A=z; touch "$A"`, true, false, nil},
		{"lost, then appended", `A=(x); c && A=(y); A+=(z); touch "${A[@]}"`, true, false, nil},
		{"lost, then set", `A=(x); c && A=(y); A=(z); touch "${A[@]}"`, false, false, []string{"z"}},
		{"appended in a loop", `A=(); for f in a b; do A+=("$f"); done; touch "${A[@]}"`, true, false, nil},
		{"printf -v", `A=(x); printf -v 'A[0]' %s y; touch "${A[0]}"`, true, false, nil},
		{"printf -v of an unknown", `A=(x); printf -v A %s "$n"; touch "$A"`, true, false, nil},
		{"associative", `declare -A m=([k]=v); touch "${m[k]}"`, true, false, nil},
		{"associative, set by key", `declare -A m; m[k]=v; touch "${m[k]}"`, true, false, nil},
		{"a nameref", `A=(x); declare -n r=A; touch "${r[0]}"`, true, false, nil},
		{"a slice", `A=(a b); touch "${A[@]:1}"`, true, false, nil},
		{"an operator", `A=(a.go); touch "${A[@]%.go}"`, true, false, nil},
		{"an operator on one", `A=(a.go); touch "${A[0]%.go}"`, true, false, nil},
		{"explicit indices", `A=([3]=a); touch "${A[@]}"`, true, false, nil},
		{"an unknown element", `A=("$n"); touch "${A[@]}"`, true, false, nil},
		{"an index not known", `A=(a b); touch "${A[$n]}"`, true, false, nil},

		// Filled from a command or from input.
		{"a command", `a=($(ls)); touch "${a[@]}"`, true, true, nil},
		{"a command, one element", `a=($(ls)); touch "${a[0]}"`, true, true, nil},
		{"a command, the first", `a=($(ls)); touch $a`, true, true, nil},
		{"a command, for", `a=($(ls)); for f in "${a[@]}"; do touch "$f"; done`, true, true, nil},
		{"a command, appended to", `a=($(ls)); a+=(x); touch "${a[@]}"`, true, true, nil},
		{"a command, replaced in a branch", `a=($(ls)); c && a=(x); touch "${a[@]}"`, true, true, nil},
		{"a command, replaced", `a=($(ls)); a=(x); touch "${a[@]}"`, false, false, []string{"x"}},
		{"mapfile", `mapfile -t a < l; touch "${a[@]}"`, true, true, nil},
		{"read -a", `read -ra a; touch "${a[1]}"`, true, true, nil},

		// No write through them.
		{"echoed", `a=($(ls)); echo "${a[@]}"`, false, false, nil},
		{"options of a program", `args=(-v); c && args+=(-race); go test "${args[@]}" ./...`, false, false, nil},
		{"a script's argument", `A=(x); c && A=(y); python run.py "${A[@]}" ${#A[@]}`, false, false, nil},
		{"an array never set", `echo x > "out-${PIPESTATUS[0]}"`, false, false, nil},
	})
}

// What a process substitution gives source is read when it is an echo of plain
// words, asks when it is built on the line, and is otherwise a script stele
// does not read, as any sourced file.
func TestSourceProcessSubstitution(t *testing.T) {
	d128(t, []d128Case{
		{"dot", `. <(echo "touch z")`, false, false, []string{"z"}},
		{"source", `source <(echo "touch z")`, false, false, []string{"z"}},
		{"a quoted dot", `"." <(echo touch z1 z2)`, false, false, []string{"z1", "z2"}},
		{"what it sets carries on", `source <(echo "Y=q"); touch $Y`, false, false, []string{"q"}},
		{"a variable stele does not know", `. <(echo "touch $n")`, true, false, nil},
		{"piped on", `. <(echo "touch z" | sed s/z/y/)`, true, false, nil},
		{"printf", `. <(printf 'touch %s\n' z)`, true, false, nil},
		{"echo -e", `. <(echo -e 'touch z')`, true, false, nil},
		{"arguments", `. <(echo 'touch $1') z`, true, false, nil},
		{"a generator", `source <(kubectl completion bash)`, false, false, nil},
		{"a file", `source <(cat env.sh)`, false, false, nil},
	})
}

// getopts sets OPTARG from the arguments, which stele does not follow.
func TestGetoptsOptarg(t *testing.T) {
	d128(t, []d128Case{
		{"written", `getopts a: o; touch "$OPTARG"`, true, true, nil},
		{"in a loop", `while getopts o: k; do echo > $OPTARG; done`, true, true, nil},
		{"through a variable", `while getopts o: k; do out=$OPTARG; done; echo x > "$out"`, true, true, nil},
		{"read only", `while getopts o: k; do echo "$OPTARG"; done`, false, false, nil},
		{"replaced", `getopts a: o; OPTARG=x; touch "$OPTARG"`, false, false, []string{"x"}},
		{"replaced in a branch", `getopts a: o; c && OPTARG=x; touch "$OPTARG"`, true, true, nil},
	})
}

// The arrays' and the C-style loops' work is bounded: past a budget it asks.
// The pipe before a group, a compound or a subshell is its own: what is inside
// reads as it does with no pipe.
func TestAfterPipeInside(t *testing.T) {
	dir := forRoot(t)
	env(t, map[string]string{"HOME": filepath.Join(dir, "home")})
	for _, c := range []struct{ setup, pipe, body string }{
		{"", "true | ", `{ if true; then cd sub; fi; touch q; }`},
		{"", "curl x | ", `{ if true; then cd sub; fi && touch q; }`},
		{"X=a; ", "true | ", `{ if true; then X=b; fi; echo > $X.txt; }`},
		{"OUT=a.txt; ", "cat f | ", `{ if [ -z "$Z" ]; then OUT=b.txt; fi; cat > $OUT; }`},
		{"set -- a; ", "true | ", `{ if true; then set -- b; fi; touch $1; }`},
		{"A=(a); ", "true | ", `{ if true; then A=(b); fi; touch "${A[@]}"; }`},
		{"", "true | ", `{ for i in 1; do cd sub; done; touch q; }`},
		{"", "true | ", `{ while true; do cd sub; break; done; touch q; }`},
		{"", "true | ", `{ until false; do cd sub; break; done; touch q; }`},
		{"", "true |& ", `{ case a in a) cd sub;; esac; touch q; }`},
		{"", "true | ", `if if true; then cd sub; fi; then touch q; fi`},
		{"", "true | ", `while { if true; then cd sub; fi; touch q; }; do break; done`},
		{"", "true | ", `( if true; then cd sub; fi; touch q )`},
		{"", "true | ", `echo "$(if true; then cd sub; fi; touch q)"`},
	} {
		want, got := Read(c.setup+c.body, dir), Read(c.setup+c.pipe+c.body, dir)
		w, g := sorted(rels(t, want, dir)), sorted(rels(t, got, dir))
		if !slices.Equal(w, g) || got.Over != want.Over || got.Unknown != want.Unknown {
			t.Errorf("%q: %v over=%v unknown=%d, want %v %v %d", c.setup+c.pipe+c.body, g, got.Over, got.Unknown, w, want.Over, want.Unknown)
		}
	}
	d128(t, []d128Case{
		{"the first command of the group", `X=a; true | { X=b; touch $X; }; touch $X.after`, false, false, []string{"b", "a.after"}},
	})
}

// An array stele lost stays one when NAME=value replaces its first element: only
// NAME=(…) or unset NAME make it known again.
func TestLostArrayReassigned(t *testing.T) {
	lost := `A=(a b); if true; then A+=(c); fi; `
	d128(t, []d128Case{
		{"after a branch", lost + `A=x; touch "${A[@]}"`, true, false, nil},
		{"after ||", `A=(a b); [ -n "$E" ] || A+=(c); A=out; echo > "${A[*]}"`, true, false, nil},
		{"its size", lost + `A=x; echo ${#A[@]} > n${#A[@]}`, true, false, nil},
		{"its keys", lost + `A=x; touch ${!A[@]}`, true, false, nil},
		{"another element", lost + `A=x; touch "${A[1]}"`, true, false, nil},
		{"a for over it", lost + `A=x; for f in "${A[@]}"; do touch "$f"; done`, true, false, nil},
		{"after a loop", `A=(a b); for i in 1; do A+=(c); done; A=x; touch "${A[@]}"`, true, false, nil},
		{"after true &&", `A=(a b); true && A+=(c); A=x; touch "${A[@]}"`, true, false, nil},
		{"a hole", `A=(a b); A[5]=z; A=x; touch "${A[@]}"`, true, false, nil},
		{"from a command", `A=($(echo a b)); A=x; touch "${A[@]}"`, true, false, nil},
		{"unset of an element", `A=(a b); unset "A[0]"; A=x; touch "${A[@]}"`, true, false, nil},
		{"source", `A=(a b); source ./s; A=x; touch "${A[@]}"`, true, false, nil},
		{"source, not reassigned", `A=(a b); source ./s; touch "${A[1]}"`, true, false, nil},
		{"eval, not reassigned", `A=(a b); eval "$Z"; touch "${A[@]}"`, true, false, nil},
		{"unset leaves no array", `A=(a b); unset A; touch "${A[@]}"`, false, false, nil},
		{"associative", `declare -A A; A[k]=v; A=x; touch "${A[@]}"`, true, false, nil},
		{"read -a", `read -a A <<< "a b"; A=x; touch "${A[@]}"`, true, false, nil},
		{"mapfile", `mapfile -t A <<< b; A=x; touch "${A[@]}"`, true, false, nil},
		{"a local hides it", lost + `f() { local A=y; touch "${A[@]}"; }; f`, false, false, []string{"y"}},
		{"and it is back", lost + `f() { local A=y; }; f; A=x; touch "${A[@]}"`, true, false, nil},
		{"its first element is known", lost + `A=x; touch $A ${A[0]}.0`, false, false, []string{"x", "x.0"}},
		{"replaced", lost + `A=(y); touch "${A[@]}"`, false, false, []string{"y"}},
		{"replaced in a branch", lost + `if true; then A=(y); touch "${A[@]}"; fi`, false, false, []string{"y"}},
		{"replaced in a branch, after it", lost + `if true; then A=(y); fi; A=x; touch "${A[@]}"`, true, false, nil},
		{"unset", lost + `unset A; A=x; touch "${A[@]}"`, false, false, []string{"x"}},
		{"a plain variable", `if true; then X=c; fi; X=x; touch $X "${X[@]}.all"`, false, false, []string{"x", "x.all"}},
	})
}

// A number with a leading zero is octal to bash: a header with one is not read.
func TestCStyleOctal(t *testing.T) {
	d128(t, []d128Case{
		{"limit", `for ((i=0;i<010;i++)); do touch c$i; done`, true, false, nil},
		{"start", `for ((i=010;i<12;i++)); do touch c$i; done`, true, false, nil},
		{"step", `for ((i=0;i<20;i+=010)); do touch c$i; done`, true, false, nil},
		{"negative", `for ((i=-2;i<0;i++)); do touch c$i; done`, false, false, []string{"c-2", "c-1"}},
	})
}

// Assignments to an element that stele does not read lose the array.
func TestArrayElementForms(t *testing.T) {
	d128(t, []d128Case{
		{"spaces in the subscript", `A=(a b); A[ 1 ]=x; touch "${A[@]}"`, true, false, nil},
		{"a space after it, +=", `A=(a b); A[1 ]+=x; touch "${A[@]}"`, true, false, nil},
		{"a test is not one", `A=(a); [ 1 ]; touch "${A[@]}"`, false, false, []string{"a"}},
		{":= on an element", `A=(k); : ${A[1]:=q}; touch "${A[@]}" z`, true, false, []string{"z"}},
		{"= on an element", `A=(k); : ${A[1]=q}; touch "${A[@]}" z`, true, false, []string{"z"}},
		{"- assigns nothing", `A=(k); : ${A[1]:-q}; touch "${A[@]}" z`, false, false, []string{"k", "z"}},
	})
}

// A function a piped compound defines is its own: a later call is not of it.
func TestPipedDefinitions(t *testing.T) {
	d128(t, []d128Case{
		{"if", `if true; then f() { touch x; }; fi | cat; f`, true, false, nil},
		{"redefined", `f() { touch a; }; if true; then f() { touch x; }; fi | cat; f`, true, false, []string{"a"}},
		{"group", `f() { touch a; }; { f() { touch x; }; } | cat; f`, true, false, []string{"a"}},
		{"for", `for i in 1; do f() { touch x; }; done | cat; f`, true, false, nil},
		{"after the pipe", `f() { touch a; }; true | if true; then f() { touch x; }; fi; f`, true, false, []string{"a"}},
		{"called inside", `{ f() { touch x; }; f; } | cat`, false, false, []string{"x"}},
	})
}

func TestD128Budgets(t *testing.T) {
	var many strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&many, " w%d", i)
	}
	for _, c := range []string{
		"A=(" + many.String() + `); touch "${A[0]}"`,
		"A=(); " + strings.Repeat("A+=(abcdefghijklmnopqrstuvwxyz); ", 4000) + `touch "${A[0]}"`,
		"A=(a b c d e f g h); " + strings.Repeat(`echo "${A[@]}"; `, 40000) + `touch "${A[0]}"`,
		"for ((i=0;i<200;i++)); do " + strings.Repeat("echo abcdefghij; ", 2000) + "touch c$i; done",
	} {
		r := Read(c, t.TempDir())
		if !r.Over {
			t.Errorf("%.40q…: not asked", c)
		}
	}
	// Many compounds with a redirection, over a long log of changes.
	c := "X=a; " + strings.Repeat("if c; then X=b; ", 10) + strings.Repeat("Y=1; ", 2000) + strings.Repeat("fi > $X; ", 10)
	res := readCommand(c, t.TempDir(), false)
	if res.redirWork > maxRedirWork+1 {
		t.Errorf("redirWork = %d, past %d", res.redirWork, maxRedirWork)
	}
	c = "X=a; " + strings.Repeat("{ X=b; } > $X; ", 8000)
	if res = readCommand(c, t.TempDir(), false); res.redirWork > maxRedirWork+1 {
		t.Errorf("redirWork = %d, past %d", res.redirWork, maxRedirWork)
	}
	// A ${…} left open is read twice, once for its commands: nested ones must
	// not double the work at each level.
	for _, c := range []string{
		strings.Repeat("echo ${X:-$(", 15) + strings.Repeat("a ", 100_000) + "}",
		strings.Repeat("echo ${X:-$(", 15) + "a}",
		strings.Repeat(`echo ${X:-$(: \}; `, 15) + strings.Repeat("a ", 2000) + strings.Repeat(")", 15),
		// Closed ones, under each operator that reads its text.
		strings.Repeat("echo ${X:-$(", 15) + strings.Repeat("a ", 2000) + strings.Repeat(")}", 15),
		strings.Repeat("echo ${X#$(", 15) + strings.Repeat("a ", 2000) + strings.Repeat(")}", 15),
		strings.Repeat("echo ${X/$(", 15) + strings.Repeat("a ", 2000) + strings.Repeat(")}", 15),
		strings.Repeat("echo ${A[$(", 15) + strings.Repeat("a ", 2000) + strings.Repeat(")]}", 15),
	} {
		start := time.Now()
		Read(c, t.TempDir())
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%d bytes of open ${: %v", len(c), d)
		}
	}
}
