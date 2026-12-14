package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoDirs makes, in a new folder, a repository (repo, with repo/sub/deep and
// repo/.git/hooks), a linked worktree (wt, whose .git is a file), a folder with
// a .git that is not one (fake), and a folder with no repository above it
// (plain). It returns the folder.
func repoDirs(t *testing.T) string {
	t.Helper()
	dir := realDir(t)
	mk := func(rel string) { must(t, os.MkdirAll(filepath.Join(dir, rel), 0o755)) }
	put := func(rel, s string) { must(t, os.WriteFile(filepath.Join(dir, rel), []byte(s), 0o644)) }
	mk("repo/sub/deep")
	mk("repo/.git/hooks")
	put("repo/.git/HEAD", "ref: refs/heads/main\n")
	mk("wt/sub")
	put("wt/.git", "gitdir: ../repo/.git/worktrees/wt\n")
	mk("fake/.git")
	mk("fake/in")
	mk("plain/x")
	return dir
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// A cd to the root of the repository, which git finds by walking up from the
// folder for a .git, is placed there without running git (D113, #264). When it
// is not found, or not sure, the folder is not known, and a relative write asks.
func TestCdRepoRoot(t *testing.T) {
	realFolders(t)
	dir := repoDirs(t)
	withEnv(t, map[string]string{"HOME": filepath.Join(dir, "home")})
	top := `cd "$(git rev-parse --show-toplevel)"`
	topPS := `cd (git rev-parse --show-toplevel)`
	for _, c := range []struct {
		name string
		cwd  string // relative to dir
		ucase
	}{
		{"from below", "repo/sub/deep", ucase{"", top + ` && echo x > a.go`, topPS + `; Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"after ;", "repo/sub/deep", ucase{"", top + `; echo x > a.go`, topPS + `; Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"from the root", "repo", ucase{"", top + `; echo x > a.go`, topPS + `; Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"cdup", "repo/sub/deep", ucase{"", `cd "$(git rev-parse --show-cdup)"; echo x > a.go`, `cd (git rev-parse --show-cdup); Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"git, any case", "repo/sub", ucase{"", ``, `cd (GIT rev-parse --show-toplevel); Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"Set-Location", "repo/sub", ucase{"", ``, `Set-Location (git rev-parse --show-toplevel); Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"-Path", "repo/sub", ucase{"", ``, `cd -Path (git rev-parse --show-toplevel); Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"$( )", "repo/sub", ucase{"", ``, `cd $(git rev-parse --show-toplevel); Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"quoted $( )", "repo/sub", ucase{"", ``, `cd "$(git rev-parse --show-toplevel)"; Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"pushd", "repo/sub", ucase{"", `pushd "$(git rev-parse --show-toplevel)"; echo x > a.go`, `Push-Location (git rev-parse --show-toplevel); Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"after a relative cd", "repo", ucase{"", `cd sub; ` + top + `; echo x > a.go`, `cd sub; ` + topPS + `; Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"after a cd in full", "plain/x", ucase{"", `cd {ROOT}/repo/sub; ` + top + `; echo x > a.go`, `cd {ROOT}/repo/sub; ` + topPS + `; Set-Content a.go y`, false, []string{"repo/a.go"}}},
		{"then a relative cd", "repo/sub", ucase{"", top + `; cd sub; echo x > a.go`, topPS + `; cd sub; Set-Content a.go y`, false, []string{"repo/sub/a.go"}}},
		{"a worktree", "wt/sub", ucase{"", top + `; echo x > a.go`, topPS + `; Set-Content a.go y`, false, []string{"wt/a.go"}}},
		{"in a subshell", "repo/sub", ucase{"", `(` + top + `; echo x > a.go); echo y > b.go`, ``, false, []string{"repo/a.go", "repo/sub/b.go"}}},
		{"a read", "repo/sub", ucase{"", top + `; cat a.go`, topPS + `; Get-Content a.go`, false, nil}},
		// Not found, or not sure: the folder is not known, and a relative write asks.
		{"no repository", "plain/x", ucase{"", top + `; echo x > a.go`, topPS + `; Set-Content a.go y`, true, nil}},
		{"a .git that is no repository", "fake/in", ucase{"", top + `; echo x > a.go`, topPS + `; Set-Content a.go y`, true, nil}},
		{"inside the .git", "repo/.git/hooks", ucase{"", top + `; echo x > a.go`, topPS + `; Set-Content a.go y`, true, nil}},
		{"a root that is not a folder stele knows", "repo/sub", ucase{"", `cd $D; ` + top + `; echo x > a.go`, `cd $v; ` + topPS + `; Set-Content a.go y`, true, nil}},
		{"a folder that is not there", "repo/sub", ucase{"", `cd nonexist; ` + top + `; echo x > a.go`, `cd nonexist; ` + topPS + `; Set-Content a.go y`, true, nil}},
		{"another form: a suffix", "repo/sub", ucase{"", `cd "$(git rev-parse --show-toplevel)/sub"; echo x > a.go`, `cd "$(git rev-parse --show-toplevel)/sub"; Set-Content a.go y`, true, nil}},
		{"another form: -C", "repo/sub", ucase{"", `cd "$(git -C . rev-parse --show-toplevel)"; echo x > a.go`, `cd (git -C . rev-parse --show-toplevel); Set-Content a.go y`, true, nil}},
		{"another form: --git-dir", "repo/sub", ucase{"", `cd "$(git rev-parse --git-dir)"; echo x > a.go`, `cd (git rev-parse --git-dir); Set-Content a.go y`, true, nil}},
		{"another form: a pipe", "repo/sub", ucase{"", `cd "$(git rev-parse --show-toplevel | cat)"; echo x > a.go`, `cd (git rev-parse --show-toplevel | Out-String); Set-Content a.go y`, true, nil}},
		{"another form: not quoted", "repo/sub", ucase{"", `cd $(git rev-parse --show-toplevel); echo x > a.go`, ``, true, nil}},
		{"another form: backticks", "repo/sub", ucase{"", "cd \"`git rev-parse --show-toplevel`\"; echo x > a.go", ``, true, nil}},
		{"another form: a path after", "repo/sub", ucase{"", `cd "$(git rev-parse --show-toplevel)" /tmp; echo x > a.go`, ``, true, nil}},
		{"after a conditional cd", "repo/sub", ucase{"", `true && cd {ROOT}/docs; ` + top + `; echo x > a.go`, ``, true, nil}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cwd := filepath.Join(dir, filepath.FromSlash(c.cwd))
			sub := func(s string) string { return replaceRoot(s, dir) }
			if c.bash != "" {
				r := Read(sub(c.bash), cwd)
				c.expect(t, "bash", r, dir)
			}
			if c.ps != "" {
				r := ReadPowerShell(sub(c.ps), cwd)
				c.expect(t, "powershell", r, dir)
			}
		})
	}
}

func replaceRoot(s, dir string) string {
	return strings.ReplaceAll(s, "{ROOT}", filepath.ToSlash(dir))
}

func (c ucase) expect(t *testing.T, dialect string, r Result, dir string) {
	t.Helper()
	got := rels(t, r, dir)
	if r.Over != c.over || len(got) != len(c.want) {
		t.Errorf("%s: targets %v over %v (unknown %d), want %v over %v", dialect, got, r.Over, r.Unknown, c.want, c.over)
		return
	}
	for i := range got {
		if got[i] != c.want[i] {
			t.Errorf("%s: targets %v over %v, want %v", dialect, got, r.Over, c.want)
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

// A session may have changed what git reads: the folder is the process's, and
// the PowerShell tool keeps it between calls, so the repository is looked for
// from where the call starts, as for any relative path (D104).
func TestCdRepoRootSession(t *testing.T) {
	realFolders(t)
	dir := repoDirs(t)
	withEnv(t, nil)
	r := ReadPowerShellIn(`cd (git rev-parse --show-toplevel); Set-Content a.go y`, filepath.Join(dir, "repo", "sub"), false)
	if got := rels(t, r, dir); r.Over || len(got) != 1 || got[0] != "repo/a.go" {
		t.Errorf("targets %v over %v, want repo/a.go", got, r.Over)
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
