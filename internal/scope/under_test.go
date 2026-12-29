package scope

import (
	"path"
	"testing"
)

// Whatever rule applies to a file also applies under each folder the file is
// in: an exclusion drops a folder only with everything below it (D127).
func TestAppliesUnderHoldsWhatAppliesHolds(t *testing.T) {
	caseSensitive(t)
	includes := []string{"", "**/*.go", "*.go", "gen*/**", "internal/**", "a/b/*.go"}
	excludes := []string{"", "!.*", "!gen*", "!**/internal", "!internal", "!internal/", "!internal/**", "!**/gen/**", "!a/b", "!a/*", "!*.go", "!**", "!a/**/z"}
	files := []string{"x.go", ".h", "gen.go", "generics/a.go", "internal/x.go", "internal/internal/y.go", "a/b/c.go", "a/gen/c.go", "a/b/z", "b/internal/x.go"}
	for _, in := range includes {
		for _, ex1 := range excludes {
			for _, ex2 := range excludes {
				var patterns []string
				for _, p := range []string{in, ex1, ex2} {
					if p != "" {
						patterns = append(patterns, p)
					}
				}
				for _, f := range files {
					if !Applies(patterns, f) {
						continue
					}
					for dir := path.Dir(f); ; dir = path.Dir(dir) {
						if dir == "." {
							dir = ""
						}
						if !AppliesUnder(patterns, dir) {
							t.Fatalf("%q applies to %s but not under %q", patterns, f, dir)
						}
						if dir == "" {
							break
						}
					}
				}
			}
		}
	}
	// A folder excluded with all it holds is still dropped.
	for _, c := range []struct{ ex, dir string }{{"!vendor/**", "vendor"}, {"!vendor/", "vendor/x"}, {"!**/gen/**", "a/gen"}, {"!**", "a"}} {
		if AppliesUnder([]string{"**/*.go", c.ex}, c.dir) {
			t.Errorf("%s does not drop %q", c.ex, c.dir)
		}
	}
}

// A folder a formatter rewrites may hold any file: AppliesUnder says whether a
// rule's scope can reach one (D127).
func TestAppliesUnder(t *testing.T) {
	caseSensitive(t)
	for _, c := range []struct {
		name     string
		patterns []string
		dir      string
		want     bool
	}{
		{"every go file, from the root", []string{"**/*.go"}, "", true},
		{"every go file, in a folder", []string{"**/*.go"}, "internal/db", true},
		{"a name at any depth", []string{"*.go"}, "src", true},
		{"a folder the pattern is in", []string{"internal/db/**"}, "internal", true},
		{"the folder itself", []string{"internal/db/**"}, "internal/db", true},
		{"below the pattern", []string{"internal/db/**"}, "internal/db/x", true},
		{"a sibling folder", []string{"internal/db/**"}, "cmd", false},
		{"a file of the root, from the root", []string{"main.go"}, "", true},
		{"a rooted file, from another folder", []string{"/main.go"}, "cmd", false},
		{"a path of files, from its parent", []string{"web/src/*.ts"}, "web", true},
		{"a path of files, from a stranger", []string{"web/src/*.ts"}, "api", false},
		{"a folder pattern", []string{"docs/"}, "docs", true},
		{"no scope", nil, "cmd", true},
		{"only exclusions", []string{"!vendor/**"}, "cmd", true},
		{"the folder is excluded", []string{"**/*.go", "!vendor/**"}, "vendor", false},
		{"a brace", []string{"{cmd,internal}/**"}, "cmd", true},
		{"a brace, other", []string{"{cmd,internal}/**"}, "web", false},
	} {
		if got := AppliesUnder(c.patterns, c.dir); got != c.want {
			t.Errorf("%s: AppliesUnder(%q, %q) = %v, want %v", c.name, c.patterns, c.dir, got, c.want)
		}
	}
}
