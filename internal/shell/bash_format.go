package shell

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Formatters that rewrite files in place (D127). gofmt -w, prettier --write,
// black, ruff format, eslint --fix, rustfmt, clang-format -i, terraform fmt and
// the like write the files they are given, or every file of a folder, and agents
// run them all the time. They are read from a table, as sed -i is: for each tool,
// the flags that make it write, the ones that stop it, the options whose next word
// is a value and not a file, what it writes with no operand, and whether it reads
// a quoted glob itself. A file or folder it writes is a target of kind
// ToolInPlace: a folder is reported as the folder, as rm -r and cp -r report one,
// and the hook takes it for every file in it.
//
// Checked against the tools' help or documentation (gofmt and terraform on this
// machine, the rest from their documentation): see fmtTable.

// fmtSpec is how to read one tool, or one of its subcommands.
type fmtSpec struct {
	sub       []string // the words after the name: ruff format, cargo fmt, npm pkg set
	subAny    bool     // it also reads the command when no known subcommand is given (ruff --fix .)
	dflt      bool     // writes unless a stop flag is given
	write     []string // flags that make it write
	stop      []string // flags that stop it (--check, --diff)
	takes     []string // options whose next word is their value
	goFlag    bool     // Go's flag package: -x or --x, flags end at the first operand, -x=false
	llvm      bool     // -x and --x are one option, and they may follow the operands
	cluster   bool     // single-dash letters cluster: -ri
	cwd       bool     // with no operand, the current folder
	fixed     string   // writes this file whatever the operands are
	globs     bool     // the tool expands a quoted glob itself: the folder before it
	tree      bool     // writes more than its operand: rustfmt's modules, in its folder
	pkgs      bool     // operands are Go packages: ./..., ./x/...
	stdin     bool     // a "-" operand is the standard input
	elsewhere []string // flags that put the write where stele cannot say: it asks
	passthru  *fmtSpec // the words after -- are for this tool, which may stop it
	manifest  string   // the option naming a folder's file, whose folder is written
}

// Options every tool has that print and do not write.
var fmtHelp = []string{"--help", "-h", "-help", "--version", "-version", "-V"}

var (
	goFmtTakes   = []string{"-r", "-cpuprofile", "-local", "-srcdir", "-memprofile", "-memrate", "-trace", "-lang", "-modpath"}
	rustfmtSpec  = fmtSpec{dflt: true, stop: []string{"--check", "--print-config"}, takes: []string{"--config-path", "--config", "--emit", "--edition", "--color", "--print-config", "--file-lines", "--style-edition"}, tree: true}
	pyBlackTakes = []string{"-c", "--code", "-l", "--line-length", "-t", "--target-version", "--include", "--exclude", "--extend-exclude", "--force-exclude", "--stdin-filename", "-W", "--workers", "--config", "--required-version", "--enable-unstable-feature", "--python-cell-magics", "--line-ranges", "--color"}
	isortTakes   = []string{"-a", "--add-import", "--append", "-l", "--line-length", "--line-width", "-w", "--lai", "--lines-after-imports", "--lbt", "--lines-before-imports", "--python-version", "--profile", "-p", "--project", "--src", "--src-path", "-m", "--multi-line", "-t", "--top", "-s", "--skip", "--sg", "--skip-glob", "--sp", "--settings-path", "--settings-file", "--ext", "--extension", "--supported-extension", "-j", "--jobs", "-o", "--thirdparty", "-b", "--builtin", "-f", "--future", "--known-first-party", "--known-third-party", "--known-local-folder", "--force-to-top", "--treat-comment-as-code", "--rr", "--reverse-relative"}
	ruffTakes    = []string{"--config", "--target-version", "--output-format", "-o", "--output-file", "--extension", "--select", "--ignore", "--extend-select", "--per-file-ignores", "--extend-per-file-ignores", "--fixable", "--unfixable", "--extend-fixable", "--exclude", "--extend-exclude", "--cache-dir", "--stdin-filename", "--color", "--line-length", "--range", "--preview-features"}
)

// fmtTable maps a tool's name to its readings.
var fmtTable = map[string][]fmtSpec{
	"gofmt":     {{goFlag: true, write: []string{"-w"}, takes: goFmtTakes}},
	"goimports": {{goFlag: true, write: []string{"-w"}, takes: goFmtTakes}},
	"gofumpt":   {{goFlag: true, write: []string{"-w"}, takes: goFmtTakes}},
	"shfmt":     {{write: []string{"-w", "--write"}, takes: []string{"-i", "-ln", "--language-dialect", "--filename", "--detect"}, stdin: true}},
	"prettier":  {{write: []string{"--write", "-w"}, globs: true, takes: []string{"--config", "--ignore-path", "--log-level", "--plugin", "--stdin-filepath", "--cache-location", "--cache-strategy", "--config-precedence", "--cursor-offset", "--range-start", "--range-end", "--parser", "--print-width", "--tab-width", "--trailing-comma", "--arrow-parens", "--end-of-line", "--quote-props", "--prose-wrap", "--html-whitespace-sensitivity", "--embedded-language-formatting", "--object-wrap", "--experimental-operator-position", "--file-info", "--find-config-path", "--stdin-filepath"}, stop: []string{"--file-info", "--find-config-path", "--support-info", "--stdin-filepath"}}},
	"black":     {{dflt: true, stop: []string{"--check", "--diff", "-c", "--code"}, takes: pyBlackTakes, cluster: true, stdin: true}},
	"isort":     {{dflt: true, stop: []string{"-c", "--check-only", "--check", "--df", "--diff", "-d", "--stdout", "--show-config", "--show-files", "--vn", "--version-number"}, takes: isortTakes, cluster: true, stdin: true}},
	"ruff": {
		{sub: []string{"format"}, dflt: true, stop: []string{"--check", "--diff", "--stdin-filename"}, takes: ruffTakes, cwd: true, stdin: true},
		{sub: []string{"check"}, subAny: true, write: []string{"--fix", "--fix-only", "--add-noqa", "--add-ignore"}, stop: []string{"--diff", "--no-fix", "--show-files", "--show-settings", "--stdin-filename"}, takes: ruffTakes, cwd: true, stdin: true},
	},
	"eslint":       {{write: []string{"--fix"}, stop: []string{"--stdin", "--print-config", "--init"}, takes: []string{"-c", "--config", "--ext", "--global", "--parser", "--parser-options", "--plugin", "--rule", "--fix-type", "--ignore-pattern", "--stdin-filename", "--max-warnings", "-o", "--output-file", "-f", "--format", "--report-unused-disable-directives-severity", "--report-unused-inline-configs", "--cache-file", "--cache-location", "--cache-strategy", "--suppress-rule", "--suppressions-location", "--print-config", "--flag", "--concurrency", "--env", "--resolve-plugins-relative-to", "--rulesdir", "--ignore-path"}, cwd: true, globs: true}},
	"rustfmt":      {rustfmtSpec},
	"clang-format": {{llvm: true, write: []string{"-i"}, stop: []string{"-n", "-dry-run", "-output-replacements-xml"}, takes: []string{"-style", "-assume-filename", "-fallback-style", "-lines", "-offset", "-length", "-cursor", "-ferror-limit", "-qualifier-alignment", "-files"}, elsewhere: []string{"-files"}}},
	"terraform":    {terraformFmt},
	"tofu":         {terraformFmt},
	"stylua":       {{dflt: true, stop: []string{"--check", "-c", "--stdin-filepath", "--lsp", "--verify-only"}, takes: []string{"--config-path", "-f", "--glob", "-g", "--stdin-filepath", "--syntax", "--output-format", "--color", "--range-start", "--range-end", "--indent-type", "--indent-width", "--column-width", "--line-endings", "--quote-style", "--call-parentheses", "--collapse-simple-statement", "--sort-requires"}, stdin: true}},
	"autopep8":     {{write: []string{"-i", "--in-place"}, takes: []string{"-j", "--jobs", "-p", "--pep8-passes", "--exclude", "--ignore", "--select", "--max-line-length", "--line-range", "--range", "--indent-size", "--global-config", "--hang-closing"}, cluster: true, stdin: true}},
	"yapf":         {{write: []string{"-i", "--in-place"}, stop: []string{"-d", "--diff", "--style-help"}, takes: []string{"-l", "--lines", "-e", "--exclude", "--style"}, cluster: true}},
	"cargo": {
		{sub: []string{"fmt"}, dflt: true, stop: []string{"--check"}, takes: []string{"--manifest-path", "-p", "--package", "--message-format", "--color", "--config", "-C", "-Z"}, cwd: true, passthru: &rustfmtSpec, manifest: "--manifest-path"},
	},
	"go": {
		{sub: []string{"fmt"}, dflt: true, goFlag: true, stop: []string{"-n"}, takes: []string{"-mod", "-modfile", "-C", "-overlay"}, elsewhere: []string{"-C"}, cwd: true, pkgs: true},
		{sub: []string{"fix"}, dflt: true, goFlag: true, stop: []string{"-n", "-diff"}, takes: []string{"-mod", "-modfile", "-C", "-overlay"}, elsewhere: []string{"-C"}, cwd: true, pkgs: true},
	},
	"npm": {
		{sub: []string{"pkg", "set"}, dflt: true, fixed: "package.json", takes: []string{"--prefix", "-C", "-w", "--workspace"}, elsewhere: []string{"--prefix", "-C", "-w", "--workspace", "--workspaces", "-ws", "--global", "-g", "--include-workspace-root"}},
		{sub: []string{"pkg", "delete"}, dflt: true, fixed: "package.json", takes: []string{"--prefix", "-C", "-w", "--workspace"}, elsewhere: []string{"--prefix", "-C", "-w", "--workspace", "--workspaces", "-ws", "--global", "-g", "--include-workspace-root"}},
		{sub: []string{"pkg", "fix"}, dflt: true, fixed: "package.json", takes: []string{"--prefix", "-C", "-w", "--workspace"}, elsewhere: []string{"--prefix", "-C", "-w", "--workspace", "--workspaces", "-ws", "--global", "-g", "--include-workspace-root"}},
	},
}

// terraformFmt: terraform fmt writes unless -check or -write=false is given; -diff
// only prints in addition. -chdir=DIR before fmt is where it runs.
var terraformFmt = fmtSpec{sub: []string{"fmt"}, dflt: true, goFlag: true, stop: []string{"-check"}, cwd: true, stdin: true, manifest: "-chdir"}

// fmtRunners are the programs that run another by its name: npx prettier, python
// -m black, uvx ruff, poetry run black, pnpm exec prettier.
var fmtRunners = map[string]bool{"npx": true, "pnpx": true, "bunx": true, "uvx": true, "pipx": true, "pnpm": true, "yarn": true, "npm": true,
	"bun": true, "python": true, "python3": true, "py": true, "uv": true, "poetry": true, "pdm": true, "hatch": true, "rye": true}

func init() {
	for n := range fmtTable {
		aliasNames[n] = true
	}
	// The runners are not: py, python and npm are everyday alias names, and an
	// alias that only renames one asks for nothing.
}

// fmtName is the name of a formatter or runner as a command word: its last part,
// without .exe, .cmd, .bat or .ps1, and for python the version (python3.12).
func fmtName(w word) string {
	n := name(w)
	for _, ext := range []string{".cmd", ".bat", ".ps1"} {
		if len(n) > len(ext) && strings.EqualFold(n[len(n)-len(ext):], ext) {
			n = n[:len(n)-len(ext)]
		}
	}
	if strings.HasPrefix(n, "python3.") || n == "python2" {
		return "python"
	}
	return n
}

// unrun looks through a runner: it returns the tool it runs and the words after
// it. ok is false when the command is no runner of a tool, or the tool's name is
// not written.
func unrun(n string, args []word) (string, []word, bool) {
	skip := func(args []word, takes ...string) []word { // the runner's options
		for len(args) > 0 {
			t := args[0].text
			if args[0].dynamic || !strings.HasPrefix(t, "-") || t == "-" {
				break
			}
			if t == "--" {
				args = args[1:]
				break
			}
			k := 1
			for _, tk := range takes {
				if t == tk {
					k = 2
				}
			}
			if k > len(args) {
				return nil
			}
			args = args[k:]
		}
		return args
	}
	first := func(args []word) (string, []word, bool) {
		if len(args) == 0 || args[0].dynamic || args[0].glob {
			return "", nil, false
		}
		return fmtName(args[0]), args[1:], true
	}
	switch n {
	case "npx", "pnpx", "bunx", "uvx":
		return first(skip(args, "-p", "--package", "--from", "-c", "--call", "-w", "--with"))
	case "pipx":
		if len(args) > 0 && args[0].text == "run" && !args[0].dynamic {
			return first(skip(args[1:], "--spec", "--python"))
		}
	case "pnpm", "bun":
		if len(args) > 0 && !args[0].dynamic && (args[0].text == "exec" || args[0].text == "dlx" || args[0].text == "x") {
			return first(skip(args[1:], "-c", "--filter", "-p", "--package"))
		}
		// pnpm prettier, bun prettier: a tool of the project by its name.
		if rest := skip(args, "-C", "--dir", "--filter"); len(rest) > 0 && !rest[0].dynamic {
			if _, ok := fmtTable[fmtName(rest[0])]; ok && fmtName(rest[0]) != "npm" {
				return first(rest)
			}
		}
	case "yarn":
		if len(args) > 0 && !args[0].dynamic {
			switch args[0].text {
			case "exec", "dlx", "run":
				return first(skip(args[1:], "-p", "--package"))
			}
			if _, ok := fmtTable[fmtName(args[0])]; ok {
				return first(args)
			}
		}
	case "npm":
		if len(args) > 0 && !args[0].dynamic && (args[0].text == "exec" || args[0].text == "x") {
			return first(skip(args[1:], "-p", "--package", "-c", "--call", "-w", "--workspace"))
		}
	case "uv":
		if len(args) > 1 && !args[0].dynamic && args[0].text == "tool" && args[1].text == "run" {
			return first(skip(args[2:], "--from", "--with", "-p", "--python"))
		}
		if len(args) > 0 && !args[0].dynamic && args[0].text == "run" {
			return first(skip(args[1:], "--with", "-p", "--python", "--project", "--directory", "--package", "--env-file", "--group"))
		}
	case "poetry", "pdm", "hatch", "rye":
		if len(args) > 0 && !args[0].dynamic && args[0].text == "run" {
			return first(skip(args[1:]))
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
			case t == "-W" || t == "-X" || t == "-c":
				i++ // -c runs a string, not a module: the loop goes on and finds no -m after it that is its own
				if t == "-c" {
					return "", nil, false
				}
			case strings.HasPrefix(t, "-"):
			default:
				return "", nil, false // a script
			}
		}
	}
	return "", nil, false
}

// fmtKey is how an option word is compared to a table entry: the Go and LLVM
// tools take -x and --x as one, so both are written with one dash.
func fmtKey(sp *fmtSpec, t string) string {
	if sp.goFlag || sp.llvm {
		return "-" + strings.TrimLeft(t, "-")
	}
	return t
}

func fmtHas(list []string, k string) bool {
	for _, x := range list {
		if x == k {
			return true
		}
	}
	return false
}

// fmtBool reads the value of a Go bool flag written -x=VALUE.
func fmtBool(v string) bool {
	switch v {
	case "0", "f", "F", "false", "FALSE", "False":
		return false
	}
	return true
}

// fmtRead is what a tool's words say: whether it writes, the operands, and whether
// a word it cannot know could change that.
type fmtRead struct {
	writes   bool
	ops      []word
	manifest *word // the folder an option named
	over     bool  // it writes where stele cannot say
	unknown  int
}

// fmtScan reads args, the words after the tool's name and subcommand, by sp.
func fmtScan(sp *fmtSpec, args []word) fmtRead {
	var r fmtRead
	on, off := false, false
	afterOps, stdinOp := false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		t := a.text
		if a.dynamic || afterOps || t == "-" || !strings.HasPrefix(t, "-") {
			if t == "-" && sp.stdin && !a.dynamic {
				stdinOp = true // the standard input
				continue
			}
			r.ops = append(r.ops, a)
			if sp.goFlag {
				afterOps = true
			}
			continue
		}
		if t == "--" {
			if sp.passthru != nil {
				in := fmtScan(sp.passthru, args[i+1:])
				if !in.writes {
					off = true
				}
			}
			afterOps = true
			if sp.passthru != nil {
				break
			}
			continue
		}
		name, val, hasVal := strings.Cut(t, "=")
		k := fmtKey(sp, name)
		if fmtHas(fmtHelp, k) || fmtHas(fmtHelp, name) {
			off = true
			continue
		}
		takes := fmtHas(sp.takes, k)
		if !takes && sp.cluster && len(name) > 2 && name[0] == '-' && name[1] != '-' {
			// -ri, -ia: each letter is an option; one that takes a value ends it.
			for j := 1; j < len(name); j++ {
				lk := "-" + name[j:j+1]
				switch {
				case fmtHas(sp.write, lk):
					on = true
				case fmtHas(sp.stop, lk):
					off = true
				}
				if fmtHas(sp.takes, lk) {
					if j == len(name)-1 && !hasVal {
						i++
					}
					break
				}
			}
			continue
		}
		switch {
		case fmtHas(sp.write, k):
			if sp.goFlag && hasVal {
				on = fmtBool(val)
			} else {
				on = true
			}
		case fmtHas(sp.stop, k):
			off = true
		case sp.dflt && sp.goFlag && k == "-write" && hasVal && !fmtBool(val):
			off = true
		case sp.tree && (k == "--emit" || k == "-emit"):
			if v := val; !hasVal && i+1 < len(args) {
				v = args[i+1].text
				i++
				if v != "files" {
					off = true
				}
			} else if v != "files" {
				off = true
			}
			continue
		case sp.manifest != "" && k == sp.manifest:
			if hasVal {
				w := a
				w.text, w.raw = val, val
				r.manifest = &w
			} else if i+1 < len(args) {
				w := args[i+1]
				r.manifest = &w
				i++
			}
			continue
		}
		if fmtHas(sp.elsewhere, k) {
			r.over = true
		}
		if takes && !hasVal && i+1 < len(args) {
			i++
		}
	}
	r.writes = (sp.dflt || on) && !off && !(stdinOp && len(r.ops) == 0)
	return r
}

// fmtFind picks the reading of the tool called n, and returns it with args less
// the words of the subcommand. The subcommand is the first plain words, after the
// options of the tool (terraform -chdir=x fmt, cargo +nightly fmt), which stay.
func fmtFind(n string, args []word) (*fmtSpec, []word, bool) {
	specs, ok := fmtTable[n]
	if !ok {
		return nil, nil, false
	}
	var plain []int     // the indexes of the plain words
	var toolchain []int // cargo +nightly: no part of the arguments
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.dynamic || a.glob {
			break
		}
		t := a.text
		switch {
		case n == "cargo" && strings.HasPrefix(t, "+"):
			toolchain = append(toolchain, i)
		case strings.HasPrefix(t, "-") && t != "-":
			if !strings.Contains(t, "=") && (t == "-C" || t == "--prefix" || t == "-w" || t == "--workspace" || t == "--color" || t == "--config" || t == "-Z") {
				i++
			}
		default:
			plain = append(plain, i)
		}
	}
	for i := range specs {
		sp := &specs[i]
		if len(sp.sub) == 0 {
			return sp, dropAt(args, toolchain), true
		}
		if len(plain) < len(sp.sub) {
			continue
		}
		match := true
		for j, s := range sp.sub {
			if args[plain[j]].text != s {
				match = false
			}
		}
		if !match {
			continue
		}
		rest := make([]word, 0, len(args))
		for k, a := range args {
			if !slices.Contains(plain[:len(sp.sub)], k) && !slices.Contains(toolchain, k) {
				rest = append(rest, a)
			}
		}
		return sp, rest, true
	}
	for i := range specs {
		if specs[i].subAny && (len(plain) == 0 || !ruffSubs[args[plain[0]].text]) {
			return &specs[i], args, true
		}
	}
	return nil, nil, false
}

func dropAt(args []word, at []int) []word {
	if len(at) == 0 {
		return args
	}
	var out []word
	for i, a := range args {
		if !slices.Contains(at, i) {
			out = append(out, a)
		}
	}
	return out
}

var ruffSubs = map[string]bool{"format": true, "check": true, "rule": true, "config": true, "linter": true, "clean": true, "server": true, "version": true, "help": true, "analyze": true, "generate-shell-completion": true}

// globFolder is the folder a quoted glob that a tool expands itself starts in: the
// path before its first glob character, up to the last slash; "." when there is
// none.
func globFolder(s string) string {
	i := strings.IndexAny(s, "*?[{")
	if i < 0 {
		return s
	}
	s = s[:i]
	j := strings.LastIndexByte(s, '/')
	if j < 0 {
		return "."
	}
	if j == 0 {
		return "/"
	}
	return s[:j]
}

// fmtOut is what a formatter command writes: the words, and what stele could not
// say (unknown targets, a write it asks about). ok is false for a command that is
// no formatter.
type fmtOut struct {
	ws      []word
	ok      bool
	unknown int
	over    bool
}

// fmtPlan reads the command n and returns the words it writes, or none.
func fmtPlan(n string, args []word, depth int) fmtOut {
	if depth < 3 && fmtRunners[n] {
		if tool, rest, found := unrun(n, args); found {
			if _, known := fmtTable[tool]; known || fmtRunners[tool] {
				if out := fmtPlan(tool, rest, depth+1); out.ok {
					return out
				}
			}
		}
	}
	sp, rest, found := fmtFind(n, args)
	if !found {
		return fmtOut{}
	}
	out := fmtOut{ok: true}
	r := fmtScan(sp, rest)
	if sp.passthru != nil && !r.writes {
		return out
	}
	out.unknown += r.unknown
	if r.over {
		out.unknown++
		out.over = true // where it writes is not known (a workspace, a prefix, a file list)
	}
	if !r.writes {
		return out
	}
	ops := r.ops
	if sp.fixed != "" {
		out.ws = []word{{raw: sp.fixed, text: sp.fixed}}
		return out
	}
	if r.manifest != nil {
		m := *r.manifest
		if sp.manifest != "-chdir" && !m.dynamic {
			d := path.Dir(filepath.ToSlash(m.text)) // --manifest-path: the folder of Cargo.toml
			m.text, m.raw = d, d
		}
		out.ws = []word{m} // terraform -chdir: the whole folder it runs in
		return out
	}
	if len(ops) == 0 {
		if sp.cwd {
			out.ws = []word{{raw: ".", text: "."}}
		}
		return out
	}
	for _, o := range ops {
		switch {
		case o.dynamic:
			out.ws = append(out.ws, o)
		case sp.pkgs:
			t := filepath.ToSlash(o.text) // on Windows a \ separates folders too
			switch {
			case t == "..." || t == "./...":
				t = "."
			case strings.HasSuffix(t, "/..."):
				t = strings.TrimSuffix(t, "/...")
			case t == "." || t == ".." || strings.HasPrefix(t, "./") || strings.HasPrefix(t, "../") || strings.HasPrefix(t, "/"):
			default: // an import path: where it is depends on go.mod
				out.unknown++
				out.over = true
				continue
			}
			o.text, o.raw, o.glob = t, t, false
			out.ws = append(out.ws, o)
		case sp.globs && !o.glob && strings.ContainsAny(o.text, "*?[{"):
			f := globFolder(filepath.ToSlash(o.text))
			o.text, o.raw = f, f
			out.ws = append(out.ws, o)
		case sp.tree && !o.glob:
			f := path.Dir(filepath.ToSlash(o.text)) // the files its mod items name are written too
			o.text, o.raw = f, f
			out.ws = append(out.ws, o)
		default:
			out.ws = append(out.ws, o)
		}
	}
	return out
}

// formatter adds the files the formatter command n writes.
func (p *parser) formatter(n string, args []word) {
	if _, ok := fmtTable[n]; !ok && !fmtRunners[n] {
		return
	}
	out := fmtPlan(n, args, 0)
	if !out.ok {
		return // python run.py $i reads no option stele follows
	}
	for _, a := range args {
		p.useDeps(a)
	}
	p.res.unknown += out.unknown
	if out.over {
		p.askHere()
	}
	for _, w := range out.ws {
		p.add(w, ToolInPlace)
	}
}

// psFormat reads a formatter called from PowerShell as a native command: the same
// table, the arguments as PowerShell passes them, which it does not expand (D127).
func (p *psReader) psFormat(cmd string, args []psTok) {
	n := strings.ToLower(filepath.Base(strings.ReplaceAll(cmd, `\`, "/")))
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1"} {
		n = strings.TrimSuffix(n, ext)
	}
	if strings.HasPrefix(n, "python3.") {
		n = "python"
	}
	if _, ok := fmtTable[n]; !ok && !fmtRunners[n] {
		return
	}
	ws := make([]word, len(args))
	for i, a := range args {
		v, ok := p.value(a)
		ws[i] = word{raw: v, text: v, dynamic: !ok || a.kind != psWordK, idx: i + 1}
	}
	out := fmtPlan(n, ws, 0)
	if !out.ok {
		return
	}
	p.res.unknown += out.unknown
	if out.over {
		p.res.over = true
	}
	for _, w := range out.ws {
		if w.idx > 0 && w.dynamic {
			p.addTok(args[w.idx-1], ToolInPlace, false)
			continue
		}
		p.addTok(psTok{text: w.text, quoted: true}, ToolInPlace, true)
	}
}

// fmtWrites reports whether the command n, as xargs runs it, writes the files it is
// given: a formatter that writes with no operand of its own.
func fmtWrites(n string, args []word) bool {
	if fmtRunners[n] {
		if tool, rest, found := unrun(n, args); found {
			return fmtWrites(tool, rest)
		}
		return false
	}
	sp, rest, found := fmtFind(n, args)
	if !found {
		return false
	}
	r := fmtScan(sp, rest)
	return r.writes
}
