package shell

import (
	"path/filepath"
	"strings"
	"testing"
)

// . /dev/stdin <<E runs the body in this shell, as eval does: its variables,
// folder and functions carry on (D123). What stele cannot read stays unknown.
func TestSourceStdin(t *testing.T) {
	cwd := t.TempDir()
	for _, tt := range []struct {
		name, cmd string
		want      []string // relative to cwd
		unknown   int
	}{
		{"a variable", ". /dev/stdin <<E\nX=3\nE\necho x > $X", []string{"3"}, 0},
		{"source", "source /dev/stdin <<E\nX=3\nE\necho x > $X", []string{"3"}, 0},
		{"/proc/self/fd/0, quoted delimiter", ". /proc/self/fd/0 <<'E'\nX=3\nE\necho x > $X", []string{"3"}, 0},
		{"/dev/fd/0, a here-string", ". /dev/fd/0 <<<'X=3'; echo x > $X", []string{"3"}, 0},
		{"a here-string and a newline", ". /dev/stdin <<<'X=3'\necho x > $X", []string{"3"}, 0},
		{"a folder", ". /dev/stdin <<E\ncd sub\nE\necho x > f", []string{"sub/f"}, 0},
		{"a function", ". /dev/stdin <<E\nf() { echo x > g; }\nE\nf", []string{"g"}, 0},
		{"a variable of the shell, expanded", "Y=a; . /dev/stdin <<E\nX=$Y/b\nE\necho x > $X", []string{"a/b"}, 0},
		{"a write in the body", ". /dev/stdin <<E\necho x > o\nE\n", []string{"o"}, 0},
		{"in a function", "f() { . /dev/stdin <<E\nX=3\nE\n}\nf\necho x > $X", []string{"3"}, 0},
		{"in a subshell, not carried", "(. /dev/stdin <<E\ncd sub\nE\n)\necho x > f", []string{"f"}, 0},
		// What it cannot read asks.
		{"a substitution in the body", ". /dev/stdin <<E\nX=$(echo 3)\nE\necho x > $X", nil, 1},
		{"read after a ;", ". /dev/stdin <<E; echo x > $X\nX=3\nE\n", nil, 1},
		{"arguments", ". /dev/stdin a <<E\nX=3\nE\necho x > $X", nil, 1},
		{"in a pipeline", "cat <<E | . /dev/stdin\nX=3\nE\necho x > $X", nil, 1},
		{"a process substitution", ". <(echo X=3)\necho x > $X", []string{"3"}, 0},
		{"the terminal", ". /dev/stdin\necho x > $X", nil, 1},
		{"a loop", "for i in a b; do\n. /dev/stdin <<E\nX=$i\nE\necho x > $X\ndone", []string{"a", "b"}, 0},
		{"return in the body", ". /dev/stdin <<'E'\nX=1\nreturn\nX=2\nE\necho x > $X", nil, 1},
		{"return in a here-string", ". /dev/stdin <<<'X=1; return; X=2'\necho x > $X", nil, 1},
		{"a conditional return", ". /dev/stdin <<'E'\nX=1\ntrue && return\nX=2\nE\necho x > $X", nil, 1},
		{"a return keeps the variable", "X=keep\n. /dev/stdin <<'E'\nreturn; X=2\nE\necho x > $X", nil, 1},
		{"a return in a function ends the source only", "f() { . /dev/stdin <<'E'\nX=a\nreturn\nX=b\nE\necho x > $X; }; f", nil, 1},
		{"r\\eturn", ". /dev/stdin <<'E'\nX=1\nr\\eturn\nX=2\nE\necho x > $X", nil, 1},
		{"a return in a variable", ". /dev/stdin <<'E'\nX=1\nR=return\n$R\nX=2\nE\necho x > $X", nil, 1},
		{"ret''urn", ". /dev/stdin <<'E'\nX=1\nret''urn\nX=2\nE\necho x > $X", nil, 1},
		{"eval ret\"\"urn", ". /dev/stdin <<'E'\nX=1\neval ret\"\"urn\nX=2\nE\necho x > $X", nil, 1},
		{"an alias for return", "shopt -s expand_aliases\n. /dev/stdin <<'E'\nX=1\nalias q='ret'\"'\"''\"'\"'urn'\nq\nX=2\nE\necho x > $X", nil, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := Read(tt.cmd, cwd)
			var want, got []string
			for _, w := range tt.want {
				want = append(want, filepath.Join(cwd, w))
			}
			for _, x := range r.Targets {
				got = append(got, x.Path)
			}
			if strings.Join(got, "|") != strings.Join(want, "|") || r.Unknown != tt.unknown {
				t.Errorf("%q: targets %v unknown %d, want %v unknown %d", tt.cmd, got, r.Unknown, want, tt.unknown)
			}
		})
	}
}

// A script sourced from the input that sets IFS is noticed, as eval's string is.
func TestSourceStdinIFS(t *testing.T) {
	r := Read(". /dev/stdin <<E\nIFS=:\nE\nX=a:b; echo x > $X", t.TempDir())
	if !r.Over {
		t.Errorf("want an ask: %+v", r)
	}
}
