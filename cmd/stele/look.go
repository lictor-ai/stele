package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/lictor-ai/stele/internal/safefile"
)

// disk is the file system as one hook call looks at it (#209). Each target a
// command names has its project found, its links followed and stele's own
// files looked for, every level of its path a call or more: a 4 KiB path is
// 2,000 levels, and 64 targets of one took 90 s on Windows. So each path is
// looked at once a call, a directory that is not there is found by halves
// and nothing below it looked at, and the looks are bounded: past maxCalls
// calls to the file system, or maxSteps looks in all, cached ones too, every
// look fails with safefile.ErrStop. The hook then cannot tell what a target
// is, and treats it as it may be one of stele's own: it asks.
type disk struct {
	infos map[string]looked         // by kind and path: 'l' Lstat, 's' Stat
	links map[string]linkRead       // Readlink by path
	tops  map[string]string         // existing's answers
	roots map[string]rootFound      // walkUp's answers, by names and directory
	gits  map[string]bool           // holdsGit's answers
	ends  map[string]resolvedTarget // resolve's answers
	calls int                       // calls to the file system
	steps int                       // looks, cached ones too
	spent bool
}

type looked struct {
	info os.FileInfo
	err  error
}

type linkRead struct {
	to  string
	err error
}

type rootFound struct {
	dir string
	ok  bool
}

type resolvedTarget struct {
	to string
	ok bool
}

// maxCalls caps a hook call's calls to the file system, and maxSteps its looks
// in all. A Write, or a command with a few targets, makes some tens; 64
// targets in as many folders of a deep project, about a thousand. At the
// 180 µs a look at a 4 KiB path takes on Windows, maxCalls is about 0.4 s.
// Tests lower them.
var (
	maxCalls = 2048
	maxSteps = 1 << 16
)

// view is the hook call's disk; nil outside one, where every look goes to
// the file system.
var view *disk

// newView makes a hook call's view; tests watch what it spends.
var newView = newDisk

func newDisk() *disk {
	d := &disk{}
	d.forget()
	return d
}

// forget drops what d has seen, keeping what it has spent: the hook writes
// .stele/ and the rules file between the decisions of one call.
func (d *disk) forget() {
	if d == nil {
		return
	}
	d.infos, d.links, d.tops = map[string]looked{}, map[string]linkRead{}, map[string]string{}
	d.roots, d.gits, d.ends = map[string]rootFound{}, map[string]bool{}, map[string]resolvedTarget{}
}

// step counts one look; it reports false once the looks are spent.
func (d *disk) step() bool {
	if d.spent {
		return false
	}
	if d.steps++; d.steps > maxSteps {
		d.spent = true
	}
	return !d.spent
}

// call counts one call to the file system; it reports false once they are
// spent.
func (d *disk) call() bool {
	if d.spent {
		return false
	}
	if d.calls++; d.calls > maxCalls {
		d.spent = true
	}
	return !d.spent
}

// spent reports whether the hook call's looks are spent: what it found
// since may be wrong.
func spent() bool { return view != nil && view.spent }

func (d *disk) look(kind byte, p string, f func(string) (os.FileInfo, error)) (os.FileInfo, error) {
	if d == nil {
		return f(p)
	}
	if !d.step() {
		return nil, safefile.ErrStop
	}
	key := string(kind) + p
	if l, ok := d.infos[key]; ok {
		return l.info, l.err
	}
	if !d.call() {
		return nil, safefile.ErrStop
	}
	info, err := f(p)
	d.infos[key] = looked{info, err}
	return info, err
}

// lstat and stat are os.Lstat and os.Stat, through the hook call's view.
func lstat(p string) (os.FileInfo, error) { return view.look('l', p, os.Lstat) }
func stat(p string) (os.FileInfo, error)  { return view.look('s', p, os.Stat) }

// readlink is os.Readlink, through the hook call's view.
func readlink(p string) (string, error) {
	d := view
	if d == nil {
		return os.Readlink(p)
	}
	if !d.step() {
		return "", safefile.ErrStop
	}
	if l, ok := d.links[p]; ok {
		return l.to, l.err
	}
	if !d.call() {
		return "", safefile.ErrStop
	}
	to, err := os.Readlink(p)
	d.links[p] = linkRead{to, err}
	return to, err
}

// spend counts n calls to the file system made outside the view, as reading
// a file is; it reports false once they are spent.
func spend(n int) bool {
	if view == nil {
		return true
	}
	for range n {
		if !view.step() || !view.call() {
			return false
		}
	}
	return true
}

// resolve is safefile.Resolve, through the hook call's view.
func resolve(file string) (string, bool) {
	if view == nil {
		return safefile.Resolve(file)
	}
	if r, ok := view.ends[file]; ok {
		return r.to, r.ok
	}
	to, ok := safefile.ResolveWith(file, lstat, readlink)
	if !view.spent {
		view.ends[file] = resolvedTarget{to, ok}
	}
	return to, ok
}

// existing returns the deepest of dir, an absolute clean path, and the
// directories above it that may exist. Below it nothing does: a path that is
// not there has nothing below it, when its names are plain (safefile.Plain).
// The first one missing is found by halves, a few looks for the 2,000 levels
// of a 4 KiB path; dir itself is looked at first, as it is usually there.
func existing(dir string) string {
	if view != nil {
		if t, ok := view.tops[dir]; ok {
			return t
		}
	}
	t := firstMissing(dir)
	if view != nil && !view.spent {
		view.tops[dir] = t
	}
	return t
}

func firstMissing(dir string) string {
	vol := filepath.VolumeName(dir)
	top := len(vol) + 1
	if !filepath.IsAbs(dir) || len(dir) <= top {
		return dir
	}
	// The end of each level, as long as the names are plain.
	var ends []int
	for start := top; start <= len(dir); {
		end := strings.IndexByte(dir[start:], filepath.Separator)
		if end < 0 {
			end = len(dir)
		} else {
			end += start
		}
		if !safefile.Plain(dir[start:end]) {
			break
		}
		ends = append(ends, end)
		start = end + 1
	}
	missing := func(i int) bool {
		_, err := lstat(dir[:ends[i]])
		return errors.Is(err, fs.ErrNotExist)
	}
	n := len(ends)
	if n == 0 || n == strings.Count(dir[top:], string(filepath.Separator))+1 && !missing(n-1) {
		return dir
	}
	lo, hi := 0, n
	for lo < hi {
		if mid := (lo + hi) / 2; missing(mid) {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	switch {
	case lo == n:
		return dir // found missing only below a name that is not plain
	case lo == 0:
		return dir[:top]
	}
	return dir[:ends[lo-1]]
}

// lowest returns where a walk up from file, under root, need start: file,
// or when its directory is not there, the deepest directory above it that may
// be. root is there.
func lowest(root, file string) string {
	dir := filepath.Dir(file)
	t := existing(dir)
	if t == dir || len(t) < len(root) {
		return file
	}
	return t
}
