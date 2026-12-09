package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// rootMarkers make a directory a project root; the nearest wins.
var rootMarkers = []string{"stele.md", "stele.json", ".git"}

// findRoot locates the project root from dir (architecture §6): the nearest
// directory holding stele.md, stele.json or a .git git would recognise. A
// subproject with its own stele.md uses its rules (ADR-0004), and a .git (a
// directory, or the file a worktree or submodule has) ends the search: rules
// never cross into another checkout (#43).
func findRoot(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if root, ok := walkUp(dir, rootMarkers...); ok {
		return root, nil
	}
	return "", fmt.Errorf("no stele.md, stele.json or git repository in %s or above", dir)
}

// holdsGit reports whether dir is the top of a git checkout: its .git is a
// directory git would take for a repository, or, in a worktree or submodule,
// a file whose "gitdir: <path>" leads to one. A .git git would not recognise
// is any other folder or file: git lists the files beside it as its own
// repository's, so it must not end a project here either. Only files are
// read, no git is run: the hook calls this.
func holdsGit(dir string) bool {
	if view == nil {
		return lookGit(dir)
	}
	if g, ok := view.gits[dir]; ok {
		return g
	}
	g := lookGit(dir)
	if !view.spent {
		view.gits[dir] = g
	}
	return g
}

// lookGit is holdsGit, looking.
func lookGit(dir string) bool {
	dotgit := filepath.Join(dir, ".git")
	info, err := stat(dotgit)
	switch {
	case err != nil:
		return false
	case info.IsDir():
		return isGitDir(dotgit)
	case !info.Mode().IsRegular():
		return false
	}
	target, ok := readGitlink(dotgit)
	if !ok {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	return isGitDir(target)
}

// maxGitFile caps what holdsGit reads of a .git file or a commondir file:
// both hold one path.
const maxGitFile = 4096

// readGitlink returns the path in a .git file, "gitdir: <path>", as git
// reads it: the whole file, trailing white space trimmed.
func readGitlink(file string) (string, bool) {
	data, ok := readSmall(file)
	if !ok {
		return "", false
	}
	rest, ok := bytes.CutPrefix(data, []byte("gitdir: "))
	if !ok {
		return "", false
	}
	p := strings.TrimRight(string(rest), " \t\r\n")
	if p == "" || strings.ContainsAny(p, "\n\x00") || remote(p) {
		return "", false
	}
	return filepath.FromSlash(p), true
}

// remote reports whether p names a network share, \\host\share or
// //host/share: the hook never reaches across the network to look.
func remote(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")
}

// isGitDir reports whether d is a directory git would take for a
// repository: a HEAD git accepts, and objects/ and refs/ in it, or in the
// common directory its commondir file names, as a worktree's has.
func isGitDir(d string) bool {
	if !validHead(filepath.Join(d, "HEAD")) {
		return false
	}
	common := d
	if data, ok := readSmall(filepath.Join(d, "commondir")); ok {
		raw := strings.TrimRight(string(data), " \t\r\n")
		if raw == "" || remote(raw) {
			return false
		}
		p := filepath.FromSlash(raw)
		if !filepath.IsAbs(p) {
			p = filepath.Join(d, p)
		}
		common = p
	}
	for _, sub := range []string{"objects", "refs"} {
		if info, err := stat(filepath.Join(common, sub)); err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

// validHead reports whether head is a HEAD git accepts, as its
// validate_headref does: a symlink into refs/, a "ref: refs/..." line, or an
// object id of 40 or 64 hex digits.
func validHead(head string) bool {
	info, err := lstat(head)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		to, err := readlink(head)
		return err == nil && strings.HasPrefix(filepath.ToSlash(to), "refs/")
	}
	data, ok := readSmall(head)
	if !ok {
		return false
	}
	if rest, ok := bytes.CutPrefix(data, []byte("ref:")); ok {
		return bytes.HasPrefix(bytes.TrimLeft(rest, " \t"), []byte("refs/"))
	}
	id := strings.TrimRight(string(data), " \t\r\n")
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	for _, c := range id {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return false
		}
	}
	return true
}

// readSmall reads a regular file of at most maxGitFile bytes. It looks
// before it opens: opening a fifo would block the hook. The open and the
// read count as two calls of the hook call's looks.
func readSmall(file string) ([]byte, bool) {
	if info, err := stat(file); err != nil || !info.Mode().IsRegular() || info.Size() > maxGitFile || !spend(2) {
		return nil, false
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxGitFile+1))
	if err != nil || len(data) > maxGitFile {
		return nil, false
	}
	return data, true
}

// walkUp returns the first directory from dir upwards that holds any of
// names. Any entry counts, a dangling link too, except .git, which counts
// only as holdsGit counts it: the hook and stele check must agree on where a
// project ends. The levels below the deepest that exists hold nothing, and
// are not looked at (#209). Once the hook call's looks are spent it finds
// nothing.
func walkUp(dir string, names ...string) (string, bool) {
	if view == nil {
		return walkFrom(existing(dir), names, nil)
	}
	pre := strings.Join(names, "\x00") + "\x00"
	if r, ok := view.roots[pre+dir]; ok {
		return r.dir, r.ok
	}
	// Every folder walked has the same answer: a later walk stops at one.
	var walked []string
	root, ok := walkFrom(existing(dir), names, func(d string) (rootFound, bool) {
		r, ok := view.roots[pre+d]
		if !ok {
			walked = append(walked, d)
		}
		return r, ok
	})
	if !view.spent {
		for _, w := range append(walked, dir) {
			view.roots[pre+w] = rootFound{root, ok}
		}
	}
	return root, ok
}

// walkFrom is walkUp from dir, a folder that may be there; known, when not
// nil, answers for a folder already walked.
func walkFrom(dir string, names []string, known func(string) (rootFound, bool)) (string, bool) {
	for !spent() {
		if known != nil {
			if r, ok := known(dir); ok {
				return r.dir, r.ok
			}
		}
		for _, name := range names {
			if name == ".git" {
				if holdsGit(dir) {
					return dir, true
				}
				continue
			}
			if _, err := lstat(filepath.Join(dir, name)); err == nil {
				return dir, true
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
	return "", false
}
