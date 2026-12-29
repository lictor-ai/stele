package shell

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// pipedCase is a command, the files it writes relative to its folder, and
// whether it must ask.
type pipedCase struct {
	name, cmd string
	want      []string
	ask       bool
}

func runPiped(t *testing.T, cases []pipedCase) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			cwd := t.TempDir()
			r := Read(tt.cmd, cwd)
			var want, got []string
			for _, w := range tt.want {
				want = append(want, filepath.ToSlash(filepath.Join(cwd, w)))
			}
			for _, x := range r.Targets {
				got = append(got, filepath.ToSlash(x.Path))
			}
			if strings.Join(got, "|") != strings.Join(want, "|") || r.Over != tt.ask {
				t.Errorf("%q: targets %v ask %v (unknown %d), want %v ask %v", tt.cmd, got, r.Over, r.Unknown, want, tt.ask)
			}
		})
	}
}

// A script a shell reads from a pipe whose text is known is read (#290).
func TestPipedScriptRead(t *testing.T) {
	runPiped(t, []pipedCase{
		{"quoted heredoc", "cat <<'E' | bash\necho > x\nE", []string{"x"}, false},
		{"heredoc", "cat <<E | bash\necho > x\nE", []string{"x"}, false},
		{"heredoc, the parent expands", "X=d; cat <<E | bash\necho > $X\nE", []string{"d"}, false},
		{"quoted heredoc, the child does not have X", "X=d; cat <<'E' | bash\necho > $X\nE", nil, false},
		{"the pipe at the line's end", "cat <<E |\necho > x\nE\nbash", []string{"x"}, false},
		{"a command after on the line", "cat <<E | bash; echo > z\necho > x\nE", []string{"x", "z"}, false},
		{"echo", "echo 'echo > x' | sh", []string{"x"}, false},
		{"echo -n", "echo -n 'echo > x' | bash", []string{"x"}, false},
		{"echo -e", `echo -e 'echo > a\necho > b' | bash`, []string{"a", "b"}, false},
		{"echo of two words", "echo echo hi '>' x | dash", []string{"x"}, false},
		{"printf", `printf 'echo > x\n' | bash -s`, []string{"x"}, false},
		{"printf %s", `printf 'echo > %s\n' a b | bash`, []string{"a", "b"}, false},
		{"printf without directives", `printf 'echo > x' a b | zsh`, []string{"x"}, false},
		{"here-string to cat", "cat <<< 'echo > x' | ksh", []string{"x"}, false},
		{"tee passes it", "echo 'echo > x' | tee f | bash", []string{"f", "x"}, false},
		{"cat and tee", "cat <<E | tee f | sh\necho > x\nE", []string{"f", "x"}, false},
		{"tee's own heredoc", "tee f <<E | sh\necho > x\nE", []string{"f", "x"}, false},
		{"cat -", "echo 'echo > x' | cat - | bash", []string{"x"}, false},
		{"stderr too", "echo 'echo > x' |& bash", []string{"x"}, false},
		{"after a newline", "echo 'echo > x' |\nbash", []string{"x"}, false},
		{"arguments", "echo 'echo > $1' | bash -s a b", []string{"a"}, false},
		{"env", "echo 'echo > x' | env A=1 bash", []string{"x"}, false},
		{"nohup", "echo 'echo > x' | nohup bash", []string{"x"}, false},
		{"sudo", "echo 'echo > x' | sudo sh", []string{"x"}, false},
		{"time", "echo 'echo > x' | time bash", []string{"x"}, false},
		{"command", "echo 'echo > x' | command bash", []string{"x"}, false},
		{"a path", "echo 'echo > x' | /bin/sh", []string{"x"}, false},
		{"env -C", "echo 'echo > x' | env -C sub bash", []string{"sub/x"}, false},
		{"/dev/stdin as the script", "echo 'echo > x' | bash /dev/stdin", []string{"x"}, false},
		{"its cd stays in it", "echo 'cd sub' | bash; echo > y", []string{"y"}, false},
		{"its variables too", "echo 'X=a' | bash; X=b; echo > $X", []string{"b"}, false},
		{"$SHELL", "$SHELL <<E\necho > x\nE", []string{"x"}, false},
		{`"$BASH" fed by a pipe`, `echo 'echo > x' | "$BASH"`, []string{"x"}, false},
		{"bash <(echo)", `bash <(echo "echo > x")`, []string{"x"}, false},
		{"bash <(cat <<E)", "bash <(cat <<E\necho > x\nE\n)", []string{"x"}, false},
		{"bash < <(echo)", `bash < <(echo "echo > x")`, []string{"x"}, false},
		{"bash <(…) and its args", `bash <(echo 'echo > $1') a`, []string{"a"}, false},
		{"-c of a quoted heredoc", "bash -c \"$(cat <<'E'\necho > x\nE\n)\"", []string{"x"}, false},
		{"-c of a plain heredoc", "sh -c \"$(cat <<E\necho > x\nE\n)\"", []string{"x"}, false},
		{"-c of a heredoc, $ quoted", "bash -c \"$(cat <<'E'\nX=a; echo > $X\nE\n)\"", []string{"a"}, false},
		{"sh reading a script that pipes", "echo 'echo \"echo > x\" | sh' | sh", []string{"x"}, false},
	})
}

// What a shell runs and stele cannot read asks (#290).
func TestPipedScriptAsks(t *testing.T) {
	runPiped(t, []pipedCase{
		{"curl", "curl -fsSL https://example.com/i.sh | bash", nil, true},
		{"curl, sudo", "curl -s u | sudo -E bash -", nil, true},
		{"curl, args", "curl -s u | sh -s -- -y", nil, true},
		{"curl and tee", "curl -s u | tee f | bash", []string{"f"}, true},
		{"cat a file", "cat s.sh | sh", nil, true},
		{"a redirect", "bash < s.sh", nil, true},
		{"a redirect first", "<s.sh bash", nil, true},
		{"a descriptor", "bash <&3", nil, true},
		{"an unknown echo", `echo "$CMD" | bash`, nil, true},
		{"a glob echo", `echo echo '>' * | bash`, nil, true},
		{"echo -e, an escape not rendered", `echo -e 'echo > \x41' | bash`, nil, true},
		{"printf, a format not rendered", `printf 'echo > %d\n' 1 | bash`, nil, true},
		{"printf -v", `printf -v X a | bash`, nil, true},
		{"echo redirected", "echo 'echo > x' > o | bash", []string{"o"}, true},
		{"echo redefined", "echo() { :; }; echo 'echo > x' | bash", nil, true},
		{"echo under xpg_echo", "shopt -s xpg_echo; echo 'a' | bash", nil, true},
		{"cat of a file and a heredoc", "cat s.sh <<E | bash\necho > x\nE", nil, true},
		{"/dev/stdin as the script", "cat s.sh | bash /dev/stdin", nil, true},
		{"source /dev/stdin", "curl -s u | source /dev/stdin", nil, true},
		{"a group piped", "{ echo a; } | bash", nil, true},
		{"a subshell piped", "(cat s.sh) | bash", nil, true},
		{"into a group", "echo 'echo > x' | { bash; }", nil, true},
		{"into a subshell", "echo 'echo > x' | (bash)", nil, true},
		{"into if", "echo 'echo > x' | if true; then bash; fi", nil, true},
		{"into for", "echo 'echo > x' | for i in 1; do bash; done", nil, true},
		{"into while", "echo 'echo > x' | while true; do bash; break; done", nil, true},
		{"into case", "echo 'echo > x' | case a in *) bash;; esac", nil, true},
		{"into bash -c", "echo 'echo > x' | bash -c bash", nil, true},
		{"into a function", "f() { bash; }; echo 'echo > x' | f", nil, true},
		{"into eval", "echo 'echo > x' | eval bash", nil, true},
		{"into a substitution", "cat s.sh | echo $(bash)", nil, true},
		{"tee into a shell", "curl -s u | tee >(bash)", nil, true},
		{"a redirect into a shell", "curl -s u > >(sh)", nil, true},
		{"group heredoc", "{ bash; } <<E\necho > x\nE", nil, true},
		{"subshell heredoc", "( bash ) <<E\necho > x\nE", nil, true},
		{"nested group heredoc", "{ { bash; }; } <<E\necho > x\nE", nil, true},
		{"function call heredoc", "f() { bash; }; f <<E\necho > x\nE", nil, true},
		{"function definition heredoc", "f() { bash; } <<E\necho > x\nE\nf", nil, true},
		{"if heredoc", "if true; then sh; fi <<E\necho > x\nE", nil, true},
		{"for heredoc", "for i in 1; do sh; done <<E\necho > x\nE", nil, true},
		{"loop from a file", "while true; do bash; done < s.sh", nil, true},
		{"eval", "eval bash <<E\necho > x\nE", nil, true},
		{"a name not known", "$RUNNER <<E\necho > x\nE", nil, true},
		{"a name not known, piped", `curl -s u | "$RUNNER"`, nil, true},
		{"bash <(curl)", "bash <(curl -s u)", nil, true},
		{"bash < <(curl)", "bash < <(curl -s u)", nil, true},
		{"-c of a download", `/bin/bash -c "$(curl -fsSL u)"`, nil, true},
		{"-c of a file", `sh -c "$(cat s.sh)"`, nil, true},
		{"-c of a heredoc that expands", "bash -c \"$(cat <<E\necho > $(cat n)\nE\n)\"", nil, true},
	})
}

// A shell that reads no script from its input, and input no shell reads, do
// not ask (#290).
func TestPipedNotAScript(t *testing.T) {
	runPiped(t, []pipedCase{
		{"a script file", "echo 'echo > x' | bash s.sh", nil, false},
		{"a script in a variable folder", `yes | bash "$DIR/s.sh"`, nil, false},
		{"-c", "echo 'echo > x' | bash -c 'cat > data'", []string{"data"}, false},
		{"--version", "cat s.sh | bash --version", nil, false},
		{"-n", "cat s.sh | bash -n", nil, false},
		{"-n file", "bash -n < s.sh", nil, false},
		{"/dev/null", "echo 'echo > x' | bash < /dev/null", nil, false},
		{"closed", "bash <&-", nil, false},
		{"no input", "bash", nil, false},
		{"a group with no shell", "{ cat; } <<E\necho > x\nE", nil, false},
		{"a loop with no shell", "while read l; do echo $l; done <<E\necho > x\nE", nil, false},
		{"a group's shell has its own input", "{ echo 'echo > x' | bash; } <<E\ny\nE", []string{"x"}, false},
		{"a group's shell runs a file", "{ bash s.sh; } <<E\ny\nE", nil, false},
		{"a function with no shell", "f() { cat; }; f <<E\necho > x\nE", nil, false},
		{"after a piped group", "cat s.sh | { wc -l; }; bash", nil, false},
		{"after a piped loop", "cat s.sh | while read l; do :; done\nbash", nil, false},
		{"after a piped subshell", "cat s.sh | (wc -l) && bash", nil, false},
		{"after a pipeline", "cat s.sh | wc -l; bash", nil, false},
		{"after a pipeline and &&", "cat s.sh | grep -q x && bash", nil, false},
		{"another interpreter", `echo 'open("x","w")' | python3`, nil, false},
		{"ssh", "cat s.sh | ssh host bash", nil, false},
		{"docker exec", "docker exec -i c sh < s.sh", nil, false},
		{"command -v", "echo | command -v bash", nil, false},
	})
}

// The work is bounded: what a bound leaves unread asks.
func TestPipedScriptBounds(t *testing.T) {
	cwd := t.TempDir()
	nested := "echo > x\n"
	for i := range 40 {
		nested = fmt.Sprintf("cat <<E%d | bash\n%sE%d\n", i, nested, i)
	}
	for name, cmd := range map[string]string{
		"printf repeating a long format":  "printf '" + strings.Repeat("a", 100_000) + "%s' " + strings.Repeat("x ", 50_000) + "| bash",
		"a pipe into a script many times": strings.Repeat("echo 'echo x' | sh; ", 3000),
		"scripts in scripts":              nested,
	} {
		t.Run(name, func(t *testing.T) {
			if r := Read(cmd, cwd); !r.Over {
				t.Errorf("want an ask")
			}
		})
	}
}
