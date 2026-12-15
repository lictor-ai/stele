package shell

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A bash function runs in the shell that calls it: its cd, pushd, popd and
// assignments are the caller's after the call, and what it writes is placed
// from the folder and the variables of the call, not of the definition (D115,
// #258, #196).
func TestBashFunctionCall(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		name, command string
		over          bool
		unknown       int
		want          []string // the targets, relative to the folder, in any order
	}{
		// The inputs of the issues.
		{"cd in the body", `f() { cd internal; }; f; echo > x.go`, false, 0, []string{"internal/x.go"}},
		{"cd in the body, function keyword", `function f { cd internal; }; f; echo > x.go`, false, 0, []string{"internal/x.go"}},
		{"cd in the body, function keyword and parens", `function f() { cd internal; }; f; echo > x.go`, false, 0, []string{"internal/x.go"}},
		{"pushd in the body", `f() { pushd exists; }; f; echo > a`, false, 0, []string{"exists/a"}},
		{"popd in the body", `pushd exists; f() { popd; }; f; echo > a`, true, 0, nil}, // the stack is not followed into a call: asks
		{"popd of a pushd in the body", `f() { pushd exists; popd; }; f; echo > a`, false, 0, []string{"a"}},
		{"popd of a pushd outside, the folder before it", `pushd exists >/dev/null; f() { popd; }; cd docs; f; echo > a`, true, 0, nil},
		{"cd - in the body", `cd exists; f() { cd -; }; f; echo > a`, true, 0, nil},
		{"assignment in the body", `f() { X=exists; }; f; echo > $X/a`, false, 0, []string{"exists/a"}},
		{"local does not leak", `f() { local X=exists; }; X=docs; f; echo > $X/b`, false, 0, []string{"docs/b"}},
		{"local, declare", `f() { declare X=exists; }; X=docs; f; echo > $X/b`, false, 0, []string{"docs/b"}},
		{"declare -g leaks", `f() { declare -g X=exists; }; X=docs; f; echo > $X/b`, false, 0, []string{"exists/b"}},
		{"export leaks", `f() { export X=exists; }; X=docs; f; echo > $X/b`, false, 0, []string{"exists/b"}},
		{"local used in the body", `f() { local X=exists; cd $X; }; f; echo > b`, false, 0, []string{"exists/b"}},
		{"local, then set again", `f() { local X; X=exists; echo > $X/c; }; X=docs; f; echo > $X/b`, false, 0, []string{"exists/c", "docs/b"}},
		{"local that may not run is unknown", `f() { if c; then local X=exists; fi; X=a; }; X=docs; f; echo > $X/b`, false, 1, nil},
		{"a variable read at the call, not the definition", `X=docs; f() { echo > $X/f; }; X=exists; f`, false, 0, []string{"exists/f"}},
		{"a variable unknown at the call", `X=docs; f() { echo > $X/f; }; X=$D; f`, false, 1, nil},
		{"a variable set in the body", `f() { X=b; echo > $X/f; }; f`, false, 0, []string{"b/f"}},
		{"a relative write in the folder of the call", `f() { echo > a; }; cd exists; f`, false, 0, []string{"exists/a"}},
		{"~+ in the folder of the call", `f() { echo x > ~+/a; }; cd exists; f`, false, 0, []string{"exists/a"}},
		{"the same call in two folders", `f() { echo > a; }; f; cd exists; f`, false, 0, []string{"a", "exists/a"}},
		{"a variable unknown in the body", `f() { X=$D; }; X=a; f; echo > $X/f`, false, 1, nil},
		{"an unknown argument to cd", `f() { cd $1; }; f x; echo > a`, true, 0, nil},
		{"a call with a redirection", `f() { :; }; f > out`, false, 0, []string{"out"}},
		{"a call that calls", `g() { cd exists; }; f() { g; }; f; echo > a`, false, 0, []string{"exists/a"}},
		{"a call and &&", `f() { cd exists; }; f && echo > a`, false, 0, []string{"exists/a"}},
		{"a function defined in the body", `f() { g() { cd exists; }; }; f; g; echo > a`, false, 0, []string{"exists/a"}},
		{"a function defined in the body, not called", `f() { g() { cd exists; }; }; g; echo > a`, false, 0, []string{"a"}},
		{"in a branch", `f() { cd exists; }; if x; then f; fi; echo > a`, false, 0, []string{"exists/a", "a"}},
		{"in a loop", `f() { cd exists; cd ..; }; for i in 1 2; do f; done; echo > a`, false, 0, []string{"a"}},
		{"a subshell body", `f() ( cd exists; echo > b ); f; echo > a`, false, 0, []string{"exists/b", "a"}},
		{"a subshell body keeps no assignment", `f() ( X=b ); X=a; f; echo > $X/f`, false, 0, []string{"a/f"}},

		// A function that is defined and not called writes nothing here; stele
		// keeps what its body had where it was defined, as it did, since it may
		// be called by a trap or by a shell it is exported to.
		{"defined, not called", `f() { echo > a; }; echo > b`, false, 0, []string{"a", "b"}},
		{"defined, not called, its cd stays in it", `f() { cd exists; }; echo > b`, false, 0, []string{"b"}},
		{"defined, not called, its assignment stays in it", `X=docs; f() { X=exists; }; echo > $X/b`, false, 0, []string{"docs/b"}},
		{"defined, not called, its pushd stays in it", `f() { pushd exists; }; popd; echo > b`, true, 0, nil},
		{"defined, not called, a relative write", `f() { cd exists; echo > a; }`, false, 0, []string{"exists/a"}},

		// Calls that do not leak.
		{"in a subshell", `f() { cd exists; }; (f); echo > a`, false, 0, []string{"a"}},
		{"in a subshell, its writes", `f() { cd exists; echo > b; }; (f); echo > a`, false, 0, []string{"exists/b", "a"}},
		{"in a substitution", `f() { cd exists; }; x=$(f); echo > a`, false, 0, []string{"a"}},
		{"in a backtick substitution", "f() { cd exists; }; x=`f`; echo > a", false, 0, []string{"a"}},
		{"in a pipeline", `f() { cd exists; }; f | cat; echo > a`, false, 0, []string{"a"}},
		{"in a pipeline, after", `f() { cd exists; }; cat | f; echo > a`, false, 0, []string{"a"}},
		{"in the background", `f() { cd exists; }; f & echo > a`, false, 0, []string{"a"}},
		{"in a background list", `f() { cd exists; }; true && f & echo > a`, false, 0, []string{"a"}},
		{"assignment in a pipeline", `f() { X=exists; }; X=docs; f | cat; echo > $X/a`, false, 0, []string{"docs/a"}},
		{"assignment in a subshell", `f() { X=exists; }; X=docs; (f); echo > $X/a`, false, 0, []string{"docs/a"}},
		{"assignment in the background", `f() { X=exists; }; X=docs; f & echo > $X/a`, false, 0, []string{"docs/a"}},
		{"a function defined in a pipeline is not defined after it", `f() { cd exists; } | cat; f; echo > a`, false, 0, []string{"a"}},

		// Where the function is not called here.
		{"eval calls it", `f() { cd exists; }; eval f; echo > a`, false, 0, []string{"exists/a"}},
		{"a shell of its own has not got it", `f() { cd exists; }; bash -c 'f; echo > a'`, false, 0, []string{"a"}},
		{"a shell of its own, exported", `f() { echo > a; }; export -f f; bash -c f`, false, 0, []string{"a"}},
		{"a trap", `f() { echo > a; }; trap f EXIT`, false, 0, []string{"a"}},
		{"a heredoc in the body", "f() { cat <<EOF > a\nhello\nEOF\n}; cd exists; f", false, 0, []string{"exists/a"}},
		{"a body of lines", "f() {\n cd exists\n echo > b\n}\nf\necho > c", false, 0, []string{"exists/b", "exists/c"}},

		// Review of the first version.
		{"cp that hands on its arguments", `cp() { command cp -i "$@"; }; cp a exists/x.go`, false, 0, []string{"exists/x.go"}},
		{"sed -i that hands on its arguments", `sed() { command sed "$@"; }; sed -i s/a/b/ exists/x.go`, false, 0, []string{"exists/x.go"}},
		{"tee that hands on its arguments", `tee() { command tee "$@"; }; echo | tee exists/x.go`, false, 0, []string{"exists/x.go"}},
		{"mv that hands on its arguments", `mv() { command mv "$@"; }; mv a exists/x.go`, false, 0, []string{"a", "exists/x.go"}},
		{"touch that hands on $1", `touch() { command touch $1; }; touch exists/x.go`, false, 0, []string{"exists/x.go"}},
		{"a call in a subshell keeps the variables", `f() { X=docs; }; X=exists; (f); echo > $X/a`, false, 0, []string{"exists/a"}},
		{"a call in a substitution keeps the variables", `f() { X=docs; }; X=exists; y=$(f); echo > $X/a`, false, 0, []string{"exists/a"}},
		{"a subshell's assignment", `X=exists; (X=docs); echo > $X/a`, false, 0, []string{"exists/a"}},
		{"defined in a subshell", `(f() { cd exists; }); f; echo > a`, false, 0, []string{"a"}},
		{"defined in a substitution", `x=$(f() { cd exists; }); f; echo > a`, false, 0, []string{"a"}},
		{"defined in a branch", `if c; then f() { cd exists; }; fi; f; echo > a`, true, 0, nil},
		{"defined in a loop", `for i in 1; do f() { cd exists; }; done; f; echo > a`, true, 0, nil},
		{"redefined in a branch", `f() { cd exists; }; if c; then f() { cd docs; }; fi; f; echo > a`, true, 0, nil},
		{"defined after &&", `c && f() { cd exists; }; f; echo > a`, true, 0, nil},
		{"unset", `f() { cd exists; }; unset f; f; echo > a`, true, 0, nil},
		{"unset of a variable of that name", `f() { cd exists; }; f=1; unset f; f; echo > a`, false, 0, []string{"exists/a"}},
		{"eval return", `f() { eval return; cd exists; }; f; echo > a`, true, 0, nil},
		{"a definition redirection to a descriptor", `f() { :; } >&2`, false, 0, nil},
		{"a definition redirection, 2>&1", `f() { :; } > /dev/null 2>&1`, false, 0, nil},
		{"a trap is the state at the end", `X=a; f() { echo > $X/f; }; X=exists; trap f EXIT`, false, 0, []string{"exists/f"}},
		{"a trap, the folder at the end", `f() { echo > g; }; cd exists; trap f EXIT`, false, 0, []string{"exists/g"}},
		{"a function defined in a body leaves no target", `f() { g() { echo > b; }; }; f; cd exists; g`, false, 0, []string{"exists/b"}},
		{"a call after source asks", `f() { cd exists; }; source x; f; echo > a`, true, 0, nil},
		{"a function named with a dot", `a.b() { cd exists; }; a.b; echo > a`, false, 0, []string{"exists/a"}},

		// Round two of the review.
		{"a return in a branch that changed the folder", `f() { if x; then cd exists; return; fi; }; f; echo > a`, true, 0, nil},
		{"a return in a case arm", `f() { case $1 in a) cd exists; return;; esac; }; f a; echo > a`, true, 0, nil},
		{"a return after a pushd", `f() { pushd exists; [ -f x ] || return; popd; }; f; echo > a`, true, 0, nil},
		{"a helper that runs its arguments", `run() { "$@"; }; run make; echo > a`, false, 0, []string{"a"}},
		{"a helper that runs its arguments, cp", `run() { "$@"; }; run cp a exists/x.go`, false, 0, []string{"exists/x.go"}},
		{"a helper that runs $1", `run() { $1 "${@:2}"; }; run touch exists/x.go`, true, 0, nil},
		{"retry", `retry() { "$@" && return 0; }; retry tee exists/x`, false, 0, []string{"exists/x"}},
		{"a logger", `log() { echo "$@" >&2; }; log hi`, false, 0, nil},
		{"a dynamic command word", `h() { "$Y"; }; g() { cd exists; }; g; echo > a`, false, 0, []string{"exists/a"}},
		{"source in a body not called", `h() { source x; }; g() { cd exists; }; g; echo > a`, false, 0, []string{"exists/a"}},
		{"source in a subshell", `(source x); f() { cd exists; }; f; echo > a`, false, 0, []string{"exists/a"}},
		{"a trap in a subshell", `f() { echo > t; }; (trap f EXIT); cd exists`, true, 0, nil},
		{"a trap in a pipeline", `f() { echo > t; }; trap f EXIT | cat; cd exists`, true, 0, nil},
		{"a trap for ERR", `f() { echo > t; }; trap f ERR; cd exists; false; cd ..`, true, 0, nil},
		{"trap --", `f() { echo > t; }; trap -- f EXIT; cd exists`, false, 0, []string{"exists/t"}},
		{"a trap cancelled", `f() { echo > t; }; trap f EXIT; trap - EXIT; cd exists`, false, 0, []string{"t"}},
		{"an uncalled function that calls its own", `f() { g() { echo > exists/x.go; }; g; }; export -f f; bash -c f`, false, 0, []string{"exists/x.go"}},
		{"unset -v does not remove a function", `f() { cd exists; }; unset -v f; f; echo > a`, false, 0, []string{"exists/a"}},
		{"defined and called in a subshell", `X=exists; (f() { :; }; f); echo > $X/a`, false, 0, []string{"exists/a"}},

		// Round three of the review.
		{"a trap in an isolated call", `f() { echo > t; }; g() { trap f EXIT; }; g | cat; cd exists`, true, 0, nil},
		{"a trap in a call in the background", `f() { echo > t; }; g() { trap f EXIT; }; g & cd exists`, true, 0, nil},
		{"a trap in a background list", `f() { echo > t; }; trap f EXIT && true & cd exists`, true, 0, nil},
		{"a trap in a group in a pipeline", `f() { echo > t; }; { trap f EXIT; } | cat; cd exists`, true, 0, nil},
		{"a guarded return, a local", `f() { local x=1; [ -f a ] || return 0; echo $x; }; f; echo > out`, false, 0, []string{"out"}},
		{"a guarded return in a loop", `f() { for i in 1 2; do [ -f a ] && return 0; done; }; f; echo > out`, false, 0, []string{"out"}},
		{"retry", `retry() { for i in 1 2 3; do "$@" && return 0; sleep 1; done; return 1; }; retry make; echo > a`, false, 0, []string{"a"}},
		{"trap -p is not an action", `f() { echo > t; }; trap f EXIT; trap -p EXIT; cd exists`, false, 0, []string{"exists/t"}},
		{"set -- in a body", `f() { set -- touch t; "$@"; }; f echo hi`, false, 0, []string{"t"}},
		{"shift in a body", `f() { shift; "$@"; }; f x cp a internal/x.go`, false, 0, []string{"internal/x.go"}},
		{"shift in a branch", `f() { if c; then shift; fi; "$@"; }; f cp a internal/x.go`, true, 0, nil}, // the arguments are not known: the command word asks (D120)
		{"arguments handed on", `run() { "$@"; }; wrap() { run "$@"; }; wrap cp a internal/x.go`, false, 0, []string{"internal/x.go"}},
		{"an argument from a variable", `X=internal; run() { "$@"; }; run touch $X/x.go`, false, 0, []string{"internal/x.go"}},

		// Round four of the review.
		{"set -euo pipefail keeps the arguments", `f() { set -euo pipefail; "$@"; }; f touch internal/x.go`, false, 0, []string{"internal/x.go"}},
		{"set -o errexit keeps the arguments", `f() { set -o errexit; "$@"; }; f touch internal/x.go`, false, 0, []string{"internal/x.go"}},
		{"set +o nounset keeps the arguments", `f() { set +o nounset; "$@"; }; f touch internal/x.go`, false, 0, []string{"internal/x.go"}},
		{"shift in a loop", `f() { while [ $# -gt 0 ]; do touch "$1"; shift; done; }; f internal/x.go docs/y`, true, 0, nil},
		// Recursion is read once, then asks.
		{"recursion", `f() { cd exists; f; }; f; echo > a`, true, 0, nil},
		{"mutual recursion", `f() { g; }; g() { f; }; f; echo > a`, true, 0, nil},
		{"recursion that does not write", `f() { f; }; f`, true, 0, nil},

		// The definition current at the call.
		{"redefined", `f() { cd exists; }; f() { cd docs; }; f; echo > a`, false, 0, []string{"docs/a"}},
		{"redefined after a call", `f() { cd exists; }; f; f() { cd ..; }; f; echo > a`, false, 0, []string{"a"}},
		{"redefined in the body", `f() { f() { cd docs; }; cd exists; }; f; cd ..; f; echo > a`, false, 0, []string{"docs/a"}},
		{"unset -f", `f() { cd exists; }; unset -f f; f; echo > a`, false, 0, []string{"a"}},

		// command and builtin skip functions.
		{"command f", `f() { cd exists; }; command f; echo > a`, false, 0, []string{"a"}},
		{"builtin f", `f() { cd exists; }; builtin f; echo > a`, false, 0, []string{"a"}},
		{"command -v f", `f() { cd exists; }; command -v f; echo > a`, false, 0, []string{"a"}},
		{"env f", `f() { cd exists; }; env f; echo > a`, false, 0, []string{"a"}},
		{"a path is not the function", `f() { cd exists; }; ./f; echo > a`, false, 0, []string{"a"}},
		{"a quoted name is the function", `f() { cd exists; }; 'f'; echo > a`, false, 0, []string{"exists/a"}},
		{"a function named cd", `cd() { builtin cd "$@"; }; cd exists; echo > a`, true, 0, nil},

		// return and exit.
		{"return after a cd", `f() { cd exists; return; }; f; echo > a`, true, 0, nil},
		{"return that may not run", `f() { if x; then return; fi; cd exists; }; f; echo > a`, true, 0, nil},
		{"return before a write", `f() { return; echo > b; }; f; echo > a`, false, 0, []string{"b", "a"}},
		{"return, and nothing changed", `f() { return 1; }; cd exists; f; echo > a`, false, 0, []string{"exists/a"}},
		{"exit in the body", `f() { cd nonexist || exit; echo > b; }; f; echo > a`, false, 0, []string{"nonexist/b", "nonexist/a"}},
		{"cd or return", `f() { cd nonexist || return; echo > b; }; f`, false, 0, []string{"nonexist/b"}},
		{"break in the body is the body's", `f() { break; }; for i in 1 2; do cd exists; f; cd ..; done; echo > x`, false, 0, []string{"x"}},

		// A redirection of the definition is run by each call.
		{"definition redirection, relative", `f() { :; } > log`, true, 0, nil},
		{"definition redirection, variable", `X=a; f() { :; } > $X/log`, true, 0, nil},
		{"definition redirection, absolute", `f() { :; } > {ROOT}/log`, false, 0, []string{"log"}},
		{"definition input redirection", `f() { :; } < in`, false, 0, nil},
	} {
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
			if r.Unknown != tt.unknown {
				t.Errorf("Unknown = %d, want %d (targets %v)", r.Unknown, tt.unknown, got)
			}
			want := slices.Clone(tt.want)
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) && !(len(got) == 0 && len(want) == 0) {
				t.Errorf("targets %v, want %v", got, want)
			}
		})
	}
}

// What a call reads again is bounded: a function does not run inside itself,
// the calls inside one another are few, and the bytes read again are capped in
// all, past which a call asks (Result.Over) and what it may have changed is not
// known. A long command of many calls of a function with a big body cost the
// cap, not their product.
func TestBashFunctionCallBounded(t *testing.T) {
	dir := cdRoot(t)
	var body strings.Builder
	for body.Len() < 8<<10 {
		body.WriteString("cd exists; cd ..; X=1; ")
	}
	head := "f() { " + body.String() + "}\n"
	command := head + strings.Repeat("f\n", (maxCommand-len(head)-16)/2)
	if len(command) > maxCommand {
		t.Fatalf("test command is %d bytes", len(command))
	}
	start := time.Now()
	r := readCommand(command, dir, false)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
	if r.replayed > maxReplay {
		t.Errorf("read %d bytes again, the cap is %d", r.replayed, maxReplay)
	}
	if !r.over {
		t.Errorf("over = false: the calls past the cap are not read, so it asks")
	}
}

// Nested calls cost their bodies once each, and a chain of functions is as deep
// as the cap allows.
func TestBashFunctionCallNestedBounded(t *testing.T) {
	dir := cdRoot(t)
	var b strings.Builder
	const n = 40
	b.WriteString("f0() { cd exists; cd ..; }\n")
	for i := 1; i < n; i++ {
		fmt.Fprintf(&b, "f%d() { f%d; f%d; }\n", i, i-1, i-1)
	}
	fmt.Fprintf(&b, "f%d\necho > a", n-1)
	start := time.Now()
	r := Read(b.String(), dir)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
	if !r.Over {
		t.Errorf("Over = false: 2^39 calls are not read")
	}
}
