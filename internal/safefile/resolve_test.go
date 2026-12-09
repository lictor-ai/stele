package safefile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The junction cases need a process to make the junction, and nothing on the
// hook's path starts one: they are in internal/toolpath's tests.

func TestResolvePlainPath(t *testing.T) {
	plain := filepath.Join(t.TempDir(), "a", "b.txt")
	if got, ok := Resolve(plain); !ok || got != plain {
		t.Errorf("Resolve(%s) = %q, %v", plain, got, ok)
	}
}

// sameDir reports whether got is want itself, not a link to it: got is not
// followed. Text cannot tell, as a temp directory can be spelled with an 8.3
// short name on one side and the long name on the other.
func sameDir(t *testing.T, got, want string) bool {
	t.Helper()
	a, err := os.Lstat(got)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Stat(want)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(a, b)
}

func TestResolveSymlink(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(out, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if sameDir(t, link, out) {
		t.Fatal("sameDir followed the link: it could not tell Resolve did nothing")
	}
	rest := filepath.Join("new", "c.txt")
	got, ok := Resolve(filepath.Join(link, rest))
	base, found := strings.CutSuffix(got, string(filepath.Separator)+rest)
	if !ok || !found || !sameDir(t, base, out) {
		t.Errorf("through a link = %q, %v, want %s below %s", got, ok, rest, out)
	}
}

func TestResolveSymlinkLoop(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if err := os.Symlink(b, a); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if err := os.Symlink(a, b); err != nil {
		t.Fatal(err)
	}
	if got, ok := Resolve(a); ok {
		t.Errorf("Resolve = %q, want it to give up", got)
	}
}

// countLstat is os.Lstat, counting its calls in n.
func countLstat(n *int) func(string) (os.FileInfo, error) {
	return func(p string) (os.FileInfo, error) {
		*n++
		return os.Lstat(p)
	}
}

// depth is the number of names in an absolute path.
func depth(p string) int {
	return strings.Count(strings.TrimSuffix(p[len(filepath.VolumeName(p)):], string(filepath.Separator)), string(filepath.Separator))
}

// A path that does not exist is looked at down to its first missing part, not
// to its end: nothing below it is a link (#209).
func TestResolveStopsAtMissing(t *testing.T) {
	dir := t.TempDir()
	deep := filepath.Join(dir, strings.Repeat("a"+string(filepath.Separator), 500)+"f.txt")
	n := 0
	got, ok := ResolveWith(deep, countLstat(&n), os.Readlink)
	if !ok || got != deep {
		t.Errorf("ResolveWith = %q, %v; want %s", got, ok, deep)
	}
	if want := depth(dir) + 1; n != want {
		t.Errorf("looked %d times, want %d: the parts of the directory and its first missing one", n, want)
	}
}

// A link above the missing part is still followed: the parts above it are
// all looked at.
func TestResolveSymlinkAboveMissing(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "x", "y"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "x", "y", "link")
	if err := os.Symlink(out, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	rest := filepath.Join("no", "such", "c.txt")
	got, ok := Resolve(filepath.Join(link, rest))
	base, found := strings.CutSuffix(got, string(filepath.Separator)+rest)
	if !ok || !found || !sameDir(t, base, out) {
		t.Errorf("through a link = %q, %v, want %s below %s", got, ok, rest, out)
	}
}

// Past a missing name Windows may read another way, the walk goes on: a
// directory "a " can exist below one where "a" does not.
func TestResolveGoesOnPastOddNames(t *testing.T) {
	old := windows
	windows = true
	t.Cleanup(func() { windows = old })
	dir := t.TempDir()
	for _, odd := range []string{"a.", "a ", "nul", "com1.txt", "a:b"} {
		p := filepath.Join(dir, odd, "b", "c")
		n := 0
		if _, ok := ResolveWith(p, countLstat(&n), os.Readlink); !ok {
			t.Errorf("%q: not resolved", odd)
		}
		if want := depth(dir) + 3; n != want {
			t.Errorf("%q: looked %d times, want %d", odd, n, want)
		}
	}
}

// A look that returns ErrStop ends the walk: it cannot tell.
func TestResolveStop(t *testing.T) {
	n := 0
	stop := func(p string) (os.FileInfo, error) {
		if n++; n > 2 {
			return nil, ErrStop
		}
		return os.Lstat(p)
	}
	dir := t.TempDir()
	if got, ok := ResolveWith(filepath.Join(dir, "f"), stop, os.Readlink); ok || n != 3 {
		t.Errorf("ResolveWith = %q, %v after %d looks; want it to give up at the third", got, ok, n)
	}
}

func TestPlain(t *testing.T) {
	old := windows
	t.Cleanup(func() { windows = old })
	for name, want := range map[string]bool{"a": true, "a.txt": true, "...x": true, "console": true, "a.": false, "a ": false,
		"NUL": false, "nul.txt": false, "Con .x": false, "LPT1": false, "COM9.go": false, "a:b": false, "": false} {
		windows = true
		if got := Plain(name); got != want {
			t.Errorf("Plain(%q) on Windows = %v, want %v", name, got, want)
		}
		windows = false
		if !Plain(name) {
			t.Errorf("Plain(%q) elsewhere = false", name)
		}
	}
}
