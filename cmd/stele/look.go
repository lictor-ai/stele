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
	clean map[string]bool           // walks up to a root known to find nothing from a folder: plain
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
// in all. A Write, or a command with a few targets, makes some tens; a
// folder walked costs about four calls a level, once a call, so a file some
// 500 levels deep, or 64 in as many folders 420 deep, is past them. At the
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
	d.clean = map[string]bool{}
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

func stat(p string) (os.FileInfo, error) {
	if view == nil {
		return os.Stat(p)
	}
	// What Lstat finds of a path that is no link, or is not there, is what
	// Stat finds: one look serves both.
	info, err := lstat(p)
	if errors.Is(err, safefile.ErrStop) || errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return info, err
	}
	return view.look('s', p, os.Stat)
}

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

// resolve is safefile.Resolve, through the hook call's view. A file whose
// folder leads nowhere else leads elsewhere only when it is a link itself,
// and one below a folder that is not there only when that folder does: the
// folders' answers are kept, so files in one deep folder walk it once.
func resolve(file string) (string, bool) {
	if view == nil {
		return safefile.Resolve(file)
	}
	if r, ok := view.ends[file]; ok {
		return r.to, r.ok
	}
	to, ok := resolveNew(file)
	if !view.spent {
		view.ends[file] = resolvedTarget{to, ok}
	}
	return to, ok
}

func resolveNew(file string) (string, bool) {
	full := func() (string, bool) { return safefile.ResolveWith(file, lstat, readlink) }
	dir := filepath.Dir(file)
	if dir == file || !filepath.IsAbs(file) || file != filepath.Clean(file) {
		return full()
	}
	if t := existing(dir); t != dir {
		// Resolve stops at the first missing folder, m, as it does for m.
		i := len(t)
		if !strings.HasSuffix(t, string(filepath.Separator)) {
			i++
		}
		m := file
		if j := strings.IndexByte(file[i:], filepath.Separator); j >= 0 {
			m = file[:i+j]
		}
		if r, ok := resolve(m); ok && r == m {
			return file, true
		}
		return full()
	}
	if r, ok := resolve(dir); !ok || r != dir {
		return full()
	}
	info, err := lstat(file)
	switch {
	case errors.Is(err, safefile.ErrStop):
		return "", false
	case err == nil && info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0:
		return full()
	}
	return file, true
}

// plainUp walks from d up to root, stopping at root or the top, and reports
// whether hit holds for a folder on the way. With a view, the folders a walk
// found nothing in are kept under kind and root, and a later walk stops at
// them: files in one deep folder walk it once. hit may answer d, where the
// walk starts, otherwise than the folders above it, as inGit does for the
// file itself: d is always asked, and only the folders above it are taken
// from what earlier walks kept. A folder found nothing in as d finds nothing
// above another d either.
func plainUp(kind, root, d string, hit func(string) bool) bool {
	var key func(string) string
	if view != nil {
		pre := kind + "\x00" + root + "\x00"
		key = func(d string) string { return pre + d }
	}
	var walked []string
	for start := d; !spent(); d = filepath.Dir(d) {
		if key != nil && d != start && view.clean[key(d)] {
			break
		}
		if hit(d) {
			return true
		}
		walked = append(walked, d)
		if d == root || filepath.Dir(d) == d {
			break
		}
	}
	if key != nil && !view.spent {
		for _, w := range walked {
			view.clean[key(w)] = true
		}
	}
	return false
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
