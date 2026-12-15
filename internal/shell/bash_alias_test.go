package shell

import (
	"strings"
	"testing"
	"time"
)

// expandOn is the line that turns alias expansion on, as an agent's shell may.
const expandOn = "shopt -s expand_aliases\n"

// An alias is expanded on the lines after the one that defines it, when the
// shell expands aliases (D121, #272). Expected values checked with Git Bash 5.2.
func TestBashAliasKnown(t *testing.T) {
	runTrapCases(t, []trapCase{
		{"the issue", expandOn + "alias f='cd exists'\nf; echo > a", false, []string{"exists/a"}},
		{"on the same line it is not expanded", expandOn + "alias f='cd exists'; f; echo > a", false, []string{"a"}},
		{"in a compound that defines it", expandOn + "{ alias f='cd exists'\nf; echo > a; }", false, []string{"a"}},
		{"in a compound that comes after", expandOn + "alias f='cd exists'\n{ f; echo > a; }", false, []string{"exists/a"}},
		{"in a branch that comes after", expandOn + "alias f='cd exists'\nif true; then f; fi\necho > a", false, []string{"exists/a", "a"}},
		{"after a pipe", expandOn + "alias f='cd exists'\ntrue | f\necho > a", false, []string{"a"}},
		{"after &&", expandOn + "alias f='cd exists'\ntrue && f; echo > a", false, []string{"a", "exists/a"}},
		{"on the line after a continued one", expandOn + "alias f='cd exists' &&\n  true\nf; echo > a", false, []string{"exists/a"}},
		{"a chain", expandOn + "alias a='cd exists'\nalias b='a'\nb; echo > x", false, []string{"exists/x"}},
		{"its own name in its value", expandOn + "alias cd='cd exists'\ncd; echo > a", false, []string{"exists/a"}},
		{"a value with a ;", expandOn + "alias mk='cd exists;'\nmk echo > a", false, []string{"exists/a"}},
		{"a value with &&", expandOn + "alias up='cd exists &&'\nup echo > a", false, []string{"exists/a"}},
		{"a value with a redirection", expandOn + "alias w='echo hi >'\nw out.txt", false, []string{"out.txt"}},
		{"after an assignment", expandOn + "alias f='cd exists'\nX=1 f; echo > a", false, []string{"exists/a"}},
		{"the value is the command", expandOn + "alias rmx='rm -f'\nrmx old.txt", false, []string{"old.txt"}},
		{"an empty value", expandOn + "alias nothing=\nnothing touch t", false, []string{"t"}},
		{"redefined", expandOn + "alias f='cd exists'\nalias f='cd docs'\nf; echo > a", false, []string{"docs/a"}},
		{"unalias", expandOn + "alias f='cd exists'\nunalias f\nf; echo > a", false, []string{"a"}},
		{"unalias -a", expandOn + "alias f='cd exists'\nunalias -a\nf; echo > a", false, []string{"a"}},
		{"unalias on the same line", expandOn + "alias f='cd exists'\nunalias f; f; echo > a", false, []string{"exists/a"}},
		{"quoted, not expanded", expandOn + "alias f='cd exists'\n\\f; echo > a", false, []string{"a"}},
		{"in quotes, not expanded", expandOn + "alias f='cd exists'\n'f'; echo > a", false, []string{"a"}},
		{"not in command position", expandOn + "alias f='cd exists'\necho f > a", false, []string{"a"}},
		{"turned off", expandOn + "alias f='cd exists'\nshopt -u expand_aliases\nf; echo > a", false, []string{"a"}},
		{"turned on after the definition", "alias f='cd exists'\nshopt -s expand_aliases\nf; echo > a", false, []string{"exists/a"}},
		{"turned on on the line of the use", "alias f='cd exists'\nshopt -s expand_aliases; f; echo > a", true, nil}, // not on yet: as the alias or as f
		{"a name written with a quote", expandOn + "alias 'f'='cd exists'\nf; echo > a", false, []string{"exists/a"}},
		{"several on one command", expandOn + "alias f='cd exists' g='cd docs'\ng; echo > a", false, []string{"docs/a"}},
		{"alias with a name alone does not define", expandOn + "alias f\nf; echo > a", false, []string{"a"}},
		{"alias -p", expandOn + "alias -p\necho > a", false, []string{"a"}},
		{"alias --", expandOn + "alias -- f='cd exists'\nf; echo > a", false, []string{"exists/a"}},
		{"a value read when it is used", expandOn + "alias f='echo > $X/t'\nX=exists\nf", false, []string{"exists/t"}},
		{"a value built where it is defined", expandOn + "X=docs\nalias f=\"echo > $X/t\"\nX=exists\nf", false, []string{"docs/t"}},
		{"in a nested shell of its own", "bash -c \"shopt -s expand_aliases\nalias f='cd exists'\nf; echo > a\"", false, []string{"exists/a"}},
		{"not inherited by a nested shell", expandOn + "alias f='cd exists'\nbash -c 'f; echo > a'", false, []string{"a"}},
		{"not leaked by a nested shell", "bash -c \"alias f='cd exists'\"\nf; echo > a", false, []string{"a"}},
		{"in an eval", expandOn + "eval \"alias f='cd exists'\nf; echo > a\"", true, nil},
		{"defined in a pipeline", expandOn + "alias f='cd exists' | cat\nf; echo > a", false, []string{"a"}},
		{"defined in the background", expandOn + "alias f='cd exists' &\nf; echo > a", false, []string{"a"}},
		{"defined in a piped group", expandOn + "{ alias f='cd exists'; } | cat\nf; echo > a", false, []string{"a"}},
	})
}

// With expand_aliases not known, an alias is read as both; it asks when they
// differ, and not for an alias that is the same either way.
func TestBashAliasUnknown(t *testing.T) {
	runTrapCases(t, []trapCase{
		{"cd asks", "alias f='cd exists'\nf; echo > a", true, nil},
		{"a write asks", "alias w='echo hi >'\nw out.txt", true, nil},
		{"ls -l does not", "alias ll='ls -l'\nll; echo > a", false, []string{"a"}},
		{"ll with an argument", "alias ll='ls -la'\nll docs\necho > a", false, []string{"a"}},
		{"ls with a color", "alias ls='ls --color=auto'\nls\necho > a", false, []string{"a"}},
		{"grep", "alias grep='grep --color=auto'\ngrep x a.txt", false, nil},
		{"git status", "alias gs='git status'\ngs", false, nil},
		{"git log", "alias gl='git log --oneline'\ngl -5", false, nil},
		{"a pipe of readers", "alias la='ls -la | less'\nla", false, nil},
		{"never used", "alias f='cd exists'\necho > a", false, []string{"a"}},
		{"used on the same line", "alias f='cd exists'; f; echo > a", false, []string{"a"}},
		{"rm -i is a different command", "alias rm='rm -i'\nrm x", true, nil},
		{"a name that is a command stele reads", "alias cp='cp -v'\ncp a b", true, nil},
		{"an alias of a function", "g() { echo > t; }\nalias f=g\nf", true, nil},
		{"an alias that writes where its value is", "alias f='tee'\nf out", true, nil},
		{"git init is read", "alias gi='git init'\ngi sub", true, nil},
		{"a trailing blank", "alias s='sudo '\ns ls", true, nil},
		{"a trailing blank before an alias", expandOn + "alias s='echo '\nalias t=x\ns t > out", true, nil},
		{"an assignment", "alias f='X=1'\nf; echo > a", true, nil},
		{"two readers", "alias a=ls b=cat\na | b", false, nil},
		{"a chain of readers", "alias a=ls\nalias b='a -l'\nb", false, nil},
		{"a loop of aliases", "alias a=b\nalias b=a\na", false, nil},
		{"inside a branch of the line", "alias ll='ls -l'\nif true; then ll; fi\necho > a", false, []string{"a"}},
	})
}

// A value stele cannot read asks only where its name is used; one defined where
// it may not run, or where its line is not known, asks when it is not harmless.
func TestBashAliasUnreadable(t *testing.T) {
	runTrapCases(t, []trapCase{
		{"unreadable, used", expandOn + "alias f=\"cd $D\"\nf; echo > a", true, nil},
		{"unreadable, not used", expandOn + "alias f=\"cd $D\"\necho > a", false, []string{"a"}},
		{"a dynamic name", expandOn + "alias $n=ls\necho > a", true, nil},
		{"a dynamic name, aliases off", expandOn + "shopt -u expand_aliases\nalias $n=ls\necho > a", false, []string{"a"}},
		{"defined in a branch", expandOn + "if c; then alias f='cd exists'; fi\nf; echo > a", true, nil},
		{"defined in a branch, harmless", expandOn + "if c; then alias ll='ls -l'; fi\nll; echo > a", false, []string{"a"}},
		{"redefined in a branch", expandOn + "alias f='cd exists'\nif c; then alias f='cd docs'; fi\nf; echo > a", true, nil},
		{"defined in a subshell", expandOn + "(alias f='cd exists')\nf; echo > a", true, nil},
		{"defined in a function, called", expandOn + "g() { alias f='cd exists'; }\ng\nf; echo > a", true, nil},
		{"defined in a function, not called", expandOn + "g() { alias f='cd exists'; }\nf; echo > a", false, []string{"a"}},
		{"used in a function", expandOn + "alias f='cd exists'\ng() { f; }\ng; echo > a", true, nil},
		{"used in a function, harmless", expandOn + "alias ll='ls -l'\ng() { ll; }\ng; echo > a", false, []string{"a"}},
		{"unalias in a branch", expandOn + "alias f='cd exists'\nif c; then unalias f; fi\nf; echo > a", true, nil},
		{"unalias of a dynamic name", expandOn + "alias f='cd exists'\nunalias $n\nf; echo > a", true, nil},
		{"shopt in a branch", "alias f='cd exists'\nshopt -s expand_aliases\nif c; then shopt -u expand_aliases; fi\nf; echo > a", true, nil},
		{"shopt of a dynamic option", "alias f='cd exists'\nshopt -s $o\nf; echo > a", true, nil},
		{"in an eval, used", expandOn + "alias f='cd exists'\neval 'f; echo > a'", true, nil},
		{"in a substitution in backticks", expandOn + "alias f='cd exists'\nx=`f`\necho > a", true, nil},
	})
}

// The cost is bounded: the values written in are charged to the budget of nested
// scripts, and the text copied and the expansions are capped (D121).
func TestBashAliasBounded(t *testing.T) {
	dir := cdRoot(t)
	command := expandOn + "alias f='cd exists; cd ..'\n" + strings.Repeat("f; echo hi\n", 20000)
	start := time.Now()
	r := Read(command, dir)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
	if !r.Over {
		t.Errorf("Over = false: the aliases past the cap were not read")
	}
	// A long command with a few: the copies of its text are capped, not quadratic.
	long := expandOn + "alias f='cd exists; cd ..'\n" + strings.Repeat("echo hi\n", 28000) + strings.Repeat("f\n", 200)
	if len(long) > maxCommand {
		t.Fatal("test command too long")
	}
	start = time.Now()
	r = Read(long, dir)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
	_ = r
	// An alias that is its own value, many times, does not grow.
	r = Read(expandOn+"alias a='a a a a'\n"+strings.Repeat("a\n", 1000), dir)
	_ = r
}

// A use of an alias is the same either way only if this use is: the value and
// the words after it write nothing and move nothing. With expand_aliases on the
// alias is always written in (D121).
func TestBashAliasUse(t *testing.T) {
	runTrapCases(t, []trapCase{
		{"git init, unknown", "alias g=git\ng init sub", true, nil},
		{"git init, on", expandOn + "alias g=git\ng init sub", false, []string{"sub/.git"}},
		{"git status, unknown", "alias g=git\ng status", false, nil},
		{"eval, unknown", "alias e=eval\ne 'echo > a'", true, nil},
		{"eval, on", expandOn + "alias e=eval\ne 'echo > a'", false, []string{"a"}},
		{"bash -c, unknown", "alias b=bash\nb -c 'echo > a'", true, nil},
		{"bash -c, on", expandOn + "alias b=bash\nb -c 'echo > a'", false, []string{"a"}},
		{"xargs, unknown", "alias x=xargs\necho f | x touch", true, nil},
		{"xargs, on", expandOn + "alias x=xargs\necho f | x touch", true, nil},
		{"sed -i, unknown", "alias s=sed\ns -i 's/a/b/' exists/file", true, nil},
		{"sed -i, on", expandOn + "alias s=sed\ns -i 's/a/b/' exists/file", false, []string{"exists/file"}},
		{"perl -i, unknown", "alias p=perl\np -i -pe 's/a/b/' exists/file", true, nil},
		{"command, unknown", "alias cm=command\ncm touch a", true, nil},
		{"env, unknown", "alias en=env\nen touch a", true, nil},
		{"nohup, unknown", "alias n=nohup\nn touch a", true, nil},
		{"time, unknown", "alias ti=time\nti touch a", true, nil},
		{"a value ending in ;", "alias l='ls;'\nl touch a", true, nil},
		{"a value ending in ; on", expandOn + "alias l='ls;'\nl touch a", false, []string{"a"}},
		{"a value ending in &&", "alias l='ls &&'\nl touch a", true, nil},
		{"a value ending in |", "alias l='ls |'\nl tee a", true, nil},
		{"a value ending in ||", "alias l='true ||'\nl touch a", true, nil},
		{"a value ending in a newline", "alias l='ls\n'\nl touch a", true, nil},
		{"a value that opens a subshell", "alias f='(cd exists;'\nf echo > o1 ); echo > o3", true, nil},
		{"a value that opens a subshell, on", expandOn + "alias f='(cd exists;'\nf echo > o1 ); echo > o3", false, []string{"exists/o1", "o3"}},
		{"the everyday ones", "alias ll='ls -l'\nll\nll docs\nalias k=kubectl dc='docker compose' py=python3 gs='git status'\nk apply -f x.yaml\ndc up -d\npy -m pytest\ngs", false, nil},
		{"ll with a redirection is the use's own", "alias ll='ls -l'\nll > out", false, []string{"out"}},
		{"grep with a redirection", "alias grep='grep --color=auto'\ngrep -rn TODO . > todo.txt", false, []string{"todo.txt"}},
		{"ls with a redirection", "alias ls='ls --color=auto'\nls > files.txt", false, []string{"files.txt"}},
		{"a one-letter alias with a redirection", "alias l='ls -l'\nl > out", false, []string{"out"}},
		{"a heredoc with a redirection", "alias c=cat\nc <<E > out\nx\nE", false, []string{"out"}},
		{"an append", "alias ll='ls -l'\nll >> out 2>&1", false, []string{"out"}},
		{"a value that redirects asks", "alias w='echo >'\nw out", true, nil},
		{"a value that redirects, with a redirection of its own", "alias w='ls >log'\nw > out", true, nil},
		{"ls with a path is fine", "alias ls='ls --color=auto'\nls docs", false, nil},
		{"git with a path", "alias gco='git checkout'\ngco main -- docs", false, nil},
	})
}

// Many uses of an alias that is the same either way do not use up the budget:
// the probe is charged by its length and kept (D121).
func TestBashAliasHarmlessBounded(t *testing.T) {
	dir := cdRoot(t)
	r := Read("alias ll='ls -l'\n"+strings.Repeat("ll\n", 20000)+"echo > a", dir)
	if r.Over || len(r.Targets) != 1 {
		t.Errorf("Over = %v, targets %v", r.Over, r.Targets)
	}
	r = Read("alias ll='ls -l'\n"+strings.Repeat("ll docs\n", 5000)+"echo > a", dir)
	if r.Over {
		t.Errorf("Over with 5000 uses of ll docs")
	}
	// What a probe reads does not leak: IFS named in a value does not make later words split.
	r = Read("alias q='ls $IFS'\nq\nX=a; echo > $X", dir)
	if r.Over || len(r.Targets) != 1 {
		t.Errorf("Over = %v, targets %v", r.Over, r.Targets)
	}
}
