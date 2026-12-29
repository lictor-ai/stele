package shell

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Where stele could not read a write target, or the command that writes, and bash
// can, the read asks (Result.Over) or has the exact value: an unknown target is fine
// only when the hook asks (D113, D120, #273).

// unknownCase is a command, whether the hook asks, and the targets placed, relative
// to the folder, in any order. A case that asks lists what was placed all the same
// only when ask is set to check it too.
type unknownCase struct {
	name, command string
	over          bool
	want          []string
	checkWant     bool // with over: the targets are checked too
}

func runUnknown(t *testing.T, cases []unknownCase) {
	t.Helper()
	realFolders(t)
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			dir := andOrRoot(t)
			r := Read(tt.command, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v, unknown %d)", r.Over, tt.over, rels(t, r, dir), r.Unknown)
			}
			if tt.over && !tt.checkWant {
				return
			}
			got, want := rels(t, r, dir), slices.Clone(tt.want)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) && !(len(got) == 0 && len(want) == 0) {
				t.Errorf("targets %v, want %v", got, want)
			}
		})
	}
}

// Positional parameters are read as variables are: in a redirection, inside a
// longer word, with a default, as the value of a local, in the string of an eval
// or a bash -c. Where they are not known, a write made of one asks.
func TestPositionalParameters(t *testing.T) {
	runUnknown(t, []unknownCase{
		// The top level, after set --.
		{"set then redirect", `set -- b; echo > $1`, false, []string{"b"}, false},
		{"set then quoted redirect", `set -- b; echo hi > "$1"`, false, []string{"b"}, false},
		{"in a longer string", `set -- b; echo hi > "$1/x.go"`, false, []string{"b/x.go"}, false},
		{"in a name", `set -- b; echo hi > "out-$1.log"`, false, []string{"out-b.log"}, false},
		{"with a default, set", `set -- b; echo > ${1:-x}`, false, []string{"b"}, false},
		{"with a default, not set", `set --; echo > ${1:-x}`, false, []string{"x"}, false},
		{"with a default, empty", `set -- ''; echo > ${1:-x}`, false, []string{"x"}, false},
		{"with a default, empty and no colon", `set -- ''; echo > "${1-x}y"`, false, []string{"y"}, false},
		{"the tenth", `set -- a b c d e f g h i j; echo > ${10}`, false, []string{"j"}, false},
		{"a digit after $1 is not the tenth", `set -- a b c d e f g h i j; echo > $10`, false, []string{"a0"}, false},
		{"no arguments at all", `echo > "x$1"`, false, []string{"x"}, false},
		{"shift", `set -- a b; shift; echo > $1`, false, []string{"b"}, false},
		{"shift past the end", `set -- a b; shift 2; echo > "x$1"`, false, []string{"x"}, false},
		{"a shift in a subshell stays there", `set -- a b; (shift); echo > $1`, false, []string{"a"}, false},
		{"a shift in a substitution stays there", `set -- a b; echo $(shift); echo > $1`, false, []string{"a"}, false},
		{"a shift in an eval is the shell's", `set -- a b; eval shift; echo > $1`, false, []string{"b"}, false},
		{"set in the middle", `set -- a; set -- "$@" b; echo > $2`, false, []string{"b"}, false},
		{"the count", `set -- a b; echo > f$#`, false, []string{"f2"}, false},
		{"env runs shift as a program", `set -- b; env shift; echo > $1`, false, []string{"b"}, false},
		{"a shift that may not run", `set -- b; if c; then shift; fi; echo > $1`, true, nil, false},
		{"a set that may not run", `set -- b; c && set -- d; echo > $1`, true, nil, false},
		{"a shift in a loop", `set -- a b; while c; do echo > "$1"; shift; done`, true, nil, false},
		{"arguments of a substitution", `set -- a b; echo $(set -- c); echo > $1`, false, []string{"a"}, false},

		// Inside a function: the call's arguments.
		{"redirect", `f() { echo > "$1"; }; f a.go`, false, []string{"a.go"}, false},
		{"longer", `f() { echo > "x/$1.go"; }; f a`, false, []string{"x/a.go"}, false},
		{"a local", `f() { local d=$1; echo > $d/f; }; f b`, false, []string{"b/f"}, false},
		{"a local, declare", `f() { declare d=$2; echo > $d/f; }; f a b`, false, []string{"b/f"}, false},
		{"an eval string", `f() { eval "echo > $1"; }; f b`, false, []string{"b"}, false},
		{"a bash -c string", `f() { bash -c "echo > $1"; }; f b`, false, []string{"b"}, false},
		{"a bash -c with arguments", `bash -c 'echo > $1' _ out.go`, false, []string{"out.go"}, false},
		{"a bash -c without", `bash -c 'echo > "x$1"'`, false, []string{"x"}, false},
		{"a default", `f() { echo > "${1:-x}"; }; f`, false, []string{"x"}, false},
		{"passed on", `f() { g "$1"; }; g() { echo > "$1"; }; f a`, false, []string{"a"}, false},
		{"a call in a loop", `f() { echo > "$1"; }; for i in 1 2; do f a; done`, false, []string{"a"}, false},
		{"an unknown argument", `f() { echo > "$1"; }; f $STELE_TEST_NOSUCH`, false, nil, false},
		{"shift in a branch", `f() { if c; then shift; fi; echo > $1; }; f a b`, true, nil, false},
		{"a glob argument", `f() { echo > "$1"; }; f *.go`, true, nil, false},
		{"all of them", `f() { echo > $@; }; f a b`, true, nil, false},
		{"in the body of a function never called", `f() { echo > "$1"; }`, true, nil, false},
		{"in the body of a function called", `f() { echo > "$1"; }; f a`, false, []string{"a"}, false},
		{"an unknown set", `f() { set -- $STELE_TEST_NOSUCH; echo > "$1"; }; f a`, true, nil, false},
		{"an argument that is a parameter that is not known", `f() { g "$1"; }; g() { echo > "$1"; }; f2() { if c; then shift; fi; f "$1"; }; f2 a b`, true, nil, false},
		{"the copy goes to the argument", `f() { cp a "$1"; }; f x.go`, false, []string{"x.go"}, false},
		{"the copy goes to an unknown argument", `f() { if c; then shift; fi; cp a "$1"; }; f x.go y.go`, true, nil, false},
	})
}

// A command word stele cannot read hides what it runs. It asks when it may be a
// program that writes its arguments: a path it cannot name and an operand, or a
// word made of parameters. A command named through a variable only in the part
// before its last slash is read by its name.
func TestHiddenCommandWord(t *testing.T) {
	runUnknown(t, []unknownCase{
		{"a variable and an operand", `$STELE_TEST_NOSUCH a internal/x.go`, true, nil, false},
		{"a variable and an option", `$STELE_TEST_NOSUCH -v`, false, nil, false},
		{"a variable alone", `$STELE_TEST_NOSUCH`, false, nil, false},
		{"a variable that is a compiler", `$STELE_TEST_NOSUCH -o out main.c`, true, nil, false},
		{"a substitution", `$(which python) script.py`, true, nil, false},
		{"a variable before the name", `$STELE_TEST_NOSUCH/bin/tool a`, false, nil, false},
		{"a variable before a name that writes", `$STELE_TEST_NOSUCH/cp a b`, false, []string{"b"}, false},
		{"a variable that is all of the command, quoted", `"$STELE_TEST_NOSUCH" a`, true, nil, false},
		{"after sudo", `sudo $STELE_TEST_NOSUCH a`, true, nil, false},
		{"after env", `env X=1 $STELE_TEST_NOSUCH a`, true, nil, false},
		{"a known variable", `C=touch; $C a`, false, []string{"a"}, false},
		{"an empty variable is no word", `X=; $X touch a`, false, []string{"a"}, false},
		{"the arguments of a script", `"$@" a`, false, nil, false},
		{"arguments not known", `f() { if c; then shift; fi; "$@"; }; f cp a b`, true, nil, false},
		{"arguments not known, none", `f() { if c; then shift; fi; "$@"; }; f cp`, true, nil, false},
		{"$1 after a shift that may not run", `f() { if c; then shift; fi; $1 a; }; f cp x`, true, nil, false},
		{"an argument that is unknown", `f() { "$@"; }; f $STELE_TEST_NOSUCH cp a b`, true, nil, false},
		{"known arguments", `run() { "$@"; }; run cp a exists/x.go`, false, []string{"exists/x.go"}, false},
		{"known arguments, a command that writes nothing", `run() { "$@"; }; run go test ./...`, false, nil, false},
		{"$1 known", `f() { $1 a; }; f touch`, false, []string{"a"}, false},
	})
}

// A glob that matches nothing passed through a helper is the command's own glob:
// stele reads the command the helper runs.
func TestHelperGlob(t *testing.T) {
	dir := andOrRoot(t)
	r := Read(`run() { "$@"; }; run cp a internal/*.go`, dir)
	if len(r.Targets) == 0 && !r.Over {
		t.Errorf("no target and no ask: the write is not seen")
	}
	if !windows && (r.Over || len(r.Targets) != 1) {
		t.Errorf("Over = %v, targets %v: on Linux a glob matching nothing is written as it is", r.Over, rels(t, r, dir))
	}
}

// A prefix assignment is for its command only: after it the variable is as it was.
func TestPrefixAssignmentKeepsValue(t *testing.T) {
	runUnknown(t, []unknownCase{
		{"substitution", `X=a; X=$(echo b) true; echo > $X/f`, false, []string{"a/f"}, false},
		{"literal", `X=a; X=b true; echo > $X/f`, false, []string{"a/f"}, false},
		{"a function reads the new value", `f() { echo > $X/g; }; X=a; X=b f; echo > $X/f`, false, []string{"b/g", "a/f"}, false},
		{"a function reads an unknown value", `f() { echo > $X/g; }; X=a; X=$(echo b) f; echo > $X/f`, false, []string{"a/f"}, false},
		{"the variable was not set", `X=b true; echo > "x$X"`, false, nil, false},
		{"an eval reads the new value", `X=a; X=b eval 'echo > $X/f'; echo > $X/g`, false, []string{"b/f", "a/g"}, false},
		{"in a branch", `X=a; if c; then X=b true; fi; echo > $X/f`, false, []string{"a/f"}, false},
		{"in a group", `X=a; { X=b true; }; echo > $X/f`, false, []string{"a/f"}, false},
		{"in a loop", `X=a; for i in 1 2; do X=b true; done; echo > $X/f`, false, []string{"a/f"}, false},
		{"two of them", `X=a; Y=c; X=b Y=d true; echo > $X/$Y`, false, []string{"a/c"}, false},
		{"env", `X=a; env X=b true; echo > $X/f`, false, []string{"a/f"}, false},
		{"an assignment alone stays", `X=a; X=b; echo > $X/f`, false, []string{"b/f"}, false},
		{"an assignment alone, then a command", `X=a; X=b; X=c true; echo > $X/f`, false, []string{"b/f"}, false},
		{"IFS is not read by its own command's words", `X=a/b; IFS=/ true $X; echo > $X/f`, false, []string{"a/b/f"}, false},
	})
}

// IFS is followed as a variable is: set, put back by a subshell, a local and a
// prefix assignment. A value with none of its characters is not split; with one,
// or with IFS not known, the word is not read and asks.
func TestIFSFollowed(t *testing.T) {
	runUnknown(t, []unknownCase{
		{"set in a subshell", `X=exists; (IFS=/); echo > $X/a`, false, []string{"exists/a"}, false},
		{"eval in a subshell", `X=exists; (eval "IFS=/"); echo > $X/a`, false, []string{"exists/a"}, false},
		{"a nameref in a subshell", `X=exists; (declare -n r=IFS; r=/); echo > $X/a`, false, []string{"exists/a"}, false},
		{"an eval of a variable in a subshell", `X=exists; (eval "$STELE_TEST_NOSUCH"); echo > $X/a`, false, []string{"exists/a"}, false},
		{"a source in a subshell", `X=exists; (source z); echo > $X/a`, false, []string{"exists/a"}, false},
		{"read in a subshell", `X=exists; (read IFS); echo > $X/a`, false, []string{"exists/a"}, false},
		{"a substitution", `X=exists; echo $(IFS=/); echo > $X/a`, false, []string{"exists/a"}, false},
		{"a group in a pipeline is put back", `X=exists; { IFS=/; } | cat; echo > $X/a`, false, []string{"exists/a"}, false},
		{"a value without it", `X=docs; IFS=x; echo > $X/a`, false, []string{"docs/a"}, false},
		{"a value with it", `X=a/b; IFS=/; echo > $X/f`, true, nil, false},
		{"set after the use", `X=a/b; echo > $X/f; IFS=/`, false, []string{"a/b/f"}, false},
		{"empty: no splitting", `IFS=; X='a b'; echo > $X`, false, []string{"a b"}, false},
		{"unset is not followed", `IFS=/; unset IFS; X='a b'; echo > $X`, true, nil, false},
		{"a prefix assignment", `X=a/b; IFS=/ true; echo > $X`, false, []string{"a/b"}, false},
		{"a local", `f() { local IFS=/; }; f; X=a/b; echo > $X`, false, []string{"a/b"}, false},
		{"a local, inside", `f() { local IFS=/; X=a/b; echo > $X; }; f`, true, nil, false},
		{"unknown after a source", `source z; X=a/b; echo > $X`, true, nil, false},
		{"unknown after a name an expansion builds", `N=IF; declare ${N}S=/; X=a/b; echo > $X`, true, nil, false},
		{"set in a loop after the use", `for i in 1 2; do X=a/b; echo > $X; IFS=/; done`, true, nil, false},
		{"a trap", `trap 'IFS=/' DEBUG; X=a/b; echo > $X`, true, nil, false},
		{"whitespace", `X='a b'; touch $X`, true, nil, false},
		{"whitespace, quoted", `X='a b'; touch "$X"`, false, []string{"a b"}, false},
		{"a list of files", `files="a.txt b.txt"; rm $files`, true, nil, false},
		{"a variable that is not split", `X=a; echo > $X`, false, []string{"a"}, false},
	})
}

// A variable stele does not know, read in a loop and set to a value later in it, is
// read again with that value by the next pass: the loop asks. One no pass sets
// does not.
func TestUnknownVariableInLoop(t *testing.T) {
	runUnknown(t, []unknownCase{
		{"set after the read", `for i in 1 2; do echo > $STELE_TEST_NOSUCH/f; STELE_TEST_NOSUCH=b; done`, true, nil, false},
		{"set after the read, while", `while c; do echo > $Q/f; Q=b; done`, true, nil, false},
		{"never set", `for i in 1 2; do echo > $STELE_TEST_NOSUCH/f; done`, false, nil, false},
		{"set before the read", `for i in 1 2; do Q=b; echo > $Q/f; done`, false, []string{"b/f"}, false},
		{"a local without a value", `f() { local X; for i in 1 2; do echo > $X/f; X=b; done; }; f`, true, nil, false},
		{"a local in the loop", `f() { for i in 1 2; do local X; echo > $X/f; X=b; done; }; f`, true, nil, false},
		{"read and not written", `for i in 1 2; do echo $Q; Q=b; echo x > out; done`, false, []string{"out"}, false},
	})
}

// A function defined in a loop is defined at each pass, before a call after it
// in the same pass; one called after the loop may not have been defined.
func TestFunctionDefinedInLoop(t *testing.T) {
	runUnknown(t, []unknownCase{
		{"called in the same pass", `X=a; for j in 1 2; do r() { echo > $X/f; }; r; done`, false, []string{"a/f"}, false},
		{"called in a nested block", `X=a; for j in 1 2; do r() { echo > $X/f; }; if c; then r; fi; done`, false, []string{"a/f"}, false},
		{"a while", `X=a; while c; do r() { echo > $X/f; }; r; done`, false, []string{"a/f"}, false},
		{"the variable changes in the loop", `X=a; for j in 1 2; do r() { echo > $X/f; }; r; X=b; done`, true, nil, false},
		{"called after the loop", `for j in 1 2; do r() { echo > a/f; }; done; r`, true, nil, false},
		{"defined in a branch of the loop", `for j in 1 2; do if c; then r() { echo > a/f; }; fi; r; done`, true, nil, false},
		{"defined after && in the loop", `for j in 1 2; do c && r() { echo > a/f; }; r; done`, true, nil, false},
		{"called in another loop", `for j in 1; do r() { echo > a/f; }; done; for k in 1; do r; done`, true, nil, false},
	})
}

// What stele reads exactly and what it does not ask about stays as it was for the
// commands an agent runs every day.
func TestCommonCommandsDoNotAsk(t *testing.T) {
	runUnknown(t, []unknownCase{
		{"go test", `go test ./... 2>&1 | tail -20`, false, nil, false},
		{"a prefix assignment", `GOFLAGS=-count=1 go test ./internal/...`, false, nil, false},
		{"a tool by a path", `$STELE_TEST_NOSUCH/bin/stele init`, false, nil, false},
		{"a variable path", `OUT=build/out.txt; mkdir -p $(dirname $OUT); echo hi > $OUT`, false, []string{"build", "build/out.txt"}, true},
		{"read a file with IFS", `IFS= read -r line < in.txt; echo "$line" >> out.txt`, false, []string{"out.txt"}, false},
		{"a function with arguments", `log() { echo "$*" >> build.log; }; log started`, false, []string{"build.log"}, false},
		{"a helper that runs its arguments", `run() { "$@"; }; run go test ./...`, false, nil, false},
		{"a glob in a loop", `for f in *.go; do gofmt -l $f; done`, false, nil, false},
		{"set -e", `set -euo pipefail; go test ./... | tee test.log`, false, []string{"test.log"}, false},
		{"a default for an environment variable", `echo ${TMPDIR:-/tmp}/x | cat`, false, nil, false},
		{"xargs", `git ls-files | xargs grep -l foo`, false, nil, false},
	})
}

// Review round: the arguments of a command are read within budgets, set - and set
// +, split arguments, the prefix assignments an export keeps, $0, and the idioms
// that read IFS in a loop.
func TestPositionalParametersRound2(t *testing.T) {
	runUnknown(t, []unknownCase{
		{"set - with words acts as --", `set -- a; set - b; echo > $1`, false, []string{"b"}, false},
		{"set - alone changes nothing", `set -- a; set -; echo > $1`, false, []string{"a"}, false},
		{"set + is an option", `set -- a; set +; echo > $1`, false, []string{"a"}, false},
		{"set - and nothing set", `set -; echo > "x$1"`, false, []string{"x"}, false},
		{"an argument that IFS splits", `set -- x/y; IFS=/; touch $1`, true, nil, false},
		{"an argument that IFS splits, in a function", `f() { IFS=/; touch $1; }; f x/y`, true, nil, false},
		{"an argument that IFS splits, as a whole word", `set -- x/y; IFS=/; touch $@`, true, nil, false},
		{"an argument IFS does not split", `set -- x/y; IFS=,; touch $1`, false, []string{"x/y"}, false},
		{"$0 of bash -c", `bash -c 'echo hi > $0' out.go`, false, []string{"out.go"}, false},
		{"$0 of bash -c, not given", `bash -c 'echo hi > $0'`, true, nil, false},
		{"$0 of the command", `echo hi > $0`, true, nil, false},
		{"export keeps the value", `X=a; X=b export X; echo > $X/f`, false, []string{"b/f"}, false},
		{"export sets a value", `X=a; X=b export X=c; echo > $X/f`, false, []string{"c/f"}, false},
		{"readonly keeps the value", `X=a; X=b readonly X; echo > $X/f`, false, []string{"b/f"}, false},
		{"declare -x keeps the value", `X=a; X=b declare -x X; echo > $X/f`, false, []string{"b/f"}, false},
		{"command export keeps the value", `X=a; X=b command export X; echo > $X/f`, false, []string{"b/f"}, false},
		{"a function that exports", `f() { export X; }; X=a; X=b f; echo > $X/f`, false, []string{"b/f"}, false},
		{"a function that exports a value", `f() { export X=c; }; X=a; X=b f; echo > $X/f`, false, []string{"c/f"}, false},
		{"a function that declares global", `f() { declare -g X=c; }; X=a; X=b f; echo > $X/f`, false, []string{"c/f"}, false},
		{"a function that sets then exports", `f() { X=c; export X; }; X=a; X=b f; echo > $X/f`, false, []string{"c/f"}, false},
		{"a function that sets only", `f() { X=c; }; X=a; X=b f; echo > $X/f`, false, []string{"a/f"}, false},
		{"nested calls that export", `g() { export X=c; }; f() { g; }; X=a; X=b f; echo > $X/f`, false, []string{"c/f"}, false},
		{"pipe call", `f() { :; }; X=a; X=b f | cat; echo > $X/f`, false, []string{"a/f"}, false},
		{"a subshell export is undone", `f() { (export X=c); }; X=a; X=b f; echo > $X/f`, false, []string{"a/f"}, false},
		{"a background export is undone", `f() { export X=c & }; X=a; X=b f; echo > $X/f`, false, []string{"a/f"}, false},
		{"a command substitution export is undone", `f() { y=$(export X=c); }; X=a; X=b f; echo > $X/f`, false, []string{"a/f"}, false},
		{"a subshell declare -g is undone", `f() { (declare -g X=c); }; X=a; X=b f; echo > $X/f`, false, []string{"a/f"}, false},
		{"a subshell export without a value is undone", `f() { (export X); }; X=a; X=b f; echo > $X/f`, false, []string{"a/f"}, false},
		{"a nested call in a subshell is undone", `g() { export X=c; }; f() { (g); }; X=a; X=b f; echo > $X/f`, false, []string{"a/f"}, false},
		{"a subshell then a plain export keeps", `f() { (export X=c); export X=d; }; X=a; X=b f; echo > $X/f`, false, []string{"d/f"}, false},
		{"an eval that exports asks", `X=a; X=b eval 'export X'; echo > $X/f`, true, nil, false},
		{"an eval that declares global asks", `X=a; X=b eval 'declare -g X=c'; echo > $X/f`, true, nil, false},
		{"declare puts the old value back", `X=a; X=b declare X; echo > $X/f`, false, []string{"a/f"}, false},
		{"typeset puts the old value back", `X=a; X=b typeset X; echo > $X/f`, false, []string{"a/f"}, false},
		{"declare -g puts the old value back", `X=a; X=b declare -g X; echo > $X/f`, false, []string{"a/f"}, false},
		{"declare -p puts the old value back", `X=a; X=b declare -p X; echo > $X/f`, false, []string{"a/f"}, false},
		{"export -n puts the old value back", `X=a; X=b export -n X; echo > $X/f`, false, []string{"a/f"}, false},
		{"declare -r keeps", `X=a; X=b declare -r X; echo > $X/f`, false, []string{"b/f"}, false},
		{"local at top level", `X=a; X=b local X; echo > $X/f`, false, []string{"a/f"}, false},
		{"IFS set after a quoted read", `OUT=a; while c; do echo > "$OUT/f"; IFS=/; done`, false, []string{"a/f"}, false},
		{"a loop variable that is no parameter write", `for f in *.go; do r() { gofmt -l "$1"; }; r "$f"; done`, false, nil, false},
		{"a function that only reads", `f() { echo > $X/g; }; X=a; X=b f; echo > $X/f`, false, []string{"b/g", "a/f"}, false},
		{"IFS read in a loop", `OUT=log.txt; while IFS= read -r l; do echo "$l" >> $OUT; done < in.txt`, false, []string{"log.txt"}, false},
		{"IFS set in the loop after the read", `OUT=a/b; while c; do echo > $OUT; IFS=/; done`, true, nil, false},
		{"a loop variable passed to a function defined in the loop", `for j in 1 2; do r() { echo > "$1"; }; r "$j"; done`, false, []string{"1", "2"}, false},
	})
}

// A command PowerShell runs as bash -c has no arguments stele reads: a write made
// of one asks.
func TestPowerShellBashArguments(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []string{`bash -c 'echo hi > "x$1"' _ out.go`, `bash -c 'touch "$@"' _ a.go`, `bash -c 'echo hi > $0' out.go`} {
		if r := ReadPowerShell(c, dir); !r.Over {
			t.Errorf("%q: Over = false, targets %v", c, r.Targets)
		}
	}
}

// "$@" and set -- copy the arguments: a loop of them is read within a budget, past
// which the arguments are not known and the command asks, whatever its length.
func TestArgumentCopiesBounded(t *testing.T) {
	dir := t.TempDir()
	for name, command := range map[string]string{
		"set --":        strings.Repeat(`set -- "$@" x;`, 16000),
		"touch":         "set -- " + strings.Repeat("a ", 50000) + ";" + strings.Repeat(`touch "$@";`, 12000),
		"in a function": "f() { " + strings.Repeat(`touch "$@";`, 1000) + " }; f " + strings.Repeat("a ", 50000),
	} {
		start := time.Now()
		r := Read(command, dir)
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%s: took %v", name, d)
		}
		if !r.Over {
			t.Errorf("%s: Over = false", name)
		}
		if r.Unknown > 1<<20 {
			t.Errorf("%s: Unknown = %d", name, r.Unknown)
		}
	}
}

// Many prefix assignments and many operands are read in linear time.
func TestPrefixBookkeepingLinear(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 15000; i++ {
		b.WriteString("X" + strconv.Itoa(i) + "=a ")
	}
	b.WriteString("export" + strings.Repeat(" q", 50000))
	start := time.Now()
	Read(b.String(), t.TempDir())
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}
