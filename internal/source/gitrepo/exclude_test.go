package gitrepo

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/lictor-ai/stele/internal/lock"
	"github.com/lictor-ai/stele/internal/source"
)

const (
	idTwo   = "9c1e6a2b-0000-4000-8000-000000000001"
	idOther = "7f5c821c-68f4-405b-a61a-bc2adf417095"
)

// withLock gives both shared rules an id of the guidelines' own stele.lock.
func withLock(t *testing.T, g *fakeGit) {
	t.Helper()
	rules, _, _, err := mustNew(t, cfg(), g, Pinned).ReadPinned(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	g.files[commitA]["stele.lock"] = encode(t, lock.File{Version: 1, Project: "guidelines", Rules: []lock.Entry{
		{ID: idOne, Source: "stelemd", Hash: source.Hash(rules[0].Body), Position: 0},
		{ID: idTwo, Source: "stelemd", Hash: source.Hash(rules[1].Body), Position: 1},
	}})
}

func excluding(ids ...string) Config {
	c := cfg()
	c.Exclude = ids
	return c
}

func TestValidateExclude(t *testing.T) {
	many := make([]string, MaxExclude+1)
	for i := range many {
		many[i] = fmt.Sprintf("%08x-0000-4000-8000-000000000000", i)
	}
	for name, c := range map[string]struct {
		ids  []string
		want string // "" is accepted
	}{
		"none":       {nil, ""},
		"one":        {[]string{idOne}, ""},
		"at the cap": {many[:MaxExclude], ""},
		"over":       {many, "at most 1000"},
		"not a uuid": {[]string{idOne, "SEC-001"}, `exclude[1] "SEC-001"`},
		"upper case": {[]string{strings.ToUpper(idOne)}, "exclude[0]"},
		"empty":      {[]string{""}, `exclude[0] ""`},
		"duplicate":  {[]string{idOne, idTwo, idOne}, `exclude[2] "` + idOne + `": listed twice`},
	} {
		_, err := New(excluding(c.ids...), newGit(), Pinned)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want it to say %q", name, err, c.want)
		}
	}
}

func TestExcludeDropsASuppliedRule(t *testing.T) {
	g := newGit()
	withLock(t, g)
	s := mustNew(t, excluding(idOne), g, Pinned)
	rules, _, pin, err := s.ReadPinned(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].ID != idTwo || rules[0].Body != "No panics in libraries." {
		t.Fatalf("rules = %+v, want only the second", rules)
	}
	// The rule keeps its position, so the others' lock entries still match.
	if rules[0].Position != 1 {
		t.Errorf("position = %d, want 1", rules[0].Position)
	}
	if notes, _ := s.Notes(context.Background(), ""); len(notes) != 0 {
		t.Errorf("notes = %v, want none", notes)
	}
	if pin.Commit != commitA {
		t.Errorf("pin = %+v", pin)
	}
}

// A shared rule whose id is only in this project's lock cannot be excluded.
func TestExcludeRefusesAMintedID(t *testing.T) {
	g := newGit() // the guidelines have no stele.lock: both ids are minted here
	root := t.TempDir()
	first, _, _, err := mustNew(t, cfg(), g, Pinned).ReadPinned(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	f := lock.File{Version: 1, Project: "p", Rules: []lock.Entry{
		{ID: idOther, Source: "git:github.com/acme/guidelines/stele.md", Hash: source.Hash(first[0].Body), Position: 0},
	}}
	if err := lock.Save(root, f); err != nil {
		t.Fatal(err)
	}
	_, _, _, err = mustNew(t, excluding(idOther), g, Pinned).ReadPinned(context.Background(), root, nil)
	if err == nil {
		t.Fatal("excluding a minted id is accepted")
	}
	for _, want := range []string{`exclude[0] "` + idOther + `"`, "stele.lock", "mint a new one"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to say %q", err, want)
		}
	}
}

// A supplied id whose rule was removed upstream still has an entry in this
// project's lock until the next compile --update: excluding it is a warning,
// not the minted-id error.
func TestExcludeRemovedSuppliedIDIsAWarning(t *testing.T) {
	g := newGit()
	root := t.TempDir()
	first, _, _, err := mustNew(t, cfg(), g, Pinned).ReadPinned(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// The project's lock holds idOther for a rule the shared file no longer has.
	if err := lock.Save(root, lock.File{Version: 1, Project: "p", Rules: []lock.Entry{
		{ID: idOther, Source: "git:github.com/acme/guidelines/stele.md", Hash: source.Hash("a removed rule"), Position: 7},
	}}); err != nil {
		t.Fatal(err)
	}
	s := mustNew(t, excluding(idOther), g, Pinned)
	rules, _, _, err := s.ReadPinned(context.Background(), root, nil)
	if err != nil {
		t.Fatalf("err = %v, want a warning", err)
	}
	if len(rules) != len(first) {
		t.Errorf("rules = %d, want all %d", len(rules), len(first))
	}
	if notes, _ := s.Notes(context.Background(), root); len(notes) != 1 || !strings.Contains(notes[0], idOther) {
		t.Errorf("notes = %q", notes)
	}
}

// A minted rule whose text changed upstream is matched by position, as
// reconcile does, and still refused.
func TestExcludeRefusesAMintedIDByPosition(t *testing.T) {
	g := newGit()
	root := t.TempDir()
	if err := lock.Save(root, lock.File{Version: 1, Project: "p", Rules: []lock.Entry{
		{ID: idOther, Source: "git:github.com/acme/guidelines/stele.md", Hash: source.Hash("the old text"), Position: 1},
	}}); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := mustNew(t, excluding(idOther), g, Pinned).ReadPinned(context.Background(), root, nil)
	if err == nil || !strings.Contains(err.Error(), "mint a new one") {
		t.Errorf("err = %v, want the minted-id refusal", err)
	}
}

// Changing "exclude" changes the fingerprint, in any order of the same set,
// and not the pin's commit.
func TestExcludeChangesTheFingerprint(t *testing.T) {
	g := newGit()
	root := t.TempDir()
	if err := lock.Save(root, lock.File{Version: 2, Project: "p", Sources: pinOf(cfg(), commitA)}); err != nil {
		t.Fatal(err)
	}
	fp := func(c Config) string {
		got, err := mustNew(t, c, g, Frozen).Fingerprint(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	none, one, two, swapped := fp(cfg()), fp(excluding(idOne)), fp(excluding(idOne, idTwo)), fp(excluding(idTwo, idOne))
	if none != commitA || one == none || two == one || two != swapped || !strings.HasPrefix(one, commitA+":") {
		t.Errorf("fingerprints: none %q, one %q, two %q, swapped %q", none, one, two, swapped)
	}
	_, read, pin, err := mustNew(t, excluding(idOne), g, Frozen).ReadPinned(context.Background(), root, pinOf(cfg(), commitA))
	if err != nil || read != one || pin.Commit != commitA || pin.Fingerprint() != one {
		t.Errorf("read fingerprint %q, pin %+v, %v; want %q at %s", read, pin, err, one, commitA)
	}
}

// An id of another source's rule is no rule of this one: a warning.
func TestExcludeUnknownIDIsAWarning(t *testing.T) {
	g := newGit()
	withLock(t, g)
	root := t.TempDir()
	if err := lock.Save(root, lock.File{Version: 1, Project: "p", Rules: []lock.Entry{
		{ID: idOther, Source: "stelemd", Hash: "h", Position: 0},
	}}); err != nil {
		t.Fatal(err)
	}
	s := mustNew(t, excluding(idOne, idOther), g, Pinned)
	rules, _, _, err := s.ReadPinned(context.Background(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 {
		t.Errorf("rules = %+v", rules)
	}
	notes, _ := s.Notes(context.Background(), root)
	if len(notes) != 1 || !strings.Contains(notes[0], idOther) || !strings.Contains(notes[0], "matches no rule") || !strings.Contains(notes[0], "aaaaaaa") {
		t.Errorf("notes = %q, want one naming %s", notes, idOther)
	}
}

// Warnings reads the pinned commit, as stele status needs.
func TestWarningsReadThePin(t *testing.T) {
	g := newGit()
	withLock(t, g)
	root := t.TempDir()
	if err := lock.Save(root, lock.File{Version: 2, Project: "p", Sources: pinOf(cfg(), commitA)}); err != nil {
		t.Fatal(err)
	}
	s := mustNew(t, excluding(idOne, idOther), g, Frozen)
	if w, err := s.Warnings(context.Background(), root); err != nil || len(w) != 1 || !strings.Contains(w[0], idOther) {
		t.Errorf("Warnings = %q, %v; want one naming %s", w, err, idOther)
	}
	// A pin the source cannot read is an error, not silence.
	g.files = map[string]map[string]string{}
	if _, err := s.Warnings(context.Background(), root); err == nil {
		t.Error("Warnings of an unreadable pin is no error")
	}
}

// Changing "exclude" does not move the pin: it matches repo, ref and path.
func TestExcludeDoesNotMoveThePin(t *testing.T) {
	g := newGit()
	withLock(t, g)
	g.resolved = nil
	g.tips["main"] = commitB
	_, _, pin, err := mustNew(t, excluding(idOne), g, Pinned).ReadPinned(context.Background(), t.TempDir(), pinOf(cfg(), commitA))
	if err != nil {
		t.Fatal(err)
	}
	if pin.Commit != commitA || len(g.resolved) != 0 {
		t.Errorf("pin = %s, resolved %v; want %s kept", pin.Commit, g.resolved, commitA)
	}
}

// Without "exclude" the source reads what it always did.
func TestNoExcludeNoNotes(t *testing.T) {
	s := mustNew(t, cfg(), newGit(), Pinned)
	if _, _, _, err := s.ReadPinned(context.Background(), t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	if notes, _ := s.Notes(context.Background(), ""); len(notes) != 0 {
		t.Errorf("notes = %v", notes)
	}
	if w, err := s.Warnings(context.Background(), t.TempDir()); w != nil || err != nil {
		t.Errorf("Warnings = %v, %v", w, err)
	}
}
