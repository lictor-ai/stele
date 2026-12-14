package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// watch records the view of each hook call; the last is returned.
func watch(t *testing.T) func() *disk {
	t.Helper()
	old := newView
	var last *disk
	newView = func() *disk {
		last = old()
		return last
	}
	t.Cleanup(func() { newView = old })
	return func() *disk { return last }
}

// deepDir is a relative path of n levels, a single letter each.
func deepDir(n int) string {
	return strings.TrimSuffix(strings.Repeat("a/", n), "/")
}

// echoes is a command that writes n files in the current directory.
func echoes(n int) string {
	var b strings.Builder
	b.WriteString("echo x")
	for i := range n {
		fmt.Fprintf(&b, " > f%d", i)
	}
	return b.String()
}

// A command naming 64 files below a 4 KiB path that is not there looks at
// the file system a few times a file, not a few times a level (#209): it
// took 90 s on Windows. The cd is joined by &&: after ; a folder that is not
// there asks (D109), and what follows && is placed under it.
func TestHookDeepMissingPathLooksBounded(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	last := watch(t)
	// 2,000 levels, under the 4 KiB the shell package resolves.
	deep := deepDir((4<<10 - len(root) - 64) / 2)

	start := time.Now()
	hook(t, bash("cd "+deep+" && "+echoes(1), root, "p1", ""))
	one := last()
	if one.spent {
		t.Fatalf("one file spent the looks: %d calls, %d steps", one.calls, one.steps)
	}
	// After ; the folder is not there and bash goes on in the one it was in: asks.
	if o, out := hook(t, bash("cd "+deep+"; "+echoes(1), root, "p3", "")); o.HookSpecificOutput.PermissionDecision != "ask" {
		t.Errorf("a missing deep folder, then ;, did not ask: %s", out)
	}
	o, out := hook(t, bash("cd "+deep+" && "+echoes(64), root, "p2", ""))
	t.Logf("64 files below %d levels: %v, %d calls, %d steps", strings.Count(deep, "/")+1, time.Since(start), last().calls, last().steps)
	if o.HookSpecificOutput.PermissionDecision != "" {
		t.Errorf("64 plain files were not let through: %s", out)
	}
	many := last()
	if many.spent {
		t.Fatalf("64 files spent the looks: %d calls, %d steps", many.calls, many.steps)
	}
	// The project is found once and the path walked once: each more file
	// is a look or two of its own.
	if limit := one.calls + 2*63; many.calls > limit {
		t.Errorf("64 files made %d calls, one made %d: want at most %d", many.calls, one.calls, limit)
	}
	if one.calls > 200 {
		t.Errorf("one file below %d levels made %d calls", strings.Count(deep, "/")+1, one.calls)
	}
}

// The project of a file below many levels that are not there is found
// looking at a few of them, by halves, and at the levels that are there.
func TestWalkUpSkipsMissingLevels(t *testing.T) {
	root := project(t, hookRules)
	view = newDisk()
	t.Cleanup(func() { view = nil })
	dir := filepath.Join(root, filepath.FromSlash(deepDir(1000)))
	got, err := findRoot(dir)
	if err != nil || got != root {
		t.Fatalf("findRoot = %q, %v; want %s", got, err, root)
	}
	// Two names and a .git looked for at each level that is there, its own
	// .git read, and a dozen halvings.
	levels := strings.Count(root[len(filepath.VolumeName(root)):], string(filepath.Separator)) + 1
	if limit := 3*levels + 20 + 12; view.calls > limit {
		t.Errorf("findRoot made %d calls, want at most %d", view.calls, limit)
	}
	calls := view.calls
	if got, _ := findRoot(filepath.Join(dir, "b")); got != root || view.calls > calls+12 {
		t.Errorf("a second file there: %q after %d more calls", got, view.calls-calls)
	}
}

// Past the call's looks a target may be one of stele's own: the command,
// the write and the patch ask, naming it, and the agent is never told it is
// outside the project or let through unchecked without the user.
func TestHookAsksWhenLooksSpent(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	old := maxCalls
	maxCalls = 3
	t.Cleanup(func() { maxCalls = old })
	file := filepath.Join(root, "sub", "a.go")

	for name, payload := range map[string]map[string]any{
		"a command": bash("echo x > sub/a.go", root, "p1", ""),
		"a write":   write(file, "p1", ""),
	} {
		t.Run(name, func(t *testing.T) {
			o, out := hook(t, payload)
			if o.HookSpecificOutput.PermissionDecision != "ask" {
				t.Fatalf("decision %q, want ask: %s", o.HookSpecificOutput.PermissionDecision, out)
			}
			reason := o.HookSpecificOutput.PermissionDecisionReason
			for _, want := range []string{"sub/a.go", "could not tell"} {
				if !strings.Contains(reason, want) {
					t.Errorf("ask lacks %q: %s", want, reason)
				}
			}
		})
	}

	t.Run("many targets", func(t *testing.T) {
		o, _ := hook(t, bash(echoes(10), root, "p1", ""))
		reason := o.HookSpecificOutput.PermissionDecisionReason
		if o.HookSpecificOutput.PermissionDecision != "ask" || !strings.Contains(reason, "and 7 more") {
			t.Errorf("decision %q: %s; want an ask naming three and counting 7", o.HookSpecificOutput.PermissionDecision, reason)
		}
	})

	t.Run("after a write", func(t *testing.T) {
		o, out := hook(t, postPayload(t, root, "post-write", "sub/a.go", "package a\n"))
		if !strings.Contains(o.HookSpecificOutput.AdditionalContext, "could not tell its project") {
			t.Errorf("after a write: %s; want a note it was not checked", out)
		}
	})
}

// The steps bound the looks the cache answers too: once spent, every look
// fails without reaching the disk.
func TestDiskSteps(t *testing.T) {
	old := maxSteps
	maxSteps = 5
	t.Cleanup(func() { maxSteps = old })
	view = newDisk()
	t.Cleanup(func() { view = nil })
	dir := t.TempDir()
	for range 5 {
		if _, err := stat(dir); err != nil {
			t.Fatal(err)
		}
	}
	if view.calls != 1 {
		t.Errorf("five looks at one path made %d calls, want 1", view.calls)
	}
	if _, err := stat(dir); err == nil || !spent() {
		t.Errorf("the sixth look: %v, spent %v; want it refused", err, spent())
	}
}

// A link above levels that are not there still leads to stele's own files:
// the walk stops at the first level missing only after following it.
func TestHookAsksForALinkAboveMissingLevels(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	if err := os.Mkdir(filepath.Join(root, ".stele"), 0o755); err != nil {
		t.Fatal(err)
	}
	link(t, filepath.Join(root, ".stele"), filepath.Join(root, "out"), true)
	last := watch(t)
	deep := deepDir(500)
	o, out := hook(t, bash("echo x > out/"+deep+"/f", root, "p1", ""))
	if o.HookSpecificOutput.PermissionDecision != "ask" || last().spent {
		t.Errorf("a write through a link to .stele/ below 500 missing levels: %s", out)
	}
}

// Past the shell's budget of destinations looked at, a copy into a folder
// is still seen: stele.md copied into the project's top or into .claude asks,
// as it does within the budget (#209).
func TestHookAsksForCopyPastDirLooks(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	if err := os.Mkdir(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := range 300 {
		if err := os.MkdirAll(filepath.Join(root, "d", fmt.Sprint(i)), 0o755); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, `cp "$X" d/%d; `, i)
	}
	for _, into := range []string{".", ".claude"} {
		o, out := hook(t, bash(b.String()+"cp evil/stele.md "+into, root, "p1", ""))
		if o.HookSpecificOutput.PermissionDecision != "ask" {
			t.Errorf("cp evil/stele.md %s after 300 copies: %s, want ask", into, out)
		}
	}
}

// 64 files in as many folders of one deep folder walk it once: the folders
// a walk found nothing in are kept, for the project, its .stele/ and .git
// under other names, and the links on the way (#209).
func TestHookSiblingFoldersWalkOnce(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	last := watch(t)
	const depth = 100
	base := deepDir(depth)
	var cmd strings.Builder
	for i := range 64 {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(base), fmt.Sprint("c", i)), 0o755); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&cmd, "echo > %s/c%d/f; ", base, i)
	}
	o, out := hook(t, bash(cmd.String(), root, "p1", ""))
	v := last()
	if o.HookSpecificOutput.PermissionDecision != "" || v.spent {
		t.Fatalf("64 plain files: %s, %d calls, %d steps", out, v.calls, v.steps)
	}
	// Four calls a level, once, and some tens a file.
	levels := depth + strings.Count(root[len(filepath.VolumeName(root)):], string(filepath.Separator))
	if limit := 4*levels + 64*16; v.calls > limit {
		t.Errorf("%d calls, want at most %d", v.calls, limit)
	}
	if limit := 8*levels + 64*48; v.steps > limit {
		t.Errorf("%d steps, want at most %d", v.steps, limit)
	}
}

// A folder plainUp found nothing in above one start is still asked when a
// later walk starts at it: inGit's hit for the file itself differs from its
// hit for a folder above it.
func TestPlainUpAsksItsStart(t *testing.T) {
	view = newDisk()
	t.Cleanup(func() { view = nil })
	root := filepath.Join(t.TempDir(), "r")
	x := filepath.Join(root, "x")
	for _, start := range []string{filepath.Join(x, "child"), x} {
		got := plainUp("test", root, start, func(d string) bool { return d == x && d == start })
		if want := start == x; got != want {
			t.Errorf("plainUp from %s = %v, want %v", start, got, want)
		}
	}
}

// The root's .git under its 8.3 short name asks when written as a file,
// whether or not a write inside it came first in the command (#209).
func TestHookAsksForRootGitShortNameInAnyOrder(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("8.3 short names are Windows only")
	}
	clock(t, time.Now())
	root := project(t, hookRules)
	if _, err := os.Stat(filepath.Join(root, "GIT~1")); err != nil {
		t.Skipf("no 8.3 short name for .git on this volume: %v", err)
	}
	for _, pair := range [][2]string{
		{"echo x > GIT~1/config", "rm -rf GIT~1"},
		{"echo x > GIT~1/config", "echo x > GIT~1"},
		{"rm -rf GIT~1/config", "rm -rf GIT~1"},
		{"touch GIT~1/config", "touch GIT~1"},
	} {
		for _, cmd := range []string{pair[0] + "; " + pair[1], pair[1] + "; " + pair[0]} {
			if o, out := hook(t, bash(cmd, root, "p1", "")); o.HookSpecificOutput.PermissionDecision != "ask" {
				t.Errorf("%s: %s, want an ask", cmd, out)
			}
		}
	}
}
