package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A formatter that rewrites a folder may rewrite any file in it, so a scoped
// rule that can reach the folder stops it once (D127).
func TestHookFormatFolder(t *testing.T) {
	root := project(t, hookRules)
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, command, cwd string
		deny               bool
	}{
		{"gofmt on the project folder", "gofmt -w .", root, true},
		{"gofmt, no write flag", "gofmt -l .", root, false},
		{"gofmt on a file a rule covers", "gofmt -w a.go", root, true},
		{"cargo fmt checks only", "cargo fmt --check", root, false},
		{"black on a folder", "black docs", root, true},
		{"a formatter outside any project", "gofmt -w .", os.TempDir(), false},
	} {
		prompt := "p-" + c.name
		if o, out := hook(t, bash(c.command, c.cwd, prompt, "")); denied(o) != c.deny {
			t.Errorf("%s: denied = %v, want %v: %s", c.name, denied(o), c.deny, out)
		}
	}
}
