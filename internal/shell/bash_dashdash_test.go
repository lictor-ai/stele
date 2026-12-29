package shell

import "testing"

// npm exec takes the first -- as the end of its own options and drops it, so
// the tool reads the flags written after it. npx, pnpm and bunx hand it on: what
// follows names files (D127).
func TestRunnerDoubleDash(t *testing.T) {
	all := []string{"."}
	src := []string{"src"}
	readCases(t, []shellCase{
		{`npm exec prettier -- --write src`, src, false},
		{`npm exec eslint -- --fix src`, src, false},
		{`npm x prettier -- --write src`, src, false},
		{`npm exec --yes prettier@3 -- --write .`, all, false},
		{`npm -w web exec eslint -- --fix src`, nil, true},
		{`npm --prefix web exec prettier -- --write src`, nil, true},
		{`npm -C web exec prettier -- --write src`, nil, true},
		{`npm -C web exec prettier --write src`, nil, true},
		{`npm exec -- prettier --write src`, src, false},
		{`npm x -- prettier --write src`, src, false},
		// Only the first -- is npm's: the next one, and one after a -- that
		// stood before the tool, reach the tool.
		{`npm exec prettier -- -- --write src`, nil, false},
		{`npm exec -- prettier -- --write src`, nil, false},
		// yarn 1 drops it too. yarn 2 and later hand it on, and the command does
		// not say which yarn it is: read as the one that writes.
		{`yarn prettier -- --write src`, src, false},
		{`yarn exec prettier -- --write src`, src, false},
		{`yarn run eslint -- --fix src`, src, false},
		{`yarn exec -- prettier --write src`, src, false},
		// These hand -- to the tool, which then writes nothing.
		{`yarn dlx prettier -- --write src`, nil, false},
		{`npx prettier -- --write src`, nil, false},
		{`pnpm exec prettier -- --write src`, nil, false},
		{`pnpm prettier -- --write src`, nil, false},
		{`pnpm dlx prettier -- --write src`, nil, false},
		{`pnpx prettier -- --write src`, nil, false},
		{`bunx prettier -- --write src`, nil, false},
	})
}

// A function's own variable does not replace the one the caller holds: a file
// named by input stays one after the call (D127).
func TestLocalKeepsInputMark(t *testing.T) {
	a := []string{"a"}
	readCases(t, []shellCase{
		{`f=$(cat n); g() { local f=a; }; g; touch "$f"`, nil, true},
		{`f=$(cat n); g() { local f; f=a; }; g; touch "$f"`, nil, true},
		{`f=$(cat n); g() { declare f=a; }; g; touch "$f"`, nil, true},
		{`f=$(cat n); g() { typeset f=a; }; g; touch "$f"`, nil, true},
		{`f=$(cat n); g() { local f=a; return; }; g; touch "$f"`, nil, true},
		{`f=$(cat n); h() { f=a; }; g() { local f; h; }; g; touch "$f"`, nil, true},
		{`f=$(cat n); g() { if x; then local f=a; fi; }; g; touch "$f"`, nil, true},
		{`f=$(cat n); g() { declare -g f=a; }; g; touch "$f"`, a, false},
		{`f=$(cat n); g() { f=a; }; g; touch "$f"`, a, false},
		// And what the function's own variable was made of does not stay with
		// the caller's.
		{`f=$X; g() { local f=$(cat n); }; g; touch "$f"`, nil, false},
		{`f=$X; g() { local f=$(cat n); return; }; g; touch "$f"`, nil, false},
	})
}
