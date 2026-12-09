package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A command's copies look at each destination on disk once, and at no more
// than maxDirLooks in all (#209): cp a b c .. repeated to 256 KiB looked
// 21,000 times.
func TestCopyDirLooksBounded(t *testing.T) {
	dir := t.TempDir()
	for _, tt := range []struct{ name, command string }{
		{"the same directory", strings.Repeat("cp a b c ..; ", (maxCommand-1)/len("cp a b c ..; "))},
		{"different paths", func() string {
			var b strings.Builder
			for i := 0; b.Len() < maxCommand-64; i++ {
				fmt.Fprintf(&b, "mv a d%d; ", i)
			}
			return b.String()
		}()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := globRun(tt.command, dir)
			if r.looked > maxDirLooks+1 {
				t.Errorf("looked at %d paths, budget %d", r.looked, maxDirLooks)
			}
		})
	}
	// The same directory is looked at once, however often it is named.
	if r := globRun(strings.Repeat("cp a b c ..; ", 1000), dir); r.looked != 1 || r.unknown != 0 {
		t.Errorf("cp into .. 1000 times: looked %d, unknown %d; want 1, 0", r.looked, r.unknown)
	}
}

// Past the budget a copy's destination may be a directory or not: the path
// as written and each source's name in it are both targets, and the copy is
// unknown. Neither reading is dropped: stele.md copied into a folder past
// the budget is still seen.
func TestCopyDirLooksSpent(t *testing.T) {
	old := maxDirLooks
	maxDirLooks = 2
	t.Cleanup(func() { maxDirLooks = old })
	dir := t.TempDir()
	for _, d := range []string{"d1", "d2", "d3"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r := globRun("cp a d1; cp a d2; mv b/stele.md d3", dir)
	want := []Target{
		{filepath.Join(dir, "d1", "a"), Copy},
		{filepath.Join(dir, "d2", "a"), Copy},
		{filepath.Join(dir, "b", "stele.md"), Remove},
		{filepath.Join(dir, "d3"), Copy},
		{filepath.Join(dir, "d3", "stele.md"), Copy},
	}
	if fmt.Sprint(r.out) != fmt.Sprint(want) || r.unknown != 1 {
		t.Errorf("targets %v, unknown %d; want %v, 1", r.out, r.unknown, want)
	}

	ps := &results{seen: map[string]int{}}
	p := &psReader{res: ps, vars: map[string]string{}, dir: dir, dirOK: true}
	p.run("Copy-Item a d1; Copy-Item a d2; Copy-Item x/stele.md d3")
	want = []Target{
		{filepath.Join(dir, "d1", "a"), Copy},
		{filepath.Join(dir, "d2", "a"), Copy},
		{filepath.Join(dir, "d3"), Copy},
		{filepath.Join(dir, "d3", "stele.md"), Copy},
	}
	if fmt.Sprint(ps.out) != fmt.Sprint(want) || ps.unknown != 1 {
		t.Errorf("Copy-Item: targets %v, unknown %d; want %v, 1", ps.out, ps.unknown, want)
	}
}
