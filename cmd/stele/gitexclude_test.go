package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lictor-ai/stele/internal/lock"
)

const unknownID = "7f5c821c-68f4-405b-a61a-bc2adf417095"

// withExclude lists the git source with an "exclude".
func withExclude(t *testing.T, root string, ids ...string) {
	t.Helper()
	list := ""
	if len(ids) > 0 {
		list = `, "exclude": ["` + strings.Join(ids, `", "`) + `"]`
	}
	writeAt(t, root, "stele.json", `{"sources": [{"name": "git", "config": {"repo": "`+sharedRepo+`", "ref": "main"`+list+`}}]}`+"\n")
}

// suppliedGuidelines compiles the guidelines repository itself, commits its
// stele.lock, and returns the two ids it supplies. It leaves the test in
// root, a project with its own rules.
func suppliedGuidelines(t *testing.T) (root string, first, second string) {
	t.Helper()
	bare, work, _ := sharedRemote(t)
	root = project(t, rules) // first: it points keyDir at a temp directory
	t.Chdir(work)
	if code, _, errOut := runCmd("compile"); code != exitOK {
		t.Fatalf("compile in the guidelines: %s", errOut)
	}
	theirs, err := lock.Load(work)
	if err != nil || len(theirs.Rules) != 2 {
		t.Fatalf("guidelines lock = %+v, %v", theirs, err)
	}
	gitIn(t, work, "add", "stele.lock")
	gitIn(t, work, "commit", "--quiet", "-m", "ids")
	gitIn(t, work, "push", "--quiet", bare, "main")
	t.Chdir(root)
	return root, theirs.Rules[0].ID, theirs.Rules[1].ID
}

func fileAt(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// An excluded rule is in no generated file, no index and no lock entry; the
// others keep their ids, and including it again gives it the same id.
func TestExcludeSwitchesOffASharedRule(t *testing.T) {
	root, first, second := suppliedGuidelines(t)
	withGitSource(t, root, "main")
	if code, _, errOut := runCmd("compile"); code != exitOK {
		t.Fatalf("compile: %s", errOut)
	}
	pinned, _ := lock.Load(root)
	if len(pinned.Rules) != 4 {
		t.Fatalf("lock before = %+v", pinned.Rules)
	}

	withExclude(t, root, first)
	code, out, errOut := runCmd("compile")
	if code != exitOK || strings.Contains(errOut, "matches no rule") {
		t.Fatalf("compile = %d, stdout %q, stderr %q", code, out, errOut)
	}
	after, _ := lock.Load(root)
	if len(after.Rules) != 3 || len(after.Sources) != 1 || after.Sources[0].Commit != pinned.Sources[0].Commit {
		t.Fatalf("lock after = %+v; want 3 rules and the same pin", after)
	}
	for _, e := range after.Rules {
		if e.ID == first {
			t.Errorf("stele.lock still has the excluded rule %s", first)
		}
	}
	rulesFile := fileAt(t, root, ".claude/rules/stele-rules.md")
	if strings.Contains(rulesFile, "Wrap every error with the context it lost.") || strings.Contains(rulesFile, first) {
		t.Errorf("the rules file still holds the excluded rule:\n%s", rulesFile)
	}
	if !strings.Contains(rulesFile, "No panic in library code.") || !strings.Contains(rulesFile, second) {
		t.Errorf("the rules file lost the other shared rule:\n%s", rulesFile)
	}
	_, list, _ := runCmd("rules", "--format", "json")
	if strings.Contains(list, first) || !strings.Contains(list, second) {
		t.Errorf("stele rules: %s", list)
	}

	// check passes, with the lock and the rules file as compile left them.
	if code, out, errOut := runCmd("check", "--all"); code != exitOK {
		t.Fatalf("check = %d, stdout %q, stderr %q", code, out, errOut)
	}

	// Including it again gives the same id.
	withExclude(t, root)
	if code, _, errOut := runCmd("compile"); code != exitOK {
		t.Fatalf("compile: %s", errOut)
	}
	back, _ := lock.Load(root)
	found := false
	for _, e := range back.Rules {
		found = found || e.ID == first
	}
	if !found || len(back.Rules) != 4 {
		t.Errorf("lock after including again = %+v; want %s back", back.Rules, first)
	}
}

func TestExcludeWritesTheAgentsSection(t *testing.T) {
	root, first, second := suppliedGuidelines(t)
	withExclude(t, root, first)
	if code, _, errOut := runCmd("init", "--agent=codex"); code != exitOK {
		t.Fatalf("init = %d: %s", code, errOut)
	}
	agents := fileAt(t, root, "AGENTS.md")
	if strings.Contains(agents, "Wrap every error with the context it lost.") || !strings.Contains(agents, second) {
		t.Errorf("AGENTS.md:\n%s", agents)
	}
}

func TestExcludeUnknownIDWarns(t *testing.T) {
	root, first, _ := suppliedGuidelines(t)
	withExclude(t, root, first, unknownID)
	code, _, errOut := runCmd("compile")
	if code != exitOK || !strings.Contains(errOut, unknownID) || !strings.Contains(errOut, "matches no rule") {
		t.Fatalf("compile = %d, stderr %q; want a warning naming %s", code, errOut, unknownID)
	}
	code, _, errOut = runCmd("check", "--all")
	if code != exitOK || !strings.Contains(errOut, "stele check: exclude[1]") || !strings.Contains(errOut, unknownID) {
		t.Errorf("check = %d, stderr %q; want the same warning", code, errOut)
	}

	st := statusJSON(t)
	var git *int
	for _, s := range st.Sources {
		if strings.HasPrefix(s.Name, "git:") {
			git = s.Excluded
		}
	}
	if git == nil || *git != 2 {
		t.Errorf("status sources = %+v, want the git source with excluded 2", st.Sources)
	}
	if stdout := strings.Join(st.Notes, "\n"); !strings.Contains(stdout, unknownID) {
		t.Errorf("status notes = %q, want the unmatched id", st.Notes)
	}
	// Offline reads nothing: the count stays, the warning is not looked up.
	off := statusJSON(t, "--offline")
	if strings.Contains(strings.Join(off.Notes, "\n"), unknownID) {
		t.Errorf("status --offline looked the id up: %q", off.Notes)
	}
	if _, text, _ := runCmd("status"); !strings.Contains(text, "2 excluded") {
		t.Errorf("status text:\n%s", text)
	}
}

// Changing "exclude" makes the index stale until stele compile, though the
// pin's commit stays; and stele check says the lock is out of date.
func TestExcludeChangeMakesTheIndexStale(t *testing.T) {
	root, first, second := suppliedGuidelines(t)
	withGitSource(t, root, "main")
	if code, _, errOut := runCmd("compile"); code != exitOK {
		t.Fatalf("compile: %s", errOut)
	}
	before, _ := lock.Load(root)
	fresh := func() (bool, bool) {
		for _, s := range statusJSON(t).Sources {
			if strings.HasPrefix(s.Name, "git:") && s.Fresh != nil {
				return *s.Fresh, true
			}
		}
		return false, false
	}
	if f, ok := fresh(); !ok || !f {
		t.Fatalf("fresh before the change = %v, %v", f, ok)
	}

	withExclude(t, root, first)
	if f, ok := fresh(); !ok || f {
		t.Errorf("fresh after adding an exclude = %v, %v; want stale", f, ok)
	}
	if code, out, errOut := runCmd("check", "--all"); code != exitFailed || !strings.Contains(out+errOut, "stele.lock is out of date") {
		t.Errorf("check = %d, %q %q; want it to fail: stele.lock is out of date", code, out, errOut)
	}
	if code, _, errOut := runCmd("compile"); code != exitOK {
		t.Fatalf("compile: %s", errOut)
	}
	if f, ok := fresh(); !ok || !f {
		t.Errorf("fresh after compile = %v, %v", f, ok)
	}
	after, _ := lock.Load(root)
	if after.Sources[0].Commit != before.Sources[0].Commit || after.Sources[0].Exclude == "" {
		t.Errorf("pin %+v, was %+v; want the same commit and an exclude digest", after.Sources[0], before.Sources[0])
	}

	// The same set in another order is the same index.
	withExclude(t, root, second, first)
	runCmd("compile")
	withExclude(t, root, first, second)
	if f, _ := fresh(); !f {
		t.Error("the same ids in another order made the index stale")
	}
}

func TestStatusCountsNoExclusionAsZero(t *testing.T) {
	_, _, first := sharedRemote(t)
	_ = first
	root := project(t, rules)
	withGitSource(t, root, "main")
	if code, _, errOut := runCmd("compile"); code != exitOK {
		t.Fatalf("compile: %s", errOut)
	}
	st := statusJSON(t)
	for _, s := range st.Sources {
		if strings.HasPrefix(s.Name, "git:") && (s.Excluded == nil || *s.Excluded != 0) {
			t.Errorf("git source excluded = %v, want 0", s.Excluded)
		}
		if !strings.HasPrefix(s.Name, "git:") && s.Excluded != nil {
			t.Errorf("%s has an excluded count", s.Name)
		}
	}
}

// A bad item stops compile, check and init, naming it.
func TestExcludeBadItems(t *testing.T) {
	_, _, first := sharedRemote(t)
	_ = first
	root := project(t, rules)
	for name, c := range map[string]struct {
		ids  []string
		want string
	}{
		"not a uuid": {[]string{"SEC-001"}, `exclude[0] "SEC-001"`},
		"duplicate":  {[]string{unknownID, unknownID}, `exclude[1] "` + unknownID + `": listed twice`},
	} {
		withExclude(t, root, c.ids...)
		code, _, errOut := runCmd("compile")
		if code != exitCantRun || !strings.Contains(errOut, c.want) {
			t.Errorf("%s: compile = %d, stderr %q; want exit 2 naming the item", name, code, errOut)
		}
		code, _, errOut = runCmd("check", "--all")
		if code != exitCantRun || !strings.Contains(errOut, c.want) {
			t.Errorf("%s: check = %d, stderr %q; want exit 2 naming the item", name, code, errOut)
		}
		_, out, errOut := runCmd("init")
		if !strings.Contains(out+errOut, c.want) {
			t.Errorf("%s: init said %q %q; want the item named", name, out, errOut)
		}
	}
	if _, err := os.Stat(filepath.Join(root, lock.FileName)); err == nil {
		t.Error("a bad exclude wrote stele.lock")
	}
}

// A rule whose id this project minted cannot be excluded.
func TestExcludeRefusesAMintedID(t *testing.T) {
	sharedRemote(t) // its stele.md has no stele.lock beside it
	root := project(t, rules)
	withGitSource(t, root, "main")
	if code, _, errOut := runCmd("compile"); code != exitOK {
		t.Fatalf("compile: %s", errOut)
	}
	f, _ := lock.Load(root)
	var minted string
	for _, e := range f.Rules {
		if strings.HasPrefix(e.Source, "git:") {
			minted = e.ID
		}
	}
	withExclude(t, root, minted)
	before := fileAt(t, root, "stele.lock")
	for _, cmd := range [][]string{{"compile"}, {"check", "--all"}} {
		code, _, errOut := runCmd(cmd...)
		if code != exitCantRun || !strings.Contains(errOut, minted) || !strings.Contains(errOut, "only in this project's stele.lock") {
			t.Errorf("%v = %d, stderr %q; want exit 2 saying why", cmd, code, errOut)
		}
	}
	if fileAt(t, root, "stele.lock") != before {
		t.Error("the refused compile changed stele.lock")
	}
}
