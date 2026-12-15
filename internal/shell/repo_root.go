package shell

import (
	"io"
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
		return validGitDir(filepath.Join(dir, ".git"))
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxGitFile {
		return false
	}
	// A gitfile: gitdir: PATH, relative to the folder it is in. git reads the
	// folder it names, and fails when that is not a repository.
	b, ok, _ := readBounded(filepath.Join(dir, ".git"), maxGitFile)
	if !ok {
		return false
	}
	rest, ok := strings.CutPrefix(strings.TrimRight(string(b), "\r\n"), "gitdir: ")
	if !ok || rest == "" || strings.ContainsAny(rest, "\r\n\x00") {
		return false
	}
	if !filepath.IsAbs(rest) {
		rest = filepath.Join(dir, rest)
	}
	return validGitDir(filepath.Clean(rest))
}

// maxGitFile bounds a gitfile, and maxGitConfig a config file, that is read.
const (
	maxGitFile   = 4 << 10
	maxGitConfig = 64 << 10
)

// bareConfig matches a config that makes the repository bare.
var bareConfig = regexp.MustCompile(`(?im)^\s*bare\s*=\s*(true|yes|on|1)\b`)

// validGitDir is git's is_git_directory: a HEAD, and the objects and refs of
// the folder, or of the common one a linked worktree names. The config is read
// too, up to a bound: one that sets a worktree, includes another file or makes
// the repository bare is a repository git finds another way, or not at all
// (D113), so the walk does not place the root.
func validGitDir(gd string) bool {
	if !validHead(filepath.Join(gd, "HEAD")) {
		return false
	}
	common := gd
	if b, ok, exists := readBounded(filepath.Join(gd, "commondir"), maxGitFile); exists {
		if !ok {
			return false
		}
		c := strings.TrimRight(string(b), "\r\n")
		if c == "" {
			return false
		}
		if !filepath.IsAbs(c) {
			c = filepath.Join(gd, c)
		}
		common = filepath.Clean(c)
	}
	for _, n := range []string{"objects", "refs"} {
		if fi, err := os.Stat(filepath.Join(common, n)); err != nil || !fi.IsDir() {
			return false
		}
	}
	f, err := os.Open(filepath.Join(common, "config"))
	if err != nil {
		return os.IsNotExist(err)
	}
	defer f.Close()
	buf := make([]byte, maxGitConfig+1)
	n, _ := io.ReadFull(f, buf)
	if n > maxGitConfig {
		return false
	}
	s := strings.ToLower(string(buf[:n]))
	return !strings.Contains(s, "worktree") && !strings.Contains(s, "include") && !bareConfig.MatchString(s)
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
var gitEnv = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_CEILING_DIRECTORIES", "GIT_DISCOVERY_ACROSS_FILESYSTEM", "GIT_COMMON_DIR", "GIT_NAMESPACE", "GIT_CONFIG", "GIT_CONFIG_COUNT", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_NOSYSTEM"}

// gitShadow matches a command text that defines something called git, or
// names an alias: what runs is then not the program.
var gitShadow = regexp.MustCompile(`(?i)\bgit\s*\(|\bfunction\s+git\b|\balias\b|\bexpand_aliases\b|\b(hash|enable)\b[^;&|\n]*\bgit\b`)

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
		if p.setHere(n) || p.res.bashEnvVar(n) != "" {
			return "", false
		}
	}
	return p.res.repoRoot(p.dir)
}

// readBounded reads path, at most max bytes: ok is false when it is longer or
// cannot be read, exists when there is something there.
func readBounded(path string, max int) (b []byte, ok, exists bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, !os.IsNotExist(err)
	}
	defer f.Close()
	buf := make([]byte, max+1)
	n, _ := io.ReadFull(f, buf)
	return buf[:n], n <= max, true
}

var hexID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// validHead is git's validate_headref: HEAD is a file that holds ref: refs/…
// or an object id, or a link into refs/. One that is empty, holds anything
// else or is a folder is no repository's, and git looks further up.
func validHead(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		to, err := os.Readlink(path)
		return err == nil && strings.HasPrefix(filepath.ToSlash(to), "refs/")
	}
	if !fi.Mode().IsRegular() {
		return false
	}
	b, ok, _ := readBounded(path, maxGitFile)
	if !ok {
		return false
	}
	s := strings.TrimSpace(string(b))
	if rest, found := strings.CutPrefix(s, "ref:"); found {
		return strings.HasPrefix(strings.TrimSpace(rest), "refs/")
	}
	return hexID.MatchString(s)
}
