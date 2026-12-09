//go:build !windows

package shell

import (
	"os"
	"path/filepath"
	"testing"
)

// hide makes dir/name hidden, as the OS has it, made as an empty file if
// it is not there, and returns its name: on Unix a name starting with a dot.
func hide(t *testing.T, dir, name string) string {
	t.Helper()
	p, h := filepath.Join(dir, name), filepath.Join(dir, "."+name)
	if _, err := os.Lstat(p); err == nil {
		if err := os.Rename(p, h); err != nil {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(h, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return "." + name
}
