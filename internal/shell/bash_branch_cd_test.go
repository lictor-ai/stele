package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A cd in a branch that may not run leaves the folder as the join of what the
// branches did: the commands after it are placed in each folder it may be in,
// and ask when one is not known, or past maxCands (D111, #253).
func TestBashBranchCd(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		name, command string
		over          bool
		want          []string // the targets, relative to the folder the command starts in
	}{
		// The inputs of the issue.
		{"if, test", `if [ -d exists ]; then cd exists; fi; echo > f`, false, []string{"exists/f", "f"}},
		{"if, newlines", "if [ -n \"$c\" ]; then\n  cd exists\nfi\necho > x.go", false, []string{"exists/x.go", "x.go"}},
		{"if, cd ..", `cd exists; if [ -n "$c" ]; then cd ..; fi; echo > x.go`, false, []string{"x.go", "exists/x.go"}},
		{"if, else, one may not run", `if [ -n "$c" ]; then cd exists; else echo no; fi; echo > f`, false, []string{"exists/f", "f"}},
		{"if, else, both cd", `if [ -n "$c" ]; then cd exists; else cd docs; fi; echo > f`, false, []string{"exists/f", "docs/f"}},
		{"elif", `if a; then cd exists; elif b; then cd docs; fi; echo > f`, false, []string{"exists/f", "docs/f", "f"}},
		{"elif, else", `if a; then cd exists; elif b; then cd docs; else cd internal; fi; echo > f`, false, []string{"exists/f", "docs/f", "internal/f"}},
		{"else only", `if a; then echo hi; else cd exists; fi; echo > f`, false, []string{"f", "exists/f"}},
		{"nested if", `if a; then if b; then cd exists; fi; fi; echo > f`, false, []string{"f", "exists/f"}},
		{"a group in an if", `if a; then { cd exists; }; fi; echo > f`, false, []string{"f", "exists/f"}},
		{"an and list in an if", `if a; then true && cd exists; fi; echo > f`, false, []string{"f", "exists/f"}},
		{"an if in an and list", `true && if a; then cd exists; fi; echo > f`, false, []string{"f", "exists/f"}},
		{"after it, a later cd", `if a; then cd exists; fi; cd internal; echo > f`, false, []string{"exists/internal/f", "internal/f"}},
		{"after it, a full path", `if a; then cd exists; fi; echo > {ROOT}/a.go`, false, []string{"a.go"}},
		{"if, then-branch commands too", `if a; then cd exists; echo > g; fi; echo > f`, false, []string{"exists/g", "exists/f", "f"}},
		{"else-branch commands", `if a; then cd exists; else echo > g; fi; echo > f`, false, []string{"g", "exists/f", "f"}},

		// The cd as the condition: the branch runs only when it went.
		{"cd as the condition", `if cd exists; then echo > g; fi; echo > f`, false, []string{"exists/g", "exists/f", "f"}},
		{"cd as the condition, else", `if cd exists; then echo > g; else echo > h; fi; echo > f`, false, []string{"exists/g", "exists/h", "h", "exists/f", "f"}},
		{"negated cd, exit", `if ! cd exists; then exit 1; fi; echo > f`, false, []string{"exists/f", "f"}},

		// A branch that exits does not go on.
		{"exit in the branch", `if a; then cd exists; exit 1; fi; echo > f`, false, []string{"f"}},
		{"exit in the other branch", `if a; then cd exists; else exit 1; fi; echo > f`, false, []string{"exists/f"}},
		{"return in a function", `f() { if a; then cd exists; return 1; fi; echo > g; }; echo > f`, false, []string{"f", "g"}},
		{"exit after an or: may not run", `if a; then cd exists; b || exit 1; fi; echo > f`, false, []string{"exists/f", "f"}},

		// The folder is the same in every way: known.
		{"same cd in both", `if a; then cd exists; else cd exists; fi; echo > f`, false, []string{"exists/f"}},
		{"a full path in both", `if a; then cd {ROOT}/exists; else cd {ROOT}/exists; fi; echo > f`, false, []string{"exists/f"}},
		{"cd and back", `if a; then cd exists; cd ..; fi; echo > f`, false, []string{"f"}},
		{"a cd to . ", `if a; then cd .; fi; echo > f`, false, []string{"f"}},

		// case.
		{"case, arms", `case $x in a) cd exists;; b) cd docs;; esac; echo > f`, false, []string{"exists/f", "docs/f", "f"}},
		{"case, default", `case $x in a) cd exists;; *) cd docs;; esac; echo > f`, false, []string{"exists/f", "docs/f"}},
		{"case, no ;; at the end", `case $x in a) cd exists;; *) cd docs ;esac; echo > f`, false, []string{"exists/f", "docs/f"}},
		{"case, one arm cd", `case $x in a) cd exists;; *) echo hi;; esac; echo > f`, false, []string{"exists/f", "f"}},
		{"case, same in all", `case $x in a) cd exists;; *) cd exists;; esac; echo > f`, false, []string{"exists/f"}},
		{"case, an arm exits", `case $x in a) cd exists; exit;; *) echo hi;; esac; echo > f`, false, []string{"f"}},
		{"case, fall through", `case $x in a) cd exists;& *) echo > g;; esac; echo > f`, false, []string{"g", "exists/g", "exists/f", "f"}},
		{"case, fall through, the write in the next arm", `case x in x) cd exists;& *) echo > internal/x.go;; esac`, false, []string{"internal/x.go", "exists/internal/x.go"}},
		{"case, ;;&, the write in the next arm", `case x in x) cd exists;;& *) echo > internal/x.go;; esac`, false, []string{"internal/x.go", "exists/internal/x.go"}},
		{"case, ;;&, then after", `case x in x) cd exists;;& *) echo hi;; esac; echo > f`, false, []string{"exists/f", "f"}},
		{"case, fall through, no cd", `case x in x) echo hi;& *) echo > internal/x.go;; esac`, false, []string{"internal/x.go"}},

		// Loops: zero or more times.
		{"for, a full path", `for d in a b; do cd {ROOT}/exists; done; echo > f`, true, []string{"exists/f", "f"}},
		{"while, a full path", `while a; do cd {ROOT}/exists; done; echo > f`, true, []string{"exists/f", "f"}},
		{"for, there and back", `for d in a b; do cd exists; make; cd ..; done; echo > f`, false, []string{"f"}},
		{"for, relative, once past", `for d in a b; do cd exists; done; echo > f`, true, nil}, // the second pass cd's from exists, which has no exists: the folder is lost
		{"while, relative", `while a; do cd ..; done; echo > f`, true, []string{"../f", "f"}},
		{"for, exit in the body", `for d in a b; do cd exists; exit; done; echo > f`, false, []string{"f"}},
		{"for, break after the cd", `for d in a; do cd {ROOT}/exists; break; done; echo > f`, true, []string{"exists/f", "f"}},
		{"for, an absolute cd in an if", `for d in a; do if b; then cd {ROOT}/exists; break; fi; done; echo > f`, true, []string{"exists/f", "f"}},
		{"for, a write before an absolute cd", `for i in 1 2; do echo > f; cd {ROOT}/docs; done`, true, []string{"f", "docs/f"}},
		{"while true, a write before an absolute cd", `while true; do echo > f; cd {ROOT}/docs; done`, true, []string{"f"}},
		{"for ((…)), a write before an absolute cd", `for ((i=0; i<2; i++)); do echo > f; cd {ROOT}/docs; done`, true, []string{"f"}},
		{"for, an absolute cd in an if", `for i in 1 2; do echo > f; if a; then cd {ROOT}/docs; fi; done`, true, []string{"f", "docs/f"}},
		{"for, return after a cd", `f() { for i in 1 2; do cd {ROOT}/docs; return; done; }; echo > g`, true, []string{"g"}},
		{"a break in a function leaves the caller's loop only in some shells", `f() { break; }; for i in 1 2; do cd exists; f; cd ..; done; echo > x`, false, []string{"x"}},
		{"a loop piped to head runs in a subshell", `for i in 1 2; do cd exists; echo; cd ..; done | head -1; echo > x`, false, []string{"x"}},
		{"for, an absolute cd to the folder it began in", `for i in 1 2; do echo > f; cd {ROOT}; done`, false, []string{"f"}},
		{"for, continue in another folder", `for d in a; do cd {ROOT}/exists; if b; then continue; fi; done; echo > f`, true, []string{"exists/f", "f"}},

		// No cd: nothing asks, nothing changes.
		{"no cd in the branch", `if a; then echo hi; fi; echo > f`, false, []string{"f"}},
		{"no cd, else", `if a; then echo > g; else echo > h; fi; echo > f`, false, []string{"g", "h", "f"}},
		{"no cd in a loop", `for d in a b; do echo hi; done; echo > f`, false, []string{"f"}},
		{"no cd in a case", `case $x in a) echo hi;; esac; echo > f`, false, []string{"f"}},
		{"a subshell in a branch", `if a; then (cd exists); fi; echo > f`, false, []string{"f"}},
		{"a function in a branch", `if a; then f() { cd exists; }; fi; echo > f`, false, []string{"f"}},
		{"a cd before the if", `cd exists; if a; then echo hi; fi; echo > f`, false, []string{"exists/f"}},

		// Not known, or too many: it asks.
		{"cd to a variable", `if a; then cd "$D"; fi; echo > f`, true, nil},
		{"cd -", `if a; then cd -; fi; echo > f`, true, nil},
		{"popd", `if a; then cd exists; fi; popd; echo > f`, true, nil},
		{"missing folder", `if a; then cd nonexist; fi; echo > f`, true, nil},
		{"$PWD", `if a; then cd exists; fi; echo > $PWD/f`, true, nil},
		{"a full path after an unknown one", `if a; then cd "$D"; fi; echo > {ROOT}/a.go`, false, []string{"a.go"}},
		{"no relative target", `if a; then cd "$D"; fi; echo hi`, false, []string{}},
		{"past the cap", `if a; then cd exists; fi; if b; then cd ..; fi; if c; then cd exists; fi; echo > f`, true, nil},
		{"two ifs", `if a; then cd exists; fi; if b; then cd ..; fi; echo > f`, false, []string{"f", "exists/f", "../f"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := andOrRoot(t)
			command := strings.ReplaceAll(tt.command, "{ROOT}", filepath.ToSlash(dir))
			for _, f := range []string{"a.txt", filepath.Join("exists", "a.txt")} {
				if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			r := Read(command, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v, unknown %d)", r.Over, tt.over, rels(t, r, dir), r.Unknown)
			}
			got := rels(t, r, dir)
			if tt.over && tt.want == nil {
				for _, g := range got {
					if g == "f" || strings.HasSuffix(g, "/f") {
						t.Errorf("an ask placed a target in a folder that is not known: %v", got)
					}
				}
				return
			}
			slices.Sort(got)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) && !(len(got) == 0 && len(want) == 0) {
				t.Errorf("targets %v, want %v", got, want)
			}
		})
	}
}
