package shell

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The repository root, for cd "$(git rev-parse --show-toplevel)" (D113, #264):
// stele never runs git. It walks up from the folder the command is in, looking
// for the .git a repository's root has, as git does, and takes the first it
// finds. Each step is a stat at the disk, within the budget of looks (D106),
// and a network path is not looked at. When it gives up, finds nothing or
// cannot tell, the folder is not known, which asks: a wrong root is never
// taken for the right one.

// gitAny and gitValid are how the walk looks at a folder; tests replace them.
// gitAny reports whether dir holds an entry named .git. gitValid, that it is
// what git takes as a repository's own: a folder with a HEAD, or a file, which
// a linked worktree and a submodule have. A .git that is neither is a place
// git would not take or would take another way, and the walk stops there.
var (
	gitAny   = func(dir string) bool { _, err := os.Lstat(filepath.Join(dir, ".git")); return err == nil }
	gitValid = hasGit
	// plain reports whether no part of dir is a link, so that git, which works
	// from the folder as the system names it, reads the same path.
	plain = noLinks
)

func hasGit(dir string) bool {
	fi, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil {
		return false
	}
	if fi.IsDir() {
		_, err := os.Stat(filepath.Join(dir, ".git", "HEAD"))
		return err == nil
	}
	return fi.Mode().IsRegular()
}

func noLinks(dir string) bool {
	real, err := filepath.EvalSymlinks(dir)
	return err == nil && (real == dir || windows && strings.EqualFold(real, dir))
}

// lookKey is look with the answer kept under the kind of look as well as the
// path: one path is asked different things.
func (r *results) lookKey(kind, path string, is func(string) bool) (found, known bool) {
	return r.look(kind+"\x00"+path, path, is)
}

// repoRoot is the root of the repository dir is in, as git rev-parse
// --show-toplevel finds it. ok is false when it is not found, or not sure.
func (r *results) repoRoot(dir string) (root string, ok bool) {
	if dir == "" || networkPath(dir) || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || inGitDir(dir) {
		return "", false
	}
	if r.gaveUp() {
		return "", false
	}
	for d := dir; ; {
		any, known := r.lookKey("git?", d, gitAny)
		if !known {
			return "", false
		}
		if any {
			// A repository, or something git does not take as one: either way
			// the walk ends here.
			if valid, known := r.lookKey("git!", d, gitValid); !valid || !known {
				return "", false
			}
			if clear, known := r.lookKey("link", dir, plain); !clear || !known {
				return "", false
			}
			return d, true
		}
		up := filepath.Dir(d)
		if up == d {
			return "", false
		}
		d = up
	}
}

// inGitDir reports whether a part of dir is named .git: git run inside a
// repository's own folder has no work tree.
func inGitDir(dir string) bool {
	for _, part := range strings.FieldsFunc(dir, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".git" || windows && strings.EqualFold(part, ".git") {
			return true
		}
	}
	return false
}

// gitEnv are the variables that change where git finds its repository.
var gitEnv = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_CEILING_DIRECTORIES", "GIT_DISCOVERY_ACROSS_FILESYSTEM", "GIT_COMMON_DIR", "GIT_NAMESPACE"}

// gitShadow matches a command text that defines something called git, or
// names an alias: what runs is then not the program.
var gitShadow = regexp.MustCompile(`(?i)\bgit\s*\(|\bfunction\s+git\b|\balias\b|\bexpand_aliases\b`)

// topCmd and upCmd are the words, as written, of the two forms: quoted, so
// that what git prints is one word, whatever it holds.
const (
	topCmd = `"$(git rev-parse --show-toplevel)"`
	upCmd  = `"$(git rev-parse --show-cdup)"`
)

// repoTarget places the cd to the root: the folder is known, nothing set up
// git to find another repository or another program, and the walk finds the
// root.
func (p *parser) repoTarget(w word) (string, bool) {
	if (w.raw != topCmd && w.raw != upCmd) || !p.dirOK || p.missing() || len(p.alts) > 0 || p.flow.failed {
		return "", false
	}
	if p.res.src == "" || gitShadow.MatchString(p.res.src) || p.dyn[allVars] || p.dyn[sourced] || p.setHere("PATH") {
		return "", false
	}
	for _, n := range gitEnv {
		if p.setHere(n) || p.res.env(n) != "" {
			return "", false
		}
	}
	return p.res.repoRoot(p.dir)
}
