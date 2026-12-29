package shell

import (
	"slices"
	"testing"
)

// A value from $(…) or read keeps asking through an operator stele cannot work
// out on it, and through an array read or mapfile filled (D127): the loop
// `while read f; do mv "$f" "${f%.go}.txt"; done` writes files nobody can name.
func TestInputThroughOperators(t *testing.T) {
	for _, tt := range []struct {
		command string
		over    bool
	}{
		{`f=$(cat n); touch "${f%.go}.bak"`, true},
		{`f=$(cat n); touch "${f//a/b}"`, true},
		{`f=$(cat n); touch "${f:1}"`, true},
		{`f=$(cat n); touch "${f^^}"`, true},
		{`f=$(cat n); touch "${f:-x}"`, true},
		{`while read -r f; do cp a "${f%.go}.txt"; done < list`, true},
		{`read -a a < l; touch "${a[1]}"`, true},
		{`mapfile -t a < l; touch "${a[0]}"`, true},
		// What is not the value, or only read, does not ask.
		{`f=$(cat n); touch "n${#f}"`, false},
		{`f=$(cat n); touch "a${f:+b}"`, false},
		{`f=$(cat n); echo "${f%.go}"`, false},
		{`f=$(cat n); f=a.go; touch "${f%.go}.bak"`, false},
		{`f=$UNSET; touch "${f%.go}.bak"`, false},
	} {
		if got := Read(tt.command, t.TempDir()).Over; got != tt.over {
			t.Errorf("%s: asks = %v, want %v", tt.command, got, tt.over)
		}
	}
}

// Looking for a formatter in the words of python or npm must not make a loop
// that changes one of them ask (D116, D127).
func TestRunnerInLoopDoesNotAsk(t *testing.T) {
	for _, c := range []string{
		`i=0; while [ $i -lt 3 ]; do python run.py $i >> log; i=$((i+1)); done`,
		`i=0; while [ $i -lt 3 ]; do npm test $i >> log; i=$((i+1)); done`,
	} {
		if r := Read(c, t.TempDir()); r.Over {
			t.Errorf("%s: asks", c)
		}
	}
}

func TestFormatterForms(t *testing.T) {
	dir := forRoot(t)
	tests := []struct {
		command string
		want    []string
		over    bool
	}{
		{`pnpm prettier --write .`, []string{"."}, false},
		{`pnpm -w prettier --write x.go`, nil, true}, // in the workspace's root, which stele does not know
		{`bun prettier --write .`, []string{"."}, false},
		{`pnpm install`, nil, false},
		{`stylua -c .`, nil, false},
		{`yapf -i -q x.go`, []string{"x.go"}, false}, // -q only silences
		{`go fix -diff ./...`, nil, false},
		{`go fmt -C sub ./...`, []string{"."}, true}, // the packages are those of sub
	}
	if windows { // to a Windows program a \ separates folders
		tests = append(tests, []struct {
			command string
			want    []string
			over    bool
		}{
			{`rustfmt 'sub\main.rs'`, []string{"sub/main.rs"}, false},
			{`cargo fmt --manifest-path 'sub\Cargo.toml'`, []string{"sub"}, false},
			{`prettier --write 'sub\**\*.ts'`, []string{"sub"}, false},
			{`go fmt '.\sub\...'`, []string{"sub"}, false},
		}...)
	}
	for _, tt := range tests {
		r := Read(tt.command, dir)
		if got := rels(t, r, dir); r.Over != tt.over || !slices.Equal(sorted(got), sorted(tt.want)) {
			t.Errorf("%s: targets %v asks %v, want %v and %v", tt.command, got, r.Over, tt.want, tt.over)
		}
	}
}
