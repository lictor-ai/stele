package scope

import "testing"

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
