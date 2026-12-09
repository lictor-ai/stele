//go:build windows

package shell

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// hide makes dir/name hidden, as the OS has it, made as an empty file if
// it is not there, and returns its name: on Windows the same, with the
// hidden attribute.
func hide(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if _, err := os.Lstat(p); err != nil {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	u, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetFileAttributes(u, syscall.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
	return name
}
