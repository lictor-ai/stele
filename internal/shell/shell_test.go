package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// cwd is where the table's commands run: a directory that need not exist,
// since Targets reads no file but for globs.
var cwd = func() string {
	if runtime.GOOS == "windows" {
		return `C:\p`
	}
	return "/p"
}()

// at is a target in cwd.
func at(rel string, k Kind) Target {
	return Target{Path: filepath.Join(cwd, filepath.FromSlash(rel)), Kind: k}
}

// written drops from want, on Windows, the targets holding a * or ?, as a
// glob matching nothing, which Git Bash writes under another name (#207), and
// counts them: those are unknown.
func written(want []Target) ([]Target, int) {
	var out []Target
	n := 0
	for _, t := range want {
		if windows && strings.ContainsAny(t.Path, "*?") {
			n++
			continue
		}
		out = append(out, t)
	}
	return out, n
}

// placed maps, on Windows, the * and ? of the targets in want to the
// characters Git Bash writes them as, U+F000 plus the character (#207, #279):
// a word that is no glob, as one written after a glob matched nothing, is
// placed so, and none is unknown.
func placed(want []Target) ([]Target, int) {
	var out []Target
	for _, t := range want {
		if windows {
			t.Path = strings.NewReplacer("*", "", "?", "").Replace(t.Path)
		}
		out = append(out, t)
	}
	return out, 0
}

// env replaces the environment the lexer reads for the test.
func env(t *testing.T, vars map[string]string) {
	t.Helper()
	old := getenv
	getenv = func(k string) string { return vars[k] }
	fakeEnviron(t, vars)
	t.Cleanup(func() { getenv = old })
}

func TestTargets(t *testing.T) {
	home := filepath.Join(cwd, "home")
	env(t, map[string]string{"HOME": home})
	R, T, S, P := Redirect, Tee, SedInPlace, PerlInPlace
	tests := []struct {
		os      string // "" for every system, else "windows" or "unix"
		command string
		want    []Target
		unknown int
	}{
		// Redirections.
		{command: "echo hi > a.go", want: []Target{at("a.go", R)}},
		{command: "echo hi >a.go", want: []Target{at("a.go", R)}},
		{command: "echo hi>a.go", want: []Target{at("a.go", R)}},
		{command: "echo hi >> a.go", want: []Target{at("a.go", R)}},
		{command: "echo hi >| a.go", want: []Target{at("a.go", R)}},
		{command: "echo > f1 > f2", want: []Target{at("f1", R), at("f2", R)}},
		{command: "cmd &> out.log", want: []Target{at("out.log", R)}},
		{command: "cmd >& out.log", want: []Target{at("out.log", R)}},
		{command: "cmd &>> out.log", want: []Target{at("out.log", R)}},
		{command: "cmd 2> err.txt", want: []Target{at("err.txt", R)}},
		{command: "cmd <> rw.txt", want: []Target{at("rw.txt", R)}},
		{command: "cmd > a.go &", want: []Target{at("a.go", R)}},
		{command: "exec > log", want: []Target{at("log", R)}},
		{command: "a2>f", want: []Target{at("f", R)}},

		// Heredocs: the body is never read as commands.
		{command: "cat > a.go <<'EOF'\nx > y.go\nEOF", want: []Target{at("a.go", R)}},
		{command: "cat <<EOF > a.go\nfoo > bar\nEOF\necho > b.go", want: []Target{at("a.go", R), at("b.go", R)}},
		{command: "cat <<-EOF\n\tx > c\n\tEOF", want: nil},
		{command: "cat <<A <<B\n>a\nA\n>b\nB", want: nil},
		{command: "cat <<EOF\n> x", want: nil},
		{command: "cat <<\"EOF\" | tee out.go\n> x\nEOF", want: []Target{at("out.go", T)}},

		// Not a write.
		{command: `echo "a > b"`, want: nil},
		{command: `echo 'a > b'`, want: nil},
		{command: `echo a \> b`, want: nil},
		{command: `git commit -m "a > b"`, want: nil},
		{command: "[[ a > b ]]", want: nil},
		{command: "(( a > b ))", want: nil},
		{command: "echo $(( 1 > 2 ))", want: nil},
		{command: "[[ $x > b ]] && echo > c.go", want: []Target{at("c.go", R)}},
		{command: "[ a > b ]", want: []Target{at("b", R)}},
		{command: "go test ./... 2>&1", want: nil},
		{command: "cmd >&2", want: nil},
		{command: "cmd 2>&-", want: nil},
		{command: "make > /dev/null 2>&1", want: nil},
		{command: "cmd < in.txt", want: nil},
		{command: "cat <<< 'x > y'", want: nil},
		{os: "windows", command: "x > NUL", want: nil},
		{os: "windows", command: "x > nul", want: nil},

		// Variables, substitutions, globs, home.
		{command: "echo x > $F", unknown: 1},
		{command: "F=a.go; echo > $F", want: []Target{at("a.go", R)}},
		{command: "export F=b.go && echo > ${F}", want: []Target{at("b.go", R)}},
		{command: `echo > "$HOME/x"`, want: []Target{{Path: filepath.Join(home, "x"), Kind: R}}},
		{command: "echo > ~/a", want: []Target{{Path: filepath.Join(home, "a"), Kind: R}}},
		{command: "echo > ~bob/a", unknown: 1},
		{command: "echo > $(mktemp)", unknown: 1},
		{command: "echo > ${x:-y}", unknown: 1},
		{command: "echo > $1", unknown: 1},
		{command: "echo $(echo y > in.go)", want: []Target{at("in.go", R)}},
		{command: "echo `echo y > t.go`", want: []Target{at("t.go", R)}},
		{command: `echo "$(echo y > q.go)"`, want: []Target{at("q.go", R)}},
		{command: "echo x | tee >(cat > p.go) > /dev/null", want: []Target{at("p.go", R)}},

		// tee.
		{command: "tee a.go b.go < in", want: []Target{at("a.go", T), at("b.go", T)}},
		{command: "tee -a log", want: []Target{at("log", T)}},
		{command: "cmd | tee", want: nil},
		{command: "tee -- -w", want: []Target{at("-w", T)}},
		{command: "tee --output-error=warn f", want: []Target{at("f", T)}},
		{os: "unix", command: "sudo tee /etc/x", want: []Target{{Path: "/etc/x", Kind: T}}},
		{command: "sudo -u bob tee f", want: []Target{at("f", T)}},
		{command: "env A=1 tee f", want: []Target{at("f", T)}},
		{command: "FOO=bar tee f", want: []Target{at("f", T)}},
		{command: "nohup nice -n 5 tee f", want: []Target{at("f", T)}},
		{command: "/usr/bin/tee f", want: []Target{at("f", T)}},

		// sed -i and perl -i.
		{command: "sed -i 's/a/b/' a.go b.go", want: []Target{at("a.go", S), at("b.go", S)}},
		{command: "sed -i.bak -e s/a/b/ a.go", want: []Target{at("a.go", S), at("a.go.bak", Create)}},
		{command: "sed -Ei s/x/y/ f", want: []Target{at("f", S)}},
		{command: "sed --in-place=.b s/x/y/ f", want: []Target{at("f", S), at("f.b", Create)}},
		{command: "sed --in-place --expression=s/x/y/ f", want: []Target{at("f", S)}},
		{command: "sed -i '' s/x/y/ f", want: []Target{at("f", S)}},
		{command: "sed -ie s/a/b/ x.go", want: []Target{at("x.go", S), at("x.goe", Create)}},
		{command: "sed -n 's/a/b/p' a.go", want: nil},
		{command: "sed s/x/y/ f > f2", want: []Target{at("f2", R)}},
		{command: "perl -pi -e 's/a/b/' a.go", want: []Target{at("a.go", P)}},
		{command: "perl -i.bak -pe 's/a/b/' a.go", want: []Target{at("a.go", P), at("a.go.bak", Create)}},
		{command: "perl -0777 -pi -e 's/a/b/' a.go", want: []Target{at("a.go", P)}},
		{command: "perl -i script.pl a.go", want: []Target{at("a.go", P)}},
		{command: "perl -ne print a.go", want: nil},
		{command: "perl s.pl a.go", want: nil},

		// The directory moves with cd.
		{command: "cd sub && echo > a.go", want: []Target{at("sub/a.go", R)}},
		{command: "cd sub; cd ..; echo > a.go", want: []Target{at("a.go", R)}},
		{command: "(cd sub && echo > a.go); echo > b.go", want: []Target{at("sub/a.go", R), at("b.go", R)}},
		{command: `cd "$X" && echo > a.go`, unknown: 1},
		{command: "cd - && echo > a.go", unknown: 1},
		{command: "cd sub | true; echo > a.go", want: []Target{at("a.go", R)}},
		{command: "{ cd sub; echo > a.go; }", want: []Target{at("sub/a.go", R)}},

		// Comments, quoting, keywords.
		{command: "# echo > a.go", want: nil},
		{command: "echo a#b > c", want: []Target{at("c", R)}},
		{command: `echo > "a b.go"`, want: []Target{at("a b.go", R)}},
		{command: `echo >out\ file`, want: []Target{at("out file", R)}},
		{command: `$'x' > f`, want: []Target{at("f", R)}},
		{command: "if true; then echo > a.go; fi", want: []Target{at("a.go", R)}},
		{command: "for f in x; do echo > $f; done", want: []Target{at("x", R)}},
		{command: "case x in a) echo > a.go;; esac", want: []Target{at("a.go", R)}},
		{command: "echo one \\\n  > a.go", want: []Target{at("a.go", R)}},
		{command: "echo x > a.go\r\necho y > a.go", want: []Target{at("a.go", R)}},

		// PWD is the directory the command has moved to, not stele's.
		{command: "echo > $PWD/a.go", want: []Target{at("a.go", R)}},
		{command: "cd sub && echo > ${PWD}/a.go", want: []Target{at("sub/a.go", R)}},
		{command: "cd $X; echo > $PWD/a.go", unknown: 1},
		{command: "echo > $OLDPWD/a.go", unknown: 1},

		// An unquoted heredoc's body runs its substitutions; a quoted one's does not.
		{command: "cat <<EOF\n$(echo x > in.go)\n`echo y > bt.go`\nEOF\necho > after.go", want: []Target{at("in.go", R), at("bt.go", R), at("after.go", R)}},
		{command: "cat <<'EOF'\n$(echo x > in.go)\nEOF", want: nil},
		{command: "cat <<EOF\n\\$(echo x > no.go)\nEOF", want: nil},

		// A function body's cd stays in the function; its writes still count.
		{command: "f() { cd sub; echo > in.go; }; echo > out.go", want: []Target{at("sub/in.go", R), at("out.go", R)}},
		{command: "function f { cd sub; }; echo > out.go", want: []Target{at("out.go", R)}},
		{command: "function f() { cd sub; }\necho > out.go", want: []Target{at("out.go", R)}},

		// A function body may be a subshell.
		{command: "f() ( echo x > d.go ); echo > e.go", want: []Target{at("d.go", R), at("e.go", R)}},
		{command: "f() ( cd sub; echo > in.go ); echo > out.go", want: []Target{at("sub/in.go", R), at("out.go", R)}},
		{command: "f ( ) ( echo > d.go )", want: []Target{at("d.go", R)}},
		{command: "function f ( echo > d.go )", want: []Target{at("d.go", R)}},
		{command: "function f() ( echo > d.go )", want: []Target{at("d.go", R)}},
		{command: "function f ( ) ( echo > d.go )", want: []Target{at("d.go", R)}},
		{command: "f()\n( echo > d.go )", want: []Target{at("d.go", R)}},
		{command: "f() ((1)); { cd sub; }; echo > a", want: []Target{at("sub/a", R)}},
		{command: "f() ( cd a ); { cd sub; }; echo > c.go", want: []Target{at("sub/c.go", R)}},
		{command: "f() ( > x ); { cd sub; }; echo > c.go", want: []Target{at("x", R), at("sub/c.go", R)}},

		// Any other compound body: the braces after it are not a function's.
		{command: "f() [[ x ]]; { cd sub; }; echo > c.go", want: []Target{at("sub/c.go", R)}},
		{command: "f() case x in esac; { cd sub; }; echo > c.go", want: []Target{at("sub/c.go", R)}},
		{command: "f() if true; then :; fi; { cd sub; }; echo > c.go", want: []Target{at("sub/c.go", R)}},
		{command: "f() while false; do :; done; { cd sub; }; echo > c.go", want: []Target{at("sub/c.go", R)}},
		{command: "f() until true; do :; done; { cd sub; }; echo > c.go", want: []Target{at("sub/c.go", R)}},
		{command: "f() for x in y; do :; done; { cd sub; }; echo > c.go", want: []Target{at("sub/c.go", R)}},
		{command: "f() select x in y; do :; done; { cd sub; }; echo > c.go", want: []Target{at("sub/c.go", R)}},
		{command: "f() if { cd a; }; then :; fi; echo > c.go", want: []Target{at("c.go", R)}},

		// An array assignment: what follows it is read, and its value is not
		// known.
		{command: "arr=(1 2); echo x > b.go", want: []Target{at("b.go", R)}},
		{command: "declare -a v=(1); rm stele.md", want: []Target{at("stele.md", Remove)}},
		{command: "x+=(1); echo > b.go", want: []Target{at("b.go", R)}},
		// bash stops these two when it runs them, "cannot assign list to array
		// member", so echo never runs: seeing b.go only denies once too often.
		{command: "a[0]=(1); echo > b.go", want: []Target{at("b.go", R)}},
		{command: "a[b[1]]+=(1); echo > b.go", want: []Target{at("b.go", R)}},
		{command: "a=(1 2) tee b.go", want: []Target{at("b.go", T)}},
		{command: "a[0]=(1) tee b.go", want: []Target{at("b.go", T)}},
		{command: "a=1 b=(2) tee f", want: []Target{at("f", T)}},
		{command: "a=() > f", want: []Target{at("f", R)}},
		{command: "FOO=1 declare v=(1); echo > b.go", want: []Target{at("b.go", R)}},
		{command: "export -n v=(1) w=(2); echo > b.go", want: []Target{at("b.go", R)}},
		{command: "a=($(echo y > in.go) `echo z > t.go`); echo > b.go", want: []Target{at("in.go", R), at("t.go", R), at("b.go", R)}},
		{command: "a=(<(echo y > p.go))", want: []Target{at("p.go", R)}},
		{command: "a=(\n  1 # c > x\n  2\n)\necho > b.go", want: []Target{at("b.go", R)}},
		{command: "a=([k]=v)", want: nil},
		{command: "a=(1); echo > $a", want: []Target{at("1", R)}},
		{command: `a=(1); echo > "c$a"`, want: []Target{at("c1", R)}},
		{command: "declare a=(1); echo > c${a}", want: []Target{at("c1", R)}},
		{command: "a=1; a+=2; echo > $a", unknown: 1},
		{command: "a=1; a+=2; echo > c$a", unknown: 1},
		{command: "a=b; a[0]=c; echo > c$a", want: []Target{at("cc", R)}},
		{command: "x+=1 tee f", want: []Target{at("f", T)}},
		{command: "a[1]=x tee f", want: []Target{at("f", T)}},
		{command: "tee a+=b", want: []Target{at("a+=b", T)}},
		{command: "[[ $x =~ a=(b|c) ]] && echo > c.go", want: []Target{at("c.go", R)}},

		// Syntax errors in bash too: nothing after one runs.
		{command: "echo a ( b > c", want: nil},
		{command: "arr= (1); echo > b.go", want: nil},
		{command: "a=b=(1); echo > b.go", want: nil},
		{command: "echo a=(1); echo > b.go", want: nil},
		{command: "a=1; echo c=(1); echo > b.go", want: nil},
		{command: "sudo a=(1); echo > b.go", want: nil},
		{command: "command declare v=(1); echo > b.go", want: nil},
		{command: `"declare" v=(1); echo > b.go`, want: nil},
		{command: `"a"=(1); echo > b.go`, want: nil},
		{command: "a=(x > y); echo > b.go", want: nil},
		{command: "a=(1; echo > b.go)", want: nil},
		{command: "a=( (1) ); echo > b.go", want: nil},
		{command: "a=(1", want: nil},

		// The time keyword takes one -p, then one --; what follows it is the
		// command.
		{command: "time tee f", want: []Target{at("f", T)}},
		{command: "time -p tee a.go", want: []Target{at("a.go", T)}},
		{command: "time -- tee f", want: []Target{at("f", T)}},
		{command: "time -p -- tee f", want: []Target{at("f", T)}},
		{command: "time -p { tee f; }", want: []Target{at("f", T)}},
		{command: "time (tee f)", want: []Target{at("f", T)}},
		{command: "time -p (tee f)", want: []Target{at("f", T)}},
		{command: "! time -p tee f", want: []Target{at("f", T)}},
		{command: "time -p; tee f", want: []Target{at("f", T)}},
		{command: "time -p -p tee f", want: nil},
		{command: "time -- -p tee f", want: nil},
		{command: "time -pp tee f", want: nil},
		{command: "time -ptee f", want: nil},
		{command: "time --tee f", want: nil},
		{command: "time -v tee f", want: nil},
		{command: "/usr/bin/time -o log -f %e tee f", want: []Target{at("log", R), at("f", T)}},

		// A case pattern's ) closes nothing. The branch's cd may not run.
		{command: "(case x in a) cd sub;; (b) true;; esac; echo > in.go); echo > out.go", want: []Target{at("sub/in.go", R), at("in.go", R), at("out.go", R)}}, // the arm may not run (D111)
		{command: "case $x in *.go) echo > g;; *) echo > h;; esac", want: []Target{at("g", R), at("h", R)}},

		// More wrappers.
		{command: "timeout 10 tee f", want: []Target{at("f", T)}},
		{command: "timeout -s KILL --kill-after=5 1m sed -i s/a/b/ f", want: []Target{at("f", S)}},
		{command: "stdbuf -oL tee f", want: []Target{at("f", T)}},
		{command: "stdbuf -o L tee f", want: []Target{at("f", T)}},
		{command: "ionice -c 3 tee f", want: []Target{at("f", T)}},

		// $[ … ] is arithmetic.
		{command: "echo $[ 1 > 2 ]", want: nil},
		{command: "echo $[1>2] > f", want: []Target{at("f", R)}},

		// Removals and copies, which only matter for stele's own files.
		{command: "rm -f stele.json", want: []Target{at("stele.json", Remove)}},
		{command: "rm -rf -- .stele", want: []Target{at(".stele", Remove)}},
		{command: "mv a stele.md", want: []Target{at("a", Remove), at("stele.md", Copy)}},
		{command: "cp x stele.lock", want: []Target{at("stele.lock", Copy)}},
		{command: "cp -t sub x y", want: []Target{at("sub/x", Copy), at("sub/y", Copy)}},
		{command: "ln -s x stele.md", want: []Target{at("stele.md", Copy)}},
		{command: "truncate -s0 f", want: []Target{at("f", Copy)}},
		{command: "truncate -s 0 f", want: []Target{at("f", Copy)}},

		// The files and folders touch, mkdir and git make.
		{command: "touch notes.txt src/stele.json", want: []Target{at("notes.txt", Create), at("src/stele.json", Create)}},
		{command: "touch -a -d 2020-01-01 -- -x", want: []Target{at("-x", Create)}},
		{command: "touch -r ref f -t 202001010000", want: []Target{at("f", Create)}},
		{command: "touch --date now f; touch --reference=r g", want: []Target{at("f", Create), at("g", Create)}},
		{command: "touch -c stele.json; touch -ac x; touch --no-create y", want: nil},
		{command: "touch -dnow f", want: []Target{at("f", Create)}},
		{command: "mkdir build", want: []Target{at("build", Create)}},
		{command: "mkdir -p src/.git -m 700 a --mode 755 b -- -c", want: []Target{at("src/.git", Create), at("a", Create), at("b", Create), at("-c", Create)}},
		{command: "mkdir -pv --mode=700 x", want: []Target{at("x", Create)}},
		{command: "cd sub && mkdir x", want: []Target{at("sub/x", Create)}},
		{command: "mkdir $D", unknown: 1},
		{command: "git init", want: []Target{at(".git", Create)}},
		{command: "git init src", want: []Target{at("src/.git", Create)}},
		{command: "git init -q -b main --template t src/", want: []Target{at("src/.git", Create)}},
		{command: "git init --bare repo.git", want: []Target{at("repo.git", Create)}},
		{command: "git --bare init r", want: []Target{at("r", Create)}},
		{command: "git init --separate-git-dir=gd w", want: []Target{at("w/.git", Create), at("gd", Create)}},
		{command: "git -C sub init x", want: []Target{at("sub/x/.git", Create)}},
		{command: "git -C a -C b init", want: []Target{at("a/b/.git", Create)}},
		{command: "git -c init.defaultBranch=main -C sub init", want: []Target{at("sub/.git", Create)}},
		{command: "cd sub && git init", want: []Target{at("sub/.git", Create)}},
		{command: "git --attr-source HEAD init src", want: []Target{at("src/.git", Create)}},
		{command: "git --attr-source=HEAD --config-env a.b=E --exec-path=/x init src", want: []Target{at("src/.git", Create)}},
		{command: "git --exec-path init src; git --help init x; git -v clone u y", want: nil},
		{command: "git clone '~'; git clone '~user'; git clone '~/.git'", unknown: 3},
		{command: "git clone ~user", unknown: 1},
		{command: "git clone ~", want: []Target{at("home/.git", Create)}},
		{command: "git --git-dir=x init", unknown: 1},
		{command: "git --work-tree w init", unknown: 1},
		{command: "git -C $D init", unknown: 1},
		{command: "git init $D", unknown: 1},
		{command: "git clone https://github.com/o/repo.git", want: []Target{at("repo/.git", Create)}},
		{command: "git clone https://github.com/o/repo/", want: []Target{at("repo/.git", Create)}},
		{command: "git clone git@github.com:o/repo.git", want: []Target{at("repo/.git", Create)}},
		{command: "git clone ../other/.git", want: []Target{at("other/.git", Create)}},
		{command: "git clone x.bundle", want: []Target{at("x/.git", Create)}},
		{command: "git clone https://host.example:8080", want: []Target{at("host.example/.git", Create)}},
		{command: "git clone --depth 1 -b main https://h/o/r.git src/r", want: []Target{at("src/r/.git", Create)}},
		{command: "git clone --branch=main -- https://h/o/r.git dst", want: []Target{at("dst/.git", Create)}},
		{command: "git clone --bare https://h/o/r.git", want: []Target{at("r.git", Create)}},
		{command: "git clone --mirror https://h/o/r.git m", want: []Target{at("m", Create)}},
		{command: "git -C sub clone https://h/o/r", want: []Target{at("sub/r/.git", Create)}},
		{command: "git clone $URL", unknown: 1},
		{command: "git clone https://h/o/.git", want: []Target{at("o/.git", Create)}},
		{command: "git clone /", unknown: 1},
		{command: "git clone ..", unknown: 1},
		{command: "git clone", want: nil},
		{command: "git worktree add ../wt", want: []Target{at("../wt/.git", Create)}},
		{command: "git worktree add -b feat src/wt HEAD~1", want: []Target{at("src/wt/.git", Create)}},
		{command: "git worktree list; git worktree remove x", want: nil},
		{command: "git submodule add https://h/o/lib.git", want: []Target{at("lib/.git", Create)}},
		{command: "git submodule --quiet add -b main --name l https://h/o/lib vendor/lib", want: []Target{at("vendor/lib/.git", Create)}},
		{command: "git submodule update --init", want: nil},
		{command: "git status; git log --oneline; git diff > d.patch", want: []Target{at("d.patch", R)}},
		{command: "git -C sub status; git $CMD x; git", want: nil},
		{command: "sudo git init x", want: []Target{at("x/.git", Create)}},
		{command: "bash -c 'git init src'", want: []Target{at("src/.git", Create)}},
		{os: "unix", command: "git -C sub init /abs/x", want: []Target{{Path: "/abs/x/.git", Kind: Create}}},
		{os: "windows", command: `git -C sub init 'C:\abs\x'`, want: []Target{{Path: `C:\abs\x\.git`, Kind: Create}}},
		// A content write wins over a folder made at the same path.
		{command: "touch a.go; echo x > a.go", want: []Target{at("a.go", R)}},

		// The string of bash -c, sh -c and the like is read as a command,
		// in a new shell: its cd stays there, and variables this command set
		// are unknown there (#153).
		{command: "bash -c 'echo x > stele.md'", want: []Target{at("stele.md", R)}},
		{command: `sh -c "tee a.go"`, want: []Target{at("a.go", T)}},
		{command: "zsh -c 'sed -i s/a/b/ f'", want: []Target{at("f", S)}},
		{command: "dash -c 'echo > a'; ksh -c 'echo > b'", want: []Target{at("a", R), at("b", R)}},
		{command: "bash -lc 'echo > a'", want: []Target{at("a", R)}},
		{command: "bash -e -c 'echo > a'", want: []Target{at("a", R)}},
		{command: "bash -c -e 'echo > a'", want: []Target{at("a", R)}},
		{command: "bash -o pipefail -c 'echo > a'", want: []Target{at("a", R)}},
		{command: "bash -eo pipefail +O extglob -c 'echo > a'", want: []Target{at("a", R)}},
		{command: "bash --norc --rcfile x -c 'echo > a'", want: []Target{at("a", R)}},
		{command: "bash -c -- 'echo > a'", want: []Target{at("a", R)}},
		{command: "sh -c 'echo > a' name arg", want: []Target{at("a", R)}},
		{command: "/bin/bash -c 'echo > a'", want: []Target{at("a", R)}},
		{command: "env FOO=1 bash -c 'echo > a'", want: []Target{at("a", R)}},
		{command: "sudo -u x sh -c 'echo > a'", want: []Target{at("a", R)}},
		{command: "bash -c 'cd sub && echo > a'; echo > b", want: []Target{at("sub/a", R), at("b", R)}},
		{command: "cd sub; bash -c 'echo > a'", want: []Target{at("sub/a", R)}},
		{command: `bash -c "sh -c 'echo > a'"`, want: []Target{at("a", R)}},
		{command: "bash -c 'echo > $HOME/a'", want: []Target{{Path: filepath.Join(home, "a"), Kind: R}}},
		{command: "X=a.go; bash -c 'echo > $X'", unknown: 1},
		// ~ is HOME: once the command sets it, unknown, not the old home (#181).
		{command: "echo > ~/t.go", want: []Target{{Path: filepath.Join(home, "t.go"), Kind: R}}},
		{command: "HOME=/q; echo > ~/t.go", unknown: 1},
		{command: "export HOME=/q; echo > ~/t.go", unknown: 1},
		{command: "HOME=$(pwd); echo > ~", unknown: 1},
		{command: "HOME=/q; bash -c 'echo > ~/t.go'", unknown: 1},
		{command: "USERPROFILE=/q; echo > ~/t.go", want: []Target{{Path: filepath.Join(home, "t.go"), Kind: R}}},
		{command: `bash -c "$cmd"`, unknown: 1},
		{command: `bash -c 'echo "x > a'`, unknown: 1},
		{command: "bash -c 'echo > a; echo \"x > b'", want: []Target{at("a", R)}, unknown: 1},
		{command: "bash script.sh; bash -c; bash -- -c x", want: nil},
		{command: "bash -o -c x", want: nil},
		{command: "bash -cx 'echo > a'", want: []Target{at("a", R)}},

		// eval reads its arguments as commands run here.
		{command: "eval 'echo > a'", want: []Target{at("a", R)}},
		{command: "eval echo '>' a", want: []Target{at("a", R)}},
		{command: "eval 'cd sub'; echo > a", want: []Target{at("sub/a", R)}},
		{command: "eval 'cd sub' | true; echo > a", want: []Target{at("a", R)}},
		{command: "eval 'X=b'; echo > $X", want: []Target{at("b", R)}},
		{command: `eval "$x"`, unknown: 1},
		{command: `eval 'echo "x > a'`, unknown: 1},

		// What the lexer does not see.
		{command: "xargs sed -i s/a/b/", want: nil},
		{command: `python -c "open('x','w')"`, want: nil},
		{command: `echo "abc > f`, want: nil},
		{command: "echo `unterminated > f", want: nil},
		// Valid bash that stele cannot parse: it reads up to there.
		{command: "a[ 1 ]=(1); echo > b.go", want: nil},
		{command: "a[(1)]=x; echo > b.go", want: nil},
		// (( is read as arithmetic, though bash falls back to nested subshells.
		{command: "((echo > d.go) && (echo > e.go))", want: nil},
		{command: "((echo > d.go) && (echo > e.go)); echo > f.go", want: []Target{at("f.go", R)}},
		// With no )) it reads to the end, so what follows it is lost too.
		{command: "((echo x > a.go) || true) && echo z > c.go", want: nil},
		// A cd in a body that is not in braces or a subshell leaves the
		// directory unknown, though bash only defines the function: it writes
		// c.go here.
		{command: "f() if true; then cd a; fi; echo > c.go", want: []Target{at("a/c.go", R), at("c.go", R)}},
		{command: "f() case x in x) cd a;; esac; echo > c.go", want: []Target{at("a/c.go", R), at("c.go", R)}},
		{command: "f() for x in y; do cd a; done; echo > c.go", want: []Target{at("a/c.go", R), at("c.go", R)}},
		{command: "f() while cd a; do break; done; echo > c.go", want: []Target{at("a/c.go", R), at("c.go", R)}},

		// Paths.
		{os: "unix", command: "echo > /tmp/x", want: []Target{{Path: "/tmp/x", Kind: R}}},
		{os: "windows", command: "echo > /c/U/a.go", want: []Target{{Path: `C:\U\a.go`, Kind: R}}},
		{os: "windows", command: `echo > 'C:\U\a.go'`, want: []Target{{Path: `C:\U\a.go`, Kind: R}}},
		{os: "windows", command: "echo > C:/U/a.go", want: []Target{{Path: `C:\U\a.go`, Kind: R}}},
		{os: "windows", command: "cd /c/o && echo > a", want: []Target{{Path: `C:\o\a`, Kind: R}}},
		{os: "windows", command: "echo > /tmp/x", unknown: 1},
		{os: "windows", command: `echo > C:\Users\x`, unknown: 1},

		// A name joined to a directory given with -t.
		{command: "cp -t sub/ x", want: []Target{at("sub/x", Copy)}},
		{command: "cp -t '' x", want: []Target{at("x", Copy)}},
		{os: "unix", command: "cp -t / x", want: []Target{{Path: "/x", Kind: Copy}}},
		{os: "unix", command: `cp -t 'a\' x`, want: []Target{at(`a\/x`, Copy)}},
		{os: "unix", command: "cp -t a: x", want: []Target{at("a:/x", Copy)}},
		{os: "windows", command: `cp -t 'a\' x`, want: []Target{at("a/x", Copy)}},
		{os: "windows", command: `cp -t 'C:\' x`, want: []Target{{Path: `C:\x`, Kind: Copy}}},
		{os: "windows", command: "cp -t C:/ x", want: []Target{{Path: `C:\x`, Kind: Copy}}},
		{os: "windows", command: "cp -t C: x", unknown: 1},
		{os: "windows", command: "cp -t /c x", want: []Target{{Path: `C:\x`, Kind: Copy}}},
	}
	for _, tt := range tests {
		if tt.os == "windows" && runtime.GOOS != "windows" || tt.os == "unix" && runtime.GOOS == "windows" {
			continue
		}
		got, unknown := Targets(tt.command, cwd)
		if diff := cmp.Diff(tt.want, got); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != tt.unknown {
			t.Errorf("Targets(%q): unknown = %d, want %d", tt.command, unknown, tt.unknown)
		}
	}
}

// A variable that unset, read, a loop or the like set is unknown from then
// on, never its earlier value or the environment's (#189).
func TestTargetsVarsSetByCommand(t *testing.T) {
	env(t, map[string]string{"HOME": filepath.Join(cwd, "home"), "E": "env"})
	R := Redirect
	tests := []struct {
		command string
		want    []Target
		unknown int
	}{
		// unset: X is empty, not the environment's.
		{command: "X=a; unset X; echo > $X/b", unknown: 1},
		{command: "unset E; echo > $E/b", unknown: 1},
		{command: "X=a; unset -v X; echo > $X/b", unknown: 1},
		{command: "X=a Y=c; unset Y X; echo > $X/b", unknown: 1},
		{command: "X=a; unset -- X; echo > $X/b", unknown: 1},
		{command: "X=a; unset -f X; echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a Y=c; unset Y; echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a; unset $n; echo > $X/b", unknown: 1},
		{command: "X=a; unset X; X=c; echo > $X/b", want: []Target{at("c/b", R)}},
		{command: "X=a; builtin unset X; echo > $X/b", unknown: 1},
		// read and its kin set X from their input.
		{command: "X=a; read X; echo > $X/b", unknown: 1},
		{command: "X=a; read -r Y X; echo > $X/b", unknown: 1},
		{command: "X=a; read -a X; echo > $X/b", unknown: 1},
		{command: "X=a; read -ra X; echo > $X/b", unknown: 1},
		{command: "X=a; read -p 'name: ' X; echo > $X/b", unknown: 1},
		{command: "X=a; read -p X Y; echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a; read -t 1 -- X; echo > $X/b", unknown: 1},
		{command: "X=a; echo | read X; echo > $X/b", unknown: 1},
		{command: "X=a; while read X; do echo > $X/b; done", unknown: 1},
		{command: "REPLY=a; read; echo > $REPLY/b", unknown: 1},
		{command: "X=a; read Y; echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a; mapfile X; echo > $X/b", unknown: 1},
		{command: "X=a; readarray -t X < f; echo > $X/b", unknown: 1},
		{command: "X=a; mapfile -t -n 2 X; echo > $X/b", unknown: 1},
		{command: "X=a; mapfile -C X Y; echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a; printf -v X '%s' c; echo > $X/b", unknown: 1},
		{command: "X=a; printf -vX '%s' c; echo > $X/b", unknown: 1},
		{command: "X=a; printf '%s' X; echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a; getopts ab: X; echo > $X/b", unknown: 1},
		{command: "OPTARG=a; getopts ab: o; echo > $OPTARG/b", unknown: 1},
		{command: "X=a; wait -p X; echo > $X/b", unknown: 1},
		// A loop variable, inside the loop and after it.
		{command: "X=a; for X in c d; do echo > $X/b; done", want: []Target{at("c/b", R), at("d/b", R)}},
		{command: "X=a; for X in c d; do :; done; echo > $X/b", unknown: 1},
		{command: "for E in c; do :; done; echo > $E/b", unknown: 1},
		{command: "X=a; for X\ndo :; done; echo > $X/b", unknown: 1},
		{command: "X=a; select X in c d; do break; done; echo > $X/b", unknown: 1},
		{command: "X=a; for f in *.go; do :; done; echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "for f in a; do echo > $f.go; done; echo > c", want: []Target{at("a.go", R), at("c", R)}},
		// Arithmetic that assigns.
		{command: "X=a; for ((X=0; X<3; X++)); do :; done; echo > $X/b", unknown: 1},
		{command: "X=a; for ((i=0; i<3; i++)); do :; done; echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a; ((X=1)); echo > $X/b", unknown: 1},
		{command: "X=a; (( X += 1 )); echo > $X/b", unknown: 1},
		{command: "X=a; ((X++)); echo > $X/b", unknown: 1},
		{command: "X=a; ((--X)); echo > $X/b", unknown: 1},
		{command: "X=a; ((X[1]=2)); echo > $X/b", unknown: 1},
		{command: "X=a; ((X == 1)); echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a; ((X <= 1 || X >= 2 || X != 0)); echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a; echo $((X=2)); echo > $X/b", unknown: 1},
		{command: "X=a; echo $[X=2]; echo > $X/b", unknown: 1},
		{command: "X=a; n=X; (($n = 1)); echo > $X/b", unknown: 1},
		{command: "X=a; let X=1; echo > $X/b", unknown: 1},
		{command: "X=a; let 'X = 1'; echo > $X/b", unknown: 1},
		{command: "X=a; let X++; echo > $X/b", unknown: 1},
		{command: "X=a; let Y=X+1; echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a; X+=c; echo > $X/b", unknown: 1},
		{command: "X=; echo ${X:=c}; echo > $X/b", unknown: 1},
		{command: "unset X; echo ${X=c}; echo > $X/b", unknown: 1},
		// declare and its kin: a literal is known; anything else is not.
		{command: "declare X=c; echo > $X/b", want: []Target{at("c/b", R)}},
		{command: "export X=c; echo > $X/b", want: []Target{at("c/b", R)}},
		{command: "local X=c; echo > $X/b", want: []Target{at("c/b", R)}},
		{command: "X=a; export X; echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a; readonly X; echo > $X/b", want: []Target{at("a/b", R)}},
		{command: "X=a; declare X=$(cmd); echo > $X/b", unknown: 1},
		{command: "X=a; export X=`cmd`; echo > $X/b", unknown: 1},
		{command: "X=a; local X; echo > $X/b", unknown: 1},
		{command: "X=a; typeset X; echo > $X/b", want: []Target{at("a/b", R)}}, // no value given: it stays (D120)
		{command: "declare -u X=c; echo > $X/b", unknown: 1},
		{command: "declare -i X; X=1+1; echo > $X/b", unknown: 1},
		{command: "local -l X; X=C; echo > $X/b", unknown: 1},
		{command: "declare -n X=E; echo > $X/b", unknown: 1},
		{command: "Y=a; declare -n X=Y; X=c; echo > $Y/b", unknown: 1},
		{command: "Y=a; declare -n X=Y; echo > $Y/b", want: []Target{at("a/b", R)}},
		{command: "Y=a; declare -n X=Y; read X; echo > $Y/b", unknown: 1},
		{command: "X=a; export -n X=c; echo > $X/b", want: []Target{at("c/b", R)}},
		{command: "X=a; declare $spec; echo > $X/b", unknown: 1},
		// A sourced script or an eval of what stele can't read may set any.
		{command: "X=a; source env.sh; echo > $X/b", unknown: 1},
		{command: "X=a; . ./env.sh; echo > $E/b", unknown: 1},
		{command: `source env.sh; X=c; echo > "$X/b"`, want: []Target{at("c/b", R)}},
		// HOME is taken to stay: source venv/bin/activate doesn't move it.
		// IFS is not: an unquoted expansion after a source may split (#224).
		{command: "source env.sh; echo > ~/b", want: []Target{at("home/b", R)}},
		{command: `source env.sh; echo > "$HOME/b"`, want: []Target{at("home/b", R)}},
		{command: "HOME=/q; source env.sh; echo > ~/b", unknown: 1},
		{command: `HOME=c; source env.sh; echo > "$HOME/b"`, want: []Target{at("c/b", R)}},
		{command: "source env.sh; X=c; echo > $X/b", unknown: 1},
		{command: "source env.sh; echo > $HOME/b", unknown: 1},
		{command: ". ./env.sh; echo > $HOME/b", unknown: 1},
		{command: "unset $n; echo > ~/b", unknown: 1},
		{command: "source env.sh; echo > $PWD/b", unknown: 1},
		{command: "X=a; eval \"$cmd\"; echo > $X/b", unknown: 2},
		// A cd to an unknown variable leaves the directory unknown.
		{command: "read d; cd $d; echo > b", unknown: 1},
		{command: "for d in a c; do cd $d; done; echo > b", want: []Target{at("a/c/b", R), at("b", R)}},
		// What a nested shell sets stays there.
		{command: "X=a; bash -c 'read X'; echo > $X/b", want: []Target{at("a/b", R)}},
	}
	for _, tt := range tests {
		got, unknown := Targets(tt.command, cwd)
		if diff := cmp.Diff(tt.want, got); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != tt.unknown {
			t.Errorf("Targets(%q): unknown = %d, want %d", tt.command, unknown, tt.unknown)
		}
	}
}

// A variable set in an if, case or loop body, a function body, a subshell, a
// pipeline or after && or || may not be set after it: unknown from the end of
// that body on, never the value set in it (#193).
func TestTargetsVarsSetConditionally(t *testing.T) {
	env(t, map[string]string{"HOME": filepath.Join(cwd, "home"), "E": "env"})
	R := Redirect
	tests := []struct {
		command string
		want    []Target
		unknown int
	}{
		// if: either branch, or neither, may have run.
		{command: "if [ -d b ]; then F=a.go; else F=b.go; fi; echo > $F", unknown: 1},
		{command: "if false; then X=b; fi; echo > $X/a", unknown: 1},
		{command: "X=a; if c; then X=b; fi; echo > $X/f", unknown: 1},
		{command: "X=a; if c; then :; else X=b; fi; echo > $X/f", unknown: 1},
		{command: "X=a; if c; then :; elif d; then X=b; fi; echo > $X/f", unknown: 1},
		{command: "if c\nthen\n  X=b\nfi\necho > $X/f", unknown: 1},
		{command: "E=a; if c; then E=b; fi; echo > $E/f", unknown: 1},
		{command: "X=a; if c; then export X=b; fi; echo > $X/f", unknown: 1},
		{command: "X=a; if c; then declare X=b; fi; echo > $X/f", unknown: 1},
		{command: "X=a; if c; then if d; then X=b; fi; echo > $X/f; fi", unknown: 1},
		{command: "X=a; if c; then if d; then X=b; fi; fi; echo > $X/f", unknown: 1},
		{command: "X=a; if c; then { X=b; }; fi; echo > $X/f", unknown: 1},
		// Within the branch that set it, X is known; in another branch it is
		// unknown, never the value the first one set.
		{command: "if c; then X=b; echo > $X/f; fi", want: []Target{at("b/f", R)}},
		{command: "X=a; if c; then X=b; else echo > $X/f; fi", unknown: 1},
		{command: "X=a; if c; then X=b; elif d; then echo > $X/f; fi", unknown: 1},
		{command: "X=a; if c; then Y=b; fi; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "if c; then X=b; fi; X=d; echo > $X/f", want: []Target{at("d/f", R)}},
		// case
		{command: "case $v in a) X=b;; esac; echo > $X/f", unknown: 1},
		{command: "X=a; case $v in a) X=b;; *) X=c;; esac; echo > $X/f", unknown: 1},
		{command: "X=a; case $v in a) X=b;& *) echo > $X/f;; esac", unknown: 1},
		{command: "X=a; case $v in a) X=b;; *) echo > $X/f;; esac", unknown: 1},
		{command: "case $v in a) X=b; echo > $X/f;; esac", want: []Target{at("b/f", R)}},
		// Loops may run their body no time at all.
		{command: "X=a; while c; do X=b; done; echo > $X/f", unknown: 1},
		{command: "X=a; until c; do X=b; done; echo > $X/f", unknown: 1},
		{command: "X=a; for i in 1; do X=b; done; echo > $X/f", unknown: 1},
		{command: "X=a; for i in $l; do X=b; done; echo > $X/f", unknown: 1},
		{command: "X=a; select i in 1; do X=b; done; echo > $X/f", unknown: 1},
		{command: "X=a; for ((i=0; i<n; i++)); do X=b; done; echo > $X/f", unknown: 1},
		{command: "X=a; for i in $l; { X=b; }; echo > $X/f", unknown: 1},
		{command: "X=a; while c; do for i in 1; do :; done; X=b; done; echo > $X/f", unknown: 1},
		{command: "while c; do X=b; echo > $X/f; done", want: []Target{at("b/f", R)}},
		{command: "X=a; while c; do Y=b; done; echo > $X/f", want: []Target{at("a/f", R)}},
		// A function body runs only when the function is called (D115).
		{command: "X=a; f() { X=b; }; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; function f { X=b; }; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; function f() { X=b; }; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; f() { local X=b; }; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; f() ( X=b ); echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; f() if c; then X=b; fi; echo > $X/f", unknown: 1},
		{command: "f() { X=b; echo > $X/f; }", want: []Target{at("b/f", R)}},
		// A subshell's assignments stay in it.
		{command: "X=a; ( X=b ); echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; Y=$(X=b); echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; Y=`X=b`; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "( X=b; echo > $X/f )", want: []Target{at("b/f", R)}},
		// So do a pipeline's and a background command's.
		{command: "X=a; echo | X=b; echo > $X/f", unknown: 1},
		{command: "X=a; X=b | cat; echo > $X/f", unknown: 1},
		// A background list runs in a subshell: X is still a (D114).
		{command: "X=a; X=b & echo > $X/f", want: []Target{at("a/f", R)}},
		// An assignment before a command is for that command only.
		// bash keeps the old value after it (D120).
		{command: "X=a; X=b true; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; X=b env Y=c true; echo > $Y/f", unknown: 1},
		// After && or ||, a command may not run.
		{command: "true || X=b; echo > $X/f", unknown: 1},
		{command: "X=a; c && X=b; echo > $X/f", unknown: 1},
		{command: "X=a; c || X=b\necho > $X/f", unknown: 1},
		{command: "X=a; c &&\n\n  X=b; echo > $X/f", unknown: 1},
		// A group in a pipeline or the background runs in a subshell.
		{command: "X=a; true | { Y=1; X=b; }; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; { X=b; } | cat; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; { X=b; } |& cat; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; { X=b; } & echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; { X=b; } 2>&1 | tee log; echo > $X/f", want: []Target{at("log", Tee), at("a/f", R)}},
		{command: "X=a; time { X=b; } | cat; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; { { X=b; }; } | cat; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; { { X=b; } | cat; }; echo > $X/f", want: []Target{at("a/f", R)}},
		{command: "X=a; c && { X=b; } | cat; echo > $X/f", unknown: 1}, // the && list may set it
		{command: "X=a; { X=b; } > log; echo > $X/f", want: []Target{at("log", R), at("b/f", R)}},
		{command: "X=a; { X=b; } && c; echo > $X/f", want: []Target{at("b/f", R)}},
		{command: "X=a; { X=b; }\n{ Y=c; } | cat; echo > $X/f", want: []Target{at("b/f", R)}},
		// A newline after | continues the pipeline.
		{command: "X=a; c |\nX=b; echo > $X/f", unknown: 1},
		{command: "X=a; c |\n\n  X=b; echo > $X/f", unknown: 1},
		{command: "X=a; c | (d)\nX=b; echo > $X/f", want: []Target{at("b/f", R)}},
		// for heads that end at do or { with no ; before.
		{command: "X=a; for ((i=0;i<n;i++)) { X=b; }; echo > $X/f", unknown: 1},
		{command: "X=a; for ((i=0;i<n;i++)) do X=b; done; echo > $X/f", unknown: 1},
		{command: "X=a; for i do X=b; done; echo > $X/f", unknown: 1},
		{command: "X=a; for i\ndo X=b; done; echo > $X/f", unknown: 1},
		{command: "X=a; select i do X=b; done; echo > $X/f", unknown: 1},
		{command: "for i do X=b; echo > $X/f; done", want: []Target{at("b/f", R)}},
		// A cd that may not run leaves the directory unknown after it; one in
		// a subshell is undone.
		{command: "c && cd b; echo > f", want: []Target{at("b/f", R), at("f", R)}}, // D110
		{command: "c || cd b\necho > f", want: []Target{at("b/f", R), at("f", R)}},
		{command: "if c; then cd b; fi; echo > f", want: []Target{at("b/f", R), at("f", R)}},
		{command: "if c; then cd b; else echo > f; fi", want: []Target{at("f", R)}},
		{command: "case $v in a) cd b;; esac; echo > f", want: []Target{at("b/f", R), at("f", R)}},
		{command: "while c; do cd b; done; echo > f", want: []Target{at("b/f", R), at("f", R)}},
		{command: "if c; then cd b; echo > f; fi", want: []Target{at("b/f", R)}},
		{command: "cd b && echo > f", want: []Target{at("b/f", R)}},
		{command: "c |\ncd b; echo > f", want: []Target{at("f", R)}},
		{command: "{ cd b; } | cat; echo > f", want: []Target{at("f", R)}},
		{command: "{ cd b; } & echo > f", want: []Target{at("f", R)}},
		{command: "true | { cd b; }; echo > f", want: []Target{at("f", R)}},
		{command: "f() { cd b; }; echo > f", want: []Target{at("f", R)}},
		{command: "{ cd b; }; echo > f", want: []Target{at("b/f", R)}},
		{command: "X=a; c && { true; X=b; }; echo > $X/f", unknown: 1},
		{command: "X=a; c && if d; then X=b; fi; echo > $X/f", unknown: 1},
		{command: "X=a; case $v in a) c && X=b;; esac; echo > $X/f", unknown: 1},
		{command: "X=a; ( c && X=b; echo > $X/f )", unknown: 1},
		{command: "X=b && echo > $X/f", want: []Target{at("b/f", R)}},
		{command: "X=b || c; echo > $X/f", want: []Target{at("b/f", R)}},
		{command: "c && X=b && echo > $X/f", want: []Target{at("b/f", R)}},
		// A { } group runs, as does what follows the body.
		{command: "{ X=b; }; echo > $X/f", want: []Target{at("b/f", R)}},
		{command: "{ { X=b; }; }; echo > $X/f", want: []Target{at("b/f", R)}},
		{command: "if c; then :; fi; X=b; echo > $X/f", want: []Target{at("b/f", R)}},
		// eval in a body sets what it sets there.
		{command: "X=a; if c; then eval 'X=b'; fi; echo > $X/f", unknown: 1},
		{command: "X=a; c && eval 'X=b'; echo > $X/f", unknown: 1},
		{command: "X=a; eval 'if c; then X=b; fi'; echo > $X/f", unknown: 1},
		{command: "X=a; eval 'X=b'; echo > $X/f", want: []Target{at("b/f", R)}},
		{command: "X=a; if c; then Y=`X=b`; fi; echo > $X/f", want: []Target{at("a/f", R)}},
	}
	for _, tt := range tests {
		got, unknown := Targets(tt.command, cwd)
		if diff := cmp.Diff(tt.want, got); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != tt.unknown {
			t.Errorf("Targets(%q): unknown = %d, want %d", tt.command, unknown, tt.unknown)
		}
	}
}

// A { } group's redirections are opened before its body runs: they name the
// directory it started in, and a variable its body sets is unknown in them,
// never the value set (#198). The if, loop, case and subshell forms behave so
// too.
func TestTargetsGroupRedirect(t *testing.T) {
	env(t, map[string]string{"HOME": filepath.Join(cwd, "home")})
	R := Redirect
	tests := []struct {
		command string
		want    []Target
		unknown int
	}{
		{command: "X=a; { X=b; } > $X/log", want: []Target{at("a/log", R)}},
		{command: "{ cd b; } > log; echo > f", want: []Target{at("log", R), at("b/f", R)}},
		{command: "{ cd b; } > log\necho > f", want: []Target{at("log", R), at("b/f", R)}},
		{command: "X=a; { Y=b; } > $X/log", want: []Target{at("a/log", R)}},
		{command: "X=a; { cd b; } > $X/log", want: []Target{at("a/log", R)}},
		{command: "{ cd b; } > $PWD/log", want: []Target{at("log", R)}},
		{command: "{ PWD=b; } > $PWD/log", want: []Target{at("log", R)}},
		{command: "X=a; { X=b; } >> $X/log", want: []Target{at("a/log", R)}},
		{command: "X=a; { X=b; } 2> $X/log", want: []Target{at("a/log", R)}},
		{command: "X=a; { X=b; } &> $X/log", want: []Target{at("a/log", R)}},
		{command: "X=a; { X=b; } &>> $X/log", want: []Target{at("a/log", R)}},
		{command: "X=a; { X=b; } >| $X/log", want: []Target{at("a/log", R)}},
		{command: "X=a; { X=b; } < $X/in > log", want: []Target{at("log", R)}},
		{command: "X=a; { X=b; cd c; } > $X/1 2> log; echo > f", want: []Target{at("a/1", R), at("log", R), at("c/f", R)}},
		{command: "{ cd b; } > x > y; echo > f", want: []Target{at("x", R), at("y", R), at("b/f", R)}},
		{command: "X=a; { unset X; X=b; } > $X/log", want: []Target{at("a/log", R)}},
		{command: "X=a; { export X=b; } > $X/log", want: []Target{at("a/log", R)}},
		{command: "X=a; { eval 'X=b'; } > $X/log", want: []Target{at("a/log", R)}},
		{command: "X=a; { read X; } > $X/log", want: []Target{at("a/log", R)}},
		// What follows the redirections sees what the body did.
		{command: "X=a; { X=b; } > log; echo > $X/f", want: []Target{at("log", R), at("b/f", R)}},
		{command: "X=a; { X=b; } > $X/log && echo > $X/f", want: []Target{at("a/log", R), at("b/f", R)}},
		// In a pipeline.
		{command: "X=a; { X=b; } > $X/log | cat", want: []Target{at("a/log", R)}},
		{command: "{ cd b; } > log | cat; echo > f", want: []Target{at("log", R), at("f", R)}},
		{command: "X=a; c | { X=b; } > $X/log", want: []Target{at("a/log", R)}},
		{command: "X=a; c && { X=b; } > $X/log", want: []Target{at("a/log", R)}},
		// Nested groups.
		{command: "X=a; { { X=b; } > $X/a; } > $X/b", want: []Target{at("a/a", R), at("a/b", R)}},
		{command: "{ { cd b; } > x; } > y; echo > f", want: []Target{at("x", R), at("y", R), at("b/f", R)}},
		{command: "{ cd b; { cd c; } > x; } > y; echo > f", want: []Target{at("b/x", R), at("y", R), at("b/c/f", R)}},
		{command: "X=a; { X=b; { Y=c; } > $X/x; } > $Y/y", want: []Target{at("b/x", R)}, unknown: 1},
		{command: "X=a; { { X=b; }; } > $X/log", want: []Target{at("a/log", R)}},
		{command: "if c; then { cd b; } > log; fi", want: []Target{at("log", R)}},
		// A substitution in a target runs before the body too.
		{command: "{ cd b; } > \"$(echo > x)\"; echo > f", want: []Target{at("x", R), at("b/f", R)}, unknown: 1},
		{command: "X=a; { X=b; } > \"$(echo > $X/x)\"", want: []Target{at("a/x", R)}, unknown: 1},
		{command: "X=a; { X=b; } > \"`echo > $X/x`\"", want: []Target{at("a/x", R)}, unknown: 1},
		{command: "{ cd b; } > \"$({ cd c; } > x; echo > y)\"; echo > f", want: []Target{at("x", R), at("c/y", R), at("b/f", R)}, unknown: 1},
		{command: "X=a; { X=b; } > \"$({ :; } > x; echo > $X/y)\"", want: []Target{at("x", R), at("a/y", R)}, unknown: 1},
		// A heredoc's substitutions too.
		{command: "X=a; { X=b; } <<EOF\n$(echo > $X/x)\nEOF\necho > $X/f", want: []Target{at("b/f", R)}, unknown: 1},
		{command: "{ cd b; } <<EOF\n$(echo > x)\nEOF\necho > f", want: []Target{at("x", R), at("b/f", R)}},
		// A heredoc of a command in the group is read after its body.
		{command: "{ cd b; cat <<E; }\n$(echo > x)\nE", want: []Target{at("b/x", R)}},
		{command: "{ cd b; cat <<E; } > log\n$(echo > x)\nE", want: []Target{at("log", R), at("b/x", R)}},
		{command: "X=a; { X=b; cat <<E; }\n$(echo > $X/x)\nE", want: []Target{at("b/x", R)}},
		{command: "{ cd b; cat <<E; } <<F\n$(echo > x)\nE\n$(echo > y)\nF", want: []Target{at("b/x", R), at("y", R)}},
		{command: "{ cd b; } <<F; cat <<E\n$(echo > y)\nF\n$(echo > x)\nE", want: []Target{at("y", R), at("b/x", R)}},
		{command: "{ { cd b; cat <<E; } > log; }\n$(echo > x)\nE", want: []Target{at("log", R), at("b/x", R)}},
		// A nested shell's assignments are its own.
		{command: "X=a; { bash -c 'X=b'; } > $X/log", want: []Target{at("a/log", R)}},
		// A function's body: its assignments and cd are its own.
		{command: "X=a; f() { X=b; } > $X/log", want: []Target{at("a/log", R)}}, // placed where the definition is; TestBashFunctionCall checks that it asks (D115)
		{command: "f() { cd b; } > log; echo > f", want: []Target{at("log", R), at("f", R)}},
		// if, loops, case and subshells.
		{command: "X=a; if c; then X=b; fi > $X/log", want: []Target{at("a/log", R)}},
		{command: "if c; then cd b; fi > log", want: []Target{at("log", R)}},
		{command: "if cd b; then :; fi > log", want: []Target{at("log", R)}},
		{command: "X=a; while c; do X=b; done > $X/log", want: []Target{at("a/log", R)}},
		{command: "while c; do cd b; done > log", want: []Target{at("log", R)}},
		{command: "X=a; for X in b; do :; done > $X/log", want: []Target{at("a/log", R)}},
		{command: "X=a; for i in 1; do X=b; done > $X/log", want: []Target{at("a/log", R)}},
		{command: "for i in 1; do cd b; done > log", want: []Target{at("log", R)}},
		{command: "X=a; for i in 1; { X=b; } > $X/log", unknown: 1},
		{command: "X=a; case $v in a) X=b;; esac > $X/log", want: []Target{at("a/log", R)}},
		{command: "case $v in a) cd b;; esac > log", want: []Target{at("log", R)}},
		{command: "X=a; ( X=b ) > $X/log", want: []Target{at("a/log", R)}},
		{command: "( cd b ) > log; echo > f", want: []Target{at("log", R), at("f", R)}},
		{command: "X=a; if c; then Y=b; fi > $X/log", want: []Target{at("a/log", R)}},
	}
	for _, tt := range tests {
		got, unknown := Targets(tt.command, cwd)
		if diff := cmp.Diff(tt.want, got); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != tt.unknown {
			t.Errorf("Targets(%q): unknown = %d, want %d", tt.command, unknown, tt.unknown)
		}
	}
}

// Bodies cost a few steps each, opened and closed, however they nest or fail
// to close: no closing keyword walks the bodies open (#193). The steps are
// counted, not timed.
func TestTargetsFramesLinear(t *testing.T) {
	const n = 20 << 10
	for _, command := range []string{
		strings.Repeat("{ ", n) + strings.Repeat("fi; done; esac; ", n),
		"if c; then " + strings.Repeat("{ ", n) + strings.Repeat("X=b; ", n) + "fi",
		strings.Repeat("if c; then X=b; else ", n) + strings.Repeat("fi; ", n),
		"if c; then " + strings.Repeat("X=b; elif d; then ", n) + "fi",
		strings.Repeat("c && ", n) + "X=b",
		strings.Repeat("c && X=b; ", n),
		"case $v in " + strings.Repeat("a) X=b;; ", n) + "esac",
		strings.Repeat("while c; do ", n) + strings.Repeat("X=b; done; ", n),
		strings.Repeat("f() { X=b; }; ", n),
		strings.Repeat("for i in 1; { X=b; }; ", n),
		strings.Repeat("( X=b ); ", n),
		strings.Repeat("eval 'if c; then X=b; fi'; ", n),
		strings.Repeat("{ ", n) + strings.Repeat("X=b; } | c; ", n),
		strings.Repeat("{ X=b; ", n) + strings.Repeat("} | c; ", n),
		strings.Repeat("c |\n", n) + "X=b",
		strings.Repeat("for ((;;)) do X=b; cd a; done; ", n),
		strings.Repeat("c && cd a; if c; then cd b; else cd c; fi; ", n),
		strings.Repeat("{ X=b; cd /a; ", n) + strings.Repeat("} > $X/f 2> g; ", n),
		strings.Repeat("{ X=b; } > $X/f; ", n),
		strings.Repeat("{ ", n) + "X=b; " + strings.Repeat("} > $X/f; ", n),
		strings.Repeat("{ cat <<E; } <<F\nE\nF\n", n),
	} {
		r := globRun(command, cwd)
		if r.frames > len(command) {
			t.Errorf("%.20s… (%d bytes): %d steps", command, len(command), r.frames)
		}
	}
}

// Looking for assignments in arithmetic costs a few reads of each byte, not a
// read of the rest at each one: a long run such as 1aaa… took 30 s (#191).
// The bytes scanned are counted, not timed.
func TestTargetsArithLinear(t *testing.T) {
	run := "1" + strings.Repeat("a1", 50<<10)
	subs := strings.Repeat("a[", 50<<10)
	for _, command := range []string{
		"((" + run + "))",
		"let " + run,
		"echo $[" + run + "]",
		"echo ${" + run + "}",
		"echo ${X:=" + run + "}",
		"((" + subs + "))",
		"((" + subs + "]))",
		"((" + strings.Repeat("a ", 50<<10) + "= 1))",
		"((" + strings.Repeat("a", 100<<10) + "=1))",
		"let " + strings.Repeat("_a1", 30<<10) + "++",
	} {
		r := globRun(command, cwd)
		if r.arith > 4*len(command) {
			t.Errorf("%.20s… (%d bytes): arithmetic scanned %d bytes", command, len(command), r.arith)
		}
	}
}

// bash leaves a backslash-newline out before it reads the command, but in
// single quotes, a comment or the body of a heredoc whose delimiter is quoted:
// it may join a word, an operator, a variable's name or a heredoc's lines
// (#197). The results are bash 5.2's.
func TestTargetsLineContinuation(t *testing.T) {
	R, T := Redirect, Tee
	tests := []struct {
		os      string // "" for every system, else "unix"
		command string
		want    []Target
		unknown int
	}{
		// #197's two commands.
		{command: "X=a; \\\nX=b; echo > $X/f", want: []Target{at("b/f", R)}},
		{command: "X=b\\\n; echo > $X/f", want: []Target{at("b/f", R)}},

		// In a word: an assignment, its name, a keyword, a command's name.
		{command: "X=a\\\nb; echo > $X/f", want: []Target{at("ab/f", R)}},
		{command: "echo > a\\\nb", want: []Target{at("ab", R)}},
		{command: "X=a; X\\\n=b; echo > $X.f", want: []Target{at("b.f", R)}},
		{command: "if true; then echo > a; f\\\ni; echo > b", want: []Target{at("a", R), at("b", R)}},
		{command: "t\\\nee f", want: []Target{at("f", T)}},
		{command: "f\\\n() { echo > in; }; f", want: []Target{at("in", R)}},
		{command: "a=\\\n(1); echo > b.go", want: []Target{at("b.go", R)}},
		{command: "echo \\\n> f", want: []Target{at("f", R)}},

		// In double quotes too; not in single quotes, where it stays.
		{command: "echo > \"a\\\nb\"", want: []Target{at("ab", R)}},
		{os: "unix", command: "echo > 'a\\\nb'", want: []Target{at("a\\\nb", R)}},

		// In an operator.
		{command: "cat <\\\n<EOF\n> x\nEOF\necho > g", want: []Target{at("g", R)}},
		{command: "echo >\\\n| f", want: []Target{at("f", R)}},
		{command: "echo >\\\n> f", want: []Target{at("f", R)}},
		{command: "echo 2\\\n> f", want: []Target{at("f", R)}},
		{command: "true &\\\n& echo > f", want: []Target{at("f", R)}},
		{command: "cat <\\\n(echo > p)", want: []Target{at("p", R)}},
		{command: "time -\\\np tee f", want: []Target{at("f", T)}},
		{command: "echo ok >\\\n& f", want: []Target{at("f", R)}},
		{command: "echo > f |\\\n& cat", want: []Target{at("f", R)}},
		{command: "case x in x) echo > a;\\\n; *) echo > b;; esac", want: []Target{at("a", R), at("b", R)}},
		{command: "cat <<\\\nEOF\n$(echo > z)\nEOF", want: []Target{at("z", R)}},
		{command: "cat <<$\\\nX\n$(echo > a)\n$X", want: []Target{at("a", R)}},
		{command: "X=Y; cat <<$X\n$(echo > a)\nY\n$X\necho > b", want: []Target{at("a", R), at("b", R)}},

		// In a variable's name, or between $ and it.
		{command: "X=q; echo > $\\\nX", want: []Target{at("q", R)}},
		{command: "X=q; Y=r; XY=s; echo > $X\\\nY", want: []Target{at("s", R)}},
		{command: "X=q; echo > ${X\\\n}", want: []Target{at("q", R)}},
		{command: "X=q; echo > $\\\n{X}", want: []Target{at("q", R)}},
		{command: "X=q; echo > \"$\\\nX\"", want: []Target{at("q", R)}},
		{command: "echo > $\\\n(echo > in)", want: []Target{at("in", R)}, unknown: 1},

		// In arithmetic, which may assign.
		{command: "X=a; ((X\\\n=1)); echo > $X", unknown: 1},
		{command: "X=a; let X\\\n=1; echo > $X", unknown: 1},
		{command: "X=a; : $[X\\\n=1]; echo > $X", unknown: 1},
		{command: "X=a; : $((X\\\n=1)); echo > $X", unknown: 1},
		{command: "X=a; (\\\n(X=1)); echo > $X", unknown: 1},
		{command: "X=a; : $(\\\n(X=1)); echo > $X", unknown: 1},
		{command: "X=a; : $((X=1)\\\n); echo > $X.g", unknown: 1},
		{command: "X=a; : ${X\\\n:=b}; echo > $X", unknown: 1},
		// bash reads the )) of ((…)) with no continuation between: this one
		// does not close, and nothing runs.
		{command: "((1)\\\n); echo > f", want: nil},

		// In substitutions.
		{command: "echo $(echo > a\\\nb)", want: []Target{at("ab", R)}},
		{command: "echo `echo > a\\\nb`", want: []Target{at("ab", R)}},
		// bash leaves a backtick body's continuations out before it reads
		// the body: even from its quotes, comments and heredocs.
		{command: "echo `echo > 'a\\\nb'`", want: []Target{at("ab", R)}},
		{command: "echo `echo > $'a\\\nb'`", want: []Target{at("ab", R)}},
		{command: "echo `echo > a; # \\\necho > b`", want: []Target{at("a", R)}},
		{command: "echo `cat <<'X'\nx\\\nX\necho > a\nX\n`", want: nil},
		{command: "echo `echo > a\\\\\nb`", want: []Target{at("ab", R)}},
		{command: "echo `echo > a\\\\\\\nb`", want: []Target{at("ab", R)}},
		{command: "echo \"`echo > a\\\\\\\nb`\"", want: []Target{at("ab", R)}},
		{command: "cat <<EOF\n`echo > a\\\\\\\nb`\nEOF", want: []Target{at("ab", R)}},
		{os: "unix", command: "echo `echo > a\\\\\\\\\\\nb`", want: []Target{at("a\\b", R)}},

		// A heredoc whose delimiter is unquoted joins its lines; a quoted
		// one's does not.
		{command: "cat <<E\\\nOF\n$(echo > z)\nEOF", want: []Target{at("z", R)}},
		{command: "cat <<EOF\nEO\\\nF\necho > h\nEOF", want: []Target{at("h", R)}},
		{command: "cat <<EOF\nx\\\\\nEOF\necho > h", want: []Target{at("h", R)}},
		{command: "cat <<EOF\nx\\\nEOF\necho > h\nEOF\necho > i", want: []Target{at("i", R)}},
		{command: "cat <<EOF\n$\\\n(echo > s)\nEOF", want: []Target{at("s", R)}},
		{command: "cat <<'EOF'\nx\\\nEOF\necho > h", want: []Target{at("h", R)}},
		{command: "cat <<-EOF\n\tEO\\\n\tF\n\techo > h\nEOF", want: nil},

		// A comment ends at its newline.
		{command: "echo # c \\\necho > g", want: []Target{at("g", R)}},

		// A backslash before CR LF escapes the CR in Linux's bash, and
		// continues the line in Git Bash's, which may change any word after
		// it: the whole command is unknown.
		{command: "X=b\\\r\necho > $X.f", unknown: 1},
		{command: "echo > f\\\r\ng", unknown: 1},
		{command: "echo > \"f\\\r\ng\"", unknown: 1},
		{command: "echo > a; X=a; \\\r\nX=b; echo > $X.f", unknown: 1},
		{command: "X=a; X\\\r\n=b; echo > $X", unknown: 1},
		{command: "cat <<E\\\r\nOF\nx\nEOF\necho > a", unknown: 1},
		{command: "cat <<EOF\nEO\\\r\nF\necho > a\nEOF", unknown: 1},
		// A nested script may only hold one once its quotes are removed.
		{command: "echo > a; bash -c \"echo > b\\\\\"'\r\nc'", want: []Target{at("a", R)}, unknown: 1},
		{command: "echo > a; eval \"echo > b\\\\\"'\r\nc'", want: []Target{at("a", R)}, unknown: 1},
	}
	for _, tt := range tests {
		if tt.os == "unix" && runtime.GOOS == "windows" {
			continue
		}
		got, unknown := Targets(tt.command, cwd)
		if diff := cmp.Diff(tt.want, got); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != tt.unknown {
			t.Errorf("Targets(%q): unknown = %d, want %d", tt.command, unknown, tt.unknown)
		}
	}
}

// Looking past line continuations for an operator steps over each a few
// times, not once for every operator tried after it. The bytes stepped over
// are counted, not timed.
func TestTargetsContinuationLinear(t *testing.T) {
	run := strings.Repeat("\\\n", 50<<10)
	for _, command := range []string{
		"echo >" + run + "> f",
		"echo <" + run + "< f",
		"echo &" + run + "& x",
		"echo ;" + run + "; x",
		strings.Repeat(">\\\n", 50<<10),
		strings.Repeat("&\\\n", 50<<10),
		"echo $" + run + "X",
		"echo $X" + strings.Repeat("\\\nX", 50<<10),
		"echo $((" + strings.Repeat(")\\\n", 50<<10) + "))",
		"echo $((" + strings.Repeat("(\\\n", 50<<10) + "))",
		"cat <<EOF\n" + strings.Repeat("$\\\n", 50<<10) + "\nEOF",
	} {
		r := globRun(command, cwd)
		if r.conts > 4*len(command) {
			t.Errorf("%.20q… (%d bytes): stepped over %d bytes of continuations", command, len(command), r.conts)
		}
	}
}

// $'…' decodes bash 5.2's escapes, as Git Bash does (#202). One whose result
// is not certain, as a NUL that ends the string, a byte past ASCII or \x with
// no digit, makes the word unknown.
func TestTargetsAnsiC(t *testing.T) {
	R := Redirect
	tests := []struct {
		os      string // "" for every system, else "windows" or "unix"
		command string
		want    []Target
		unknown int
	}{
		{command: `echo > $'a\x41b'`, want: []Target{at("aAb", R)}},
		{command: `echo > $'a\x414'`, want: []Target{at("aA4", R)}},
		{command: `echo > $'a\X41b'`, want: []Target{at(`a\X41b`, R)}, os: "unix"},
		{command: `echo > $'a\101b'`, want: []Target{at("aAb", R)}},
		{command: `echo > $'a\1018'`, want: []Target{at("aA8", R)}},
		{command: `echo > $'a\'b'`, want: []Target{at("a'b", R)}},
		{command: `echo > $'a\u` + `0041b'`, want: []Target{at("aAb", R)}},
		{command: `echo > $'a\u41'`, want: []Target{at("aA", R)}},
		{command: `echo > $'a\U00000041b'`, want: []Target{at("aAb", R)}},
		{command: `echo > $'a\U000000411'`, want: []Target{at("aA1", R)}},
		{command: `echo > $'a\?b' $'\"'`, want: []Target{at("a?b", R)}, os: "unix"},
		{command: `echo > $'a\\b'`, want: []Target{at(`a\b`, R)}, os: "unix"},
		// An escape bash does not know keeps its backslash.
		{command: `echo > $'a\zb'`, want: []Target{at(`a\zb`, R)}, os: "unix"},
		{command: `echo > $'a\8b'`, want: []Target{at(`a\8b`, R)}, os: "unix"},
		{command: "echo > $'a\\\nb'", want: []Target{at("a\\\nb", R)}, os: "unix"},
		// Control characters: bash writes them; Git Bash writes another
		// character in their place, so on Windows the name is unknown.
		{command: `echo > $'a\nb'`, want: []Target{at("a\nb", R)}, os: "unix"},
		{command: `echo > $'a\tb'`, want: []Target{at("a\tb", R)}, os: "unix"},
		{command: `echo > $'a\eb\Ec\ad\be\ff\vg\rh'`, want: []Target{at("a\x1bb\x1bc\ad\be\ff\vg\rh", R)}, os: "unix"},
		{command: `echo > $'a\cAb\czc'`, want: []Target{at("a\x01b\x1ac", R)}, os: "unix"},
		{command: `echo > $'a\x4g'`, want: []Target{at("a\x04g", R)}, os: "unix"},
		{command: `echo > $'a\18'`, want: []Target{at("a\x018", R)}, os: "unix"},
		{command: `echo > $'a\nb'`, want: []Target{at("a\uf00ab", R)}, os: "windows"},
		{command: `echo > $'a\tb'`, want: []Target{at("a\uf009b", R)}, os: "windows"},
		{command: `echo > $'a\cAb'`, want: []Target{at("a\uf001b", R)}, os: "windows"},
		{command: "echo > \"a\tb\"", want: []Target{at("a\uf009b", R)}, os: "windows"},
		// So is a directory holding one, and what is written in it: placed as Git Bash names it (#279).
		{command: `cd $'d\nx'; echo > x`, want: []Target{at("d\uf00ax/x", R)}, os: "windows"},
		{command: `cd $'d\nx' && touch y`, want: []Target{at("d\uf00ax/y", Create)}, os: "windows"},
		{command: `pushd $'d\nx'; echo > x`, want: []Target{at("d\uf00ax/x", R)}, os: "windows"},
		{command: `cd $'d\x41'/$'\cA'; cp a b`, want: []Target{at("dA/\uf001/b", Copy)}, os: "windows"},
		{command: "cd \"d\tx\"; echo > y", want: []Target{at("d\uf009x/y", R)}, os: "windows"},
		{command: `cd $'d\nx'; echo > x`, want: []Target{at("d\nx/x", R)}, os: "unix"},
		{command: `cd $'d\x41'; echo > x`, want: []Target{at("dA/x", R)}},
		// Git Bash writes " * : < > ? | in a name as other characters too
		// (#207); DEL it keeps.
		{command: `echo > 'a|b'`, want: []Target{at("a\uf07cb", R)}, os: "windows"}, // placed as Git Bash names it (#279)
		{command: `echo > 'a>b' 'q"1' 'l<3'`, want: []Target{at("a\uf03eb", R)}, os: "windows"},
		{command: `echo > $'a\x3eb'`, want: []Target{at("a\uf03eb", R)}, os: "windows"},
		{command: `echo > 'ab:c'`, want: []Target{at("ab\uf03ac", R)}, os: "windows"},
		{command: `echo > 'a:b'`, unknown: 1, os: "windows"},
		{command: `echo > 'a?b'`, want: []Target{at("a\uf03fb", R)}, os: "windows"},
		{command: `echo > 'a*b'`, want: []Target{at("a\uf02ab", R)}, os: "windows"},
		{command: `echo > nomatch*`, unknown: 1, os: "windows"},
		{command: `cd 'e:y'; echo > z`, unknown: 1, os: "windows"},
		{command: `cp a 'x|y/'`, unknown: 1, os: "windows"},
		{command: `echo > 'a|b'`, want: []Target{at("a|b", R)}, os: "unix"},
		{command: `echo > $'a\x7fb'`, want: []Target{at("a\x7fb", R)}},
		{command: `echo > /c/x/a.go`, want: []Target{{Path: `C:\x\a.go`, Kind: R}}, os: "windows"},
		{command: `echo > C:/x/a.go`, want: []Target{{Path: `C:\x\a.go`, Kind: R}}, os: "windows"},
		// Not certain: unknown.
		{command: `echo > $'a\0b'`, unknown: 1},
		{command: `echo > $'a\400'`, unknown: 1},
		{command: `echo > $'a\777'`, unknown: 1},
		{command: `echo > $'a\xff'`, unknown: 1},
		{command: `echo > $'a\xg'`, unknown: 1},
		{command: `echo > $'a\x'`, unknown: 1},
		{command: `echo > $'a\u'`, unknown: 1},
		{command: `echo > $'a\u` + `00e9'`, unknown: 1},
		{command: `echo > $'a\u41b'`, unknown: 1},
		{command: `echo > $'a\U0001F600'`, unknown: 1},
		{command: `echo > $'a\c@'`, unknown: 1},
		{command: `echo > $'a\c?'`, unknown: 1},
		{command: `echo > $'a\c1'`, unknown: 1},
		{command: `echo > $'a\c\\x'`, unknown: 1},
		// A heredoc ends at its decoded delimiter.
		{command: "cat <<$'E\\x4fF'\necho > a\nEOF\necho > b", want: []Target{at("b", R)}},
		{command: "cat <<$'E\\0F'\necho > a\nE\necho > b", unknown: 1},
		// A nested script is read as decoded.
		{command: `bash -c $'echo > a\necho > b'`, want: []Target{at("a", R), at("b", R)}},
		{command: `bash -c $'echo > \x61'`, want: []Target{at("a", R)}},
		{command: `eval $'echo > a\x3b echo > b'`, want: []Target{at("a", R), at("b", R)}},
		// And the CR LF guard sees the decoded text.
		{command: `echo > a; bash -c $'X=a; X\\\r\n=b; echo > $X.f'`, want: []Target{at("a", R)}, unknown: 1},
		{command: `X=$'\\\r\n'; eval "echo > c${X}d"`, unknown: 1},
		{command: `echo > a; eval $'echo > b\\\r\nc'`, want: []Target{at("a", R)}, unknown: 1},
	}
	old := windows
	t.Cleanup(func() { windows = old })
	for _, tt := range tests {
		// Every row runs on every system, as on the one it names.
		windows = tt.os == "windows" || tt.os == "" && old
		got, unknown := Targets(tt.command, cwd)
		// A Windows path is only built as Windows has it there: elsewhere
		// filepath keeps the slashes, and only the unknown count is checked.
		if tt.os != "windows" || runtime.GOOS == "windows" {
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
			}
		}
		if unknown != tt.unknown {
			t.Errorf("Targets(%q): unknown = %d, want %d", tt.command, unknown, tt.unknown)
		}
	}
}

// Checking for names Git Bash remaps costs the word, not the directory it
// resolves in: a cd before each target grows the directory, which checked
// every time made a long command quadratic (#207). The bytes checked are
// counted, not timed.
func TestTargetsRemappedLinear(t *testing.T) {
	old := windows
	windows = true
	t.Cleanup(func() { windows = old })
	for _, command := range []string{
		strings.Repeat("cd a; echo > f; ", 16<<10),
		strings.Repeat("cd a; cp x y/; ", 16<<10),
	} {
		r := globRun(command, cwd)
		if r.named == 0 || r.named > len(command) {
			t.Errorf("%.20q… (%d bytes): checked %d bytes for remapped names", command, len(command), r.named)
		}
	}
}

// With no directory to resolve against, a relative target is unknown.
func TestTargetsNoCwd(t *testing.T) {
	got, unknown := Targets("echo > a", "")
	if len(got) != 0 || unknown != 1 {
		t.Errorf("Targets = %v, unknown %d; want none, 1 unknown", got, unknown)
	}
}

// Targets reads no file but for globs: a directory that does not exist is
// as good as any.
func TestTargetsReadsNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "no", "such", "dir")
	got, _ := Targets("cd sub && cat > a.go <<EOF\nx\nEOF", dir)
	want := []Target{{Path: filepath.Join(dir, "sub", "a.go"), Kind: Redirect}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
}

func TestTargetsGlob(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"a.go", "b.go"} {
		if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "src", f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := Targets("sed -i s/a/b/ src/*.go", dir)
	want := []Target{
		{Path: filepath.Join(dir, "src", "a.go"), Kind: SedInPlace},
		{Path: filepath.Join(dir, "src", "b.go"), Kind: SedInPlace},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("with matches (-want +got):\n%s", diff)
	}
	// No match: the word stays as written, as in bash; unknown on Windows,
	// where Git Bash writes its star as another character.
	got, unknown := Targets("sed -i s/a/b/ src/*.ts", dir)
	want, n := []Target{{Path: filepath.Join(dir, "src", "*.ts"), Kind: SedInPlace}}, 0
	if runtime.GOOS == "windows" {
		want, n = nil, 1
	}
	if diff := cmp.Diff(want, got); diff != "" || unknown != n {
		t.Errorf("no match (-want +got):\n%s, unknown %d, want %d", diff, unknown, n)
	}
	// A quoted star is a character.
	got, unknown = Targets(`echo > "src/*.go"`, dir)
	want, n = []Target{{Path: filepath.Join(dir, "src", "*.go"), Kind: Redirect}}, 0
	if runtime.GOOS == "windows" {
		want, n = []Target{{Path: filepath.Join(dir, "src", "\uf02a.go"), Kind: Redirect}}, 0 // placed as Git Bash names it (#207, #279)
	}
	if diff := cmp.Diff(want, got); diff != "" || unknown != n {
		t.Errorf("quoted (-want +got):\n%s, unknown %d, want %d", diff, unknown, n)
	}
	// Fixed text Git Bash looks up under another name matches nothing, even
	// where Windows has it, as a file's stream: unknown there (#207).
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(filepath.Join(dir, "src", "a.go:s"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, unknown = Targets("rm */a.go:s", dir)
	want, n = []Target{{Path: filepath.Join(dir, "*", "a.go:s"), Kind: Remove}}, 0
	if runtime.GOOS == "windows" {
		want, n = nil, 1
	}
	if diff := cmp.Diff(want, got); diff != "" || unknown != n {
		t.Errorf("remapped fixed text (-want +got):\n%s, unknown %d, want %d", diff, unknown, n)
	}
}

// A backslash in a directory separates on Windows only, so a .. after it goes
// up one level there: joining a name must leave that to Abs.
func TestTargetsCopyBackslashDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "a", "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		command       string
		windows, unix string
	}{
		{`cp x 'a\b/../c'`, "a/c/x", "c/x"},
		{`cp -t 'a\b/../c' x`, "a/c/x", "c/x"},
		{`cp x 'a\b/..'`, "a/x", "x"},
	}
	for _, tt := range tests {
		rel := tt.unix
		if runtime.GOOS == "windows" {
			rel = tt.windows
		}
		want := []Target{{Path: filepath.Join(dir, filepath.FromSlash(rel)), Kind: Copy}}
		got, _ := Targets(tt.command, dir)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
	}
}

// A glob's * and ? skip a name starting with a dot, unless the pattern starts
// with one, and a pattern ending in / matches directories, as in bash.
func TestTargetsGlobNames(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"dst", "bak/sub"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"bak/.hidden", "bak/plain"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(f)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	file := func(rel string, k Kind) Target {
		return Target{Path: filepath.Join(dir, filepath.FromSlash(rel)), Kind: k}
	}
	tests := []struct {
		command string
		want    []Target
	}{
		{"rm bak/*", []Target{file("bak/plain", Remove), file("bak/sub", Remove)}},
		{"rm bak/.*", []Target{file("bak/.hidden", Remove)}},
		{"rm bak/?hidden", []Target{file("bak/?hidden", Remove)}},
		{"rm bak/[.]hidden", []Target{file("bak/[.]hidden", Remove)}},
		{"cp bak/* dst/", []Target{file("dst/plain", Copy), file("dst/sub", Copy)}},
		{"cp -r bak/*/ dst/", []Target{file("dst/sub", Copy)}},
		{"rm -r bak/*/", []Target{file("bak/sub", Remove)}},
		{"rm -r bak/p*/", []Target{file("bak/p*", Remove)}},
		// A fixed last segment must exist.
		{"rm b*/plain", []Target{file("bak/plain", Remove)}},
		{"rm b*/none", []Target{file("b*/none", Remove)}},
	}
	for _, tt := range tests {
		got, unknown := Targets(tt.command, dir)
		want, n := written(tt.want)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != n {
			t.Errorf("Targets(%q): unknown = %d, want %d", tt.command, unknown, n)
		}
	}
}

// A bracket set takes ! as bash does, and a ] first in it is a member.
func TestTargetsGlobSets(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"_x.go", "a.go", ".h.go", "!x", "]x"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		os      string // "" for every system, else "windows" or "unix"
		command string
		want    []string
	}{
		{command: "rm [!_]*.go", want: []string{"a.go"}},
		{command: "rm [^_]*.go", want: []string{"a.go"}},
		{command: "rm [!a-z]*.go", want: []string{"_x.go"}},
		{command: "rm [_a]*.go", want: []string{"_x.go", "a.go"}},
		{command: "rm x[!]", want: []string{"x[!]"}},
		{command: "rm [a!]x", want: []string{"!x"}},
		{command: "rm [!x", want: []string{"[!x"}},
		{os: "unix", command: "rm []]x", want: []string{"]x"}},
		{os: "unix", command: "rm [!]]x", want: []string{"!x"}},
		{os: "unix", command: "rm []!]x", want: []string{"!x", "]x"}},
	}
	for _, tt := range tests {
		if tt.os == "windows" && runtime.GOOS != "windows" || tt.os == "unix" && runtime.GOOS == "windows" {
			continue
		}
		var want []Target
		for _, f := range tt.want {
			want = append(want, Target{Path: filepath.Join(dir, f), Kind: Remove})
		}
		got, unknown := Targets(tt.command, dir)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != 0 {
			t.Errorf("Targets(%q): unknown = %d", tt.command, unknown)
		}
	}
	// filepath.Match has no escape on Windows, so no ] in a set: such a
	// glob is unknown there, never the word as written (#211).
	if runtime.GOOS == "windows" {
		for _, command := range []string{"rm []]x", "rm [!]]x", "rm []!]x"} {
			if got, unknown := Targets(command, dir); len(got) != 0 || unknown != 1 {
				t.Errorf("Targets(%q) = %v, unknown %d; want none, unknown 1", command, got, unknown)
			}
		}
	}
	if got, _ := Targets("sed -i s/a/b/ [!_]*.go", dir); len(got) != 1 || got[0].Kind != SedInPlace {
		t.Errorf("sed: %v", got)
	}
}

func TestChild(t *testing.T) {
	sep := string(filepath.Separator)
	for dir, want := range map[string]string{sep: sep + "a", sep + "b": sep + "b" + sep + "a"} {
		if got := child(dir, "a"); got != want {
			t.Errorf("child(%q, a) = %q, want %q", dir, got, want)
		}
	}
}

func TestMatchPattern(t *testing.T) {
	old := windows
	t.Cleanup(func() { windows = old })
	// "" stands for a segment filepath.Match cannot be told on Windows.
	// \x01 marks a quoted *, \x03 a quoted [, \x04 a quoted ], \x06 a quoted !
	// and \x08 a quoted - (#211).
	for _, tt := range []struct{ seg, unix, windows string }{
		{"*.go", "*.go", "*.go"},
		{"[!_]*.go", "[^_]*.go", "[^_]*.go"},
		{"[^_]x", "[^_]x", "[^_]x"},
		{"[a!]", "[a!]", "[a!]"},
		{"a[!b]c[!d]", "a[^b]c[^d]", "a[^b]c[^d]"},
		{"[]]x", `[\]]x`, ""},
		{"[!]]x", `[^\]]x`, ""},
		{"[]!]x", `[\]!]x`, ""},
		{"[!x", `\[!x`, "[[]!x"},
		{"[!]", `\[!]`, "[[]!]"},
		{"[]", `\[]`, "[[]]"},
		{"a\x01b*", `a\*b*`, "a[*]b*"},
		{"a\x03b*", `a\[b*`, "a[[]b*"},
		{"[a\x04]x", `[a\]]x`, ""},
		{"[\x06a]x", `[\!a]x`, "[!a]x"},
		{"[a\x08c]x", `[a\-c]x`, ""},
		{"x\x04", `x\]`, "x]"},
		{"[![!x]", "[^[!x]", "[^[!x]"},
		{`\[!x]`, `\[!x]`, `\[^x]`},
		{`[!\]]x`, `[^\]]x`, `[^\]]x`},
		{`[a\]!]`, `[a\]!]`, `[a\]!]`},
		{`[\][!a]`, `[\][!a]`, `[\][^a]`},
		{`a\`, `a\`, `a\`},
	} {
		windows = false
		if got, ok := matchPattern(tt.seg); got != tt.unix || !ok {
			t.Errorf("matchPattern(%q) = %q, %v, want %q", tt.seg, got, ok, tt.unix)
		}
		windows = true
		if got, ok := matchPattern(tt.seg); got != tt.windows || ok != (tt.windows != "") {
			t.Errorf("on Windows, matchPattern(%q) = %q, %v, want %q", tt.seg, got, ok, tt.windows)
		}
	}
}

// A glob source copied into a directory lands under the names it matches.
func TestTargetsCopyGlob(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"a", ".claude"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"settings.json", "x.go"} {
		if err := os.WriteFile(filepath.Join(dir, "a", f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	in := func(d, f string) string { return filepath.Join(dir, d, f) }
	tests := []struct {
		command string
		want    []Target
	}{
		{"cp a/* .claude/", []Target{
			{Path: in(".claude", "settings.json"), Kind: Copy},
			{Path: in(".claude", "x.go"), Kind: Copy},
		}},
		{"mv a/* .claude/", []Target{
			{Path: in("a", "settings.json"), Kind: Remove},
			{Path: in(".claude", "settings.json"), Kind: Copy},
			{Path: in("a", "x.go"), Kind: Remove},
			{Path: in(".claude", "x.go"), Kind: Copy},
		}},
		{"cp -t .claude a/*.json", []Target{{Path: in(".claude", "settings.json"), Kind: Copy}}},
		// Quoted, or matching nothing, the word stays as written, as in bash.
		{"cp 'a/*' .claude/", []Target{{Path: in(".claude", "*"), Kind: Copy}}},
		{"cp a/*.zz .claude/", []Target{{Path: in(".claude", "*.zz"), Kind: Copy}}},
		{"mv a/*.zz .claude/", []Target{
			{Path: in("a", "*.zz"), Kind: Remove},
			{Path: in(".claude", "*.zz"), Kind: Copy},
		}},
	}
	for _, tt := range tests {
		got, unknown := Targets(tt.command, dir)
		want, n := placed(tt.want)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", tt.command, diff)
		}
		if unknown != n {
			t.Errorf("Targets(%q): unknown = %d, want %d", tt.command, unknown, n)
		}
	}

	t.Run("over the budget", func(t *testing.T) {
		old := maxGlobEntries
		maxGlobEntries = 1
		t.Cleanup(func() { maxGlobEntries = old })
		if got, unknown := Targets("mv a/* .claude/", dir); len(got) != 0 || unknown != 1 {
			t.Errorf("%v, unknown %d; want none, 1 unknown", got, unknown)
		}
	})
	t.Run("past the target cap", func(t *testing.T) {
		for i := range maxTargets + 10 {
			if err := os.WriteFile(filepath.Join(dir, "a", fmt.Sprint("f", i)), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if got, _ := Targets("cp a/* .claude/", dir); len(got) != maxTargets {
			t.Errorf("%d targets, want the cap %d", len(got), maxTargets)
		}
	})
}

// A directory given as Git Bash writes it keeps that form when a file's name
// is joined to it, or Windows reads it as a path with no drive.
func TestTargetsCopyIntoGitBashPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	word := filepath.ToSlash(dir)
	if runtime.GOOS == "windows" {
		word = "/" + strings.ToLower(word[:1]) + word[2:]
	}
	file := filepath.Join(dir, ".claude", "settings.json")
	for _, c := range []string{
		"cp settings.json '" + word + "/.claude/'",
		"cp -t '" + word + "/.claude' settings.json",
	} {
		got, unknown := Targets(c, dir)
		if diff := cmp.Diff([]Target{{Path: file, Kind: Copy}}, got); diff != "" {
			t.Errorf("Targets(%q) (-want +got):\n%s", c, diff)
		}
		if unknown != 0 {
			t.Errorf("Targets(%q): unknown = %d", c, unknown)
		}
	}
}

// A glob reads at most a budget of directory entries: past it, its target is
// unknown, so a glob over a whole drive costs no more than a small one. The
// cost is counted in entries read, the unit of the budget, not timed: a clock
// measures the machine's load as well (#135).
func TestTargetsGlobBudget(t *testing.T) {
	old := maxGlobEntries
	maxGlobEntries = 100
	t.Cleanup(func() { maxGlobEntries = old })
	dir := t.TempDir()
	for i := range 15 {
		for j := range 15 {
			if err := os.MkdirAll(filepath.Join(dir, fmt.Sprint("d", i), fmt.Sprint("e", j)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	const command = "rm -f */*/*.xyz; echo > */*/*/*.q"
	// The tree holds 15 + 225 entries: the first glob alone would read them all.
	r := globRun(command, dir)
	// One more than the budget: that is how a read finds it spent.
	if r.entries > maxGlobEntries+1 {
		t.Errorf("globs over the budget read %d entries, budget %d", r.entries, maxGlobEntries)
	}
	got, unknown := Targets(command, dir)
	if len(got) != 0 || unknown != 2 {
		t.Errorf("over the budget: %v, unknown %d; want none, 2 unknown", got, unknown)
	}
	// Within it, a glob still matches.
	if got, _ := Targets("echo > d1/*", dir); len(got) != 15 {
		t.Errorf("within the budget: %d matches, want 15", len(got))
	}
}

// The budget is in entries, not directories: everything up to it expands.
func TestTargetsGlobBudgetBound(t *testing.T) {
	flat := t.TempDir()
	for i := range maxGlobEntries {
		if err := os.WriteFile(filepath.Join(flat, fmt.Sprint("f", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, unknown := Targets("rm *", flat); len(got) != maxTargets || unknown != 0 {
		t.Errorf("%d files: %d targets, unknown %d", maxGlobEntries, len(got), unknown)
	}
	if err := os.WriteFile(filepath.Join(flat, "one more"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, unknown := Targets("rm *", flat); len(got) != 0 || unknown != 1 {
		t.Errorf("%d files: %d targets, unknown %d", maxGlobEntries+1, len(got), unknown)
	}

	dir := t.TempDir()
	for i := range 300 {
		d := filepath.Join(dir, fmt.Sprint("d", i))
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for j := range 5 {
			if err := os.WriteFile(filepath.Join(d, fmt.Sprint("f", j, ".go")), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got, unknown := Targets("sed -i s/a/b/ */*.go", dir); len(got) != maxTargets || unknown != 0 {
		t.Errorf("300 directories of 5 files: %d targets, unknown %d", len(got), unknown)
	}
}

// A glob whose pattern cannot be resolved, or one after maxGlob files have
// matched, is unknown: cp does not copy to the word as written, as it would
// when nothing matches (#208).
func TestTargetsGlobUnresolved(t *testing.T) {
	g := t.TempDir()
	for _, f := range []string{"a.go", "b.go"} {
		if err := os.WriteFile(filepath.Join(g, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	many := t.TempDir()
	for i := range maxGlob {
		if err := os.WriteFile(filepath.Join(many, fmt.Sprint("f", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(g, "dst")
	cd := "cd " + filepath.ToSlash(g) + "; "
	cp := "cp -t " + filepath.ToSlash(dst) + " *.go"
	want := []Target{{filepath.Join(dst, "a.go"), Copy}, {filepath.Join(dst, "b.go"), Copy}}
	if got, unknown := Targets(cd+cp, cwd); !slices.Equal(got, want) || unknown != 0 {
		t.Errorf("resolved: %v, unknown %d; want %v", got, unknown, want)
	}
	for name, command := range map[string]string{
		"copy budget spent": deepDir + strings.Repeat("echo > f; ", 300) + cd + cp,
		"past maxPath":      cd + "cp -t " + filepath.ToSlash(dst) + " " + strings.Repeat("a/", maxPath/2) + "*.go",
		"unknown directory": "cd $X; " + cp,
		"past maxGlob":      "rm " + filepath.ToSlash(many) + "/*; " + cd + cp,
	} {
		got, unknown := Targets(command, cwd)
		for _, tg := range got {
			if strings.Contains(tg.Path, "*") || strings.HasPrefix(tg.Path, dst) {
				t.Errorf("%s: target %s", name, tg.Path)
			}
		}
		if unknown == 0 {
			t.Errorf("%s: no unknown", name)
		}
	}
}

// The budgets span a command: once one is spent no glob reads anything, however
// many follow. A directory with nothing in it spends steps, as does a path.
func TestTargetsGlobBudgetHolds(t *testing.T) {
	old, oldSteps := maxGlobEntries, maxGlobSteps
	maxGlobEntries = 10
	t.Cleanup(func() { maxGlobEntries, maxGlobSteps = old, oldSteps })
	dir := t.TempDir()
	for i := range 50 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint("f", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	empty := t.TempDir()
	for _, tt := range []struct{ name, dir, command string }{
		{"rm", dir, "rm" + strings.Repeat(" *", 20)},
		{"cp", dir, "cp" + strings.Repeat(" *", 20) + " ."},
		{"mv", dir, "mv" + strings.Repeat(" *", 20) + " ."},
		{"redirect", dir, strings.Repeat("echo > *; ", 20)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := globRun(tt.command, tt.dir)
			// One more than the budget: that is how a read finds it spent.
			if r.entries > maxGlobEntries+1 {
				t.Errorf("read %d entries, budget %d", r.entries, maxGlobEntries)
			}
			if r.unknown == 0 {
				t.Error("no glob reported over the budget")
			}
		})
	}

	maxGlobEntries = old
	nested := t.TempDir()
	for _, d := range []string{"d1", "d2"} {
		if err := os.Mkdir(filepath.Join(nested, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The path of the directory itself is walked too, a step a segment.
	depth := func(dir string) int {
		return strings.Count(dir[len(filepath.VolumeName(dir)):], string(filepath.Separator))
	}
	for _, tt := range []struct {
		name, dir, command string
		steps              int // beyond the directory's own path
	}{
		{"an empty directory", empty, "rm *", 1},
		{"no such directory", empty, "rm no/*", 2},
		{"fixed segments first", empty, "rm a/b/c/*", 4},
		{"each match its own", nested, "rm */a/*", 5},
		{"a fixed last segment", nested, "rm */a", 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got, want := globRun(tt.command, tt.dir).steps, depth(tt.dir)+tt.steps; got != want {
				t.Errorf("took %d steps, want %d", got, want)
			}
		})
	}

	for _, tt := range []struct{ name, dir, command string }{
		{"empty directories", empty, "rm" + strings.Repeat(" *", 20)},
		{"no such directories", empty, "rm" + strings.Repeat(" no/*", 20)},
		{"a long path", empty, "rm " + strings.Repeat("a/", 20) + "*"},
		{"a long path after a glob", nested, "rm */" + strings.Repeat("a/", 20) + "*"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			maxGlobSteps = depth(tt.dir) + 8
			t.Cleanup(func() { maxGlobSteps = oldSteps })
			r := globRun(tt.command, tt.dir)
			if r.unknown == 0 {
				t.Errorf("no glob reported over a budget of %d steps", maxGlobSteps)
			}
			if r.steps > maxGlobSteps+depth(tt.dir)+21 {
				t.Errorf("took %d steps, budget %d", r.steps, maxGlobSteps)
			}
		})
	}
}

// globRun returns what command's globs spent.
func globRun(command, dir string) *results {
	r := &results{seen: map[string]int{}}
	p := &parser{src: command, res: r, vars: map[string]string{}, dyn: map[string]bool{}, dir: dir, dirOK: true}
	p.list("")
	return r
}

// A path as long as a command can be costs no more than its length: walked a
// segment at a time and cleaned at each, the first of these took 1m30s, and
// on the step budget it still copies the path at each step. The cost is
// counted in bytes allocated, not timed: a clock measures the machine's load
// as well (#138). These take 10 to 21 bytes for each byte of the command. In a
// directory where * matches, the fixed segments after it are joined once for
// each match, not copied at each one: a copy at each took 650 MB (#141). A
// segment too long to be a name is not joined to any: after the 1,999 matches
// * may read, joined to each, it took 1.5 GB (#143).
func TestTargetsLongPathsLinear(t *testing.T) {
	long := strings.Repeat(strings.Repeat("a", 50)+"/", maxCommand/51-1)
	name := strings.Repeat("a", maxCommand-16)
	for _, matches := range []int{0, 1, 2, 3, maxGlobEntries - 1} {
		dir := t.TempDir()
		for i := range matches {
			if err := os.Mkdir(filepath.Join(dir, fmt.Sprint("d", i)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, command := range []string{
			"rm " + strings.Repeat("a/", maxCommand/2-3) + "*",
			"rm " + long + "*",
			"rm */" + strings.Repeat("a/", maxCommand/2-4) + "*",
			"rm */" + long + "x",
			"rm */" + name,
			"rm */" + name + "/*",
			// Only Windows drops trailing dots: elsewhere this is too long.
			"rm */" + name[:1000] + strings.Repeat(".", len(name)-1000),
		} {
			if windows && strings.HasSuffix(command, ".") {
				continue
			}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			Targets(command, dir)
			runtime.ReadMemStats(&after)
			if got, budget := after.TotalAlloc-before.TotalAlloc, 64*uint64(len(command)); got > budget {
				t.Errorf("a path of %d bytes, * matching %d, allocated %d MiB, budget %d MiB", len(command), matches, got>>20, budget>>20)
			}
		}
	}
}

// A segment too long to be a name gives what the walk gave when it built each
// path and found none: the word as written, the same unknowns, and the same
// steps, a step for each segment of the run and each Open of a glob after it
// (#143). These ran on the walk before it, with the same results.
func TestTargetsGlobTooLong(t *testing.T) {
	oldEntries, oldSteps, oldWindows := maxGlobEntries, maxGlobSteps, windows
	t.Cleanup(func() { maxGlobEntries, maxGlobSteps, windows = oldEntries, oldSteps, oldWindows })
	long := strings.Repeat("a", maxName+1)
	cjk := strings.Repeat("名", 255) // 255 UTF-16 units, 765 bytes
	for _, tt := range []struct {
		windows bool
		seg     string
		want    bool
	}{
		{false, strings.Repeat("a", maxName), false},
		{true, strings.Repeat("a", maxName), false},
		{false, long, true},
		{true, long, true},
		{false, "a" + strings.Repeat(".", 2*maxName), true},
		{false, "a" + strings.Repeat(" ", 2*maxName), true},
		{true, "a" + strings.Repeat(".", 2*maxName), false},
		{true, "a" + strings.Repeat(" ", 2*maxName), false},
		{false, cjk + ":" + cjk, true},
		{true, cjk + ":" + cjk, false},
		{true, cjk + ":" + cjk + ":$DATA", false},
		{true, long + ":s", true},
		{true, "f:" + long, true},
	} {
		windows = tt.windows
		if got := tooLong(tt.seg); got != tt.want {
			t.Errorf("windows %v, a segment of %d bytes: too long %v, want %v", tt.windows, len(tt.seg), got, tt.want)
		}
	}
	windows = oldWindows

	dir := t.TempDir()
	for _, d := range []string{"d0", "d1"} {
		if err := os.MkdirAll(filepath.Join(dir, d, "a"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A file among the matches, a base no path goes under.
	mixed := t.TempDir()
	if err := os.Mkdir(filepath.Join(mixed, "d0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mixed, "f"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	depth := strings.Count(dir[len(filepath.VolumeName(dir)):], string(filepath.Separator))
	if strings.Count(mixed[len(filepath.VolumeName(mixed)):], string(filepath.Separator)) != depth {
		t.Fatal("two temporary directories at different depths")
	}
	for _, tt := range []struct {
		name, command string
		targets       []string
		unknown       int
		steps         int  // beyond the directory's own path
		budget        int  // steps beyond the directory's own path; 0 is the default
		entries       int  // the entries budget; 0 is the default
		mixed         bool // in the directory with a file among the matches
	}{
		{name: "last", command: "rm */" + long, targets: []string{"*/" + long}, steps: 3},
		{name: "then a glob", command: "rm */" + long + "/*", targets: []string{"*/" + long + "/*"}, steps: 5},
		{name: "after a fixed one", command: "rm */a/" + long, targets: []string{"*/a/" + long}, steps: 5},
		{name: "then a fixed one", command: "rm */" + long + "/a", targets: []string{"*/" + long + "/a"}, steps: 5},
		{name: "then a glob and more", command: "rm */" + long + "/*/x", targets: []string{"*/" + long + "/*/x"}, steps: 5},
		{name: "in a run, then a glob", command: "rm */a/" + long + "/b/*", targets: []string{"*/a/" + long + "/b/*"}, steps: 9},
		{name: "no match before it", command: "rm x*/" + long, targets: []string{"x*/" + long}, steps: 1},
		{name: "no such directory", command: "rm no/*/" + long, targets: []string{"no/*/" + long}, steps: 2},
		{name: "a file among the bases", command: "rm */" + long, targets: []string{"*/" + long}, steps: 3, mixed: true},
		{name: "a file among the bases, then a glob", command: "rm */" + long + "/*", targets: []string{"*/" + long + "/*"}, steps: 5, mixed: true},
		{name: "the run over the budget", command: "rm */" + long, unknown: 1, steps: 2, budget: 1},
		{name: "the glob after over the budget", command: "rm */" + long + "/*", unknown: 1, steps: 4, budget: 3},
		{name: "and every glob after", command: "rm */" + long + " *", unknown: 2, steps: 2, budget: 1},
		{name: "over the entries budget", command: "rm */" + long, unknown: 1, steps: 1, entries: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			maxGlobSteps, maxGlobEntries = oldSteps, oldEntries
			if tt.budget > 0 {
				maxGlobSteps = depth + tt.budget
			}
			if tt.entries > 0 {
				maxGlobEntries = tt.entries
			}
			d := dir
			if tt.mixed {
				d = mixed
			}
			r := globRun(tt.command, d)
			var got []string
			for _, target := range r.out {
				rel, err := filepath.Rel(d, target.Path)
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, filepath.ToSlash(rel))
			}
			// A glob matching nothing is unknown where Git Bash writes its
			// star as another character (#207).
			var targets []string
			unknown := tt.unknown
			for _, rel := range tt.targets {
				if windows && strings.ContainsAny(rel, "*?") {
					unknown++
				} else {
					targets = append(targets, rel)
				}
			}
			if !slices.Equal(got, targets) || r.unknown != unknown || r.steps != depth+tt.steps {
				t.Errorf("targets %q, unknown %d, %d steps; want %q, %d, %d",
					got, r.unknown, r.steps-depth, targets, unknown, tt.steps)
			}
		})
	}
}

// On Windows a segment can name a file's stream, 255 UTF-16 units each for the
// name and the stream: 1,531 bytes of UTF-8 that exist, not too long (#143).
// Git Bash looks the colon up as another character, so the glob matches
// nothing, and the word is unknown (#207).
func TestTargetsGlobStream(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("streams are NTFS's")
	}
	dir := t.TempDir()
	name, stream := strings.Repeat("名", 255), strings.Repeat("流", 255)
	if err := os.Mkdir(filepath.Join(dir, "d0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d0", name), nil, 0o644); err != nil {
		t.Skipf("no name of 255 units here: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d0", name+":"+stream), []byte("x"), 0o644); err != nil {
		t.Skipf("no stream here: %v", err)
	}
	if len(name+":"+stream) <= maxName {
		t.Fatalf("a segment of %d bytes is not past maxName", len(name+":"+stream))
	}
	if tooLong(name + ":" + stream) {
		t.Errorf("a stream that exists is too long")
	}
	got, unknown := Targets("rm */"+name+":"+stream, dir)
	if len(got) != 0 || unknown != 1 {
		t.Errorf("targets %v, unknown %d; want none, 1 unknown", got, unknown)
	}
}

// Linear in the command. This one keeps a clock: there is no count to read
// back, as the slow algorithm rescanned the command's words for every array.
// It runs on four times the size cap, the parser called directly: linear, that
// takes about 0.1 s; quadratic, it took 1m48s (4.4 s at the cap). The 30 s
// limit is far above any stall of a loaded machine and well under that (#138).
func TestTargetsArraysLinear(t *testing.T) {
	for _, command := range []string{
		strings.Repeat("a=() ", 4*maxCommand/5),
		"declare " + strings.Repeat("a=() ", 4*(maxCommand-8)/5),
	} {
		start := time.Now()
		if r := globRun(command, cwd); len(r.out) != 0 {
			t.Errorf("%d targets", len(r.out))
		}
		if d := time.Since(start); d > 30*time.Second {
			t.Errorf("%d bytes of arrays took %v", len(command), d)
		}
	}
}

// The caps bound what one command costs.
func TestTargetsCaps(t *testing.T) {
	if got, unknown := Targets(strings.Repeat("x", maxCommand+1), cwd); got != nil || unknown != 1 {
		t.Errorf("a command over the cap: %v, unknown %d", got, unknown)
	}
	var b strings.Builder
	for i := range maxTargets + 10 {
		b.WriteString("echo > f")
		b.WriteString(strings.Repeat("x", i))
		b.WriteString("; ")
	}
	if got, _ := Targets(b.String(), cwd); len(got) != maxTargets {
		t.Errorf("%d targets, want the cap %d", len(got), maxTargets)
	}
	// A shell's string adds to the depth it is read at.
	nested := func(n int) string {
		return strings.Repeat("$(", n) + "bash -c 'echo > f'" + strings.Repeat(")", n)
	}
	if got, unknown := Targets(nested(maxDepth-2), cwd); len(got) != 1 || unknown != 0 {
		t.Errorf("bash -c within the nesting cap: %v, %d", got, unknown)
	}
	if got, unknown := Targets(nested(maxDepth-1), cwd); len(got) != 0 || unknown != 1 {
		t.Errorf("bash -c past the nesting cap: %v, %d", got, unknown)
	}
	// A variable that holds itself, evaluated four times a level, stops at
	// the budget of nested script read, well before the depth would. It is
	// quoted: unquoted, bash splits a value with spaces, which is unknown.
	start := time.Now()
	for _, cmd := range []string{
		`X='eval "$X";eval "$X";eval "$X";eval "$X"'; eval "$X"`,
		`X='eval "$X"; bash -c "eval x"; sh -c "echo > a"; eval "$X"'; eval "$X"`,
	} {
		r := globRun(cmd, cwd)
		if r.unknown == 0 || r.nested <= maxNested {
			t.Errorf("%s: unknown %d, nested %d: the nested budget %d was not hit", cmd, r.unknown, r.nested, maxNested)
		}
		if limit := maxNested + readCost + len(cmd); r.nested > limit {
			t.Errorf("%s: nested %d, past the budget's bound %d", cmd, r.nested, limit)
		}
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("eval of itself took %v", d)
	}
	// Copies of a long variable are counted before they are joined: past the
	// budget, nothing is built or read, and the count stops near the budget.
	long := "X='" + strings.Repeat("a", 50<<10) + "'; eval" + strings.Repeat(" $X", 20)
	if r := globRun(long, cwd); r.unknown != 1 || r.nested <= maxNested || r.nested > maxNested+readCost+len(long) {
		t.Errorf("eval of 20 copies of 50 KB: unknown %d, nested %d; want 1 and the budget %d hit, within %d",
			r.unknown, r.nested, maxNested, maxNested+readCost+len(long))
	}
	deep := strings.Repeat("$(", 100) + "echo > f" + strings.Repeat(")", 100)
	if got, _ := Targets(deep, cwd); len(got) != 0 {
		t.Errorf("past the nesting cap: %v", got)
	}
	// A repeated target counts once.
	if got, _ := Targets("echo > a; echo >> a; tee a", cwd); len(got) != 1 {
		t.Errorf("duplicates: %v", got)
	}
}

// What variables expand to has a budget per command (#171): a long variable
// named many times, or doubled again and again, stops at it and is unknown
// past it, so a command under the cap does not expand to gigabytes. The cost
// is counted in bytes expanded and allocated, not timed (#138).
func TestTargetsExpandBudget(t *testing.T) {
	cwd := t.TempDir()
	big := strings.Repeat("a", 50<<10)
	// The environment is read once a variable: on Windows each read copies
	// the value, so a long one named many times would cost that many copies.
	reads := 0
	old := getenv
	getenv = func(k string) string {
		reads++
		return map[string]string{"HOME": cwd, "BIG": strings.Repeat("b", 32<<10)}[k]
	}
	t.Cleanup(func() { getenv = old })
	fakeEnviron(t, map[string]string{"HOME": cwd, "BIG": strings.Repeat("b", 32<<10)})
	spend := "X='" + big + "'; echo" + strings.Repeat(" $X", 21) + ";"
	for _, cmd := range []string{
		"X='" + big + "'; echo" + strings.Repeat(" $X", 20000) + " > f",
		"X='" + big + "'; echo" + strings.Repeat(` "${X}"`, 20000) + " > f",
		"X='" + big + "'; " + strings.Repeat("X=$X$X; ", 30) + "echo > $X",
		"cd '" + big[:2000] + "'; echo" + strings.Repeat(" $PWD", 20000) + " > f", // a directory within maxPath
		"echo" + strings.Repeat(" $BIG", 7000) + " > f",
		spend + " echo" + strings.Repeat(" $BIG", 7000) + " > f",
		spend + " echo" + strings.Repeat(" ~/", 20000) + " > f",
	} {
		reads = 0
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		r := globRun(cmd, cwd)
		runtime.ReadMemStats(&after)
		if r.unknown == 0 || r.grown != maxExpand+1 {
			t.Errorf("%.40s…: unknown %d, expanded %d: the budget %d was not hit", cmd, r.unknown, r.grown, maxExpand)
		}
		if got, limit := after.TotalAlloc-before.TotalAlloc, uint64(64<<20); got > limit {
			t.Errorf("%.40s…: allocated %d MiB, limit %d MiB", cmd, got>>20, limit>>20)
		}
		if reads > 2 {
			t.Errorf("%.40s…: the environment read %d times", cmd, reads)
		}
	}
	// Past the budget, a target that expands is unknown; one written out is
	// still seen.
	over := "X='" + big + "'; echo" + strings.Repeat(" $X", 30) + " > $X.go > b.go"
	if got, unknown := Targets(over, cwd); len(got) != 1 || filepath.Base(got[0].Path) != "b.go" || unknown != 2 {
		t.Errorf("past the budget: %v, unknown %d; want b.go and 2 unknown", got, unknown)
	}
	// Within it, a long value named a few times is still read: the path it
	// makes is longer than maxPath, so the one unknown is that path's.
	x := strings.Repeat("a", 100<<10)
	within := "X='" + x + "'; echo" + strings.Repeat(" $X", 9) + " > $X.go"
	if r := globRun(within, cwd); len(r.out) != 0 || r.unknown != 1 || r.grown != 10*len(x) {
		t.Errorf("within the budget: %d targets, unknown %d, expanded %d; want none, 1 and %d", len(r.out), r.unknown, r.grown, 10*len(x))
	}
}

func TestAbs(t *testing.T) {
	if runtime.GOOS == "windows" {
		for word, want := range map[string]string{
			"/c/U/a": `C:\U\a`, "/C": `C:\`, `C:\x\..\y`: `C:\y`, "C:/a": `C:\a`, "a": `C:\p\a`,
		} {
			if got, ok := Abs(`C:\p`, word); !ok || got != want {
				t.Errorf("Abs(%q) = %q, %v; want %q", word, got, ok, want)
			}
		}
		for _, word := range []string{"/usr/x", "/tmp/../x", "//host/x", `\x`, "C:foo", ""} {
			if got, ok := Abs(`C:\p`, word); ok {
				t.Errorf("Abs(%q) = %q, want unknown", word, got)
			}
		}
		return
	}
	for word, want := range map[string]string{"/a/../b": "/b", "a": "/p/a", "./a/": "/p/a"} {
		if got, ok := Abs("/p", word); !ok || got != want {
			t.Errorf("Abs(%q) = %q, %v; want %q", word, got, ok, want)
		}
	}
	if _, ok := Abs("", "a"); ok {
		t.Error("a relative path with no directory resolved")
	}
}

// join is filepath.Join for a clean, absolute directory, though it cleans
// only the word (#203).
func TestJoin(t *testing.T) {
	dirs := []string{"/", "/a", "/a/b", "/a/b/c", "a/b", "."}
	if runtime.GOOS == "windows" {
		dirs = []string{`C:\`, `C:\a`, `C:\a\b`, `C:\a\b\c`, `\\h\s`, `\\h\s\a`, `\\h\s\a\b`, `C:`, `C:a`, `a\b`}
	}
	words := []string{"x", "x/y", "./x", ".", "./", "x/", "x//y", "x/.", "..", "../", "../..", "../../..",
		"../../../..", "../x", "../../x/y", "x/../..", "x/../../y", "..x", "...", ".x", "a:b", "x/a:b",
		`x\y`, `..\x`, `x\..\..`, "名/x"}
	for _, dir := range dirs {
		for _, word := range words {
			want := filepath.Join(dir, word)
			if got, ok := join(dir, word, &results{}); !ok || got != want {
				t.Errorf("join(%q, %q) = %q, %v; want %q", dir, word, got, ok, want)
			}
		}
	}
}

// A path longer than maxPath is unknown, never cut short: the directory cd
// moves past it is unknown, and so is every relative path after, .. too, as
// after any cd stele cannot follow (#203). An absolute path is still known.
func TestTargetsMaxPath(t *testing.T) {
	// fit is the name that makes cwd/name exactly maxPath bytes long.
	fit := strings.Repeat("a", maxPath-len(cwd)-1)
	deep := strings.Repeat("a/", (maxPath-len(cwd))/2+1)
	root := filepath.ToSlash(cwd) // bash reads a backslash as an escape
	for _, tt := range []struct {
		command string
		want    []Target
		unknown int
	}{
		{"echo > " + fit, []Target{at(fit, Redirect)}, 0},
		{"echo > " + fit + "b", nil, 1},
		{"echo > " + fit + "/../b", []Target{at("b", Redirect)}, 0},
		{"cd " + fit + "; echo > ../b", []Target{at("b", Redirect)}, 0},
		{"cd " + fit + "b; echo > ../b", nil, 1},
		{"cd " + deep + "; echo > f", nil, 1},
		{"cd " + deep + "; cd ..; cd ..; echo > f", nil, 1},
		{"cd " + deep + "; cd " + root + "; echo > f", nil, 1},
		{"cd " + deep + "; echo > " + root + "/f", []Target{at("f", Redirect)}, 0},
		{"(cd " + deep + "); echo > f", []Target{at("f", Redirect)}, 0},
		{"cd " + fit[:len(fit)-2] + "; cd b; echo > f", nil, 1},
		{"cd " + fit[:len(fit)-2] + "; cd b/..; echo > f", []Target{at(fit[:len(fit)-2]+"/f", Redirect)}, 0},
	} {
		got, unknown := Targets(tt.command, cwd)
		if !slices.Equal(got, tt.want) || unknown != tt.unknown {
			t.Errorf("%.30s…%s: %v, unknown %d; want %v, %d", tt.command, tt.command[max(0, len(tt.command)-30):], got, unknown, tt.want, tt.unknown)
		}
	}
	// The directory is copied into each path resolved against it, within
	// maxJoined: 100 copies of a directory near maxPath fit, 300 do not.
	for _, tt := range []struct {
		n       int
		unknown bool
	}{{100, false}, {300, true}} {
		got, unknown := Targets(deepDir+strings.Repeat("echo > f; ", tt.n), cwd)
		if len(got) != 1 || filepath.Base(got[0].Path) != "f" || (unknown > 0) != tt.unknown {
			t.Errorf("%d targets in a deep directory: %v, unknown %d", tt.n, got, unknown)
		}
	}
	// An absolute path past it is unknown too.
	long := filepath.Join(cwd, strings.Repeat("a", maxPath))
	if got, unknown := Targets("echo > "+filepath.ToSlash(long), cwd); len(got) != 0 || unknown != 1 {
		t.Errorf("an absolute path of %d bytes: %v, unknown %d; want none, 1", len(long), got, unknown)
	}
}

// deepDir is a cd to a directory a few bytes short of maxPath: each target or
// cd after it costs that much again if the directory is cleaned each time.
var deepDir = "cd " + strings.Repeat("a/", (maxPath-len(cwd)-8)/2) + "; "

// fill repeats unit to fill a command of nearly maxCommand bytes after prefix.
func fill(prefix, unit string) string {
	return prefix + strings.Repeat(unit, (maxCommand-1-len(prefix))/len(unit))
}

// Resolving against a deep directory cleans each word, not the directory
// again at each cd and target: cd a; echo > f repeated to the length of a
// command took 8 s (#203). The bytes cleaned are counted, not timed: twice
// the command's, and the bytes variables expanded to, which maxExpand bounds.
func TestTargetsDeepDirLinear(t *testing.T) {
	n := maxCommand / len("{ X=b; cd a; } > $X/f 2> g; ")
	for _, command := range []string{
		fill("", "cd a; echo > f; "),
		fill("", "cd a; "),
		fill("", "cd a/b/..; "),
		strings.Repeat("{ X=b; cd a; ", n) + strings.Repeat("} > $X/f 2> g; ", n),
		fill("", "cd b; { cat <<E; } <<F\nE\nF\n"),
		fill(deepDir, "echo > f; "),
		fill(deepDir, "cd ..; cd a; "),
		fill(deepDir, "cd a/..; "),
		fill(deepDir, "cd ../a; echo > ../b; "),
		fill(deepDir, "(cd a); "),
		fill(deepDir, "cd a:b; cd ..; "),
		fill(deepDir, "echo > $PWD/f; "),
	} {
		r := globRun(command, cwd)
		if r.cleaned > 2*len(command)+r.grown {
			t.Errorf("%.20s…%s (%d bytes): %d bytes cleaned", command, command[len(command)-20:], len(command), r.cleaned)
		}
	}
}

// Targets never panics, and its work grows with the command, not faster.
func FuzzTargets(f *testing.F) {
	for _, s := range []string{
		"cat > a.go <<'EOF'\nx > y\nEOF", "echo $(echo `a > b` > c) > d", "[[ a > b ]] && (( 1 > 2 ))",
		"HOME=/q; echo > ~/x; export HOME; bash -c 'echo > ~/y'", "sed -i -e s/a/b/ f", "perl -0777 -pi -e x f", "cd a; (cd b && tee c) | tee d", "${", "$((", "<(", "'",
		"a=(", "a[", "a[b]+=(1) x", "f() (", "function f (", "time -p", "time -p --", "cp a/* b/",
		"rm [!", "rm [!]", "rm [!]]x", "rm []", "rm []]*", "rm a/b/[!c]/d", "rm * */*",
		"touch -d x -- a; mkdir -pm 7 b", "git -C a -C b clone --bare -b x u:/r.git", "git clone ://", "git worktree add",
		"git submodule -q add -- u", "git --git-dir= init", "git -C",
		"git --attr-source x init src", "git --exec-path init", "git clone ~u", "git clone '~/.git'",
		"X=a; unset -v X; read -rp p -a Y; mapfile -t Z; printf -vW x; getopts a: V; echo > $X$Y$Z$W$V",
		"for X in a; do :; done; for ((i=0;i<2;i++)); do let j++; done; ((k[1]+=2)); echo ${X:=b}$[y=1] > $X",
		"declare -n r=X; declare -iu Y=1; r=c; source f; eval \"$c\"; echo > ~/$X$Y",
		`rm "a?"b* a\?[x"]"]* ["!"a"-"]* 'f*'* $'[\x01'*`, `X='a\b*'; Y='[!f]*'; rm $X $Y "$Y"* ~/"*"*`,
	} {
		f.Add(s)
	}
	// The commands run in a directory of 21 entries, one a directory of 20,
	// and a glob may also read from ~ or /. What globs read is counted against
	// the budget, kept small here, rather than timed (#138): a read stops one
	// entry past it. TestTargetsGlobBudgetHolds holds the steps. The clock
	// only catches a blow-up in parsing: these inputs parse in microseconds,
	// so 30 s is far above any stall.
	dir := f.TempDir()
	for i := range 20 {
		for _, name := range []string{fmt.Sprint("f", i), filepath.Join("a", fmt.Sprint("g", i))} {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
				f.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
				f.Fatal(err)
			}
		}
	}
	old, oldSteps := maxGlobEntries, maxGlobSteps
	maxGlobEntries, maxGlobSteps = 16, 64
	f.Cleanup(func() { maxGlobEntries, maxGlobSteps = old, oldSteps })
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > maxCommand {
			Targets(s, dir)
			return
		}
		start := time.Now()
		r := globRun(s, dir)
		if d := time.Since(start); d > 30*time.Second {
			t.Errorf("Targets took %v on %d bytes", d, len(s))
		}
		if r.entries > maxGlobEntries+1 {
			t.Errorf("globs read %d entries, budget %d", r.entries, maxGlobEntries)
		}
	})
}

func BenchmarkTargets(b *testing.B) {
	var sb strings.Builder
	for sb.Len() < 10<<10 {
		sb.WriteString("cat > internal/x.go <<'EOF'\npackage x\n\nfunc f() { if a > b { return } }\nEOF\n")
		sb.WriteString(`go test ./... 2>&1 | tee out.log && sed -i "s/a/b/" a.go; echo "x > y"` + "\n")
	}
	cmd := sb.String()
	b.ResetTimer()
	for range b.N {
		Targets(cmd, cwd)
	}
}

// The common glob: one directory read, no fixed segment after it.
func BenchmarkTargetsGlob(b *testing.B) {
	dir := b.TempDir()
	for i := range 20 {
		name := filepath.Join(dir, "build", fmt.Sprint("f", i))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for range b.N {
		Targets("rm -rf build/*", dir)
	}
}
