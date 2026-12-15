package shell

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// trapCase is one command and what stele reads of it from a folder with
// exists, docs and internal in it.
type trapCase struct {
	name, command string
	over          bool
	want          []string // the targets, relative to the folder, in any order; not checked when over
}

func runTrapCases(t *testing.T, cases []trapCase) {
	t.Helper()
	realFolders(t)
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			dir := cdRoot(t)
			command := strings.ReplaceAll(tt.command, "{ROOT}", filepath.ToSlash(dir))
			r := Read(command, dir)
			got := rels(t, r, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v)", r.Over, tt.over, got)
			}
			if tt.over {
				return
			}
			want := slices.Clone(tt.want)
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) && !(len(got) == 0 && len(want) == 0) {
				t.Errorf("targets %v, want %v", got, want)
			}
			if r.Unknown != 0 {
				t.Errorf("Unknown = %d", r.Unknown)
			}
		})
	}
}

// A trap string runs when the shell exits, in the state there (D121, #272).
// Expected values checked with Git Bash 5.2.
func TestBashTrapString(t *testing.T) {
	runTrapCases(t, []trapCase{
		{"the issue", `trap 'echo > t' EXIT; echo > a`, false, []string{"a", "t"}},
		{"the folder at the end", `trap 'echo > t' EXIT; cd exists`, false, []string{"exists/t"}},
		{"the variable at the end", `X=a; trap 'echo > $X/f' EXIT; X=exists`, false, []string{"exists/f"}},
		{"double quotes expand where it is set", `X=docs; trap "echo > $X/f" EXIT; X=exists`, false, []string{"docs/f"}},
		{"the last trap wins", `trap 'echo > t1' EXIT; trap 'echo > t2' EXIT`, false, []string{"t2"}},
		{"trap - EXIT", `trap 'echo > t' EXIT; trap - EXIT; echo > a`, false, []string{"a"}},
		{"trap '' EXIT", `trap 'echo > t' EXIT; trap '' EXIT; echo > a`, false, []string{"a"}},
		{"trap EXIT resets it", `trap 'echo > t' EXIT; trap EXIT; echo > a`, false, []string{"a"}},
		{"signal 0 is EXIT", `trap 'echo > t' 0; cd exists`, false, []string{"exists/t"}},
		{"SIGEXIT is not a signal", `trap 'echo > t' SIGEXIT; cd exists`, false, nil},
		{"sigexit is not a signal", `trap 'echo > t' sigexit; cd exists`, false, nil},
		{"-- after the action is not a signal", `trap 'echo > t' -- EXIT; cd exists`, false, []string{"exists/t"}},
		{"EXIT in lower case", `trap 'echo > t' exit; cd exists`, false, []string{"exists/t"}},
		{"trap --", `trap -- 'echo > t' EXIT; cd exists`, false, []string{"exists/t"}},
		{"trap -p lists", `trap 'echo > t' EXIT; trap -p EXIT; cd exists`, false, []string{"exists/t"}},
		{"a trap that writes nothing", `trap 'echo hi' EXIT; echo > a`, false, []string{"a"}},
		{"a function named in it, defined later", `trap cleanup EXIT; cleanup() { echo > t; }; cd exists`, false, []string{"exists/t"}},
		{"a function named, defined before", `cleanup() { echo > t; }; trap 'cleanup' EXIT; cd exists`, false, []string{"exists/t"}},
		{"several commands", `trap 'cd docs; echo > t; rm x' EXIT`, false, []string{"docs/t", "docs/x"}},
		{"set in an eval", `eval "trap 'echo > t' EXIT"; cd exists`, false, []string{"exists/t"}},
		{"in a branch", `if c; then trap 'echo > t' EXIT; fi; cd exists`, false, []string{"exists/t"}},
		{"in a branch, after another", `trap 'echo > a' EXIT; if c; then trap 'echo > b' EXIT; fi`, true, nil},
		{"reset in a branch is kept", `trap 'echo > a' EXIT; if c; then trap - EXIT; fi`, false, []string{"a"}},
		{"set in a loop", `for i in 1 2; do trap 'echo > t' EXIT; done; cd exists`, false, []string{"exists/t"}},
		{"not set in a function never called", `f() { trap 'echo > t' EXIT; }; echo > a`, false, []string{"a"}},
		{"set in a function stays", `f() { trap 'echo > t' EXIT; }; f; cd exists`, false, []string{"exists/t"}},
		{"set in a function called in a pipeline", `f() { trap 'echo > t' EXIT; }; f | cat; cd exists`, false, []string{"t"}},
		{"in a pipeline", `echo | trap 'echo > t' EXIT; cd exists`, false, []string{"t"}},
		{"in the background", `cd exists; trap 'echo > t' EXIT & cd ..`, false, []string{"exists/t"}},
		{"a bash -c has its own", `bash -c "trap 'echo > t' EXIT; cd exists"; echo > a`, false, []string{"exists/t", "a"}},
		{"a bash -c's trap is not this shell's", `trap 'echo > p' EXIT; bash -c "trap - EXIT"; cd exists`, false, []string{"exists/p"}},
		{"a bash -c's trap does not leak", `bash -c "trap 'echo > t' EXIT"; cd exists; echo > a`, false, []string{"t", "exists/a"}},
		{"the trap that sets a trap does not run it", `trap 'trap "echo > t2" EXIT; echo > t1' EXIT`, false, []string{"t1"}},
		{"the trap that cds", `trap 'cd exists; echo > t' EXIT; echo > a`, false, []string{"a", "exists/t"}},
		{"the trap reads its own words", `trap 'echo > "a b"' EXIT`, false, []string{"a b"}},
	})
}

// A subshell has its own traps, and the EXIT one runs where it ends, in its
// state (D121).
func TestBashTrapSubshell(t *testing.T) {
	runTrapCases(t, []trapCase{
		{"in the subshell's folder", `(trap 'echo > t' EXIT; cd exists); echo > a`, false, []string{"exists/t", "a"}},
		{"not the shell's", `(trap 'echo > t' EXIT); cd exists`, false, []string{"t"}},
		{"the shell's own is not run in it", `trap 'echo > p' EXIT; (echo hi); cd exists`, false, []string{"exists/p"}},
		{"reset in it", `trap 'echo > p' EXIT; (trap - EXIT); cd exists`, false, []string{"exists/p"}},
		{"a variable of the subshell", `(X=exists; trap 'echo > $X/t' EXIT; X=docs); echo > a`, false, []string{"docs/t", "a"}},
		{"a substitution", `X=$(trap 'echo > t' EXIT; cd exists); echo > a`, false, []string{"exists/t", "a"}},
		{"a function trap in a subshell still asks", `f() { echo > t; }; (trap f EXIT); cd exists`, true, nil},
		{"a body in a subshell", `f() ( trap 'echo > t' EXIT; cd exists ); f; echo > a`, false, []string{"exists/t", "a"}},
		{"a group in a pipeline", `{ trap 'echo > t' EXIT; cd exists; } | cat; echo > a`, false, []string{"exists/t", "a"}},
		{"nested subshells", `( ( trap 'echo > t' EXIT; cd exists ); cd docs ); echo > a`, false, []string{"exists/t", "a"}},
		{"unparsable in a subshell", `(trap 'echo "x' EXIT)`, true, nil},
	})
}

// A string that is not known is a command stele did not see: Over.
func TestBashTrapUnreadable(t *testing.T) {
	runTrapCases(t, []trapCase{
		{"a dynamic action", `trap "$CMD" EXIT; echo > a`, true, nil},
		{"a substitution", `trap "$(f)" EXIT`, true, nil},
		{"a dynamic action for INT", `trap "$CMD" INT`, true, nil},
		{"unparsable", `trap 'echo "x' EXIT`, true, nil},
		{"a dynamic action in a pipeline", `echo | trap "$CMD" EXIT`, true, nil},
		{"dynamic signals", `trap 'echo > t' $S; echo > a`, false, []string{"t", "a"}},
	})
}

// A signal may come at any time: the string is read where it is set, and asks
// when the state it uses changed since, as it may write elsewhere (D121).
func TestBashTrapSignal(t *testing.T) {
	runTrapCases(t, []trapCase{
		{"set, nothing changes", `trap 'echo > t' INT; echo > a`, false, []string{"t", "a"}},
		{"the folder changes", `trap 'echo > t' INT; cd exists; echo > a`, true, nil},
		{"the folder before is the one", `cd exists; trap 'echo > t' INT; echo > a`, false, []string{"exists/t", "exists/a"}},
		{"a variable changes", `X=a; trap 'echo > $X/t' ERR; X=exists`, true, nil},
		{"a variable that the string does not use", `X=a; trap 'echo > t' TERM; X=exists`, false, []string{"t"}},
		{"an absolute path does not depend on the folder", `trap 'rm -f {ROOT}/x' INT TERM; cd exists; echo > a`, false, []string{"x", "exists/a"}},
		{"a trap that writes nothing", `trap 'echo hi' INT TERM; cd exists; X=1; echo > a`, false, []string{"exists/a"}},
		{"DEBUG", `trap 'echo > t' DEBUG; cd exists`, true, nil},
		{"RETURN", `trap 'echo > t' RETURN; echo > a`, false, []string{"t", "a"}},
		{"reset after it wrote", `trap 'echo > t' INT; trap - INT`, true, nil},
		{"replaced after it wrote", `trap 'echo > t' INT; trap 'echo > u' INT`, true, nil},
		{"reset of another signal", `trap 'echo > t' INT; trap - TERM`, false, []string{"t"}},
		{"one of two signals reset", `trap 'echo > t' INT TERM; trap - INT`, false, []string{"t"}},
		{"reset after it wrote nothing", `trap 'echo hi' INT; trap - INT; cd exists`, false, nil},
		{"a function defined after the trap", `trap 'cleanup' INT; cleanup() { echo > t; }`, true, nil},
		{"in a pipeline, read where set", `cd exists; echo | trap 'echo > t' INT; cd ..`, false, []string{"exists/t"}},
		{"a function's trap names INT still asks", `f() { echo > t; }; trap f INT`, true, nil},
		{"in a subshell, read where it ends", `(trap 'echo > t' INT; echo hi); cd exists`, false, []string{"t"}},
		{"in a subshell that changes folder", `(trap 'echo > t' INT; cd exists)`, true, nil},
		{"an unknown signal name is read", `trap 'echo > t' BOGUS`, false, []string{"t"}},
	})
}

// What a trap costs is charged to the budget of nested scripts, so a long command
// of traps is not read forever (D121).
func TestBashTrapBounded(t *testing.T) {
	dir := cdRoot(t)
	one := `trap 'echo > t' INT; cd exists; cd ..; `
	command := strings.Repeat(one, 4000)
	start := time.Now()
	r := Read(command, dir)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
	if !r.Over {
		t.Errorf("Over = false, want true: the traps were not all read")
	}
	exit := strings.Repeat(`trap 'echo > t' EXIT; `, 5000)
	start = time.Now()
	r = Read(exit, dir)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
	if len(r.Targets) != 1 {
		t.Errorf("targets %v", r.Targets)
	}
	// A trap string that is long is charged by its length.
	long := `trap '` + strings.Repeat("echo hi; ", 20000) + `echo > t' EXIT; cd exists`
	if len(long) > maxCommand {
		t.Fatal("test command too long")
	}
	r = Read(long, dir)
	_ = r
}

// The traps and aliases an agent writes every day do not ask (D121).
func TestBashTrapAliasCommon(t *testing.T) {
	runTrapCases(t, []trapCase{
		{"kill 0", `trap "kill 0" INT TERM; go test ./...`, false, nil},
		{"echo done", `trap 'echo done' EXIT; npm test`, false, nil},
		{"exit 1", `trap 'exit 1' INT; cd docs; ls`, false, nil},
		{"rm of an absolute file", `trap 'rm -f {ROOT}/lock' EXIT; make build`, false, []string{"lock"}},
		{"ll and gs", "alias ll='ls -l'; alias gs='git status'\nll; gs", false, nil},
		{"k and g", "alias k=kubectl g=git\nk get pods\ng commit -m x", false, nil},
		{"gco", "alias gco='git checkout'\ngco main", false, nil},
		{"alias for a path of tools", "alias ..='cd ..'\nls", false, nil},
		{"an alias that is never used", "alias rm='rm -i'\necho hi", false, nil},
	})
}

// An exit runs the EXIT trap where it is, in the state there, and what follows
// it does not run (D121). Expected values checked with Git Bash 5.2.
func TestBashTrapExit(t *testing.T) {
	runTrapCases(t, []trapCase{
		{"the folder at the exit", `trap 'echo > t' EXIT; cd exists; exit; cd ..`, false, []string{"exists/t"}},
		{"exit 0", `trap 'echo > t' EXIT; cd exists; exit 0; cd ..`, false, []string{"exists/t"}},
		{"a variable at the exit", `trap 'echo > $X/t' EXIT; X=exists; exit; X=docs`, false, []string{"exists/t"}},
		{"a variable at the exit, set before", `X=docs; trap 'echo > $X/t' EXIT; X=exists; exit 0; X=docs`, false, []string{"exists/t"}},
		{"in a function", `f() { cd exists; exit; }; trap 'echo > t' EXIT; f; cd ..`, false, []string{"exists/t"}},
		{"after &&", `trap 'echo > t' EXIT; cd exists && exit; cd docs`, true, []string{"exists/t"}},
		{"in a branch", `trap 'echo > t' EXIT; cd exists; if true; then exit; fi; cd ..`, true, nil},
		{"in a guard", `trap 'echo > t' EXIT; cd exists; test -f nofile || exit 1; cd ..`, true, nil},
		{"in a subshell, its own trap", `(trap 'echo > t' EXIT; cd exists; exit; cd ..)`, false, []string{"exists/t"}},
		{"in a subshell, the shell's is not run", `trap 'echo > t' EXIT; (cd exists; exit); cd docs`, false, []string{"docs/t"}},
		{"in a nested subshell", `(trap 'echo > t' EXIT; cd exists; (cd ../docs; exit); cd ..)`, false, []string{"t"}},
		{"in a substitution", `trap 'echo > t' EXIT; X=$(cd exists; exit 0); echo > a`, false, []string{"a", "t"}},
		{"in a bash -c", `trap 'echo > t' EXIT; bash -c 'cd exists; exit'; cd docs`, false, []string{"docs/t"}},
		{"in a trap string for a signal", `trap 'echo > t' EXIT; trap 'exit 1' INT; cd exists`, false, []string{"exists/t"}},
		{"exec of a command ends the shell", `trap 'echo > t' EXIT; cd exists; exec true; cd ..`, false, nil},
		{"exec with a redirection does not", `trap 'echo > t' EXIT; cd exists; exec >log; cd ..`, false, []string{"exists/log", "t"}},
		{"a cd that failed, at the end", `trap 'echo > t' EXIT; cd nothere`, false, []string{"t"}},
		{"a cd that failed, in a subshell", `(trap 'echo > t' EXIT; cd nothere)`, false, []string{"t"}},
		{"a cd that failed, then exit", `trap 'rm -rf build' EXIT; cd nothere || exit 1`, false, []string{"build"}},
		{"a cd that succeeded, then exit", `trap 'rm -rf build' EXIT; cd exists || exit 1; make`, false, []string{"exists/build"}},
		{"set -e", `set -e; trap 'echo > t' EXIT; cd exists; false; cd ..`, true, nil},
		{"set -e, an absolute path", `set -e; trap 'rm -rf {ROOT}/z' EXIT; cd exists; make`, false, []string{"z"}},
		{"set -e then set +e", `set -e; set +e; trap 'echo > t' EXIT; cd exists; false; cd ..`, false, []string{"t"}},
		{"set -e, set +e, set -e", `set -e; set +e; set -e; trap 'echo > t' EXIT; cd exists; false; cd ..`, true, nil},
		{"set +o errexit", `set -o errexit; set +o errexit; trap 'echo > t' EXIT; cd exists; cd ..`, false, []string{"t"}},
		{"set +e in a subshell", `set -e; (set +e); trap 'echo > t' EXIT; cd exists; false; cd ..`, true, nil},
		{"set -o errexit", `set -o errexit; trap 'echo > t' EXIT; cd exists`, true, nil},
		{"bash -e", `bash -e -c "trap 'echo > t' EXIT; cd exists"`, true, []string{"exists/t", "t"}},
		{"a trap for another signal and one for EXIT", `trap 'echo > t' EXIT; trap 'exit 1' INT TERM; cd exists; make`, false, []string{"exists/t"}},
	})
}

// A trap for a signal may run between any two commands: it asks when what it
// writes depends on the folder or a variable that changed after it was set,
// whatever the state in between (D121).
func TestBashTrapSignalStates(t *testing.T) {
	runTrapCases(t, []trapCase{
		{"the folder changes and back", `trap 'echo > t' ERR; cd exists; false; cd ..`, true, nil},
		{"a variable changes and back", `X=a; trap 'echo > $X/t' ERR; X=exists; false; X=a`, true, nil},
		{"an absolute path does not depend on it", `trap 'rm -f {ROOT}/x' ERR; cd exists; false; cd ..`, false, []string{"x"}},
		{"an absolute path and a variable", `trap 'rm -f {ROOT}/$X' ERR; X=a; cd exists`, true, nil},
		{"DEBUG", `trap 'echo > t' DEBUG; cd exists; cd ..`, true, nil},
		{"RETURN", `trap 'echo > t' RETURN; f() { cd exists; }; f; cd ..`, true, nil},
		{"a trap that sets a trap does not set it", `trap "trap 'echo > t' EXIT" INT; echo > a`, false, []string{"a"}},
		{"a trap that exits does not run the EXIT trap twice", `trap 'echo > u' EXIT; trap 'exit 1' INT; cd exists`, false, []string{"exists/u"}},
	})
}

// A trap in double quotes that holds only plain variables is read as the string
// it is, as the single-quoted form is (D121).
func TestBashTrapDoubleQuoted(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		name, command string
		over          bool
		unknown       int
	}{
		{"a pid", `./server & PID=$!; trap "kill $PID" EXIT; curl localhost`, false, 0},
		{"$$", `trap "rm -f /tmp/x.$$" EXIT; make`, false, 1},
		{"a variable of an unknown value", `TMP=$(mktemp -d); trap "rm -rf $TMP" EXIT; go build -o "$TMP/bin" .`, true, 0},
		{"a number set from $!", `./server & PID=$!; trap "kill $PID" EXIT; curl localhost`, false, 0},
		{"a number set from $$", `P=$$; trap "kill $P" EXIT`, false, 0},
		{"a number then reset", `PID=$!; PID=$(f); trap "kill $PID" EXIT`, true, 0},
		{"a number then read", `PID=$!; read PID; trap "kill $PID" EXIT`, true, 0},
		{"a number in a subshell only", `(PID=$!); trap "kill $PID" EXIT`, true, 0},
		{"a number in a function that sets it again", `PID=$!; f() { PID=$(g); }; f; trap "kill $PID" EXIT`, true, 0},
		{"one from a file", `X=$(cat exists/file); trap "echo $X" EXIT`, true, 0},
		{"one from read", `read X; trap "echo $X" EXIT`, true, 0},
		{"one from a file, for a signal", `X=$(cat exists/file); trap "echo $X" INT`, true, 0},
		{"one twice", `X=$(cat f); trap "echo $X; $X" EXIT`, true, 0},
		{"one in quotes", `X=$(cat f); trap "rm -f '$X'" EXIT`, true, 0},
		{"one that is set after", `X=$(echo docs); trap "echo > $X/t" EXIT; X=exists`, true, 0},
		{"in braces", `D=$(f); trap "rm -rf ${D}/x" EXIT`, true, 0},
		{"the whole action is a variable", `trap "$CMD" EXIT`, true, 0},
		{"it begins with one", `trap "${CMD} x" EXIT`, true, 0},
		{"a substitution", `trap "rm $(f)" EXIT`, true, 0},
		{"a backtick", "trap \"rm `f`\" EXIT", true, 0},
		{"a positional parameter", `f() { trap "rm $1" EXIT; }; f x`, false, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := Read(tt.command, cdRoot(t))
			if r.Over != tt.over || !tt.over && r.Unknown != tt.unknown {
				t.Errorf("Over = %v, Unknown = %d; want %v, %d", r.Over, r.Unknown, tt.over, tt.unknown)
			}
		})
	}
	// The known variables are put in where it is set.
	runTrapCases(t, []trapCase{
		{"a known one is read there", `X=docs; trap "echo > $X/t; rm \$X" EXIT; X=exists`, false, []string{"docs/t", "exists"}}, // an escaped one is read at the end
		{"a known one and an unknown one", `X=docs; trap "echo > $X/t $U" EXIT; X=exists`, true, nil},
		{"a known one is put in where it is set", `X=docs; trap "echo > $X/t" EXIT; X=exists`, false, []string{"docs/t"}},
		{"a known one with a command in it", `X='x; echo > pwn'; trap "echo $X" EXIT`, false, []string{"pwn"}},
	})
}

func TestBashTrapHomeFixed(t *testing.T) {
	realFolders(t)
	dir := cdRoot(t)
	// The home folder is the same wherever the command is, unless it sets HOME.
	for _, tt := range []struct {
		command string
		over    bool
	}{
		{`trap 'echo > ~/t' ERR; cd exists`, false},
		{`trap 'echo > ~/t' ERR; HOME=/x; false`, true},
		{`trap 'echo > ~/t' ERR; cd exists; HOME=docs`, true},
	} {
		if r := Read(tt.command, dir); r.Over != tt.over {
			t.Errorf("%s: Over = %v, want %v", tt.command, r.Over, tt.over)
		}
	}
}

// A variable is a number only where the assignment from $! surely ran.
func TestBashTrapNumberMaybe(t *testing.T) {
	pre := "printf 'x; echo > pwn' > exists/file; PID=$(cat exists/file); "
	runTrapCases(t, []trapCase{
		{"in an if", pre + `if false; then PID=$!; fi; trap "echo $PID" EXIT`, true, nil},
		{"after &&", pre + `false && PID=$!; trap "echo $PID" EXIT`, true, nil},
		{"after ||", pre + `true || PID=$!; trap "echo $PID" EXIT`, true, nil},
		{"in a while", pre + `while false; do PID=$!; done; trap "echo $PID" EXIT`, true, nil},
		{"in a case", pre + `case y in x) PID=$!;; esac; trap "echo $PID" EXIT`, true, nil},
		{"in a loop, set again after", `sleep 0 & PID=$!; for i in 1 2; do trap "echo $PID" EXIT; PID=$(cat exists/file); done`, true, nil},
		{"the pid file preamble", `PID=$(cat .pid 2>/dev/null); if [ -z "$PID" ]; then sleep 0 & PID=$!; fi; trap "kill $PID" EXIT`, true, nil},
		{"set before, changed in a branch", `sleep 0 & PID=$!; if c; then PID=$(cat f); fi; trap "kill $PID" EXIT`, true, nil},
		{"set before, kept by a branch", `sleep 0 & PID=$!; if c; then echo hi; fi; trap "kill $PID" EXIT`, false, nil},
		{"set before a loop, read in it", `sleep 0 & PID=$!; for i in 1 2; do trap "kill $PID" EXIT; done`, true, nil},
	})
}

// A return before the assignment from $! may skip it.
func TestBashTrapNumberReturn(t *testing.T) {
	pre := "printf 'x; echo > pwn' > .pid; PID=$(cat .pid); "
	runTrapCases(t, []trapCase{
		{"and return", pre + `f() { [ -n "$PID" ] && return; sleep 0 & PID=$!; }; f; trap "echo $PID" EXIT`, true, nil},
		{"if return", pre + `f() { if [ -n "$PID" ]; then return; fi; sleep 0 & PID=$!; }; f; trap "echo $PID" EXIT`, true, nil},
		{"case return", pre + `f() { case $PID in ?*) return;; esac; sleep 0 & PID=$!; }; f; trap "echo $PID" EXIT`, true, nil},
		{"return first", pre + `f() { return; sleep 0 & PID=$!; }; f; trap "echo $PID" EXIT`, true, nil},
		{"eval return", pre + `f() { eval 'return'; sleep 0 & PID=$!; }; f; trap "echo $PID" EXIT`, true, nil},
		{"a caller returned before the call", pre + `f() { [ -n "$PID" ] && return; g; }; g() { sleep 0 & PID=$!; }; f; trap "echo $PID" EXIT`, true, nil},
		{"two callers up", pre + `f() { [ -n "$PID" ] && return; g; }; g() { h; }; h() { sleep 0 & PID=$!; }; f; trap "echo $PID" EXIT`, true, nil},
		{"a callee returned, not a caller", `g() { return; }; f() { g; sleep 0 & PID=$!; }; f; trap "kill $PID" EXIT`, false, nil},
		{"a call before a return", `g() { sleep 0 & PID=$!; }; f() { g; return; }; f; trap "kill $PID" EXIT`, false, nil},
		{"an eval of a function after a return", pre + `f() { [ -n "$PID" ] && return; eval g; }; g() { sleep 0 & PID=$!; }; f; trap "echo $PID" EXIT`, true, nil},
		{"an eval of the assignment after a return", pre + `f() { [ -n "$PID" ] && return; eval "sleep 0 & PID=\$!"; }; f; trap "echo $PID" EXIT`, true, nil},
		{"an eval with no return", `f() { eval "./server & PID=\$!"; }; f; trap "kill $PID" EXIT`, false, nil},
		{"a bash -c does not set it here", pre + `f() { [ -n "$PID" ] && return; bash -c 'sleep 0 & PID=$!'; }; f; trap "echo $PID" EXIT`, true, nil},
		{"no return", `start() { ./server & PID=$!; }; start; trap "kill $PID" EXIT`, false, nil},
		{"a return after it", `start() { ./server & PID=$!; return; }; start; trap "kill $PID" EXIT`, false, nil},
	})
}
