package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoDirs makes, in a new folder, repositories as git makes them and the
// ways a .git is not one git takes (D113):
//   - repo: a repository, with repo/sub/deep, and repo/.git/worktrees/wt;
//   - wt: a linked worktree, whose .git is a file that names it;
//   - fake: an empty .git; outer/headonly: a .git with only a HEAD, in outer,
//     which is a repository; badfile and badptr: a .git file that is not one;
//   - bare, cw and inc: repositories whose config makes them bare, sets a
//     worktree, or includes another file;
//   - plain: a folder with no repository above it.
//
// It returns the folder.
func repoDirs(t *testing.T) string {
	t.Helper()
	dir := realDir(t)
	mk := func(rel string) { must(t, os.MkdirAll(filepath.Join(dir, rel), 0o755)) }
	put := func(rel, s string) { mk(filepath.Dir(rel)); must(t, os.WriteFile(filepath.Join(dir, rel), []byte(s), 0o644)) }
	repo := func(root, config string) {
		mk(root + "/.git/objects")
		mk(root + "/.git/refs")
		put(root+"/.git/HEAD", "ref: refs/heads/main\n")
		put(root+"/.git/config", config)
		mk(root + "/sub")
	}
	plain := "[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tfilemode = true\n[remote \"origin\"]\n\turl = https://example.com/r.git\n"
	repo("repo", plain)
	mk("repo/sub/deep")
	mk("repo/.git/hooks")
	put("repo/.git/worktrees/wt/HEAD", "ref: refs/heads/wt\n")
	put("repo/.git/worktrees/wt/commondir", "../..\n")
	put("repo/.git/worktrees/wt/gitdir", "../../../../wt/.git\n")
	mk("wt/sub")
	put("wt/.git", "gitdir: ../repo/.git/worktrees/wt\n")
	mk("fake/.git")
	mk("fake/in")
	mk("plain/x")
	repo("outer", plain)
	put("outer/headonly/.git/HEAD", "ref: refs/heads/main\n")
	mk("outer/headonly/sub")
	head := func(name, content string, folder bool) {
		g := "outer/" + name + "/.git"
		mk(g + "/objects")
		mk(g + "/refs")
		mk("outer/" + name + "/sub")
		if folder {
			mk(g + "/HEAD")
		} else {
			put(g+"/HEAD", content)
		}
	}
	head("emptyhead", "", false)
	head("garbagehead", "not a head\n", false)
	head("dirhead", "", true)
	head("idhead", "0123456789012345678901234567890123456789\n", false)
	put("badfile/.git", "garbage\n")
	mk("badfile/sub")
	put("badptr/.git", "gitdir: nowhere\n")
	mk("badptr/sub")
	repo("bare", "[core]\n\tbare = true\n")
	repo("cw", "[core]\n\tworktree = ../elsewhere\n")
	repo("inc", "[include]\n\tpath = ../other\n")
	repo("incif", "[includeIf \"gitdir:/x/\"]\n\tpath = ../other\n")
	return dir
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// rexp is what a cd to the root reads as: in bash, which places the commands
// in the root and in the folder they started in, as git may fail and the cd
// then stays (D113); in PowerShell, which follows one folder, and places them
// only when the two are the same.
type rexp struct {
	bover bool
	bwant []string
	pover bool
	pwant []string
}

var askBoth = rexp{true, nil, true, nil}

// both is a root that is the folder the command started in.
func both(rel ...string) rexp { return rexp{false, rel, false, rel} }

// either is a root that is not: bash places both, PowerShell asks.
func either(rel ...string) rexp { return rexp{false, rel, true, nil} }

// A cd to the root of the repository, which git finds by walking up from the
// folder for a .git, is placed there without running git (D113, #264). Git may
// fail where the walk finds a root, and then the cd stays: bash places what
// follows in both folders; PowerShell, which has one, asks unless they are the
// same. When the root is not found, or not sure, the folder is not known, and a
// relative write asks.
func TestCdRepoRoot(t *testing.T) {
	realFolders(t)
	dir := repoDirs(t)
	withEnv(t, map[string]string{"HOME": filepath.Join(dir, "home")})
	top := `cd "$(git rev-parse --show-toplevel)"`
	topPS := `cd (git rev-parse --show-toplevel)`
	w := `; echo x > a.go`
	wps := `; Set-Content a.go y`
	for _, c := range []struct {
		name, cwd, bash, ps string
		exp                 rexp
	}{
		{"from below", "repo/sub/deep", top + ` && echo x > a.go`, topPS + wps, either("repo/a.go", "repo/sub/deep/a.go")},
		{"after ;", "repo/sub/deep", top + w, topPS + wps, either("repo/a.go", "repo/sub/deep/a.go")},
		{"a HEAD that is an object id", "outer/idhead/sub", top + w, topPS + wps, either("outer/idhead/a.go", "outer/idhead/sub/a.go")},
		{"from the root", "repo", top + w, topPS + wps, both("repo/a.go")},
		{"cdup", "repo/sub/deep", `cd "$(git rev-parse --show-cdup)"` + w, `cd (git rev-parse --show-cdup)` + wps, either("repo/a.go", "repo/sub/deep/a.go")},
		{"cdup from the root", "repo", `cd "$(git rev-parse --show-cdup)"` + w, `cd (git rev-parse --show-cdup)` + wps, both("repo/a.go")},
		{"git, any case", "repo", ``, `cd (GIT rev-parse --show-toplevel)` + wps, both("repo/a.go")},
		{"Set-Location", "repo", ``, `Set-Location (git rev-parse --show-toplevel)` + wps, both("repo/a.go")},
		{"-Path", "repo", ``, `cd -Path (git rev-parse --show-toplevel)` + wps, both("repo/a.go")},
		{"$( )", "repo", ``, `cd $(git rev-parse --show-toplevel)` + wps, both("repo/a.go")},
		{"quoted $( )", "repo", ``, `cd "$(git rev-parse --show-toplevel)"` + wps, both("repo/a.go")},
		{"pushd", "repo/sub", `pushd "$(git rev-parse --show-toplevel)"` + w, `Push-Location (git rev-parse --show-toplevel)` + wps, either("repo/a.go", "repo/sub/a.go")},
		{"after a relative cd", "repo", `cd sub; ` + top + w, `cd sub; ` + topPS + wps, either("repo/a.go", "repo/sub/a.go")},
		{"after a cd in full", "plain/x", `cd {ROOT}/repo/sub; ` + top + w, `cd {ROOT}/repo/sub; ` + topPS + wps, either("repo/a.go", "repo/sub/a.go")},
		{"then a relative cd", "repo", top + `; cd sub; echo x > a.go`, topPS + `; cd sub; Set-Content a.go y`, both("repo/sub/a.go")},
		{"a worktree", "wt/sub", top + w, topPS + wps, either("wt/a.go", "wt/sub/a.go")},
		{"a worktree, from its root", "wt", top + w, topPS + wps, both("wt/a.go")},
		{"in a subshell", "repo/sub", `(` + top + w + `); echo y > b.go`, ``, rexp{false, []string{"repo/a.go", "repo/sub/a.go", "repo/sub/b.go"}, false, nil}},
		{"a read", "repo/sub", top + `; cat a.go`, topPS + `; Get-Content a.go`, both()},
		// Not found, or not sure: the folder is not known, and a relative write asks.
		{"no repository", "plain/x", top + w, topPS + wps, askBoth},
		{"a .git that is no repository", "fake/in", top + w, topPS + wps, askBoth},
		{"a .git with only a HEAD, in a repository", "outer/headonly/sub", top + w, topPS + wps, askBoth},
		{"an empty HEAD, in a repository", "outer/emptyhead/sub", top + w, topPS + wps, askBoth},
		{"a HEAD that is garbage, in a repository", "outer/garbagehead/sub", top + w, topPS + wps, askBoth},
		{"a HEAD that is a folder, in a repository", "outer/dirhead/sub", top + w, topPS + wps, askBoth},
		{"a .git file that is not one", "badfile/sub", top + w, topPS + wps, askBoth},
		{"a .git file to nowhere", "badptr/sub", top + w, topPS + wps, askBoth},
		{"a bare repository", "bare/sub", top + w, topPS + wps, askBoth},
		{"core.worktree", "cw/sub", top + w, topPS + wps, askBoth},
		{"an include", "inc/sub", top + w, topPS + wps, askBoth},
		{"an includeIf", "incif/sub", top + w, topPS + wps, askBoth},
		{"inside the .git", "repo/.git/hooks", top + w, topPS + wps, askBoth},
		{"a root that is not a folder stele knows", "repo/sub", `cd $D; ` + top + w, `cd $v; ` + topPS + wps, askBoth},
		{"a folder that is not there", "repo/sub", `cd nonexist; ` + top + w, `cd nonexist; ` + topPS + wps, askBoth},
		{"another form: a suffix", "repo", `cd "$(git rev-parse --show-toplevel)/sub"` + w, `cd "$(git rev-parse --show-toplevel)/sub"` + wps, askBoth},
		{"another form: -C", "repo", `cd "$(git -C . rev-parse --show-toplevel)"` + w, `cd (git -C . rev-parse --show-toplevel)` + wps, askBoth},
		{"another form: --git-dir", "repo", `cd "$(git rev-parse --git-dir)"` + w, `cd (git rev-parse --git-dir)` + wps, askBoth},
		{"another form: a pipe", "repo", `cd "$(git rev-parse --show-toplevel | cat)"` + w, `cd (git rev-parse --show-toplevel | Out-String)` + wps, askBoth},
		{"another form: not quoted", "repo", `cd $(git rev-parse --show-toplevel)` + w, ``, askBoth},
		{"another form: backticks", "repo", "cd \"`git rev-parse --show-toplevel`\"" + w, ``, askBoth},
		{"another form: a path after", "repo", `cd "$(git rev-parse --show-toplevel)" /tmp` + w, ``, askBoth},
		{"after a conditional cd", "repo/sub", `true && cd {ROOT}/docs; ` + top + w, ``, askBoth},
	} {
		t.Run(c.name, func(t *testing.T) {
			cwd := filepath.Join(dir, filepath.FromSlash(c.cwd))
			sub := func(s string) string { return strings.ReplaceAll(s, "{ROOT}", filepath.ToSlash(dir)) }
			if c.bash != "" {
				expect(t, "bash", Read(sub(c.bash), cwd), dir, c.exp.bover, c.exp.bwant)
			}
			if c.ps != "" {
				expect(t, "powershell", ReadPowerShell(sub(c.ps), cwd), dir, c.exp.pover, c.exp.pwant)
			}
		})
	}
}

func expect(t *testing.T, dialect string, r Result, dir string, over bool, want []string) {
	t.Helper()
	got := rels(t, r, dir)
	if r.Over != over || len(got) != len(want) {
		t.Errorf("%s: targets %v over %v (unknown %d), want %v over %v", dialect, got, r.Over, r.Unknown, want, over)
		return
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("%s: targets %v over %v, want %v", dialect, got, r.Over, want)
			return
		}
	}
}

// Anything that changes which git runs, or which repository it finds, makes
// the root not known.
func TestCdRepoRootChanged(t *testing.T) {
	realFolders(t)
	dir := repoDirs(t)
	cwd := filepath.Join(dir, "repo", "sub")
	top := `cd "$(git rev-parse --show-toplevel)"; echo x > a.go`
	topPS := `cd (git rev-parse --show-toplevel); Set-Content a.go y`
	for _, c := range []struct {
		name, bash, ps string
		env            map[string]string
	}{
		{"GIT_DIR in the environment", top, topPS, map[string]string{"GIT_DIR": "/x"}},
		{"GIT_WORK_TREE in the environment", top, topPS, map[string]string{"GIT_WORK_TREE": "/x"}},
		{"GIT_CEILING_DIRECTORIES in the environment", top, topPS, map[string]string{"GIT_CEILING_DIRECTORIES": "/x"}},
		{"GIT_DISCOVERY_ACROSS_FILESYSTEM in the environment", top, topPS, map[string]string{"GIT_DISCOVERY_ACROSS_FILESYSTEM": "1"}},
		{"GIT_CONFIG_GLOBAL in the environment", top, topPS, map[string]string{"GIT_CONFIG_GLOBAL": "/x"}},
		{"GIT_CONFIG_COUNT in the environment", top, topPS, map[string]string{"GIT_CONFIG_COUNT": "1"}},
		{"GIT_CONFIG_PARAMETERS set", `export GIT_CONFIG_PARAMETERS=x; ` + top, `$env:GIT_CONFIG_SYSTEM = 'x'; ` + topPS, nil},
		{"hash -p", `hash -p /x/git git; ` + top, ``, nil},
		{"enable -f", `enable -f ./git.so git; ` + top, ``, nil},
		{"GIT_DIR set", `GIT_DIR=/x; ` + top, `$env:GIT_DIR = 'x'; ` + topPS, nil},
		{"GIT_DIR exported", `export GIT_DIR=/x; ` + top, `$env:GIT_WORK_TREE = $x; ` + topPS, nil},
		{"a git function", `git() { echo /x; }; ` + top, `function git { 'C:\x' }; ` + topPS, nil},
		{"a git function, another way", `function git { echo /x; }; ` + top, ``, nil},
		{"an alias", `alias git=true; ` + top, `Set-Alias git Write-Output; ` + topPS, nil},
		{"PATH set", `PATH=/x:$PATH; ` + top, `$env:PATH = 'C:\x;' + $env:PATH; ` + topPS, nil},
		{"a script", `. ./env.sh; ` + top, ``, nil},
		{"unreadable code", `eval "$X"; ` + top, `iex $x; ` + topPS, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			withEnv(t, c.env)
			if c.bash != "" {
				if r := Read(c.bash, cwd); !r.Over || len(r.Targets) != 0 {
					t.Errorf("bash: targets %v over %v, want none and over", rels(t, r, dir), r.Over)
				}
			}
			if c.ps != "" {
				if r := ReadPowerShell(c.ps, cwd); !r.Over || len(r.Targets) != 0 {
					t.Errorf("powershell: targets %v over %v, want none and over", rels(t, r, dir), r.Over)
				}
			}
		})
	}
}

// A session may have changed what git reads, or which git runs: an earlier call
// may have set $env:GIT_DIR, Path, a function or an alias (D104). It asks.
func TestCdRepoRootSession(t *testing.T) {
	realFolders(t)
	dir := repoDirs(t)
	withEnv(t, nil)
	r := ReadPowerShellIn(`cd (git rev-parse --show-toplevel); Set-Content a.go y`, filepath.Join(dir, "repo"), false)
	if got := rels(t, r, dir); !r.Over || len(got) != 0 {
		t.Errorf("targets %v over %v, want none and over", got, r.Over)
	}
}

// The walk is bounded by the budget of looks, never follows a link and does
// not look at a network path: where it cannot tell it does not place the root.
func TestRepoRootBounds(t *testing.T) {
	realFolders(t)
	dir := repoDirs(t)
	deep := filepath.Join(dir, "repo", "sub", "deep")
	root := func(cwd string) (string, bool) {
		r := &results{}
		return r.repoRoot(cwd)
	}
	if got, ok := root(deep); !ok || got != filepath.Join(dir, "repo") {
		t.Errorf("root = %q, %v", got, ok)
	}
	old := maxDirLooks
	t.Cleanup(func() { maxDirLooks = old })
	// Each folder the walk passes, and the .git it finds, is a look.
	maxDirLooks = 2
	if got, ok := root(deep); ok {
		t.Errorf("past the budget: root = %q", got)
	}
	maxDirLooks = old
	// A look that is not made is not an answer: a stub that says there is no .git.
	oldAny := gitAny
	t.Cleanup(func() { gitAny = oldAny })
	gitAny = func(string) bool { return false }
	if got, ok := root(deep); ok {
		t.Errorf("no .git anywhere: root = %q", got)
	}
	gitAny = oldAny
	// A relative folder, an unclean one, and one in a .git are not looked up.
	for _, d := range []string{"", "repo/sub", deep + string(filepath.Separator) + "..", filepath.Join(dir, "repo", ".git", "hooks")} {
		if got, ok := root(d); ok {
			t.Errorf("root(%q) = %q", d, got)
		}
	}
	if windows {
		if got, ok := root(`\\server\share\repo\sub`); ok {
			t.Errorf("a network path: root = %q", got)
		}
	}
	// A link in the path: git reads the folder it leads to.
	link := filepath.Join(dir, "plain", "link")
	if err := os.Symlink(filepath.Join(dir, "repo", "sub"), link); err != nil {
		t.Logf("no symbolic links here: %v", err)
		return
	}
	if got, ok := root(link); ok {
		t.Errorf("a link: root = %q", got)
	}
	if got, ok := root(filepath.Join(link, "deep")); ok {
		t.Errorf("below a link: root = %q", got)
	}
}

// A path with a link in it is not placed, whatever the system says (so the
// check holds where a test cannot make a link).
func TestRepoRootLinkStub(t *testing.T) {
	realFolders(t)
	dir := repoDirs(t)
	old := plain
	t.Cleanup(func() { plain = old })
	plain = func(string) bool { return false }
	r := &results{}
	if got, ok := r.repoRoot(filepath.Join(dir, "repo", "sub")); ok {
		t.Errorf("root = %q with a link in the path", got)
	}
}
