package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Location stacks (D108): -StackName on Push-Location, Pop-Location and
// Set-Location, and a pop on an empty stack. Every case runs as Codex runs a
// command, in a new process with empty stacks, and as Claude Code's PowerShell
// tool does, in a session where an earlier call may have pushed (D104).

// stkWant is what a command should read: the targets it places, relative to
// the folder it starts in, and whether the hook stkAsks.
type stkWant struct {
	paths []string
	over  bool
}

// stkAsks is a command whose write is not placed, and the hook stkAsks.
var stkAsks = stkWant{nil, true}

func stkAt(paths ...string) stkWant { return stkWant{paths: paths} }

type stkCase struct {
	name, cmd string
	codex     stkWant // a new process: every stack starts empty
	session   stkWant // a session: an earlier call may have pushed to any stack
}

// same is a case that reads the same in both.
func stkSame(name, cmd string, w stkWant) stkCase { return stkCase{name, cmd, w, w} }

func runStkCases(t *testing.T, cwd string, cases []stkCase) {
	t.Helper()
	check := func(t *testing.T, r Result, w stkWant) {
		t.Helper()
		var got []string
		for _, tg := range r.Targets {
			rel, err := filepath.Rel(cwd, tg.Path)
			if err != nil {
				rel = tg.Path
			}
			got = append(got, filepath.ToSlash(rel))
		}
		if strings.Join(got, ",") != strings.Join(w.paths, ",") || r.Over != w.over {
			t.Errorf("targets %v over %v (unknown %d), want %v over %v", got, r.Over, r.Unknown, w.paths, w.over)
		}
	}
	for _, c := range cases {
		t.Run(c.name+"/codex", func(t *testing.T) { check(t, ReadPowerShell(c.cmd, cwd), c.codex) })
		t.Run(c.name+"/session", func(t *testing.T) { check(t, ReadPowerShellIn(c.cmd, cwd, false), c.session) })
	}
}

func stkDirs(t *testing.T) string {
	cwd := t.TempDir()
	for _, d := range []string{"sub", "sub2", filepath.Join("sub", "in")} {
		if err := os.MkdirAll(filepath.Join(cwd, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return cwd
}

// A named stack is not the default one: Pop-Location with no name pops the
// default stack, which is empty, and the location stays (issue 249).
func TestPowerShellNamedStacks(t *testing.T) {
	cwd := stkDirs(t)
	runStkCases(t, cwd, []stkCase{
		// Checked in Windows PowerShell 5.1: the pop of the default stack, which
		// has nothing, fails quietly and leaves the location in sub.
		{"a named push, an unnamed pop", `Push-Location sub -StackName s; Pop-Location; Set-Content a x`, stkAt("sub/a"), stkAsks},
		{"a named push, an unnamed popd", `pushd sub -StackName s; popd; Set-Content a x`, stkAt("sub/a"), stkAsks},
		stkSame("a named push and pop", `Push-Location sub -StackName s; Pop-Location -StackName s; Set-Content a x`, stkAt("a")),
		stkSame("pushd and popd", `pushd sub -StackName s; popd -StackName s; Set-Content a x`, stkAt("a")),
		stkSame("Push-Location -Path", `Push-Location -Path sub -StackName s; Pop-Location -StackName s; Set-Content a x`, stkAt("a")),
		stkSame("Push-Location -LiteralPath", `Push-Location -LiteralPath sub -StackName s; Pop-Location -StackName s; Set-Content a x`, stkAt("a")),
		stkSame("the name first", `Push-Location -StackName s sub; Pop-Location -StackName s; Set-Content a x`, stkAt("a")),
		stkSame("a push with no path", `Push-Location -StackName s; Pop-Location -StackName s; Set-Content a x`, stkAt("a")),
		stkSame("a name in any case", `Push-Location sub -StackName S; Pop-Location -StackName s; Set-Content a x`, stkAt("a")),
		stkSame("a quoted name", `Push-Location sub -StackName 's'; Pop-Location -StackName "s"; Set-Content a x`, stkAt("a")),
		stkSame("a name in a variable the command sets", `$n = 's'; Push-Location sub -StackName $n; Pop-Location -StackName $n; Set-Content a x`, stkAt("a")),
		// The stack is empty once popped: a second pop of it fails, and stays.
		{"a named stack popped twice", `Push-Location sub -StackName s; Pop-Location -StackName s; Pop-Location -StackName s; Set-Content a x`, stkAt("a"), stkAsks},
		{"a named pop, never pushed", `Pop-Location -StackName s; Set-Content a x`, stkAt("a"), stkAsks},
		{"a named pop of another stack", `Push-Location sub -StackName s; Pop-Location -StackName t; Set-Content a x`, stkAt("sub/a"), stkAsks},
		stkSame("two names", `Push-Location sub -StackName s; Push-Location ..\sub2 -StackName t; Pop-Location -StackName s; Set-Content a x`, stkAt("a")),
		stkSame("two names, the other", `Push-Location sub -StackName s; Push-Location ..\sub2 -StackName t; Pop-Location -StackName s; Pop-Location -StackName t; Set-Content a x`, stkAt("sub/a")),
		stkSame("a name popped in the other order", `Push-Location sub -StackName s; Push-Location ..\sub2 -StackName t; Pop-Location -StackName t; Pop-Location -StackName s; Set-Content a x`, stkAt("a")),
		{"a name and the default one", `Push-Location sub; Push-Location in -StackName s; Pop-Location -StackName s; Pop-Location; Set-Content a x`, stkAt("a"), stkAsks},
		stkSame("a name, nested", `Push-Location sub -StackName s; Push-Location in -StackName s; Pop-Location -StackName s; Set-Content a x`, stkAt("sub/a")),
		stkSame("a name, nested twice", `Push-Location sub -StackName s; Push-Location in -StackName s; Pop-Location -StackName s; Pop-Location -StackName s; Set-Content a x`, stkAt("a")),
	})
}

// PowerShell takes any unique prefix of a parameter, and -Name:value.
func TestPowerShellStackNameForms(t *testing.T) {
	cwd := stkDirs(t)
	for _, c := range []struct{ name, push, pop string }{
		{"-Stack", "-Stack s", "-Stack s"},
		{"-St", "-St s", "-St s"},
		{"-S", "-S s", "-S s"},
		{"-StackName:", "-StackName:s", "-StackName:s"},
		{"-stackname", "-stackname s", "-STACKNAME s"},
		{"a mix", "-S:s", "-StackName s"},
	} {
		runStkCases(t, cwd, []stkCase{
			stkSame(c.name+", Push and Pop", `Push-Location sub `+c.push+`; Pop-Location `+c.pop+`; Set-Content a x`, stkAt("a")),
			stkSame(c.name+", pushd and popd", `pushd sub `+c.push+`; popd `+c.pop+`; Set-Content a x`, stkAt("a")),
			{c.name + ", a pop of the default stack", `Push-Location sub ` + c.push + `; Pop-Location; Set-Content a x`, stkAt("sub/a"), stkAsks},
		})
	}
}

// Set-Location -StackName makes a stack the current one, where an unnamed push
// and pop go, and moves nowhere. One that is not there is an error and the
// current stack stays; so is a path given with it.
func TestPowerShellSetLocationStackName(t *testing.T) {
	cwd := stkDirs(t)
	runStkCases(t, cwd, []stkCase{
		stkSame("it makes the stack current", `Push-Location sub -StackName s; Set-Location -StackName s; Pop-Location; Set-Content a x`, stkAt("a")),
		stkSame("cd and sl", `Push-Location sub -StackName s; cd -StackName s; sl -StackName s; Pop-Location; Set-Content a x`, stkAt("a")),
		stkSame("an unnamed push goes to it", `Push-Location sub -StackName s; Set-Location -StackName s; Push-Location in; Pop-Location; Pop-Location; Set-Content a x`, stkAt("a")),
		stkSame("an unnamed push goes to it, one pop", `Push-Location sub -StackName s; Set-Location -StackName s; Push-Location in; Pop-Location; Set-Content a x`, stkAt("sub/a")),
		stkSame("-StackName:", `Push-Location sub -StackName s; Set-Location -StackName:s; Pop-Location; Set-Content a x`, stkAt("a")),
		stkSame("-PassThru", `Push-Location sub -StackName s; Set-Location -StackName s -PassThru; Pop-Location; Set-Content a x`, stkAt("a")),
		// It moves nowhere, and the stack that is there is the one popped.
		stkSame("it does not move", `Push-Location sub -StackName s; Set-Location -StackName s; Set-Content a x`, stkAt("sub/a")),
		// A stack that is not there: an error, and nothing changes.
		{"a stack that is not there", `Push-Location sub; Set-Location -StackName s; Pop-Location; Set-Content a x`, stkAt("a"), stkAsks},
		{"a stack that is not there, no push", `Set-Location -StackName s; Push-Location sub; Pop-Location; Set-Content a x`, stkAt("a"), stkAsks},
		{"a stack that was popped", `Push-Location sub -StackName s; Pop-Location -StackName s; Set-Location -StackName s; Push-Location sub; Pop-Location; Set-Content a x`, stkAt("a"), stkAsks},
		// A path with it fails, and does not move (5.1: no such parameter set).
		stkSame("a path", `Set-Location sub -StackName s; Set-Content a x`, stkAt("a")),
		stkSame("-Path", `Set-Location -Path sub -StackName s; Set-Content a x`, stkAt("a")),
		// The current stack stays when it is emptied: a pop of it fails.
		{"the current stack, emptied", `Push-Location sub -StackName s; Set-Location -StackName s; Pop-Location; Pop-Location; Set-Content a x`, stkAt("a"), stkAsks},
		// "default" with nothing in it is not made current, and is no error.
		{"default, empty, does not switch", `Push-Location sub -StackName s; Set-Location -StackName s; Set-Location -StackName default; Pop-Location; Set-Content a x`, stkAt("a"), stkAsks},
		{"default, with a location, does", `Push-Location sub; Push-Location ..\sub2 -StackName s; Set-Location -StackName s; Set-Location -StackName default; Pop-Location; Set-Content a x`, stkAt("a"), stkAsks},
		{"s, with a location, switches back", `Push-Location sub; Push-Location ..\sub2 -StackName s; Set-Location -StackName s; Pop-Location; Set-Content a x`, stkAt("sub/a"), stkAsks},
	})
}

// A -StackName that stele cannot read, past the cap, or code it cannot read:
// which stack is used is not known, and the location after a pop is not either.
func TestPowerShellStackNameUnknown(t *testing.T) {
	cwd := stkDirs(t)
	var nine []string
	for i := range 9 {
		nine = append(nine, fmt.Sprintf("Push-Location . -StackName n%d", i))
	}
	var eight []string
	for i := range 8 {
		eight = append(eight, fmt.Sprintf("Push-Location . -StackName n%d", i))
	}
	runStkCases(t, cwd, []stkCase{
		stkSame("a push with a name from a variable", `Push-Location sub -StackName $v; Pop-Location -StackName s; Set-Content a x`, stkAsks),
		stkSame("a push with a name from a variable, unnamed pop", `Push-Location sub -StackName $v; Pop-Location; Set-Content a x`, stkAsks),
		stkSame("a pop with a name from a variable", `Push-Location sub -StackName s; Pop-Location -StackName $v; Set-Content a x`, stkAsks),
		stkSame("a pop with a name from a variable, the same one", `Push-Location sub -StackName $v; Pop-Location -StackName $v; Set-Content a x`, stkAsks),
		stkSame("a name from $env:", `Push-Location sub -StackName $env:X; Pop-Location -StackName $env:X; Set-Content a x`, stkAsks),
		stkSame("a name made of a variable", `Push-Location sub -StackName "s$v"; Pop-Location -StackName s; Set-Content a x`, stkAsks),
		stkSame("a name from a subexpression", `Push-Location sub -StackName (Get-Item .).Name; Pop-Location; Set-Content a x`, stkAsks),
		stkSame("a list of names", `Push-Location sub -StackName s,t; Pop-Location -StackName s; Set-Content a x`, stkAsks),
		stkSame("an empty name", `Push-Location sub -StackName ''; Pop-Location; Set-Content a x`, stkAsks),
		stkSame("Set-Location with a name from a variable", `Push-Location sub -StackName s; Set-Location -StackName $v; Pop-Location; Set-Content a x`, stkAsks),
		// Nothing popped after it: the location is where the push put it.
		stkSame("a push with a name from a variable, no pop", `Push-Location sub -StackName $v; Set-Content a x`, stkAt("sub/a")),
		stkSame("a name from a variable, not written", `Push-Location sub -StackName $v; Pop-Location -StackName $v`, stkAt()),
		// An absolute folder after it is one stele knows again.
		stkSame("a folder written out, after", `Push-Location sub -StackName $v; Pop-Location; cd `+filepath.Join(cwd, "sub2")+`; Set-Content a x`, stkAt("sub2/a")),
		// The cap: eight named stacks are followed, a ninth is not.
		stkSame("eight names", strings.Join(eight, "; ")+`; Pop-Location -StackName n0; Set-Content a x`, stkAt("a")),
		stkSame("nine names", strings.Join(nine, "; ")+`; Pop-Location -StackName n0; Set-Content a x`, stkAsks),
		stkSame("nine names, no pop", strings.Join(nine, "; ")+`; Set-Content a x`, stkAt("a")),
		// Code stele cannot read may have pushed or popped.
		stkSame("a script", `Push-Location sub; ./s.ps1; cd `+filepath.Join(cwd, "sub2")+`; Pop-Location; Set-Content a x`, stkAsks),
	})
}

// A pop with nothing to pop (issue 251). In a new process nothing was pushed,
// the pop fails, and the location stays, so a relative write is placed: there
// is nothing to ask about. In a session an earlier call may have pushed, so
// where the pop returns is not known, and a relative write stkAsks.
func TestPowerShellPopEmptyStack(t *testing.T) {
	cwd := stkDirs(t)
	runStkCases(t, cwd, []stkCase{
		{"popd", `popd; Set-Content a.go x`, stkAt("a.go"), stkAsks},
		{"Pop-Location", `Pop-Location; Set-Content a.go x`, stkAt("a.go"), stkAsks},
		{"Pop-Location -PassThru", `Pop-Location -PassThru; Set-Content a.go x`, stkAt("a.go"), stkAsks},
		{"a redirection", `popd; 'x' > a.go`, stkAt("a.go"), stkAsks},
		{"after a cd", `cd sub; popd; Set-Content a.go x`, stkAt("sub/a.go"), stkAsks},
		{"popped twice", `pushd sub; popd; popd; Set-Content a.go x`, stkAt("a.go"), stkAsks},
		{"-StackName default", `Pop-Location -StackName default; Set-Content a.go x`, stkAt("a.go"), stkAsks},
		// The next statement runs: the error is not terminating.
		{"a statement after", `popd; popd; Set-Content a.go x; Set-Content b.go y`, stkAt("a.go", "b.go"), stkAsks},
		// A write that is no relative path is placed in both.
		stkSame("an absolute path", `popd; Set-Content `+filepath.Join(cwd, "a.go")+` x`, stkAt("a.go")),
		stkSame("nothing written", `popd`, stkAt()),
		stkSame("a read", `popd; Get-Content a.go`, stkAt()),
		// What the command pushed is its own, known stack: the pop returns.
		stkSame("pushd and popd", `pushd sub; popd; Set-Content a x`, stkAt("a")),
		stkSame("Push-Location and Pop-Location", `Push-Location sub; Pop-Location; Set-Content a x`, stkAt("a")),
		stkSame("nested", `pushd sub; pushd in; popd; popd; Set-Content a x`, stkAt("a")),
		stkSame("nested, one pop", `pushd sub; pushd in; popd; Set-Content a x`, stkAt("sub/a")),
		stkSame("a cd between", `pushd sub; cd in; popd; Set-Content a x`, stkAt("a")),
		stkSame("a push with no path", `Push-Location; Pop-Location; Set-Content a x`, stkAt("a")),
		stkSame("pushd, then a pop and a write, twice", `pushd sub; popd; Set-Content a x; pushd sub2; popd; Set-Content b x`, stkAt("a", "b")),
		// A pop after one that emptied the stack, in a session, is not known again.
		{"a stack the command emptied", `pushd sub; popd; popd; Set-Content a x`, stkAt("a"), stkAsks},
		// Get-Location -Stack reads nothing, and moves nothing.
		stkSame("Get-Location -Stack", `Get-Location -Stack; Set-Content a x`, stkAt("a")),
		stkSame("Get-Location -Stack -StackName", `Get-Location -Stack -StackName s; Set-Content a x`, stkAt("a")),
		stkSame("Get-Location -Stack, after a push", `pushd sub; Get-Location -Stack; Set-Content a x`, stkAt("sub/a")),
		stkSame("Get-Location", `Get-Location; Set-Content a x`, stkAt("a")),
	})
}

// The stack of locations a job has is its own (D107), and so is a named one:
// the job's process is new, so a pop in it of a stack it never pushed to fails
// and stays, in a new process and in a session alike.
func TestPowerShellStacksInAJob(t *testing.T) {
	cwd := stkDirs(t)
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	o := filepath.ToSlash(other)
	check := func(t *testing.T, cmd string, wantPaths []string, wantOver, session bool) {
		t.Helper()
		var r Result
		if session {
			r = ReadPowerShellIn(cmd, cwd, false)
		} else {
			r = ReadPowerShell(cmd, cwd)
		}
		var got []string
		for _, tg := range r.Targets {
			got = append(got, filepath.ToSlash(tg.Path))
		}
		if strings.Join(got, ",") != strings.Join(wantPaths, ",") || r.Over != wantOver {
			t.Errorf("%s\ntargets %v over %v, want %v over %v", cmd, got, r.Over, wantPaths, wantOver)
		}
	}
	// The job's stack is not the caller's: what it pushed stays in it, so the
	// caller's pop of that name fails, and stays; in a session it may have pushed.
	push := `Start-Job { Push-Location sub -StackName s }; Push-Location sub; Pop-Location -StackName s; Set-Content a x`
	t.Run("the job's push/codex", func(t *testing.T) {
		check(t, push, []string{filepath.ToSlash(filepath.Join(cwd, "sub", "a"))}, false, false)
	})
	t.Run("the job's push/session", func(t *testing.T) { check(t, push, nil, true, true) })
	for _, c := range []struct {
		name, cmd string
		paths     []string
		over      bool
	}{
		{"a pop on its own empty stack", `Start-Job { Set-Location ` + o + `; Pop-Location; Set-Content a.go x }`, []string{o + "/a.go"}, false},
		{"a named pop on its own empty stack", `Start-Job { Set-Location ` + o + `; Pop-Location -StackName s; Set-Content a.go x }`, []string{o + "/a.go"}, false},
		{"its own push and pop", `Start-Job { Set-Location ` + o + `; Push-Location sub -StackName s; Pop-Location -StackName s; Set-Content a.go x }`, []string{o + "/a.go"}, false},
		{"its own push, an unnamed pop", `Start-Job { Set-Location ` + o + `; Push-Location sub -StackName s; Pop-Location; Set-Content a.go x }`, []string{o + "/sub/a.go"}, false},
		{"a thread job", `Start-ThreadJob { Set-Location ` + o + `; Pop-Location -StackName s; Set-Content a.go x }`, []string{o + "/a.go"}, false},
		// The caller's stack is not the job's.
		{"the caller's stack", `Push-Location sub -StackName s; Start-Job { Set-Location ` + o + `; Pop-Location -StackName s; Set-Content a.go x }`, []string{o + "/a.go"}, false},
		{"the caller's default stack", `pushd sub; Start-Job { Set-Location ` + o + `; popd; Set-Content a.go x }`, []string{o + "/a.go"}, false},
		{"the caller's current stack", `Push-Location sub -StackName s; Set-Location -StackName s; Start-Job { Set-Location ` + o + `; Push-Location sub; Pop-Location; Set-Content a.go x }`, []string{o + "/a.go"}, false},
		// After the job, the caller's own stack is as it left it.
		{"the caller's stack, after", `Push-Location sub -StackName s; Start-Job { Pop-Location -StackName s }; Pop-Location -StackName s; Set-Content a x`, []string{filepath.ToSlash(filepath.Join(cwd, "a"))}, false},
		// The block starts with no folder: a relative path in it stkAsks.
		{"no folder in it", `Start-Job { Pop-Location; Set-Content a.go x }`, nil, true},
	} {
		t.Run(c.name+"/codex", func(t *testing.T) { check(t, c.cmd, c.paths, c.over, false) })
		t.Run(c.name+"/session", func(t *testing.T) { check(t, c.cmd, c.paths, c.over, true) })
	}
}

// Stacks the command pushed to in a session are read as in a new process, and
// the rest of D106 stays: a push that may have failed returns to no known folder.
func TestPowerShellStacksKeepD106(t *testing.T) {
	realFolders(t)
	cwd := stkDirs(t)
	runStkCases(t, cwd, []stkCase{
		stkSame("a missing folder, popped", `Push-Location nonexist; Pop-Location; Set-Content a.go y`, stkAsks),
		stkSame("a missing folder, named, popped", `Push-Location nonexist -StackName s; Pop-Location -StackName s; Set-Content a.go y`, stkAsks),
		stkSame("a missing folder, named, then another stack", `Push-Location sub -StackName t; Push-Location nonexist -StackName s; Pop-Location -StackName s; Pop-Location -StackName t; Set-Content a.go y`, stkAsks),
		stkSame("a missing folder on one stack, none on the other", `Push-Location nonexist -StackName s; Push-Location sub -StackName t; Pop-Location -StackName t; Set-Content a.go y`, stkAsks),
	})
}

// Pop-Location takes its -StackName as a wildcard: 'a?' pops ab, 'def*' pops
// default, two matches fail (checked in 5.1). Which stack is not followed, so a
// pop with a wildcard in its name asks. Set-Location takes the name as it is.
func TestPowerShellStackNameWildcard(t *testing.T) {
	cwd := stkDirs(t)
	runStkCases(t, cwd, []stkCase{
		stkSame("*", `Push-Location sub -StackName ab; Pop-Location -StackName a*; Set-Content x y`, stkAsks),
		stkSame("?", `Push-Location sub -StackName ab; Pop-Location -StackName 'a?'; Set-Content x y`, stkAsks),
		stkSame("[", `Push-Location sub -StackName ab; Pop-Location -StackName 'a[b]'; Set-Content x y`, stkAsks),
		stkSame("default*", `Push-Location sub; Push-Location in -StackName ab; Pop-Location -StackName 'def*'; Set-Content x y`, stkAsks),
		stkSame("more than one match", `Push-Location sub -StackName ab; Push-Location in -StackName ac; Pop-Location -StackName 'a*'; Set-Content x y`, stkAsks),
		stkSame("popd", `pushd sub -StackName ab; popd -StackName a*; Set-Content x y`, stkAsks),
		stkSame("nothing written", `Push-Location sub -StackName ab; Pop-Location -StackName a*`, stkAt()),
		// A push takes the name as it is: a* is a stack of its own.
		stkSame("a push", `Push-Location sub -StackName 'a*'; Set-Content x y`, stkAt("sub/x")),
		// Set-Location does not use wildcards: it fails, and the stack stays.
		{"Set-Location", `Push-Location sub -StackName ab; Set-Location -StackName 'a*'; Pop-Location; Set-Content x y`, stkAt("sub/x"), stkAsks},
	})
}

// PowerShell keeps the default stack once it was pushed to, emptied, and
// Set-Location -StackName default switches to it; a named stack is gone.
func TestPowerShellDefaultStackStays(t *testing.T) {
	cwd := stkDirs(t)
	runStkCases(t, cwd, []stkCase{
		{"the default stack, emptied", `Push-Location sub; Pop-Location; Push-Location sub -StackName s; Set-Location -StackName s; Set-Location -StackName default; Pop-Location; Set-Content x y`, stkAt("sub/x"), stkAsks},
		{"the default stack, never pushed to", `Push-Location sub -StackName s; Set-Location -StackName s; Set-Location -StackName default; Pop-Location; Set-Content x y`, stkAt("x"), stkAsks},
		{"a named stack, emptied", `Push-Location sub -StackName s; Pop-Location -StackName s; Push-Location sub -StackName t; Set-Location -StackName t; Set-Location -StackName s; Pop-Location; Set-Content x y`, stkAt("x"), stkAsks},
		{"pushed with the name", `Push-Location sub -StackName default; Pop-Location -StackName default; Push-Location sub -StackName s; Set-Location -StackName s; Set-Location -StackName default; Pop-Location; Set-Content x y`, stkAt("sub/x"), stkAsks},
	})
}

// In a session the unnamed stack may be a named one an earlier call made
// current, until the command makes one current itself.
func TestPowerShellSessionUnnamedStack(t *testing.T) {
	cwd := stkDirs(t)
	runStkCases(t, cwd, []stkCase{
		{"a named push, an unnamed push, a named pop", `Push-Location sub -StackName s; Push-Location ..\sub2; Pop-Location -StackName s; Set-Content x y`, stkAt("x"), stkAsks},
		{"an unnamed push, a named push, an unnamed pop", `Push-Location sub; Push-Location ..\sub2 -StackName s; Pop-Location; Set-Content x y`, stkAt("x"), stkAsks},
		{"a named push, an unnamed pop", `Push-Location sub -StackName s; Push-Location ..\sub2 -StackName t; Pop-Location; Set-Content x y`, stkAt("sub2/x"), stkAsks},
		stkSame("made current by the command", `Push-Location sub -StackName s; Set-Location -StackName s; Push-Location ..\sub2; Pop-Location -StackName s; Set-Content x y`, stkAt("sub/x")),
		stkSame("made current, then an unnamed pop", `Push-Location sub -StackName s; Set-Location -StackName s; Push-Location ..\sub2; Pop-Location; Set-Content x y`, stkAt("sub/x")),
		{"made current after an unnamed push", `Push-Location sub; Push-Location ..\sub2 -StackName s; Set-Location -StackName s; Pop-Location; Set-Content x y`, stkAt("sub/x"), stkAsks},
		stkSame("the same stack both ways", `Push-Location sub; Push-Location ..\sub2; Pop-Location; Pop-Location; Set-Content x y`, stkAt("x")),
		stkSame("named both ways", `Push-Location sub -StackName s; Push-Location ..\sub2 -StackName s; Pop-Location -StackName s; Set-Content x y`, stkAt("sub/x")),
	})
}

// A pop that is not known in a session returns to a folder that is not known,
// and a cd to a full path names it again, as D106's does.
func TestPowerShellSessionPopThenCd(t *testing.T) {
	cwd := stkDirs(t)
	abs := filepath.Join(cwd, "sub2")
	runStkCases(t, cwd, []stkCase{
		stkSame("popd, then an absolute cd", `popd; cd `+abs+`; Set-Content x y`, stkAt("sub2/x")),
		stkSame("a named pop, then an absolute cd", `Pop-Location -StackName s; Set-Location `+abs+`; Set-Content x y`, stkAt("sub2/x")),
		{"popd, then a relative cd", `popd; cd sub2; Set-Content x y`, stkAt("sub2/x"), stkAsks},
		// A path that depends on what an earlier call set still asks.
		{"a path an earlier call may have set", `Set-Content $o y; popd; cd ` + abs + `; Set-Content x y`, stkAt("sub2/x"), stkWant{[]string{"sub2/x"}, true}},
		{"after it, a path an earlier call may have set", `popd; cd ` + abs + `; Set-Content $o y; Set-Content x y`, stkAt("sub2/x"), stkWant{[]string{"sub2/x"}, true}},
	})
}

// A script block run here pushes on the stacks of this process.
func TestPowerShellStackScriptBlock(t *testing.T) {
	cwd := stkDirs(t)
	runStkCases(t, cwd, []stkCase{
		stkSame("& { pushd }", `& { pushd sub }; popd; Set-Content a x`, stkAt("a")),
		stkSame(". { pushd }", `. { pushd sub }; popd; Set-Content a x`, stkAt("a")),
		stkSame("& { popd }", `pushd sub; & { popd }; Set-Content a x`, stkAt("a")),
	})
}
