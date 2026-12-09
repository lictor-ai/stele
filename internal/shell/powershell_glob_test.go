package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// psGlobDir is a directory to match PowerShell wildcards in: a hidden file
// and a hidden directory, hidden as the OS has it (hide), and names with
// PowerShell's wildcard characters in them.
func psGlobDir(t *testing.T) (dir, hidden string) {
	t.Helper()
	dir = t.TempDir()
	for _, f := range []string{"a.go", "b.go", "h.go", "^.go", "!.go", "[a].go", "c.md", "x", "xy", "q1.txt", "sub/in.go", "hdir/in.go"} {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hide(t, dir, "hdir")
	return dir, hide(t, dir, "hid.go")
}

// PowerShell's wildcards as Windows PowerShell 5.1 matches them (#210): ^ and
// ! in a set are members, hidden entries need -Force, case does not matter on
// Windows; -Include, -Exclude, -Filter, a backtick escape, and what stele
// cannot match as PowerShell does are unknown, never a wrong target.
func TestPowerShellGlobRules(t *testing.T) {
	dir, hidden := psGlobDir(t)
	hdir := "hdir"
	if !windows {
		hdir = ".hdir"
	}
	visible := []string{"!.go", "[a].go", "^.go", "a.go", "b.go", "h.go"}
	for _, tt := range []struct {
		cmd     string
		want    []string
		unknown int
		// On Unix pwsh: what differs, where case matters to the file system.
		unix    []string
		unixUnk int
		unixSet bool
	}{
		{cmd: "Remove-Item *.go", want: visible},
		{cmd: "Remove-Item *.go -Force", want: sortedWith(visible, hidden)},
		{cmd: "Remove-Item ?.go", want: []string{"!.go", "^.go", "a.go", "b.go", "h.go"}},
		{cmd: "Remove-Item x?", want: []string{"xy"}},
		{cmd: "Remove-Item x*", want: []string{"x", "xy"}},
		{cmd: "Remove-Item '[^a].go'", want: []string{"^.go", "a.go"}},
		{cmd: "Remove-Item '[!a].go'", want: []string{"!.go", "a.go"}},
		{cmd: "Remove-Item '[a-c].go'", want: []string{"a.go", "b.go"}},
		{cmd: "Remove-Item '[ab][.]go'", want: []string{"a.go", "b.go"}},
		{cmd: "Remove-Item sub\\*", want: []string{"sub/in.go"}},
		{cmd: "Remove-Item *\\in.go", want: []string{"sub/in.go"}},
		{cmd: "Remove-Item *\\in.go -Force", want: []string{hdir + "/in.go", "sub/in.go"}},
		{cmd: "Remove-Item zz*", want: nil},
		// Case does not matter on Windows; on Unix stele does not know
		// whether pwsh folds it, so a match only one way is unknown.
		{cmd: "Remove-Item A*.GO", want: []string{"a.go"}, unixSet: true, unixUnk: 1},
		{cmd: "Remove-Item '[A-C].go'", want: []string{"a.go", "b.go"}, unixSet: true, unixUnk: 1},
		{cmd: "Remove-Item 'X?'", want: []string{"xy"}, unixSet: true, unixUnk: 1},
		// What stele does not match as PowerShell does: unknown.
		{cmd: "Remove-Item '[c-a].go'", unknown: 1},
		{cmd: "Remove-Item '[ab.go'", unknown: 1},
		{cmd: "Remove-Item '[]a].go'", unknown: 1},
		{cmd: "Remove-Item '[a-].go'", unknown: 1},
		{cmd: "Remove-Item '[A-c].go'", unknown: 1},
		{cmd: "Remove-Item 'x]*'", unknown: 1},
		{cmd: "Remove-Item '`[a`].go'", unknown: 1},
		{cmd: "Remove-Item 'sub`*'", unknown: 1},
		{cmd: "Remove-Item s*\\..\\a.go", unknown: 1},
		// -Include, -Exclude and -Filter: unknown, with a wildcard or not.
		{cmd: "Remove-Item * -Exclude *.go", unknown: 1},
		{cmd: "Remove-Item *.go -Include a*", unknown: 1},
		{cmd: "Remove-Item * -Filter *.md", unknown: 1},
		{cmd: "Remove-Item a.go -Exclude *.go", unknown: 1},
		{cmd: "Remove-Item -LiteralPath a.go -Exclude *.go", unknown: 1},
		{cmd: "Set-Content * x -Exclude q*", unknown: 1},
		{cmd: "Clear-Content * -Include *.md", unknown: 1},
		{cmd: "Move-Item *.go sub -Exclude a*", unknown: 1},
		{cmd: "Copy-Item a.go sub -Filter *.go", unknown: 1},
		// Set-Content writes every match.
		{cmd: "Set-Content q?.txt v", want: []string{"q1.txt"}},
		{cmd: "Set-Content x* v", want: []string{"x", "xy"}},
		{cmd: "Set-Content 'q[2].txt' v", want: nil},
		// Out-File, Tee-Object, Export-Csv and > take one match: none or
		// more than one write nothing, as PowerShell refuses them.
		{cmd: "'v' | Out-File x?", want: []string{"xy"}},
		{cmd: "'v' > 'q[1].txt'", want: []string{"q1.txt"}},
		{cmd: "'v' >> x?", want: []string{"xy"}},
		{cmd: "'v' | Tee-Object -FilePath x?", want: []string{"xy"}},
		{cmd: "'v' | Out-File 'q[2].txt'", want: nil},
		{cmd: "'v' | Out-File *.go", unknown: 1},
		{cmd: "'v' > x*", unknown: 1},
		// New-Item's path is literal.
		{cmd: "New-Item 'q[1].txt'", want: []string{"q[1].txt"}},
		{cmd: "New-Item 's[u]b/n.txt'", want: []string{"s[u]b/n.txt"}},
	} {
		want, unknown := tt.want, tt.unknown
		if !windows && tt.unixSet {
			want, unknown = tt.unix, tt.unixUnk
		}
		got, u := psFiles(t, tt.cmd, dir)
		if !slices.Equal(got, want) || u != unknown {
			t.Errorf("%s: %q, unknown %d; want %q, %d", tt.cmd, got, u, want, unknown)
		}
	}
}

func sortedWith(s []string, more ...string) []string {
	out := append(slices.Clone(s), more...)
	slices.Sort(out)
	return out
}

// The name Copy-Item copies a source under: . and .. are the directory's own
// name, which stele does not look up, and a destination with * or ? is no
// file it can name (#210).
func TestPowerShellCopyNames(t *testing.T) {
	dir, _ := psGlobDir(t)
	for _, tt := range []struct {
		cmd     string
		want    []string
		unknown int
	}{
		{"Copy-Item . sub", nil, 1},
		{"Copy-Item .. sub", nil, 1},
		{"Copy-Item sub/.. d2", []string{"d2"}, 0}, // not a directory: d2 is the copy
		{"Copy-Item a.go -Destination sub\\*", nil, 1},
		{"Copy-Item a.go -Destination sub\\x?", nil, 1},
		{"Move-Item a.go -Destination 's?b'", []string{"a.go"}, 1},
		{"Copy-Item a.go 'sub\\[x]'", []string{"sub/[x]"}, 0},
		{"Copy-Item a.go sub", []string{"sub/a.go"}, 0},
	} {
		got, u := psFiles(t, tt.cmd, dir)
		if !slices.Equal(got, tt.want) || u != tt.unknown {
			t.Errorf("%s: %q, unknown %d; want %q, %d", tt.cmd, got, u, tt.want, tt.unknown)
		}
	}
}

// Case: on Windows only ASCII letters fold for certain; a name whose match
// turns on another letter's case is unknown, as .NET folds some and not
// others (É matches é, the Kelvin sign does not match k).
func TestPowerShellGlobUnicodeCase(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"é.t", "k.t", "😀.t"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		cmd     string
		want    []string
		unknown int
	}{
		{"Remove-Item 'É*'", nil, 1},
		{"Remove-Item '\u212a*'", nil, 1}, // the Kelvin sign
		{"Remove-Item 'é*'", []string{"é.t"}, 0},
		// ? is one UTF-16 unit to PowerShell: an emoji is two.
		{"Remove-Item '?.t'", nil, 1},
		{"Remove-Item '*.t'", []string{"k.t", "é.t", "😀.t"}, 0},
	} {
		got, u := psFiles(t, tt.cmd, dir)
		if !slices.Equal(got, tt.want) || u != tt.unknown {
			t.Errorf("%s: %q, unknown %d; want %q, %d", tt.cmd, got, u, tt.want, tt.unknown)
		}
	}
}

func psGlobRun(command, dir string) *results {
	r := &results{seen: map[string]int{}}
	p := &psReader{res: r, vars: map[string]string{}, set: map[string]bool{}, dir: dir, dirOK: true}
	p.run(command)
	return r
}

// PowerShell's wildcards share the bash globs' budgets of directory entries
// and steps, over the whole command: past them a wildcard is unknown, and
// nothing more is read (#210). Counted, not timed (#138).
func TestPowerShellGlobBudget(t *testing.T) {
	old, oldSteps := maxGlobEntries, maxGlobSteps
	maxGlobEntries = 100
	t.Cleanup(func() { maxGlobEntries, maxGlobSteps = old, oldSteps })
	dir := t.TempDir()
	for i := range 15 {
		for j := range 15 {
			if err := os.MkdirAll(filepath.Join(dir, fmt.Sprint("d", i), fmt.Sprint("e", j)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The tree holds 15 + 225 entries: the first wildcard alone would read them all.
	const command = `Remove-Item *\*\*.xyz; Set-Content *\*\*\*.q v`
	r := psGlobRun(command, dir)
	if r.entries > maxGlobEntries+1 {
		t.Errorf("wildcards over the budget read %d entries, budget %d", r.entries, maxGlobEntries)
	}
	if got, unknown := PowerShellTargets(command, dir); len(got) != 0 || unknown != 2 {
		t.Errorf("over the budget: %v, unknown %d; want none, 2 unknown", got, unknown)
	}
	if got, unknown := PowerShellTargets(`Remove-Item d1\*`, dir); len(got) != 15 || unknown != 0 {
		t.Errorf("within the budget: %d matches, unknown %d; want 15, 0", len(got), unknown)
	}
	// However many wildcards follow, once spent nothing more is read.
	r = psGlobRun(strings.Repeat(`Remove-Item *\*; `, 50), dir)
	if r.entries > maxGlobEntries+1 || r.unknown != 50 {
		t.Errorf("50 wildcards: read %d entries, unknown %d; want at most %d, 50", r.entries, r.unknown, maxGlobEntries+1)
	}

	// An empty directory costs a step a wildcard; so does each fixed segment.
	maxGlobEntries, maxGlobSteps = old, 200
	empty := t.TempDir()
	r = psGlobRun(strings.Repeat(`Remove-Item *; `, 1000), empty)
	if r.steps > maxGlobSteps+1 || r.unknown == 0 {
		t.Errorf("1000 wildcards over an empty directory: %d steps, unknown %d; budget %d", r.steps, r.unknown, maxGlobSteps)
	}
	deep := strings.Repeat(`a\`, 300) + "*"
	r = psGlobRun("Remove-Item "+deep, empty)
	if r.steps > maxGlobSteps+1 || r.unknown != 1 {
		t.Errorf("a deep path: %d steps, unknown %d; budget %d", r.steps, r.unknown, maxGlobSteps)
	}
}

// Matching a pattern against a name compares characters, at most its length
// times the name's: a command's comparisons have a budget too, and past it a
// wildcard is unknown (#210).
func TestPowerShellGlobMatchBudget(t *testing.T) {
	dir := t.TempDir()
	for i := range 50 {
		if err := os.WriteFile(filepath.Join(dir, strings.Repeat("a", 200)+fmt.Sprint(i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The fixed text after * is tried at each place in the name: its length
	// times the name's, if unbounded.
	pattern := "*" + strings.Repeat("a", 100) + "b"
	r := psGlobRun(strings.Repeat("Remove-Item "+pattern+"; ", 20), dir)
	// Past the budget by one name's comparisons at most, each way.
	if r.matched > maxGlobMatch+3*(len(pattern)+2)*212 {
		t.Errorf("compared %d characters, budget %d", r.matched, maxGlobMatch)
	}
	if r.unknown == 0 {
		t.Error("no wildcard reported over the budget")
	}
	// An ordinary wildcard costs about the names' length.
	r = psGlobRun("Remove-Item *1", dir)
	if r.matched > 4*50*210 || len(r.out) != 5 {
		t.Errorf("*1: compared %d characters, %d targets", r.matched, len(r.out))
	}
}
