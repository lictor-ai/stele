package shell

import (
	"slices"
	"strings"
	"testing"
)

// sed -i.bak, and the like, leave the backup of each file beside it (D125, #277).
// Checked against GNU sed 4.9 in Git Bash: the suffix of the last -i or
// --in-place wins, a suffix with no * is added to the file's name, each * of one
// is the file's name as it was given, and a / puts the backup in another folder
// that must exist.
func TestSedInPlaceBackup(t *testing.T) {
	dir := forRoot(t)
	for _, tt := range []struct {
		name, command string
		over          bool
		want          map[string]Kind // relative to the folder; sed -i is SedInPlace, perl -i PerlInPlace
	}{
		{"-i.bak", `sed -i.bak s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "f.bak": Create}},
		{"in a folder", `sed -i.bak s/a/b/ sub/g`, false, map[string]Kind{"sub/g": SedInPlace, "sub/g.bak": Create}},
		{"several files", `sed -i.bak s/a/b/ f g`, false, map[string]Kind{"f": SedInPlace, "f.bak": Create, "g": SedInPlace, "g.bak": Create}},
		{"the script after the file", `sed -i.bak f -e s/a/b/`, false, map[string]Kind{"f": SedInPlace, "f.bak": Create}},
		{"with -e", `sed -i.bak -e s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "f.bak": Create}},
		{"in a cluster", `sed -ni.bak s/a/b/p f`, false, map[string]Kind{"f": SedInPlace, "f.bak": Create}},
		{"-E in the cluster", `sed -Ei.orig s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "f.orig": Create}},
		{"the suffix is the rest of the cluster", `sed -ie s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "fe": Create}},
		{"a brace expansion", `sed -i{,.bak} s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "f.bak": Create}},
		{"a brace expansion with a prefix", `sed -i{.orig,.bak} s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "f.bak": Create}},
		{"--in-place=", `sed --in-place=.bak s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "f.bak": Create}},
		{"--in-place= after the script", `sed s/a/b/ --in-place=.bak f`, false, map[string]Kind{"f": SedInPlace, "f.bak": Create}},
		{"--in-place alone", `sed --in-place s/a/b/ f`, false, map[string]Kind{"f": SedInPlace}},
		{"-i alone", `sed -i s/a/b/ f`, false, map[string]Kind{"f": SedInPlace}},
		{"-i '' (BSD)", `sed -i '' s/a/b/ f`, false, map[string]Kind{"f": SedInPlace}},
		{"the last -i wins", `sed -i -i.bak s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "f.bak": Create}},
		{"a later -i has no backup", `sed -i.bak -i s/a/b/ f`, false, map[string]Kind{"f": SedInPlace}},
		{"--in-place after -i.bak", `sed -i.bak --in-place s/a/b/ f`, false, map[string]Kind{"f": SedInPlace}},
		{"a glob", `sed -i.bak s/a/b/ *.go`, false, map[string]Kind{"x.go": SedInPlace, "x.go.bak": Create, "y.go": SedInPlace, "y.go.bak": Create}},
		{"a glob that matches nothing makes no backup", `sed -i.bak s/a/b/ *.zip`, false, map[string]Kind{}},
		{"-i'*' is no backup", `sed -i'*' s/a/b/ f`, false, map[string]Kind{"f": SedInPlace}},
		{"--in-place=* is no backup", `sed --in-place='*' s/a/b/ f`, false, map[string]Kind{"f": SedInPlace}},
		{"not in place", `sed -n s/a/b/p f`, false, nil},
		{"a loop", `for f in x.go y.go; do sed -i.bak s/a/b/ "$f"; done`, false, map[string]Kind{"x.go": SedInPlace, "x.go.bak": Create, "y.go": SedInPlace, "y.go.bak": Create}},
		// A suffix with a * or a /.
		{"a prefix", `sed -i'bk_*' s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "bk_f": Create}},
		{"a folder", `sed -i'bk/*' s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "bk/f": Create}},
		{"a folder and a suffix", `sed -i'bk/*.o' s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "bk/f.o": Create}},
		{"two asterisks", `sed -i'*.o*' s/a/b/ f`, false, map[string]Kind{"f": SedInPlace, "f.of": Create}},
		{"a folder, a file in a folder: the rule is not certain", `sed -i'bk/*' s/a/b/ sub/g`, true, map[string]Kind{"sub/g": SedInPlace, "bk/sub/g": Create}},
		{"a folder, a glob: not read", `sed -i'bk/*' s/a/b/ *.go`, true, map[string]Kind{"x.go": SedInPlace, "y.go": SedInPlace}},
		// perl.
		{"perl -pi.bak", `perl -pi.bak -e s/a/b/ f`, false, map[string]Kind{"f": PerlInPlace, "f.bak": Create}},
		{"perl -i.bak", `perl -i.bak -pe s/a/b/ f`, false, map[string]Kind{"f": PerlInPlace, "f.bak": Create}},
		{"perl -i", `perl -pi -e s/a/b/ f`, false, map[string]Kind{"f": PerlInPlace}},
		{"perl, a glob", `perl -pi.bak -e s/a/b/ *.go`, false, map[string]Kind{"x.go": PerlInPlace, "x.go.bak": Create, "y.go": PerlInPlace, "y.go.bak": Create}},
		{"perl, a * in the extension asks", `perl -pi'orig_*' -e s/a/b/ f`, true, map[string]Kind{"f": PerlInPlace}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := Read(tt.command, dir)
			got := map[string]Kind{}
			for i, rel := range rels(t, r, dir) {
				got[rel] = r.Targets[i].Kind
			}
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v)", r.Over, tt.over, got)
			}
			if len(got) == 0 && len(tt.want) == 0 {
				return
			}
			if tt.want != nil && len(tt.want) == 0 {
				for p := range got { // an unmatched pattern is kept as written on Linux: no backup of it
					if strings.HasSuffix(p, ".bak") {
						t.Errorf("a backup of nothing: %v", got)
					}
				}
				return
			}
			for p, k := range tt.want {
				if gk, ok := got[p]; !ok || gk != k {
					t.Errorf("target %s: got %v (%v), want kind %v; all: %v", p, ok, gk, k, got)
				}
			}
			if !tt.over && len(got) != len(tt.want) {
				t.Errorf("targets %v, want %v", got, tt.want)
			}
		})
	}
}

// <( ) and >( ) inside a brace group: bash runs the substitution and the word is
// /dev/fd/N, which is no file (D125, #277).
func TestProcessSubstitutionInBraces(t *testing.T) {
	dir := forRoot(t)
	for _, tt := range []struct {
		name, command string
		want          []string
	}{
		{"an alternative", `touch {a,<(echo b)}`, []string{"a"}},
		{"an output one", `touch {a,>(cat)}`, []string{"a"}},
		{"in the middle", `touch {a,<(echo b),c}`, []string{"a", "c"}},
		{"only substitutions", `touch {<(true),<(true)}`, nil},
		{"a write inside it is read", `touch {a,<(echo > made)}`, []string{"made", "a"}},
		{"a redirection", `echo {a,<(true)} > out`, []string{"out"}},
		{"a copy", `cp {a,<(echo b)} dst/`, []string{"dst"}},
		{"after a word", `touch x{a,>(cat)}y`, []string{"xay", "x/dev/fd/63y"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if tt.want == nil {
				tt.want = []string{}
			}
			if len(got) != len(tt.want) {
				t.Errorf("targets %v, want %v", got, tt.want)
				return
			}
			for _, w := range tt.want {
				if !slices.Contains(got, w) {
					t.Errorf("targets %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// Only an IFS assignment in effect where a glob is expanded makes it ask: the
// mention of IFS, a read with IFS set for it alone, a function that does not run
// yet do not (D125, #277).
func TestGlobAndIFSInEffect(t *testing.T) {
	dir := forRoot(t)
	for _, tt := range []struct {
		name, command string
		over          bool
	}{
		{"the while IFS= read idiom", `while IFS= read -r l; do echo "$l"; done < list; touch *.go`, false},
		{"IFS= read -r", `IFS= read -r l < list; touch *.go`, false},
		{"IFS=: read", `IFS=: read a b < list; touch *.go`, false},
		{"the glob in the loop", `while IFS= read -r l; do touch *.go; done < list`, false},
		{"the word IFS in a string", `echo "IFS"; touch *.go`, false},
		{"a glob before the assignment", `touch *.go; IFS=:`, false},
		{"IFS set in a subshell", `(IFS=:); touch *.go`, false},
		{"IFS set in $(…)", `x=$(IFS=:; echo); touch *.go`, false},
		{"IFS to its default", `IFS=$' \t\n'; touch *.go`, false},
		{"a local IFS", `f() { local IFS=:; }; f; touch *.go`, false},
		{"IFS set", `IFS=:; touch *.go`, true},
		{"IFS emptied", `IFS=; touch *.go`, true},
		{"IFS unset after", `IFS=:; unset IFS; touch *.go`, true},
		{"IFS set before the loop", `IFS=:; for i in 1 2; do touch *.go; done`, true},
		{"IFS set in a function that ran", `f() { IFS=:; }; f; touch *.go`, true},
		{"IFS set in the loop, after the glob", `for i in 1 2; do touch *.go; IFS=:; done`, true},
		{"IFS set in the loop, before the glob", `for i in 1 2; do IFS=:; touch *.go; done`, true},
		{"IFS read into", `read IFS; touch *.go`, true},
		{"a source", `. ./x.sh; touch *.go`, true},
		{"a name an expansion builds", `eval "$n=x"; touch *.go`, true},
		{"BASH_ENV in the command", `BASH_ENV=/x bash -c 'touch *.go'`, true},
		{"IFS set in a nested shell, read there", `bash -c 'IFS=:; touch *.go'`, true},
		{"a nested shell is not known to start without it", `IFS=:; bash -c 'touch *.go'`, true},
		{"GLOBIGNORE", `GLOBIGNORE=x.go; touch *.go`, true},
		{"shopt", `shopt -s nullglob; touch *.go`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := Read(tt.command, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v, unknown %d)", r.Over, tt.over, rels(t, r, dir), r.Unknown)
			}
			if !tt.over {
				for _, want := range []string{"x.go", "y.go"} {
					if !slices.Contains(rels(t, r, dir), want) {
						t.Errorf("targets %v lack %s", rels(t, r, dir), want)
					}
				}
			}
		})
	}
}
