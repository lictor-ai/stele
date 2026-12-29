package shell

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Runners of a formatter (D127): npx prettier@3, pnpm -C sub exec eslint,
// uv run --extra dev black. A runner's options are skipped with their values, a
// version after the tool's name is dropped, and an option that moves the command
// to another folder places what it writes there, or asks when stele cannot say
// which folder that is.

// runMove is what a runner's options say about where the tool runs.
type runMove struct {
	dirs []string // folders it moves to, each from the one before
	ask  bool     // to a folder stele cannot say: a workspace, a filter
	call *word    // npx -c: a command line of its own
	dash bool     // a -- ended the runner's options
}

// runOpts is a runner's options: those that take the next word as their value,
// those whose value is a folder, and those after which the folder is not known.
type runOpts struct{ takes, dirs, asks, calls []string }

func words(s string) []string { return strings.Fields(s) }

var (
	npxOpts = runOpts{takes: words("-p --package -c --call -w --workspace --prefix"), asks: words("-w --workspace --workspaces --prefix"), calls: words("-c --call")}
	// npm's -C is --prefix, which npx does not take.
	npmOpts  = runOpts{takes: append(words("-C"), npxOpts.takes...), asks: append(words("-C"), npxOpts.asks...), calls: npxOpts.calls}
	uvOpts   = runOpts{takes: words("--from --with -w --with-editable --with-requirements --extra --no-extra --group --no-group --only-group -p --python --project --directory --package --env-file --index --index-url --default-index --extra-index-url --constraints -c --color --cache-dir --config-file"), dirs: words("--directory")}
	pipxOpts = runOpts{takes: words("--spec --python --pip-args --index-url")}
	poeOpts  = runOpts{takes: words("-C --directory --project -p -P --venv -e --env"), dirs: words("-C --directory --project -P")}
	pnpmOpts = runOpts{takes: words("-C --dir --filter -F --filter-prod --workspace-concurrency --reporter --loglevel --config -p --package"), dirs: words("-C --dir"), asks: words("--filter -F --filter-prod -r --recursive -w --workspace-root")}
	bunOpts  = runOpts{takes: words("--cwd --filter -p --package"), dirs: words("--cwd"), asks: words("--filter")}
	yarnOpts = runOpts{takes: words("--cwd -p --package"), dirs: words("--cwd"), asks: words("-A --all -W --worktree -R --recursive")}
)

// skip reads the options at the start of args into mv, and returns the rest.
func (o runOpts) skip(args []word, mv *runMove) []word {
	for len(args) > 0 {
		t := args[0].text
		if args[0].dynamic || !strings.HasPrefix(t, "-") || t == "-" {
			break
		}
		args = args[1:]
		if t == "--" {
			mv.dash = true
			break
		}
		name, val, hasVal := strings.Cut(t, "=")
		v := word{raw: val, text: val}
		if !hasVal && slices.Contains(o.takes, name) {
			if len(args) == 0 {
				return nil
			}
			v, args = args[0], args[1:]
		}
		switch {
		case slices.Contains(o.calls, name):
			c := v
			mv.call = &c
		case slices.Contains(o.asks, name):
			mv.ask = true
		case slices.Contains(o.dirs, name):
			if v.dynamic || v.glob {
				mv.ask = true
			} else {
				mv.dirs = append(mv.dirs, filepath.ToSlash(v.text))
			}
		}
	}
	return args
}

// stripVersion drops the version a runner takes after a package's name:
// prettier@3, ruff@0.6.0, black==24.1.0. A scope's @ is the name's own.
func stripVersion(n string) string {
	if i := strings.IndexByte(n, '@'); i > 0 {
		n = n[:i]
	}
	n, _, _ = strings.Cut(n, "==")
	return n
}

func runnerTool(w word) string { return stripVersion(fmtName(w)) }

// dropDash takes the first -- out of the words after the tool's name, for a
// runner that reads it as the end of its own options and drops it: npm exec,
// and yarn 1. One that stood before the name was that one.
func (mv *runMove) dropDash(tool string, rest []word, ok bool) (string, []word, bool) {
	i := slices.IndexFunc(rest, func(w word) bool { return !w.dynamic && w.text == "--" })
	if i >= 0 && !mv.dash {
		rest = slices.Delete(slices.Clone(rest), i, i+1)
	}
	return tool, rest, ok
}

// unrun looks through a runner: it returns the tool it runs and the words after
// it, and notes in mv where it runs. ok is false when the command is no runner
// of a tool, or the tool's name is not written.
func unrun(n string, args []word, mv *runMove) (string, []word, bool) {
	first := func(args []word) (string, []word, bool) {
		if len(args) == 0 || args[0].dynamic || args[0].glob {
			return "", nil, false
		}
		return runnerTool(args[0]), args[1:], true
	}
	// known is a tool of the project run by its name: pnpm prettier.
	known := func(args []word) (string, []word, bool) {
		if len(args) == 0 || args[0].dynamic {
			return "", nil, false
		}
		if t := runnerTool(args[0]); t != "npm" && fmtTable[t] != nil {
			return first(args)
		}
		return "", nil, false
	}
	is := func(args []word, names ...string) bool {
		return len(args) > 0 && !args[0].dynamic && slices.Contains(names, args[0].text)
	}
	// called ends a runner that was given a command line instead of a tool.
	called := func(tool string, rest []word, ok bool) (string, []word, bool) {
		if mv.call != nil {
			return "", nil, true
		}
		return tool, rest, ok
	}
	switch n {
	case "npx", "pnpx":
		rest := npxOpts.skip(args, mv)
		return called(first(rest))
	case "bunx", "uvx":
		return first(uvOpts.skip(args, mv))
	case "pipx":
		if is(args, "run") {
			return first(pipxOpts.skip(args[1:], mv))
		}
	case "npm":
		rest := npmOpts.skip(args, mv)
		if is(rest, "exec", "x") {
			rest = npmOpts.skip(rest[1:], mv)
			return called(mv.dropDash(first(rest)))
		}
	case "pnpm":
		rest := pnpmOpts.skip(args, mv)
		switch {
		case is(rest, "exec", "dlx"):
			o := pnpmOpts
			o.takes, o.calls = append(slices.Clone(o.takes), "-c"), []string{"-c"}
			return called(first(o.skip(rest[1:], mv)))
		case is(rest, "pkg"):
			return "npm", rest, true
		}
		return known(rest)
	case "bun":
		rest := bunOpts.skip(args, mv)
		if is(rest, "x", "exec", "run") {
			return first(bunOpts.skip(rest[1:], mv))
		}
		return known(rest)
	case "yarn":
		rest := yarnOpts.skip(args, mv)
		switch {
		case is(rest, "workspace") && len(rest) > 1:
			mv.ask, rest = true, rest[2:]
		case is(rest, "workspaces") && len(rest) > 1:
			mv.ask, rest = true, rest[1:]
			if is(rest, "foreach") {
				rest = yarnOpts.skip(rest[1:], mv)
			}
		}
		// yarn 1 drops the first --; later ones hand it on, and the command does
		// not say which runs: read as the one that writes. dlx is only theirs.
		switch {
		case is(rest, "dlx"):
			return first(yarnOpts.skip(rest[1:], mv))
		case is(rest, "exec", "run"):
			return mv.dropDash(first(yarnOpts.skip(rest[1:], mv)))
		}
		return mv.dropDash(known(rest))
	case "uv":
		rest := uvOpts.skip(args, mv)
		if is(rest, "tool") && is(rest[1:], "run") {
			return first(uvOpts.skip(rest[2:], mv))
		}
		if is(rest, "run") {
			return first(uvOpts.skip(rest[1:], mv))
		}
	case "poetry", "pdm", "hatch", "rye", "pipenv":
		rest := poeOpts.skip(args, mv)
		if is(rest, "run") {
			return first(poeOpts.skip(rest[1:], mv))
		}
	case "python", "py":
		for i := 0; i < len(args); i++ {
			if args[i].dynamic {
				return "", nil, false
			}
			t := args[i].text
			switch {
			case t == "-m" && i+1 < len(args):
				if args[i+1].dynamic {
					return "", nil, false
				}
				return fmtName(args[i+1]), args[i+2:], true
			case strings.HasPrefix(t, "-m") && len(t) > 2 && !strings.HasPrefix(t, "--"):
				return t[2:], args[i+1:], true
			case t == "-c":
				return "", nil, false // a string, not a module
			case t == "-W" || t == "-X":
				i++
			case strings.HasPrefix(t, "-"):
			default:
				return "", nil, false // a script
			}
		}
	}
	return "", nil, false
}

// callPlan is npx -c LINE: the line is a shell's, so one that writes with a
// formatter asks.
func callPlan(line word, depth int) fmtOut {
	ask := fmtOut{ok: true, over: true, unknown: 1}
	if line.dynamic {
		return ask
	}
	f := strings.Fields(line.text)
	if len(f) == 0 {
		return fmtOut{}
	}
	ws := make([]word, len(f))
	for i, s := range f {
		ws[i] = word{raw: s, text: s}
	}
	if strings.ContainsAny(line.text, ";&|`$<>()'\"\\\n") {
		for _, w := range ws {
			if fmtTable[runnerTool(w)] != nil {
				return ask // more than one command, or quoting: not read
			}
		}
		return fmtOut{}
	}
	if out := fmtPlan(runnerTool(ws[0]), ws[1:], depth+1); out.ok && (len(out.ws) > 0 || out.over) {
		return ask
	}
	return fmtOut{}
}

// moved places what a tool writes in the folder its runner moved to.
func (mv *runMove) moved(out fmtOut) fmtOut {
	if !out.ok || !mv.ask && len(mv.dirs) == 0 || len(out.ws) == 0 && !out.over {
		return out
	}
	unplaced := mv.ask
	for _, w := range out.ws {
		unplaced = unplaced || w.glob && !w.dynamic // the shell expands it here, not there
	}
	if unplaced {
		return fmtOut{ok: true, over: true, unknown: out.unknown + 1}
	}
	ws := make([]word, len(out.ws))
	for i, w := range out.ws {
		if !w.dynamic {
			t := filepath.ToSlash(w.text)
			for j := len(mv.dirs) - 1; j >= 0 && !path.IsAbs(t) && !filepath.IsAbs(t); j-- {
				t = path.Join(mv.dirs[j], t)
			}
			w.text, w.raw = t, t
		}
		ws[i] = w
	}
	out.ws = ws
	return out
}
