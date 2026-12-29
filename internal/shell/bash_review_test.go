package shell

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

type shellCase struct {
	command string
	want    []string // relative to the folder; nil: no target
	over    bool
}

func readCases(t *testing.T, cases []shellCase) {
	t.Helper()
	dir := forRoot(t)
	for _, c := range cases {
		r := Read(c.command, dir)
		if got := rels(t, r, dir); r.Over != c.over || !slices.Equal(sorted(got), sorted(c.want)) {
			t.Errorf("%s: targets %v asks %v, want %v and %v", c.command, got, r.Over, c.want, c.over)
		}
	}
}

// A runner's version suffix, its own options and the folder it moves to do not
// hide the formatter it runs (D127).
func TestRunnerForms(t *testing.T) {
	all := []string{"."}
	src := []string{"src"}
	readCases(t, []shellCase{
		{`npx prettier@3 --write .`, all, false},
		{`npx -y prettier@latest --write src`, src, false},
		{`pnpm dlx prettier@3 --write src`, src, false},
		{`uvx ruff@0.6.0 format .`, all, false},
		{`uvx black@24.1.0 src`, src, false},
		{`npx @acme/prettier@1 --write src`, src, false},
		{`pipx run black==24.1.0 src`, src, false},
		{`uv run --extra dev black src`, src, false},
		{`uvx --python 3.12 black src`, src, false},
		{`uv run --no-group x --only-group y --with-requirements r.txt black src`, src, false},
		{`pipenv run black src`, src, false},
		{`bun run prettier --write src`, src, false},
		{`pnpm pkg set a=b`, []string{"package.json"}, false},
		// The folder moves: resolved, or asked about, never the current one.
		{`pnpm -C sub exec prettier --write .`, []string{"sub"}, false},
		{`pnpm --dir=sub exec prettier --write p.go`, []string{"sub/p.go"}, false},
		{`uv run --directory sub black .`, []string{"sub"}, false},
		{`yarn --cwd sub prettier --write .`, []string{"sub"}, false},
		{`pnpm --filter web exec prettier --write .`, nil, true},
		{`pnpm --filter=web prettier --write .`, nil, true},
		{`pnpm -r exec eslint --fix .`, nil, true},
		{`pnpm -w exec prettier --write .`, nil, true},
		{`yarn workspace web prettier --write .`, nil, true},
		{`npx --prefix sub prettier --write .`, nil, true},
		{`poetry -C sub run black .`, []string{"sub"}, false},
		{`npx -c "prettier --write ."`, nil, true},
		{`npm exec -c 'gofmt -w x.go && echo'`, nil, true},
		// What does not write stays silent.
		{`pnpm -r exec prettier --check .`, nil, false},
		{`npx -c "prettier --check ."`, nil, false},
		{`npx -c "tsc --noEmit"`, nil, false},
		{`pnpm --filter web test`, nil, false},
		{`yarn workspace web build`, nil, false},
	})
}

// A mark that a value came from input is cleared only by an assignment that
// surely runs and replaces the value (D127).
func TestInputMarkKept(t *testing.T) {
	for _, c := range []string{
		`read f; [ -z "$f" ] && f=default; touch "$f"`,
		`f=$(cat n) || f=x; touch "$f"`,
		`f=$(cat n); if x; then f=b; fi; touch "$f"`,
		`f=$(cat n); case $x in a) f=b;; esac; touch "$f"`,
		`f=$(cat n); [ -n "$f" ] || f=out; rm -rf "$f"`,
		`f=$(cat n); while x; do f=b; done; touch "$f"`,
		`f=$(cat n); f=b | cat; touch "$f"`,
		`f=$(cat n); (f=b); touch "$f"`,
		`f=$(cat n); f+=.txt; rm "$f"`,
		`f=a; f+=$(cat n); rm "$f"`,
		`printf -v f '%s' "$(cat n)"; rm "$f"`,
		`out=${OUT:-$(cat n)}; rm -rf "$out"`,
		`touch ${X:-$(cat n)}`,
		`touch ${X:=$(cat n)}`,
		`: ${X:=$(cat n)}; touch "$X"`,
		"touch ${X:-`cat n`}",
		`read g; touch ${X:-$g}`,
	} {
		if !Read(c, t.TempDir()).Over {
			t.Errorf("%s: does not ask", c)
		}
	}
	for _, c := range []string{
		`f=$(cat n); f=a.go; touch "$f"`,
		`f=$(cat n); f=$UNSET; touch "$f"`,
		`f=$(cat n); printf -v f '%s' a; touch "$f"`,
		`f=$(cat n); unset f; touch "$f"`,
		`f=$(cat n); for f in "$@"; do touch "$f"; done`,
		`touch ${X:-$(date +%s)}`,
		`X=a; touch ${X:-$(cat n)}`,
		`echo ${X:-$(cat n)}`,
	} {
		if Read(c, t.TempDir()).Over {
			t.Errorf("%s: asks", c)
		}
	}
}

// $(pwd) is the folder the command is in, as $PWD is (D127).
func TestPwdSubstitution(t *testing.T) {
	readCases(t, []shellCase{
		{`echo x > "$(pwd)/a"`, []string{"a"}, false},
		{`echo x > $(pwd -L)/a`, []string{"a"}, false},
		{`cd sub && echo x > "$(pwd)/a"`, []string{"sub/a"}, false},
		{`d=$(pwd); cd sub; touch "$d/a"`, []string{"a"}, false},
		{`pwd() { cat n; }; touch "$(pwd)/a"`, nil, true},
		{`cd "$X"; touch "$(pwd)/a"`, nil, true},
		{`PWD=/x; touch "$(pwd)/a"`, nil, true},
	})
}

// A temporary name in the temporary folder, and seq -w, do not ask (D127).
func TestTemporaryNamesDoNotAsk(t *testing.T) {
	for _, c := range []string{
		`p=$(mktemp /tmp/x.XXXXXX); echo > "$p"`,
		`tmp="$(mktemp -t foo.XXXX)"; rm "$tmp"`,
		`d=$(mktemp -d -t x); touch "$d/a"`,
		`d=$(mktemp -d "/tmp/b.XXXX"); touch "$d/a"`,
		`f=$(mktemp --suffix=.go); echo > "$f"`,
		`for i in $(seq -w 01 10); do touch "f$i"; done`,
	} {
		if Read(c, t.TempDir()).Over {
			t.Errorf("%s: asks", c)
		}
	}
	for _, c := range []string{
		`p=$(mktemp ./x.XXXX); echo > "$p"`,
		`p=$(mktemp x.XXXX); echo > "$p"`,
		`p=$(mktemp -p . x.XXXX); echo > "$p"`,
		`p=$(mktemp --tmpdir=. x.XXXX); echo > "$p"`,
		`p=$(mktemp /tmp/../x.XXXX); echo > "$p"`,
		`p=$(mktemp -t ../x.XXXX); echo > "$p"`,
		`p=$(mktemp --suffix=/../x); echo > "$p"`,
		`touch "f$(seq -s / 1 3)"`,
		`touch "f$(seq -f %g/x 1 3)"`,
	} {
		if !Read(c, t.TempDir()).Over {
			t.Errorf("%s: does not ask", c)
		}
	}
}

// rustfmt on a file is that file: which modules it also rewrites is in the
// source, which stele does not read (D127). Negated globs write nothing.
func TestRustfmtFileAndPrettierNegation(t *testing.T) {
	readCases(t, []shellCase{
		{`rustfmt build.rs`, []string{"build.rs"}, false},
		{`rustfmt sub/main.rs`, []string{"sub/main.rs"}, false},
		{`prettier --write "sub/**/*.ts" "!sub/gen/**"`, []string{"sub"}, false},
		{`prettier --write sub "!**/dist/**"`, []string{"sub"}, false},
		{`prettier --write '!sub/gen/**'`, nil, false},
	})
}

// Operators on a hostile command cost a bounded work and memory, and spending
// the budget asks (D127).
func TestPatternWorkBounded(t *testing.T) {
	long := strings.Repeat("a", 4096)
	for name, c := range map[string]string{
		"unclosed braces":        "echo " + strings.Repeat("${a#${b}", 30000),
		"unclosed substitutions": "echo " + strings.Repeat("${a#$(}", 8000),
		"unclosed quotes":        "echo " + strings.Repeat(`${a#"}`, 8000),
		"many matches":           "v=" + long + "; : " + strings.Repeat("${v//x/y} ", 2000),
		"long replacement":       "v=" + long + "; : " + strings.Repeat("${v//a/"+long+"} ", 50),
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		r := readCommand(c, t.TempDir(), false)
		runtime.ReadMemStats(&after)
		mb := (after.TotalAlloc - before.TotalAlloc) >> 20
		t.Logf("%s: %d bytes, work %d, %d MB, asks %v", name, len(c), r.patWork, mb, r.over)
		if r.patWork > 2*maxPatWork || mb > 300 {
			t.Errorf("%s: work %d, %d MB", name, r.patWork, mb)
		}
		// An unclosed form is a syntax error, which may stop the read first.
		if !r.over && !strings.HasPrefix(name, "unclosed") {
			t.Errorf("%s: does not ask", name)
		}
	}
}
