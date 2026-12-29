// Package shell finds the files a shell command writes, as far as reading
// the command can tell. It never runs the command. stele uses it before a
// Bash call, so a file written through Bash is not invisible (#57): only the
// Write and Edit tools show the agent a file's rules and check what it wrote.
//
// It understands the forms an agent uses to write a file: redirections
// (heredoc bodies skipped), tee, sed -i and perl -i, plus rm, mv, cp, ln,
// truncate, touch, mkdir, and the .git folders git init, clone, worktree add
// and submodule add make, for stele's own files and a .git below a project.
// It follows cd, simple NAME=value variables and globs, and reads the literal
// string of bash -c, sh -c, zsh -c, dash -c, ksh -c and eval as commands: one
// it cannot read whole counts as unknown.
// Scripts, generators, find -exec and targets it cannot
// resolve are not seen: Targets counts the last kind as unknown. A command it
// cannot parse is read up to the error: nothing after it runs when bash agrees,
// and it hides only what follows a form stele does not know when bash does not.
// (( is always read as arithmetic up to its )): what subshells written that way
// write is not seen, and with no )) nothing after it is. shopt options are not
// followed, but expand_aliases. xargs is Over when its command writes its
// arguments (D119). A trap string is read as a command, at the end of the
// command for EXIT, and an alias is expanded on the lines after its definition
// (D121).
package shell

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Kind is how a command touches a file.
type Kind int

const (
	Redirect    Kind = iota // > >> >| <> &> &>> n> >&file
	Tee                     // an operand of tee
	SedInPlace              // a file of sed -i
	PerlInPlace             // a file of perl -i
	ToolInPlace             // a file or folder a formatter rewrites: gofmt -w, prettier --write, black (D127)
	Remove                  // an operand of rm, a source of mv
	Copy                    // what cp, mv, ln or truncate leave there
	Create                  // a file or folder touch, mkdir or git makes
)

// Writes reports whether the kind writes content, which rules are about.
// Remove, Copy and Create matter only for stele's own files.
func (k Kind) Writes() bool { return k <= ToolInPlace }

// Target is a file a command writes.
type Target struct {
	Path string // absolute, cleaned
	Kind Kind
}

// The caps bound what one command can cost.
const (
	maxCommand = 256 << 10  // longer: nothing is read, one unknown
	maxDepth   = 16         // subshells and substitutions
	maxTargets = 64         // after duplicates are merged
	maxGlob    = 1000       // files a command's globs may match, in all
	maxNested  = maxCommand // bytes of nested scripts read, in all: eval, bash -c, iex
	maxExpand  = 1 << 20    // bytes variables expand to, in all
)

// windows is whether paths follow Windows rules; getenv reads the
// environment. Tests replace them.
var (
	windows = runtime.GOOS == "windows"
	getenv  = os.Getenv
	environ = os.Environ
)

// msysUpper is the names MSYS2 (Git Bash) writes in upper case when it imports
// the Windows environment: the variables the Cygwin runtime treats as its own
// (Windows spells them ProgramFiles, SystemRoot, windir, ComSpec, Path).
// Every other name keeps the case Windows gives it, and bash compares names
// exactly, so $tmp is not $TMP and $ProgramData is not $PROGRAMDATA (D123).
var msysUpper = map[string]bool{
	"COMMONPROGRAMFILES": true, "COMSPEC": true, "PATH": true, "PROGRAMFILES": true,
	"SYSTEMDRIVE": true, "SYSTEMROOT": true, "TEMP": true, "TMP": true,
	"WINDIR": true, "MSYSTEM": true,
}

// bashEnvVar reads an environment variable the way bash does. On Windows the
// OS ignores case, but bash does not: it sees only the names MSYS2 gave it, so
// $tmp is unset though %TMP% is not (D123). The view is built once a command
// from the environment, which is bounded by the OS. Elsewhere it is getenv.
func (r *results) bashEnvVar(name string) string {
	if !windows {
		return r.env(name)
	}
	if r.bashView == nil {
		env := environ()
		r.bashView = make(map[string]string, len(env))
		for _, kv := range env {
			if kv == "" {
				continue
			}
			i := strings.IndexByte(kv[1:], '=') + 1 // a name may start with =: =C:
			if i < 1 {
				continue
			}
			k, v := kv[:i], kv[i+1:]
			if u := strings.ToUpper(k); msysUpper[u] {
				k = u
			}
			r.bashView[k] = v
		}
	}
	return r.bashView[name]
}

// Targets returns the files command writes, resolved from cwd, in the order
// they appear, each once. unknown counts targets it saw but could not
// resolve: a variable it does not know, a substitution, a path with no
// directory to resolve it against.
func Targets(command, cwd string) (ts []Target, unknown int) {
	r := Read(command, cwd)
	return r.Targets, r.Unknown
}

// Result is what stele read of a command.
type Result struct {
	Targets []Target
	Unknown int
	// Over is set when a target was dropped, because the command has more
	// than 64 (maxTargets) or is too long to be read: something it writes
	// was never seen, so the hook must not take what was seen as all (#229).
	Over bool
	// Input is set when Over is set because a file written is named by a
	// command's output or by input; InputOnly, when for that alone (D127).
	Input, InputOnly bool
	// NetFolder is set when Over is set for no reason but these two, and one
	// is a .NET path not placed because the process's folder is not known;
	// SessionSet, when the other is a value an earlier call may have set
	// (D104). Both are set when both apply.
	NetFolder, SessionSet bool
}

// Read is Targets for bash with the cost of the read made known: see Result.
func Read(command, cwd string) Result {
	if len(command) > maxCommand || crlfContinued(command) {
		return Result{Unknown: 1, Over: true} // not read at all
	}
	r := readCommand(command, cwd, false)
	return Result{Targets: r.out, Unknown: r.unknown, Over: r.over || r.input, Input: r.input, InputOnly: r.input && !r.over}
}

// readCommand reads command as bash from cwd. A command may set IFS after
// an expansion it runs later, in a loop or a function: when one first noted
// IFS as set midway, it is read again with IFS set from the start, with
// budgets of its own, so a command costs at most twice its reading (#224).
func readCommand(command, cwd string, ifs bool) *results {
	return readCommandEnv(command, cwd, ifs, false, false)
}

// readCommandEnv is readCommand with env set when IFS may come from outside the
// command from the start (BASH_ENV), as a read again does after one noted it midway.
func readCommandEnv(command, cwd string, ifs, env, gd bool) *results {
	r := &results{seen: map[string]int{}, ifs: ifs, ifsEnv: env, globDyn: gd, src: command}
	r.bashEnv()
	r.readIFS(command)
	from, fromEnv := r.ifs, r.ifsEnv
	p := &parser{src: command, res: r, vars: map[string]string{}, dyn: map[string]bool{}, dir: clean(cwd), dirOK: cwd != "", args: []word{}, top: true}
	p.loopArgs, p.relaxed = loopShifts(command)
	if p.loopArgs {
		p.args = nil // a loop that shifts reads another argument at each lap (D120)
	}
	p.list("")
	p.endTraps(0)
	r.finishFns(0)
	if r.ifs && !from || r.ifsEnv && !fromEnv {
		return readCommandEnv(command, cwd, true, r.ifsEnv, r.globDyn)
	}
	return r
}

// clean is cwd cleaned once, as Abs and join take a directory: "" stays "".
func clean(cwd string) string {
	if cwd == "" {
		return ""
	}
	return filepath.Clean(cwd)
}

// results is what every parser of one command adds to.
type results struct {
	out     []Target
	seen    map[string]int // path to its index in out
	unknown int
	// over is set when part of the command was not read: a new target past
	// maxTargets, matches past a glob budget, or the rest of a command past
	// a budget of depth, nested scripts, expansion or copied directories. A
	// word whose value is unknown does not set it (#229, D101).
	over bool
	// chroot is the root folder sudo -R gives the command being read, as a
	// path outside it, or chrootUnnamed (D119).
	chroot string
	// sess is set for a command run in a session that lives between commands
	// (D104); sessOver holds the causes it added to over: sessNet, sessSet.
	sess     bool
	sessOver int
	globbed  int // files matched by globs
	entries  int // directory entries globs read
	steps    int // directories globs opened and fixed path segments they walked
	matched  int // characters PowerShell wildcards compared to names
	nested   int // bytes of nested scripts read, each read counted readCost more
	grown    int // bytes variables expanded to; maxExpand+1 once spent
	arith    int // bytes arithmetic was scanned for assignments, a cost tests bound
	patWork  int // steps the glob matching of parameter operators took, up to maxPatWork (D127)
	pat      matcher // the buffers of that matching
	input    bool    // a file written is named by a command's output or by input (D127)
	frameIDs int // frames opened, to number them (D120)
	frames   int // bodies opened and closed, and their assignments forgotten: a cost tests bound
	conts    int // bytes of line continuations looked past, a cost tests bound
	cleaned  int // bytes of paths cleaned, a cost tests bound
	joined   int // bytes of directories copied into paths; maxJoined+1 once spent
	wrote    int // targets added, duplicates too: a nested read in a body that added one wrote a path (D106)
	// touches are the targets added, in order, up to maxTouches: what a change
	// of folder may rely on, made or removed (D106).
	touches   []touch
	touchFull bool
	lookDead  bool // a look at the disk timed out, or the looks of the command took too long: no more are made
	lookSpent time.Duration
	named     int // bytes of words checked for names Git Bash remaps, a cost tests bound
	// looked counts the paths the copy checks looked at on disk,
	// maxDirLooks+1 once spent; dirs holds what each found: a directory or not.
	looked int
	dirs   map[string]bool
	// seq numbers the assignments made; setAt maps a variable to the
	// number of the last one to it (#198).
	seq   int
	setAt map[string]int
	envs  map[string]string
	// bashView is the environment as Git Bash sees it on Windows, built
	// once by bashEnvVar (D123).
	bashView map[string]string
	// ifs is set once a bash script read names IFS: an assignment to it
	// changes how bash splits every unquoted expansion after it (#224).
	ifs bool
	// ifsEnv is set when IFS may be set from outside the command or where stele
	// does not follow: BASH_ENV, which a bash -c sources first, or a name no
	// variable has. Every unquoted expansion may then split. Otherwise the
	// parser follows IFS as it does a variable, and a subshell puts it back (D120).
	ifsEnv bool
	// globDyn is set when a script stele does not read, or a name an expansion
	// builds, may set GLOBIGNORE or a shell option: a glob may then match other
	// names than stele finds (D117, D125). IFS alone does not set it: an
	// assignment to IFS is followed, and only one in effect where a glob is
	// expanded counts (parser.globOpts).
	globDyn bool
	// folded are the environment variables a PowerShell command set, lower
	// case, unknown in a bash it runs; "\x00" stands for all. foldIFS is set
	// once one is BASH_ENV, which a bash -c sources first and which may set
	// IFS, or a name no variable has, as an expression builds (#224, #226).
	folded   map[string]bool
	foldIFS  bool
	foldGlob bool // GLOBIGNORE, SHELLOPTS or BASHOPTS: a glob in a bash it runs is not matched as stele does (#225)
	// globOpt is set when the command names shopt or GLOBIGNORE, or the
	// environment sets one: they change what a glob matches.
	globOpt bool
	// src is the text of the command being read, for what a text scan can tell:
	// a function or alias called git (D113). Empty for a script a PowerShell
	// command runs.
	src string
	// fns are the functions the command defines (D113).
	fns map[string]bool
	// bodies are the definitions of those functions, which a call reads again
	// (D115): defs holds each one made; muted counts the bodies being read where
	// they are defined, whose effects are thrown away; replayed, the bytes of
	// bodies read again.
	bodies   map[string]*fnDef
	defs     []*fnDef
	muted    int
	pending  []string        // the variables of the prefix assignments of the commands being read (D120)
	pendingN map[string]int  // how many of them name each variable
	touched  map[string]int  // of those, the ones a command made global or exported: 1 in a function, 2 in an eval (D120)
	argWork  int  // words of arguments copied by "$@" and set --, in all, up to maxArgWork (D120)
	mutedAsk bool // a body read where it is defined wrote to or ran a word made of its arguments (D120)
	exitTrap string   // the EXIT trap, read again at the end: a function's name, or strTrap and the text of a trap string (D121)
	sigTraps []sigTrap // the traps for other signals, set or reset, in order (D121)
	moves    int       // cd, pushd, popd and lost folders read, to tell a folder that changed (D121)
	// Aliases (D121): the ones in effect on the lines being read, the ones a
	// branch, subshell, function, eval or pipeline may have made, what was
	// defined and not yet in effect, whether expand_aliases is on, and the work
	// expanding them cost.
	aliases    map[string]*aliasDef
	aliasMaybe map[string][]*aliasDef
	aliasQ     []aliasOp
	aliasMode  int
	aliasExp   int
	aliasWork  int
	aliasDepth int
	aliasMemo  map[string]bool // what a probe of an alias found, by the value and the use (D121)
	probing    int             // probes of an alias being read: they define nothing
	probeFx    bool            // one defined something
	errexit    bool            // the command may stop at a failing command: set -e (D121)
	homeDone   bool            // startHome has run (D124)
	homeVal    string          // what it found
	fixedHome  string          // $HOME as stele knows it while a state free read puts the variables out (D121)
	sigRead    int             // strings of traps for signals being read: an exit in them is not the shell's
	aliasBusy  map[string]bool // the aliases being read for a probe, which their own value does not expand
	fnsAny   bool // unset -f of a name stele could not read: any function may be gone
	replayed int
	// undo logs the changes to variables and functions since the list that a
	// & may put back began; lists counts the lists being read (D114).
	undo     []undo
	lists    int
	undoWork int // variables copied into undo by clears, up to maxUndoWork

	// A loop's pass reads what the one before set (D116, #195). clock numbers the
	// reads of a known variable inside a loop and the changes to a variable;
	// readAt maps a name to the last read of it, and lastRead is the last of any.
	// loops are the loops open, outermost first: a change to a name read since a
	// loop began is one that loop's next pass reads. gen counts the changes to the
	// variables, functions and arguments, for a heredoc's body (#204). quiet is
	// above 0 while a change is only the end of a construct forgetting what it
	// set, which was a change when it was made. loopWork and dropWork are costs
	// tests bound.
	clock, lastRead int
	readAt          map[string]int
	strongAt        map[string]int // readAt for the reads of a command name or option
	loops           []loopRec
	gen             int
	quiet           int
	loopWork        int
	unrolled        int // bytes of for-loop bodies read again, a word each pass (D125)
	dropWork        int
	// redirWork counts the changes read to put variables back for compounds'
	// redirections, and lastpipe is set when a script names it: the last
	// command of a pipeline may then run in this shell (D128).
	redirWork int
	lastpipe  bool
	// paramOpen is set when a ${…} holding a command never closed: its text is
	// read twice, so no later one is walked, or nested ones double the work at
	// each level (D128).
	paramOpen bool
	// stdinShells counts the shells read that take their script from the input
	// of what runs them; childFed says the script about to be read runs with
	// such an input (#290).
	stdinShells int
	childFed    bool
	xpgEcho     bool // a script names xpg_echo: what echo writes is then not known

	// Brace expansion (D117): the words and bytes brace expansion wrote, in all, and
	// the work it did, a cost tests bound.
	braced, braceBytes, braceWork int
	tmp                           string // TEMP, once /tmp was placed there: a path from it must not climb out (D117)
	noBrace                       bool // the command may turn brace expansion off: set +B, set +o braceexpand (D117)
}

// fold notes an environment variable a PowerShell command set, once.
func (r *results) fold(name string) {
	if r.folded == nil {
		r.folded = map[string]bool{}
	}
	if k := strings.ToLower(name); !r.folded[k] {
		r.folded[k] = true
		if k == "bash_env" || nameLen(k) != len(k) {
			r.foldIFS = true
		}
		if k == "globignore" || k == "shellopts" || k == "bashopts" {
			r.foldGlob = true
		}
	}
}

// globOpts reports whether bash may match globs other than as stele does, where
// the glob being read is expanded: the command names shopt, which sets dotglob,
// nocaseglob, extglob, globstar, nullglob and failglob, or GLOBIGNORE, which
// turns dotglob on, or noglob is set; it sets a variable by a name an expansion
// builds, or sources a script, which may set GLOBIGNORE (#224); or IFS is set,
// or not known, at this point, or may come from the environment (D125). The
// mere mention of IFS, an assignment that was put back (`IFS= read -r l`) or
// one that has not run yet does not count.
func (p *parser) globOpts() bool {
	r := p.res
	if r.globOpt || r.globDyn || r.ifsEnv {
		return true
	}
	p.noteRead("IFS", false) // a loop that sets it after this glob reads it again (D116)
	if p.dyn["IFS"] {
		return true
	}
	v, ok := p.vars["IFS"]
	return ok && v != " \t\n"
}

// readIFS notes a bash script about to be read that names IFS, a line
// continuation inside the name too, or BASH_ENV, the script a bash -c
// sources first, which may set IFS. bash takes no IFS from the environment.
// A name an expansion builds is noted where the parser assigns or forgets it.
func (r *results) readIFS(script string) {
	if !r.lastpipe && (strings.Contains(joinLines(script), "lastpipe") || strings.Contains(r.env("BASHOPTS"), "lastpipe")) {
		r.lastpipe = true
	}
	if !r.xpgEcho && (strings.Contains(joinLines(script), "xpg_echo") || strings.Contains(r.env("BASHOPTS"), "xpg_echo")) {
		r.xpgEcho = true
	}
	if !r.errexit && errexitWord.MatchString(script) {
		r.errexit = true
	}
	if s := joinLines(script); strings.Contains(s, "+B") || strings.Contains(s, "braceexpand") {
		r.noBrace = true
	}
	if !r.ifsEnv && strings.Contains(joinLines(script), "BASH_ENV") {
		r.ifsEnv = true
	}
	if r.ifs && r.globOpt {
		return
	}
	if s := joinLines(script); strings.Contains(s, "shopt") || strings.Contains(s, "GLOBIGNORE") || strings.Contains(s, "SHELLOPTS") || strings.Contains(s, "BASHOPTS") || setsNoglob(s) {
		r.globOpt = true
	}
	if r.ifs {
		return
	}
	if s := joinLines(script); strings.Contains(s, "IFS") || strings.Contains(s, "BASH_ENV") {
		r.ifs = true
	}
}

// bashEnv notes a BASH_ENV in stele's own environment: the agent's bash -c,
// the command itself, and a bash -c in it source that script first, which
// may set IFS, and stele does not read it.
func (r *results) bashEnv() {
	if r.env("GLOBIGNORE") != "" || r.env("SHELLOPTS") != "" || r.env("BASHOPTS") != "" {
		r.globOpt = true
	}
	if r.env("BASH_ENV") != "" {
		r.ifs, r.ifsEnv = true, true
	}
	if strings.Contains(r.env("SHELLOPTS"), "errexit") {
		r.errexit = true
	}
	if v := r.env("SHELLOPTS"); v != "" && !strings.Contains(v, "braceexpand") {
		r.noBrace = true
	}
}

// env reads an environment variable once a command: on Windows each read
// copies the value, so a variable named many times would cost that many
// copies, past the budget too.
func (r *results) env(name string) string {
	if v, ok := r.envs[name]; ok {
		return v
	}
	if r.envs == nil {
		r.envs = map[string]string{}
	}
	v := getenv(name)
	r.envs[name] = v
	return v
}

// readCost is what reading a nested script costs beyond its bytes: a parser
// set up, its words and statements. It keeps many tiny reads, as of a
// variable that holds itself, to about a thousand.
const readCost = 256

// reread counts a nested script of n bytes about to be read: a variable
// expanded into eval or iex can hold itself, so the depth alone does not
// bound the work. It reports whether the script is within the budget.
func (r *results) reread(n int) bool {
	if r.nested > maxNested {
		r.over = true
		return false
	}
	r.nested += n + readCost
	if r.nested > maxNested {
		r.over = true
		return false
	}
	return true
}

// expand counts n bytes of a variable's value about to be written into a
// word: a command under maxCommand can name a long variable many times, or
// double it again and again, and expand to gigabytes (#171). It reports
// whether they are within the budget. The first expansion past it counts as
// one unknown; it and every expansion after it are not written, so their
// words are unknown, and the count stops one past the budget. The budget is
// four times the longest command: paths and short values, expanded as often
// as a command written by hand or an agent does, stay far below it, and a
// value as long as the command still expands four times.
func (r *results) expand(n int) bool {
	if r.grown > maxExpand {
		return false
	}
	if n > maxExpand-r.grown {
		r.grown = maxExpand + 1 // spent
		r.over = true
		r.unknown++
		return false
	}
	r.grown += n
	return true
}

// add adds one target, merging a duplicate. A content write wins over a
// removal or a copy of the same file.
func (r *results) add(path string, k Kind) {
	r.wrote++
	if len(r.touches) < maxTouches {
		r.touches = append(r.touches, touch{path, k == Remove})
	} else {
		r.touchFull = true
	}
	if i, ok := r.seen[path]; ok {
		if k.Writes() && !r.out[i].Kind.Writes() {
			r.out[i].Kind = k
		}
		return
	}
	if len(r.out) >= maxTargets {
		r.over = true
		return
	}
	r.seen[path] = len(r.out)
	r.out = append(r.out, Target{Path: path, Kind: k})
}

// Abs resolves word, a path as a command wrote it, against dir, a clean
// path as Abs returns it. On Windows, Git Bash's /c/... is C:\..., C:\...
// and C:/... are absolute, and any other leading slash or a drive-relative
// C:x is unknown: it is not under dir. A relative word with no dir is
// unknown, as is a path longer than maxPath.
func Abs(dir, word string) (string, bool) {
	return abs(dir, word, &results{})
}

// abs is Abs for a command, its cost counted in r.
func abs(dir, word string, r *results) (string, bool) {
	p, ok := absIn(dir, word, r)
	if !ok || r.tmp == "" {
		return p, ok
	}
	// A folder that came from the /tmp mapping has a floor: Git Bash's /tmp is a
	// mount, its .. is the MSYS root, not the parent of TEMP. A path that starts in
	// TEMP and ends outside it is not known (D117).
	pre := dir
	switch {
	case len(word) >= 2 && word[0] == '/' && letter(word[1]) && (len(word) == 2 || word[2] == '/'):
		pre = strings.ToUpper(word[1:2]) + `:\` + word[min(len(word), 3):]
	case word[0] == '/' || word[0] == '\\', len(word) >= 2 && word[1] == ':':
		pre = word
	}
	pre = strings.ReplaceAll(pre, "/", `\`)
	if sameOrUnder(pre, r.tmp) && !sameOrUnder(p, r.tmp) {
		r.over = true
		return "", false
	}
	return p, ok
}

func absIn(dir, word string, r *results) (string, bool) {
	if word == "" {
		return "", false
	}
	r.cleaned += len(word)
	if windows {
		switch {
		case len(word) >= 2 && word[0] == '/' && letter(word[1]) && (len(word) == 2 || word[2] == '/'):
			return short(filepath.Clean(strings.ToUpper(word[1:2]) + `:\` + word[min(len(word), 3):]))
		case len(word) >= 3 && letter(word[0]) && word[1] == ':' && (word[2] == '\\' || word[2] == '/'):
			return short(filepath.Clean(word))
		case word[0] == '/' && len(word) > 1 && word[1] != '/' && isTmp(path.Clean(word)):
			// /tmp is Git for Windows' usertemp mount: the user's temp folder (D117).
			t := r.env("TEMP")
			if len(t) < 3 || !letter(t[0]) || t[1] != ':' || !filepath.IsAbs(t) {
				return "", false
			}
			base := filepath.Clean(t)
			r.tmp = base
			return short(filepath.Clean(base + path.Clean(word)[4:]))
		case word[0] == '/' || word[0] == '\\', len(word) >= 2 && word[1] == ':':
			return "", false
		}
	} else if word[0] == '/' {
		return short(filepath.Clean(word))
	}
	if dir == "" {
		return "", false
	}
	return join(dir, word, r)
}

// isTmp reports whether the clean slash path is /tmp or in it.
func isTmp(p string) bool { return p == "/tmp" || strings.HasPrefix(p, "/tmp/") }

// maxPath caps the bytes of a path stele resolves, the directory cd moves
// to included: past it the path is unknown, never cut short. It is Linux's
// PATH_MAX, the longest path a call there takes; Windows takes longer ones
// only with long paths turned on. maxJoined caps the bytes of directories
// copied into the paths resolved against them, in all: past it a relative
// path is unknown. Cleaning and copying the whole directory at each cd and
// each target took 8 s for cd a; echo > f repeated 20,000 times (#203). The
// budget is maxExpand's: a relative path holds the directory as $PWD/x
// does, and a command's few targets and cds copy a directory far less.
const (
	maxPath   = 4 << 10
	maxJoined = maxExpand
)

// dropsDir reports whether a directory cd moves to, written v from dir, is
// dropped for its length: its value is known, so the rest of the command,
// whose relative paths it decides, is not read (D101).
func dropsDir(dir, v string) bool {
	return len(v) > maxPath || len(dir)+len(v)+1 > maxPath
}

// short returns path if it is no longer than maxPath, else not ok.
func short(path string) (string, bool) {
	if len(path) > maxPath {
		return "", false
	}
	return path, true
}

// join is filepath.Join(dir, word) for dir clean and absolute, cleaning only
// word: a .. drops dir's last name, and the rest is appended. dir is not
// cleaned again, so a path built one cd at a time costs the length of each
// word to clean, not of the directory, at each cd and each target (#203).
// Near the root, or with a dir not absolute, it falls back to filepath.Join,
// which cleans both, on a short dir or once. A path it builds copies dir,
// within maxJoined.
func join(dir, word string, r *results) (string, bool) {
	if len(dir) > maxPath {
		return "", false
	}
	sep := string(filepath.Separator)
	slow := func(dir, w string) (string, bool) {
		if !r.join(len(dir)) {
			return "", false
		}
		r.cleaned += len(dir) + len(w)
		return short(filepath.Join(dir, w))
	}
	vol := len(filepath.VolumeName(dir))
	if !filepath.IsAbs(dir) || len(dir)-vol <= 1 { // the root: Join knows its rules
		return slow(dir, word)
	}
	w := filepath.Clean(word)
	if w != "." {
		// Windows' Clean writes a first name with a colon as .\a:b, lest it
		// read as a drive; after dir, it is a name like any other.
		w = strings.TrimPrefix(w, "."+sep)
	}
	for w == ".." || strings.HasPrefix(w, ".."+sep) {
		i := strings.LastIndexByte(dir, filepath.Separator)
		if i <= vol { // a name in the root
			return slow(dir, w)
		}
		dir, w = dir[:i], strings.TrimPrefix(w[2:], sep)
	}
	switch {
	case w == "." || w == "":
		return dir, true
	case len(dir)+len(sep)+len(w) > maxPath, !r.join(len(dir)):
		return "", false
	}
	return dir + sep + w, true // dir is no root: it has no separator at its end
}

// maxDirLooks caps the paths a command's copies look at on disk to tell
// whether they copy into a directory, in all: cp a b c .. repeated to 256 KiB
// looked 21,000 times, 1.9 s on Windows (#209). Each path is looked at once.
// Past it a copy's destination is both: the path as written and each
// source's name in it are targets, and the copy counts as unknown. Tests
// lower it.
var maxDirLooks = 256

// isDir reports whether path is a directory, for a cp, mv or Copy-Item into
// it. known is false past maxDirLooks.
func (r *results) isDir(path string) (dir, known bool) { return r.look(path, path, isDir) }

// folderExists is how a change of folder looks at the disk; tests replace it.
var folderExists = isDir

// exists is isDir for a folder a command changes into (D106): the same looks,
// the same budget.
func (r *results) exists(path string) (dir, known bool) { return r.look(path, path, folderExists) }

func (r *results) look(key, path string, is func(string) bool) (dir, known bool) {
	if windows {
		key = strings.ToLower(key) // the file system ignores case
	}
	if d, ok := r.dirs[key]; ok {
		return d, true
	}
	if r.lookDead || r.lookSpent >= lookTotal {
		r.lookDead = true
		return false, false
	}
	if r.looked >= maxDirLooks {
		r.looked = maxDirLooks + 1
		return false, false
	}
	r.looked++
	if r.dirs == nil {
		r.dirs = map[string]bool{}
	}
	if lookLimit <= 0 || lookTotal <= 0 { // no time to look (tests)
		r.lookDead = true
		return false, false
	}
	// A stalled network or mapped drive must not hold the hook past its own
	// time: a look that takes longer than lookLimit is not known, and is the
	// last one (D106).
	done := make(chan bool, 1)
	go func() { done <- is(path) }()
	start := time.Now()
	timer := time.NewTimer(min(lookLimit, lookTotal-r.lookSpent))
	defer timer.Stop()
	defer func() { r.lookSpent += time.Since(start) }()
	select {
	case d := <-done:
		r.dirs[key] = d
		return d, true
	case <-timer.C:
		r.lookDead = true
		return false, false
	}
}

// lookLimit is how long a look at the disk may take, and lookTotal how long all
// of a command's may: the hook has 10 s. Tests change them.
var (
	lookLimit = 150 * time.Millisecond
	lookTotal = time.Second
)

// gaveUp reports whether a look was not made, or timed out: past the budget, a
// stall or the total time. What was not looked at is not known, even after a
// copy that took the same road and went on (D106).
func (r *results) gaveUp() bool { return r.lookDead || r.looked > maxDirLooks }

// maxTouches caps the targets kept in order for a change of folder to read.
const maxTouches = 4096

// touch is a target a command added: a path, and whether it removed it.
type touch struct {
	path   string
	remove bool
}

// madeOrRemoved reports, for a folder the command changes into, what the
// targets it has so far did to it, the last one deciding: made when a target
// that is not a removal is the folder, is in it or is a folder above it (a
// folder that is not there now may be by the time the command changes into
// it); removed when the folder, or one above it, was removed after. Past
// maxTouches it is neither known: removed, which asks.
func (r *results) madeOrRemoved(path string) (made, removed bool) {
	for _, t := range r.touches {
		switch {
		case t.remove && sameOrUnder(path, t.path):
			made, removed = false, true
		case !t.remove && (sameOrUnder(t.path, path) || sameOrUnder(path, t.path)):
			made, removed = true, false
		}
	}
	return made, removed || r.touchFull
}

// sameOrUnder reports whether p is dir or is in it.
func sameOrUnder(p, dir string) bool {
	eq := func(a, b string) bool { return a == b || windows && strings.EqualFold(a, b) }
	if len(p) < len(dir) {
		return false
	}
	if !eq(p[:len(dir)], dir) {
		return false
	}
	rest := p[len(dir):]
	return rest == "" || strings.HasSuffix(dir, string(filepath.Separator)) || rest[0] == filepath.Separator
}

// networkPath reports whether a folder is a UNC or device path: stele does not
// look at one, which may wait on the network, and takes it as there (D106).
func networkPath(p string) bool {
	return windows && strings.HasPrefix(p, `\\`)
}

// join counts n bytes of a directory about to be copied into a path and
// reports whether they are within maxJoined.
func (r *results) join(n int) bool {
	if r.joined > maxJoined-n {
		r.joined = maxJoined + 1
		r.over = true
		return false
	}
	r.joined += n
	return true
}

func letter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

// device reports whether word names a device, not a file.
func device(word string) bool {
	// The path is cleaned first: /dev/../etc/x is not a device (D117).
	if strings.HasPrefix(word, "/") && pseudo(path.Clean(word)) == pseudoDevice {
		return true
	}
	return reserved(word)
}

// psDevice is device for PowerShell: on Windows /dev/stdout is a file of the
// current drive, C:\dev\stdout, and only the reserved names are devices (D118).
func psDevice(word string) bool {
	if windows {
		return reserved(word)
	}
	return device(word)
}

// reserved reports whether word names a device of Windows, as NUL, CON or
// COM1, in any folder and with any extension.
func reserved(word string) bool {
	if !windows {
		return false
	}
	base := strings.ToUpper(filepath.Base(word))
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "NUL", "CON", "PRN", "AUX":
		return true
	}
	return len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && '1' <= base[3] && base[3] <= '9'
}

const (
	pseudoNone   = iota // not a path of /dev or /proc stele reads specially
	pseudoDevice        // a device: it writes no file
	pseudoDeep          // a path through one: it names a file, or where a process is
)

// pseudo classifies the clean path c. A device is /dev/<name>, /dev/fd/N,
// /dev/tcp/… and /dev/udp/…, and /proc/self/fd/N; a path below one (/dev/fd/3/x,
// /proc/self/fd/3/x) is the file it names, and /proc/self/cwd and /proc/<pid>/root
// are other folders than the one they are written in: stele does not place them (D117).
func pseudo(c string) int {
	digits := func(s string) bool {
		return s != "" && strings.Trim(s, "0123456789") == ""
	}
	if rest, ok := strings.CutPrefix(c, "/dev/"); ok {
		switch {
		case !strings.Contains(rest, "/"):
			return pseudoDevice
		case strings.HasPrefix(rest, "tcp/") || strings.HasPrefix(rest, "udp/"):
			return pseudoDevice
		case strings.HasPrefix(rest, "fd/") && digits(rest[3:]):
			return pseudoDevice
		}
		return pseudoDeep
	}
	if rest, ok := strings.CutPrefix(c, "/proc/"); ok {
		seg := strings.Split(rest, "/")
		if seg[0] != "self" && seg[0] != "thread-self" && !digits(seg[0]) || len(seg) < 2 {
			return pseudoNone
		}
		switch seg[1] {
		case "cwd", "root":
			return pseudoDeep
		case "fd":
			switch {
			case len(seg) == 3 && digits(seg[2]) && seg[0] == "self":
				return pseudoDevice
			case len(seg) > 2:
				return pseudoDeep
			}
		}
	}
	return pseudoNone
}

// setsNoglob reports whether the script may set noglob, which stops bash
// expanding any glob: it names noglob, or has set with an option cluster
// holding f, or with an argument stele cannot read, which may be one, or a
// command word stele cannot read, as $X -f, followed by such a cluster. It
// reads the text, so a set in a function, a trap or a later command counts
// wherever it runs, and drops the quotes and backslashes that bash removes, as
// in s"e"t -f.
func setsNoglob(script string) bool {
	if strings.Contains(script, "noglob") {
		return true
	}
	text := strings.NewReplacer(`"`, "", `'`, "", `\`, "").Replace(script)
	if strings.Contains(text, "noglob") {
		return true
	}
	if !strings.Contains(text, "set") && !strings.ContainsAny(text, "$`") {
		return false
	}
	text = strings.NewReplacer("$(", "$ ", "${", "$ ", "(", " ", ")", " ", "{", " ", "}", " ").Replace(text)
	cluster := func(a string) bool {
		return (a[0] == '-' || a[0] == '+') && !strings.HasPrefix(a, "--") && strings.Contains(a, "f")
	}
	for _, c := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(";&|\n", r) }) {
		toks := strings.Fields(c)
		k := 0 // the command word: past the assignments before it
		for k < len(toks) && nameLen(toks[k]) > 0 && strings.HasPrefix(toks[k][nameLen(toks[k]):], "=") {
			k++
		}
		dynamic := k < len(toks) && strings.ContainsAny(toks[k], "$`")
		for i, tok := range toks {
			if dynamic && i > k && cluster(tok) {
				return true
			}
			if tok != "set" {
				continue
			}
			for _, a := range toks[i+1:] {
				if strings.ContainsAny(a, "$`") || cluster(a) {
					return true
				}
			}
		}
	}
	return false
}
