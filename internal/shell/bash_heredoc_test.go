package shell

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// runHdCases is runTrapCases for cases some of which leave a target unknown
// without asking: those named in unknown.
func runHdCases(t *testing.T, unknown []string, cases []trapCase) {
	t.Helper()
	realFolders(t)
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			dir := cdRoot(t)
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v)", r.Over, tt.over, got)
			}
			if tt.over {
				return
			}
			want := slices.Clone(tt.want)
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) && !(len(got) == 0 && len(want) == 0) {
				t.Errorf("targets %v, want %v", got, want)
			}
			if (r.Unknown != 0) != slices.Contains(unknown, tt.name) {
				t.Errorf("Unknown = %d, want some: %v", r.Unknown, slices.Contains(unknown, tt.name))
			}
		})
	}
}

// A shell with no script to run reads its commands from its input, so the body
// of a heredoc given to it is a script (D122, #275). Expected values checked
// with Git Bash 5.2.
func TestBashHeredocToShell(t *testing.T) {
	runHdCases(t, []string{"escaped", "a quoted body keeps $X for the shell"}, []trapCase{
		{"the issue", "bash <<E\necho > x\nE", false, []string{"x"}},
		{"sh", "sh <<E\necho > x\nE", false, []string{"x"}},
		{"zsh", "zsh <<E\necho > x\nE", false, []string{"x"}},
		{"dash", "dash <<E\necho > x\nE", false, []string{"x"}},
		{"ksh", "ksh <<E\necho > x\nE", false, []string{"x"}},
		{"a path to it", "/bin/bash <<E\necho > x\nE", false, []string{"x"}},
		{"quoted delimiter", "bash <<'E'\necho > x\nE", false, []string{"x"}},
		{"double-quoted delimiter", "bash <<\"E\"\necho > x\nE", false, []string{"x"}},
		{"backslash delimiter", "bash <<\\E\necho > x\nE", false, []string{"x"}},
		{"several lines", "bash <<'E'\necho > a\ncd docs\necho > b\nE", false, []string{"a", "docs/b"}},
		{"the line goes on", "bash <<E; echo > after\necho > x\nE", false, []string{"after", "x"}},
		{"a ; ends the command before the body is read", "bash <<E; true\necho > x\nE", false, []string{"x"}},
		{"&& after it", "bash <<E && echo > after\necho > x\nE", false, []string{"after", "x"}},
		{"in a pipeline", "bash <<E | cat\necho > x\nE", false, []string{"x"}},
		{"the folder it runs in", "cd docs; bash <<E\necho > x\nE", false, []string{"docs/x"}},
		{"its own cd stays in it", "bash <<E\ncd docs\nE\necho > x", false, []string{"x"}},
		{"-e", "bash -e <<E\necho > x\nE", false, []string{"x"}},
		{"-eu -o pipefail", "bash -eu -o pipefail <<E\necho > x\nE", false, []string{"x"}},
		{"sh -x", "sh -x <<E\necho > x\nE", false, []string{"x"}},
		{"+e", "bash +e <<E\necho > x\nE", false, []string{"x"}},
		{"--norc", "bash --norc <<E\necho > x\nE", false, []string{"x"}},
		{"-s", "bash -s <<E\necho > x\nE", false, []string{"x"}},
		{"-s with arguments, a quoted body", "bash -s a b <<'E'\necho > $1\necho > $2\nE", false, []string{"a", "b"}},
		{"-s --", "bash -s -- a <<'E'\necho > $1\nE", false, []string{"a"}},
		{"-", "bash - <<E\necho > x\nE", false, []string{"x"}},
		{"--", "bash -- <<E\necho > x\nE", false, []string{"x"}},
		{"the redirection first", "<<E bash\necho > x\nE", false, []string{"x"}},
		{"a here-string", "bash <<< 'echo > x'", false, []string{"x"}},
		{"a here-string, double quotes", "X=y; bash <<< \"echo > $X\"", false, []string{"y"}},
		{"sudo", "sudo bash <<E\necho > x\nE", false, []string{"x"}},
		{"sudo -u", "sudo -u root bash -s <<E\necho > x\nE", false, []string{"x"}},
		{"env", "env FOO=1 bash <<E\necho > x\nE", false, []string{"x"}},
		{"nohup", "nohup bash <<E\necho > x\nE", false, []string{"x"}},
		{"timeout", "timeout 5 bash <<E\necho > x\nE", false, []string{"x"}},
		{"command", "command bash <<E\necho > x\nE", false, []string{"x"}},
		{"env -C", "env -C docs bash <<E\necho > x\nE", false, []string{"docs/x"}},
		{"a heredoc in the script", "bash <<E\ncat <<F > y\nhi\nF\nE", false, []string{"y"}},
		{"tabs are stripped", "bash <<-E\n\techo > x\n\tE", false, []string{"x"}},
		{"tabs, an unquoted delimiter", "X=y; bash <<-E\n\techo > $X\n\tE", false, []string{"y"}},
		{"an empty body", "bash <<E\nE", false, nil},
		{"nothing written", "bash <<E\necho hi\nE", false, nil},
		{"tee in it", "bash <<E\necho hi | tee x\nE", false, []string{"x"}},
		{"the lines after it", "bash <<E\necho > a\nE\necho > b", false, []string{"a", "b"}},
		{"two shells", "bash <<A; bash <<B\necho > a\nA\necho > b\nB", false, []string{"a", "b"}},
		{"the same line as another heredoc", "cat <<A; bash <<B\nhi\nA\necho > b\nB", false, []string{"b"}},

		// What is expanded first: the shell that runs the heredoc reads the text
		// after bash has expanded it.
		{"a variable of the shell", "X=docs; bash <<E\necho > $X/f\nE", false, []string{"docs/f"}},
		{"braced", "X=docs; bash <<E\necho > ${X}/f\nE", false, []string{"docs/f"}},
		{"an environment variable of the hook", "bash <<E\necho > $ENVX/f\nE", true, nil},
		{"escaped", "X=docs; bash <<E\necho > \\$X/f\nE", false, nil},
		{"a variable it sets", "bash <<E\nX=docs\necho > $X/f\nE", true, nil},
		{"a quoted body keeps $X for the shell", "X=docs; bash <<'E'\necho > $X/f\nE", false, nil},
		{"a quoted body, a variable the shell sets", "bash <<'E'\nX=docs\necho > $X/f\nE", false, []string{"docs/f"}},
		{"a backslash and a newline", "X=docs; bash <<E\necho > \\\n$X/f\nE", false, []string{"docs/f"}},
		{"an unknown variable", "bash <<E\necho > $NOPE/f\nE", true, nil},
		{"a substitution", "bash <<E\necho > $(date)\nE", true, nil},
		{"a substitution that writes", "bash <<E\necho $(echo > s)\nE", true, nil},
		{"backticks", "bash <<E\necho > `date`\nE", true, nil},
		{"arithmetic", "bash <<E\necho > f$((1+1))\nE", true, nil},
		{"a default", "bash <<E\necho > ${X:-a}\nE", true, nil},
		{"a positional parameter of the command, none", "bash <<E\necho > $1\nE", false, nil},
		{"a positional parameter of a function", "f() { bash <<E\necho > $1\nE\n}; f a", false, []string{"a"}},
		{"$?", "bash <<E\necho > f$?\nE", true, nil},
		{"a dollar that is none", "bash <<E\necho '$ x' > y\nE", false, []string{"y"}},

		// Not a script: the shell's input is data, or the shell is elsewhere.
		{"a script file", "bash script.sh <<E\necho > x\nE", false, nil},
		{"a script file and an option", "bash -e script.sh <<E\necho > x\nE", false, nil},
		{"a script file after --", "bash -- script.sh <<E\necho > x\nE", false, nil},
		{"-c takes the string", "bash -c 'echo > y' <<E\necho > x\nE", false, []string{"y"}},
		{"-c and a body for the command", "bash -c 'cat > y' <<E\necho > x\nE", false, []string{"y"}},
		{"-c, no string", "bash -c <<E\necho > x\nE", false, nil},
		{"-n runs nothing", "bash -n <<E\necho > x\nE", false, nil},
		{"-o noexec", "bash -o noexec <<E\necho > x\nE", false, nil},
		{"--version", "bash --version <<E\necho > x\nE", false, nil},
		{"ssh", "ssh host bash <<E\necho > x\nE", false, nil},
		{"ssh -s", "ssh host bash -s <<E\necho > x\nE", false, nil},
		{"docker exec", "docker exec -i c bash <<E\necho > x\nE", false, nil},
		{"kubectl exec", "kubectl exec -i p -- sh <<E\necho > x\nE", false, nil},
		{"another command", "cat <<E\necho > x\nE", false, nil},
		{"a command that names bash", "grep bash <<E\necho > x\nE", false, nil},
		{"echo bash", "echo bash <<E\necho > x\nE", false, nil},
		{"a file replaces the heredoc", "bash <<E < in\necho > x\nE", true, nil}, // the file is the script (#290)
		{"a heredoc replaces the file", "bash < in <<E\necho > x\nE", false, []string{"x"}},
		{"a heredoc on another descriptor", "bash 3<<E\necho > x\nE", false, nil},
		{"a here-string replaces the heredoc", "bash <<E <<< 'echo > y'\necho > x\nE", false, []string{"y"}},
		{"data for a program", "python - <<E\nopen('x', 'w')\nE", false, nil},

		// A word stele cannot read could be the script or -s.
		{"a variable, the script's file", "bash $F <<E\necho > x\nE", true, nil},
		{"a variable after -s", "bash -s $F <<'E'\necho > x\nE", false, []string{"x"}},
	})
}

// A heredoc given to a shell is read in the state of the command. The commands
// after it on the line, which may change a variable, are read first.
func TestBashHeredocToShellState(t *testing.T) {
	runHdCases(t, []string{"the shell's own variable, exported"}, []trapCase{
		{"a variable set after the command, on the line", "X=a; bash <<E; X=b; true\necho > $X/f\nE", true, nil},
		{"a variable set before it", "X=a; X=b; bash <<E\necho > $X/f\nE", false, []string{"b/f"}},
		{"a quoted body doesn't care", "X=a; bash <<'E'; X=b; true\necho > f\nE", false, []string{"f"}},
		{"a function called after it on the line", "X=a; f() { X=b; }; bash <<E; f\necho > $X/f\nE", false, []string{"a/f"}},
		{"in a function", "f() { bash <<E\necho > $1/x\nE\n}; f docs", false, []string{"docs/x"}},
		{"in a subshell", "(X=docs; bash <<E\necho > $X/f\nE\n)", false, []string{"docs/f"}},
		{"in a loop", "for d in docs internal; do bash <<'E'\necho > f\nE\ndone", false, []string{"f"}},
		{"a prefix assignment", "X=docs bash <<E\necho > $X/f\nE", true, nil},
		{"the shell's own variable, exported", "export X=docs; bash <<'E'\necho > $X/f\nE", false, nil},
		{"in eval", "eval 'bash <<E\necho > x\nE'", false, []string{"x"}},
		{"in bash -c", "bash -c 'bash <<E\necho > x\nE'", false, []string{"x"}},
		{"in a trap", "trap 'bash <<E\necho > t\nE' EXIT", false, []string{"t"}},
		{"in an alias", "shopt -s expand_aliases; alias sb='bash <<E'; sb\necho > x\nE", false, []string{"x"}},
	})
}

// The budgets that bound a nested script bound a heredoc read as one.
func TestBashHeredocToShellBounded(t *testing.T) {
	dir := cdRoot(t)
	// Shells in shells, each reading the heredoc of the line it is in.
	var deep strings.Builder
	for i := 0; i < 40; i++ {
		deep.WriteString("bash <<E" + strings.Repeat("x", i) + "\n")
	}
	deep.WriteString("echo > f\n")
	for i := 39; i >= 0; i-- {
		deep.WriteString("E" + strings.Repeat("x", i) + "\n")
	}
	start := time.Now()
	r := Read(deep.String(), dir)
	if !r.Over {
		t.Errorf("40 shells in each other: Over = false, targets %v", rels(t, r, dir))
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("40 shells in each other took %v", time.Since(start))
	}
	// Many shells in a row.
	var many strings.Builder
	for i := 0; i < 2000; i++ {
		many.WriteString("bash <<E\necho hi\nE\n")
	}
	start = time.Now()
	r = Read(many.String(), dir)
	if time.Since(start) > 5*time.Second {
		t.Errorf("2000 shells took %v", time.Since(start))
	}
	if !r.Over {
		t.Errorf("2000 shells: Over = false: the budget of nested scripts was not charged")
	}
	// A long body, read as a script and as text.
	body := strings.Repeat("echo hi\n", 20000)
	start = time.Now()
	r = Read("bash <<E\n"+body+"E\n", dir)
	if time.Since(start) > 5*time.Second {
		t.Errorf("a long script took %v", time.Since(start))
	}
	// Many heredocs on one line, with no body.
	start = time.Now()
	Read(strings.Repeat("bash <<E; ", 20000), dir)
	if time.Since(start) > 5*time.Second {
		t.Errorf("many heredocs with no body took %v", time.Since(start))
	}
	// A variable that holds itself, expanded in a body.
	start = time.Now()
	Read("X=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa; X=$X$X$X$X$X$X$X$X; X=$X$X$X$X$X$X$X$X; bash <<E\necho > $X$X$X$X\nE", dir)
	if time.Since(start) > 5*time.Second {
		t.Errorf("a long variable in a body took %v", time.Since(start))
	}
}

// The heredocs agents write every day keep their targets and do not ask.
func TestBashHeredocCommon(t *testing.T) {
	runHdCases(t, nil, []trapCase{
		{"cat to a file", "cat <<EOF > out.txt\nhello $HOME\nEOF", false, []string{"out.txt"}},
		{"cat to a file, quoted", "cat <<'EOF' > out.txt\nhello $HOME\nEOF", false, []string{"out.txt"}},
		{"cat appends", "cat >> out.txt <<EOF\nhello\nEOF", false, []string{"out.txt"}},
		{"tee", "tee out.txt <<EOF\nhello\nEOF", false, []string{"out.txt"}},
		{"python", "python - <<EOF\nprint('hi')\nEOF", false, nil},
		{"python3, quoted", "python3 - <<'EOF'\nprint('$x')\nEOF", false, nil},
		{"git commit", "git commit -F - <<EOF\nmessage\n\nbody\nEOF", false, nil},
		{"git commit with a substitution", "git commit -m \"$(cat <<'EOF'\nmessage\nEOF\n)\"", false, nil},
		{"node", "node <<EOF\nconsole.log(1)\nEOF", false, nil},
		{"a body with arithmetic that assigns nothing", "cat <<EOF > out.txt\n$((1+2)) $(( 4 * 5 ))\nEOF", false, []string{"out.txt"}},
		{"a body with a default", "cat <<EOF > out.txt\n${HOME:-x} ${X:+y}\nEOF", false, []string{"out.txt"}},
		{"a body with a comparison", "cat <<EOF > out.txt\n$((1 == 1)) $((2 >= 1))\nEOF", false, []string{"out.txt"}},
		{"a script run after the heredoc", "cat <<EOF > run.sh\necho hi\nEOF\nbash run.sh", false, []string{"run.sh"}},
		{"sh -c with a heredoc inside", "sh -c 'cat <<EOF > out\nhi\nEOF'", false, []string{"out"}},
	})
}

// Variables a heredoc body assigns when its command runs are not the ones
// read after it (D122, #275): ${X:=v}, ${X=v}, $((X=v)), $((X++)).
func TestBashHeredocBodyAssigns(t *testing.T) {
	runHdCases(t, nil, []trapCase{
		{"$((X=2))", "X=1; : <<E\n$((X=2))\nE\necho > f$X", true, nil},
		{"${X:=b}", "X=; : <<E\n${X:=b}\nE\necho > g$X", true, nil},
		{"${X=b}", "unset X; : <<E\n${X=b}\nE\necho > g$X", true, nil},
		{"$((X++))", "X=1; : <<E\n$((X++))\nE\necho > f$X", true, nil},
		{"$((X+=2))", "X=1; : <<E\n$((X+=2))\nE\necho > f$X", true, nil},
		{"read", "X=1; read r <<E\n$((X=2))\nE\necho > f$X", true, nil},
		{"cat is a program: it expands the body in its own process", "X=1; cat <<E\n$((X=2))\nE\necho > f$X", false, []string{"f1"}},
		{"a program's heredoc to /dev/null", "X=1; cat <<E >/dev/null\n$((X=2))\nE\necho > f$X", false, []string{"f1"}},
		{"a program's default", "cat > f <<EOF\n: ${PORT:=8080}\nEOF", false, []string{"f"}},
		{"a function runs in the shell", "X=1; f() { :; }; f <<E\n$((X=2))\nE\necho > f$X", true, nil},
		{"echo is a builtin", "X=1; echo <<E\n$((X=2))\nE\necho > f$X", true, nil},
		{"${X:=v} inside arithmetic", "X=; : <<E\n$((${X:=2}+1))\nE\necho > f$X", true, nil},
		{"$[X=2]", "X=1; : <<E\n$[X=2]\nE\necho > f$X", true, nil},
		{"$[X+1] assigns nothing", "X=1; : <<E\n$[X+1]\nE\necho > f$X", false, []string{"f1"}},
		{"an array element", "a=1; : <<E\n${a[i=1]}\nE\necho > f$i", true, nil},
		{"indirect", "N=X; X=; : <<E\n${!N:=b}\nE\necho > g$X", true, nil},
		{"on the same line, read after", "X=1; : <<E; echo > f$X\n$((X=2))\nE", true, nil},
		{"on the same line, in the redirection", "X=1; : <<E > f$X\n$((X=2))\nE", true, nil},
		{"on the same line, with a function", "X=1; f() { echo > f$X; }; : <<E; f\n$((X=2))\nE", true, nil},
		{"in a subshell", "X=1; ( : <<E\n$((X=2))\nE\n); echo > f$X", true, nil},
		{"a substitution's own assignment is its own", "X=1; : <<E\n$(X=2)\nE\necho > f$X", false, []string{"f1"}},
		{"a backtick's own", "X=1; : <<E\n`X=2`\nE\necho > f$X", false, []string{"f1"}},
		{"arithmetic that reads", "X=1; : <<E\n$((X+1)) $((X == 1)) $((X <= 2))\nE\necho > f$X", false, []string{"f1"}},
		{"a quoted body expands nothing", "X=1; : <<'E'\n$((X=2)) ${X:=b}\nE\necho > f$X", false, []string{"f1"}},
		{"an escaped one", "X=1; : <<E\n\\$((X=2))\nE\necho > f$X", false, []string{"f1"}},
		{"a default that does not assign", "X=1; : <<E\n${X:-b} ${X:+c} ${X-d} ${#X}\nE\necho > f$X", false, []string{"f1"}},
		{"a quoted body on the same line", "X=1; : <<'E'; echo > f$X\n$((X=2))\nE", false, []string{"f1"}},
		{"no assignment on the same line", "X=1; : <<E; echo > f$X\n$((X+1))\nE", false, []string{"f1"}},
	})
}

// A group's heredoc is expanded where the group begins (D122, #275). The
// variables as they were there are not kept: when one changed since, what the
// body writes is asked for.
func TestBashHeredocGroup(t *testing.T) {
	runHdCases(t, nil, []trapCase{
		{"the issue, a group", "X=a; { cat; } <<E; X=b; true\n$(echo > $X/f)\nE", true, nil},
		{"nothing changed", "X=docs; { cat; } <<E\n$(echo > $X/f)\nE", false, []string{"docs/f"}},
		{"nothing changed, after it", "X=docs; { cat; } <<E; echo > z\n$(echo > $X/f)\nE", false, []string{"docs/f", "z"}},
		{"changed in the group", "X=a; { X=b; cat; } <<E\n$(echo > $X/f)\nE", true, nil},
		{"changed after it", "X=a; { cat; } <<E\n$(echo > $X/f)\nE\nX=b", false, []string{"a/f"}},
		{"a quoted body", "X=a; { cat; } <<'E'; X=b; true\n$(echo > $X/f)\nE", false, nil},
		{"a body with no substitution", "X=a; { cat; } <<E; X=b; true\nhi $X\nE", false, nil},
		{"a command, the same", "X=a; cat <<E; X=b; true\n$(echo > $X/f)\nE", true, nil},
		{"the group's folder", "{ cd docs; cat; } <<E\n$(echo > f)\nE", false, []string{"f"}},
	})
}

func TestBashInstall(t *testing.T) {
	runHdCases(t, []string{"a variable"}, []trapCase{
		{"a file", "install s dst", false, []string{"dst"}},
		{"a file, a mode", "install -m 755 s dst", false, []string{"dst"}},
		{"a file, a mode attached", "install -m755 s dst", false, []string{"dst"}},
		{"a file, a long mode", "install --mode=755 s dst", false, []string{"dst"}},
		{"a file, a long mode, its own word", "install --mode 755 s dst", false, []string{"dst"}},
		{"an owner and a group", "install -o root -g root s dst", false, []string{"dst"}},
		{"-C -v", "install -Cv s dst", false, []string{"dst"}},
		{"-D", "install -D s a/b/dst", false, []string{"a/b/dst"}},
		{"-Dm755", "install -Dm755 s dst", false, []string{"dst"}},
		{"into a folder", "install s exists", false, []string{"exists/s"}},
		{"several into a folder", "install a b c exists", false, []string{"exists/a", "exists/b", "exists/c"}},
		{"sources with a path", "install x/a y/b exists", false, []string{"exists/a", "exists/b"}},
		{"-t", "install -t exists a b", false, []string{"exists/a", "exists/b"}},
		{"-t attached", "install -texists a b", false, []string{"exists/a", "exists/b"}},
		{"-t in a cluster", "install -Dt exists a", false, []string{"exists", "exists/a"}},
		{"-t, a mode", "install -m 644 -t exists a", false, []string{"exists/a"}},
		{"--target-directory=", "install --target-directory=exists a b", false, []string{"exists/a", "exists/b"}},
		{"--target-directory", "install --target-directory exists a b", false, []string{"exists/a", "exists/b"}},
		{"an abbreviation", "install --target exists a", false, []string{"exists/a"}},
		{"-T", "install -T s exists", false, []string{"exists"}},
		{"--no-target-directory", "install --no-target-directory s exists", false, []string{"exists"}},
		{"--", "install -- -s dst", false, []string{"dst"}},
		{"-d", "install -d a b/c", false, []string{"a", "b/c"}},
		{"-d with a mode", "install -d -m 755 a", false, []string{"a"}},
		{"--directory", "install --directory a", false, []string{"a"}},
		{"a variable", "install s $D/dst", false, nil},
		{"after cd", "cd docs; install s dst", false, []string{"docs/dst"}},
		{"a redirection", "install s dst > log", false, []string{"dst", "log"}},
		{"sudo", "sudo install -m 755 s dst", false, []string{"dst"}},
		{"one operand", "install s", false, nil},
		{"--help", "install --help", false, nil},
		{"--version", "install --version", false, nil},
		{"a backup", "install -b s dst", true, nil},
		{"a suffix", "install -S .bak s dst", true, nil},
		{"an option it does not know", "install --frobnicate s dst", true, nil},
		{"-s strips", "install -s s dst", false, []string{"dst"}},
		{"-p", "install -p s dst", false, []string{"dst"}},
	})
}

func TestBashDd(t *testing.T) {
	runHdCases(t, []string{"a word made of a variable"}, []trapCase{
		{"the issue", "dd of=dst", false, []string{"dst"}},
		{"with an input", "dd if=src of=dst", false, []string{"dst"}},
		{"with options", "dd if=/dev/zero of=dst bs=1M count=1 conv=notrunc", false, []string{"dst"}},
		{"the output first", "dd bs=1 of=dst if=src", false, []string{"dst"}},
		{"quoted", "dd of='a b'", false, []string{"a b"}},
		{"a quoted word", "dd \"of=a b\"", false, []string{"a b"}},
		{"a path", "dd if=x of=docs/dst", false, []string{"docs/dst"}},
		{"a device", "dd if=x of=/dev/null", false, nil},
		{"a variable that is known", "F=docs/f; dd if=x of=$F", false, []string{"docs/f"}},
		{"after cd", "cd docs; dd of=dst", false, []string{"docs/dst"}},
		{"a pipe in", "cat src | dd of=dst", false, []string{"dst"}},
		{"to a pipe", "dd if=src | cat", false, nil},
		{"to stdout", "dd if=src of=/dev/stdout", false, nil},
		{"a redirection", "dd if=src > out", false, []string{"out"}},
		{"sudo", "sudo dd if=x of=dst", false, []string{"dst"}},
		{"reading", "dd if=src", false, nil},
		{"--help", "dd --help", false, nil},
		{"a word that may be of=", "dd $ARGS", true, nil},
		{"a word made of a variable", "dd if=$A of=$B", false, nil},
		{"count from a variable", "dd of=dst count=$N", false, []string{"dst"}},
	})
}

// -t was read only as its own word, so cp -tDIR and cp -rt DIR took the last
// source as the destination (D122).
func TestBashCopyTargetDirectory(t *testing.T) {
	runHdCases(t, nil, []trapCase{
		{"cp -t", "cp -t exists a b", false, []string{"exists/a", "exists/b"}},
		{"cp -tDIR", "cp -texists a b", false, []string{"exists/a", "exists/b"}},
		{"cp -rt", "cp -rt exists a b", false, []string{"exists/a", "exists/b"}},
		{"cp --target-directory DIR", "cp --target-directory exists a", false, []string{"exists/a"}},
		{"cp --target-directory=DIR", "cp --target-directory=exists a", false, []string{"exists/a"}},
		{"mv -tDIR", "mv -texists a", false, []string{"a", "exists/a"}},
		{"ln -st", "ln -st exists a", false, []string{"exists/a"}},
		{"cp -S", "cp -S .bak a b", false, []string{"b"}},
		{"cp -S attached", "cp -S.bak a b", false, []string{"b"}},
		{"cp -r", "cp -r a b", false, []string{"b"}},
	})
}

// Review of #289: what a heredoc, a compound and the copy commands left out.
func TestBashHeredocReview(t *testing.T) {
	runHdCases(t, []string{"${X:=v} in arithmetic, not in a heredoc", "a variable that holds no options", "a variable destination", "mv of a made name", "-t with a variable, cp long", "-t with a variable, install", "-t with a quoted variable", "-t with a variable, install long", "-rt with a variable", "-t with a variable, mv"}, []trapCase{
		{"${X:=v} in arithmetic, not in a heredoc", "X=; : $(( ${X:=2} )); echo > f$X", false, nil},
		{"bind is a builtin", "X=1; bind <<E\n$((X=2))\nE\necho > f$X", true, nil},
		{"fc is a builtin", "X=1; fc <<E\n$((X=2))\nE\necho > f$X", true, nil},
		{"compopt is a builtin", "X=1; compopt <<E\n$((X=2))\nE\necho > f$X", true, nil},
		{"logout is a builtin", "X=1; logout <<E\n$((X=2))\nE\necho > f$X", true, nil},
		{"suspend is a builtin", "X=1; suspend <<E\n$((X=2))\nE\necho > f$X", true, nil},
		{"a name in a variable, copying", "for f in a b; do cp $f out/; done", false, []string{"out"}},
		{"a variable and a folder", "cp $f dst/", false, []string{"dst"}},
		{"braced", "cp ${f} dst/", false, []string{"dst"}},
		{"mv of a made name", "tmp=$(mktemp); mv $tmp out.txt", false, []string{"out.txt"}},
		{"a substitution", "cp $(ls *.go) out/", false, []string{"out"}},
		{"backticks", "cp `cat list` out/", false, []string{"out"}},
		{"mv in a loop", "for f in a b; do mv $f $f.bak; done", false, []string{"a", "a.bak", "b", "b.bak"}},
		{"a variable destination", "cp a $DEST", false, nil},
		{"install of a variable", "install -m 755 $BIN bin/", false, []string{"bin"}},
		{"a known value with a space", "F='a b'; cp $F c", true, nil},
		{"-t with a variable, cp long", "cp --target-directory=$D a b", false, nil},
		{"-t with a variable, install", "install -t$D a b", false, nil},
		{"-t with a quoted variable", "install -t\"$D\" a b", false, nil},
		{"-t with a variable, install long", "install --target-directory=$D a b", false, nil},
		{"-rt with a variable", "cp -rt$D a b", false, nil},
		{"-t with a variable, mv", "mv -t$D a b", false, []string{"a", "b"}},
		{"-m with a variable", "install -m$MODE s d", false, []string{"d"}},
		{"--mode= with a variable", "install --mode=$MODE s d", false, []string{"d"}},
		{"-d with a mode from a variable", "install -dm$MODE a b", false, []string{"a", "b"}},
		{"-b with a suffix from a variable", "install -bS$X s d", true, nil},
		{"-T with a mode from a variable", "install -Tm$M s exists", false, []string{"exists"}},
		{"-T with a suffix, cp", "cp -TS$X s exists", false, []string{"exists"}},
		{"-- written by a variable", "cp --$U a b", true, nil},
		{"-- written", "cp -- -a b", false, []string{"b"}},
		{"unknown option letters", "cp -$U a b", true, nil},
		{"unknown option letters, install", "install -$U a b", true, nil},
		{"a known option and an unknown rest", "A=-t; cp $A$U a b", true, nil},
		{"a quoted option", "cp \"-t\" exists a", false, []string{"exists/a"}},
		{"a single-quoted flag", "cp '-r' a b", false, []string{"b"}},
		{"a backslashed flag", "cp \\-r a b", false, []string{"b"}},
		{"a known option, one word", "OPTS=-texists; install $OPTS s d", false, []string{"exists/s", "exists/d"}},
		{"an option in a variable, install", "OPTS='-t exists'; install $OPTS s d", true, nil},
		{"an option in a variable, cp", "OPTS='-t exists'; cp $OPTS s d", true, nil},
		{"an option in a variable, mv", "OPTS='-t exists'; mv $OPTS s d", true, nil},
		{"an option in a variable, ln", "OPTS='-s -f'; ln $OPTS s d", true, nil},
		{"a variable that holds no options", "cp \"$SRC\" \"$DST\"", false, nil},
		{"unquoted, a known value", "S=a; D=b; cp $S $D", false, []string{"b"}},
		{"-T, cp", "cp -rT src exists", false, []string{"exists"}},
		{"-T, cp alone", "cp -T a exists", false, []string{"exists"}},
		{"-T, mv", "mv -T a exists", false, []string{"a", "exists"}},
		{"-T, ln", "ln -sT s exists", false, []string{"exists"}},
		{"--no-target-directory", "cp --no-target-directory a exists", false, []string{"exists"}},
		{"a shell heredoc with nothing to expand, after an assignment", "bash <<EOF; rc=$?; echo $rc\necho > x\nEOF", false, []string{"x"}},
		{"a shell heredoc to expand, after an assignment", "X=a; bash <<E; X=b; true\necho > $X\nE", true, nil},
		{"PWD in an unquoted body", "cd docs; bash <<E\necho > $PWD/x\nE", false, []string{"docs/x"}},
		{"an if that changed it", "X=docs; if true; then X=b; cat; fi <<E\n$(echo > $X/f)\nE", true, nil},
		{"an if that changed nothing", "X=docs; if true; then cat; fi <<E\n$(echo > $X/f)\nE", false, []string{"docs/f"}},
		{"a for that changed it", "X=docs; for i in 1; do X=b; done <<E\n$(echo > $X/f)\nE", true, nil},
		{"a while that changed it", "X=docs; while c; do X=b; done <<E\n$(echo > $X/f)\nE", true, nil},
		{"a case that changed it", "X=docs; case a in a) X=b;; esac <<E\n$(echo > $X/f)\nE", true, nil},
		{"a subshell's own changes are its own", "X=docs; ( X=c; cat ) <<E\n$(echo > $X/f)\nE", false, []string{"docs/f"}},
	})
}
