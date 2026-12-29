package shell

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A trap string is a command bash runs when the shell exits, or when a signal
// arrives (D121, #272). trap 'echo > t' EXIT; echo > a writes a and t.
//
// EXIT: the string runs where the shell ends, in the state there: its folder,
// its variables, its arguments. The last trap set for EXIT is the one that runs;
// `trap - EXIT` and `trap '' EXIT` leave none, one set in a function stays after
// the call, and a subshell has its own, which runs where the subshell ends and
// in its state (subTraps). A trap set in a pipeline's command runs where that
// command ends, so it is read where it is set. The string is read at the end
// as eval reads one, charged to the budget of nested scripts (results.nested).
// One stele cannot read (a dynamic word, a string that does not parse whole)
// is Result.Over.
//
// Another signal (INT, TERM, ERR, DEBUG, RETURN…) may come at any time. The
// string is read where it is set, in the state there; if the folder or the
// variables it may use changed after, it is read again at the end, and a read
// that does not write the same files asks. A trap that is set again or reset,
// after one that wrote, asks too: what the first wrote may not run.

// strTrap marks, in results.exitTrap, the text of a trap string; a function's
// trap is its bare name.
const strTrap = "\x00"

// sigTrap is a trap set or reset for signals other than EXIT.
type sigTrap struct {
	sigs  []string // upper case, without SIG
	text  string   // "" for a reset or an ignore
	gen   int      // results.gen and moves where it was set
	moves int
	set   []touch // what reading it there wrote
}

// signals are the names bash knows, without SIG, and the numbers of the usual ones.
var signalNames = map[string]bool{
	"HUP": true, "INT": true, "QUIT": true, "ILL": true, "TRAP": true, "ABRT": true, "IOT": true,
	"EMT": true, "FPE": true, "KILL": true, "BUS": true, "SEGV": true, "SYS": true, "PIPE": true,
	"ALRM": true, "TERM": true, "URG": true, "STOP": true, "TSTP": true, "CONT": true, "CHLD": true,
	"CLD": true, "TTIN": true, "TTOU": true, "IO": true, "XCPU": true, "XFSZ": true, "VTALRM": true,
	"PROF": true, "WINCH": true, "INFO": true, "USR1": true, "USR2": true, "STKFLT": true, "PWR": true,
	"POLL": true, "LOST": true, "RTMIN": true, "RTMAX": true, "THR": true,
	"EXIT": true, "ERR": true, "DEBUG": true, "RETURN": true,
}

// sigSpec reports whether w names a signal: trap INT, with no action, resets it.
func sigSpec(w word) bool {
	if w.dynamic || w.glob {
		return false
	}
	t := strings.ToUpper(w.text)
	if rest, ok := strings.CutPrefix(t, "SIG"); ok {
		switch rest {
		case "EXIT", "ERR", "DEBUG", "RETURN":
			return false // not signals: bash does not know SIGEXIT
		}
		t = rest
	}
	return isInt(w.text) || signalNames[t] || strings.HasPrefix(t, "RTMIN+") || strings.HasPrefix(t, "RTMAX-")
}

// errexitWord finds a script that may stop at a failing command: set -e,
// set -o errexit, a shell started with -e.
var errexitWord = regexp.MustCompile(`\berrexit\b|\bset\s+(-\S*e|[^;&|\n]*\s-\S*e)|\b(bash|sh|zsh|dash|ksh)\s+(-\S+\s+)*-[A-Za-z]*e`)

// trapSignals sorts the signals of a trap: whether EXIT is one, and the names of
// the others, upper case without SIG. A word that is not a signal is not one
// (`--` after the action); a name stele cannot read may be any.
func trapSignals(sigs []word) (exit bool, names []string) {
	for _, g := range sigs {
		t := strings.ToUpper(g.text)
		switch {
		case g.dynamic || g.glob:
			exit = true
			names = append(names, "\x00")
		case g.text == "--":
		case strings.HasPrefix(t, "SIG") && (t == "SIGEXIT" || t == "SIGERR" || t == "SIGDEBUG" || t == "SIGRETURN"):
			// not a signal
		case t == "EXIT" || t == "0":
			exit = true
		default:
			names = append(names, strings.TrimPrefix(t, "SIG"))
		}
	}
	return exit, names
}

// dynTrapText is the text of a trap action in double quotes that holds only
// plain variable references: `trap "kill $PID" EXIT`. bash puts the values in
// the string when the trap is set, then reads the result as commands, so a value
// that holds a metacharacter or a command is code. The values stele knows are put
// in here; `$!`, `$$`, `$?` and `$#` are numbers and stay; a variable that was
// only ever set from one of them (`PID=$!`) is a number and is written `$!`. Any
// other unknown variable makes the string unreadable: it is never left to be read
// at the end, where it may be another value. An action that begins with an
// expansion, or holds a substitution, a backtick, a backslash, a positional
// parameter or an inner quote is not readable either.
func (p *parser) dynTrapText(a word) (string, bool) {
	raw := a.raw
	if !a.dynamic || a.glob || a.param || a.split || len(raw) < 3 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	in := raw[1 : len(raw)-1]
	if strings.ContainsAny(in, "\"\\`") || strings.Contains(in, "$(") || in[0] == '$' {
		return "", false
	}
	var b strings.Builder
	for i := 0; i < len(in); i++ {
		if in[i] != '$' {
			b.WriteByte(in[i])
			continue
		}
		if i+1 >= len(in) {
			return "", false
		}
		j := i + 1
		switch c := in[j]; {
		case c == '!' || c == '$' || c == '?' || c == '#':
			b.WriteString(in[i : j+1])
			i = j
			continue
		case c == '{':
			k := strings.IndexByte(in[j:], '}')
			if k < 0 {
				return "", false
			}
			name := in[j+1 : j+k]
			if nameLen(name) != len(name) || name == "" {
				return "", false
			}
			j += k
			v, ok := p.trapVar(name)
			if !ok {
				return "", false
			}
			b.WriteString(v)
			i = j
			continue
		default:
			k := nameLen(in[j:])
			if k == 0 {
				return "", false
			}
			v, ok := p.trapVar(in[j : j+k])
			if !ok {
				return "", false
			}
			b.WriteString(v)
			i = j + k - 1
		}
	}
	return b.String(), true
}

// errexitArgs follows set -e and set +e, -o errexit and +o errexit where they
// surely run in the shell itself: errexit is on from the start of a script that
// names it (readIFS), and turned off by a set +e, back on by the next set -e.
func (p *parser) errexitArgs(args []word, inPipe bool) {
	r := p.res
	if inPipe || r.muted > 0 || r.probing > 0 || p.maybeSkipped() || p.shellStart() >= 0 {
		return
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.dynamic || a.glob {
			return
		}
		t := a.text
		switch {
		case t == "--":
			return
		case len(t) > 1 && (t[0] == '-' || t[0] == '+'):
			on := t[0] == '-'
			if strings.Contains(t[1:], "o") && !strings.Contains(t[1:], "e") && i+1 < len(args) {
				i++
				if args[i].text == "errexit" {
					r.errexit = on
				}
				continue
			}
			if strings.Contains(t[1:], "e") && !strings.Contains(t[1:], "o") {
				r.errexit = on
			}
		default:
			return
		}
	}
}

// trapVar is the text bash puts in a trap string in place of $name: the value
// stele knows, or `$!` for a variable that only ever held a number.
func (p *parser) trapVar(name string) (string, bool) {
	if p.dyn[name] && p.dyn[numeric+name] && len(p.res.loops) == 0 && !p.dyn[allVars] && !p.dyn[sticky+name] && !p.dyn[nameref+name] {
		return "$!", true
	}
	var b strings.Builder
	var w word
	p.expand(&b, &w, name, true)
	if w.dynamic || strings.ContainsAny(b.String(), "\\") {
		return "", false // a value with a backslash (a Windows path) is read as an escape there
	}
	return b.String(), true
}

// trapString reads trap ACTION SIGNAL… for an action that is not the name of a
// function the command defines: a string bash runs as commands.
func (p *parser) trapString(act word, sigs []word, inPipe bool) {
	r := p.res
	text := act.text
	unreadable := act.dynamic || act.glob || act.param || act.split
	if unreadable {
		if t, ok := p.dynTrapText(act); ok {
			text, unreadable = t, false
		}
	}
	reset := !unreadable && (text == "" || text == "-")
	exit, names := trapSignals(sigs)
	if unreadable {
		r.over = true // the string is not known
		if exit && !inPipe {
			r.setExitTrap("")
		}
		return
	}
	if inPipe {
		// A command of a pipeline runs in a subshell that ends with it: the string
		// runs there, in this state.
		if !reset {
			p.readSig(text)
		}
		return
	}
	if exit {
		switch {
		case reset:
			if !p.maybeSkipped() {
				r.setExitTrap("")
			}
		default:
			v := strTrap + text
			if p.maybeSkipped() && r.exitTrap != "" && r.exitTrap != v {
				r.over = true // this one, or the one before it
			}
			r.setExitTrap(v)
		}
		if r.errexit {
			// The shell may stop at any failing command: it runs as another signal's.
			names = append(names, "EXIT")
		}
	}
	if len(names) == 0 {
		return
	}
	s := sigTrap{sigs: names, gen: r.gen, moves: r.moves}
	if !reset {
		s.text = text
		t0 := len(r.touches)
		p.readSig(text)
		if r.touchFull {
			r.over = true
		}
		s.set = slices.Clone(r.touches[min(t0, len(r.touches)):])
	}
	r.undo = append(r.undo, undo{kind: uSig, n: len(r.sigTraps)})
	r.sigTraps = append(r.sigTraps, s)
}

// readSig reads the string of a trap for a signal, as it may run where stele
// does not follow: a trap it sets, and an exit it reaches, are not this shell's
// (the EXIT trap is read at the end).
func (p *parser) readSig(text string) {
	r := p.res
	exit, n, u := r.exitTrap, len(r.sigTraps), len(r.undo)
	r.sigRead++
	p.readTrap(text, true)
	r.sigRead--
	r.exitTrap = exit
	r.sigTraps = r.sigTraps[:min(n, len(r.sigTraps))]
	for i := min(u, len(r.undo)); i < len(r.undo); i++ {
		switch r.undo[i].kind {
		case uTrap:
			r.undo[i].kind = uTrapRead
		case uSig:
			r.undo[i].kind = uSigRead
		}
	}
}

// stateFree reads the string of a trap with the folder and every variable
// unknown, and reports whether it wrote the files set, the ones it wrote where it
// was set: then what it writes does not depend on the state that changed after.
func (p *parser) stateFree(text string, set []touch) bool {
	r := p.res
	s := p.probeStart()
	vars, dyn := p.vars, p.dyn
	over, unknown, gen, moves := r.over, r.unknown, r.gen, r.moves
	input := r.input
	fixed := p.res.fixedHome
	p.res.fixedHome = p.home() // the home folder is the same where the folder is not, unless the command set it
	p.vars, p.dyn = map[string]string{}, map[string]bool{allVars: true}
	p.dir, p.dirOK, p.alts = missingDir, false, nil
	t0 := len(r.touches)
	p.readSig(text)
	now := slices.Clone(r.touches[min(t0, len(r.touches)):])
	full := r.touchFull
	p.vars, p.dyn, p.res.fixedHome = vars, dyn, fixed
	p.probeEnd(s)
	r.gen, r.moves = gen, moves
	r.over, r.unknown, r.input = over, unknown, input
	return !full && slices.Equal(now, set)
}

// finishSigs ends the traps for other signals set since the one numbered from:
// one that was replaced or reset after it wrote may not run, and one that was
// set where the folder or the variables it uses were not the ones at the end may
// run in any state between: it asks unless what it wrote where it was set does
// not depend on them (the same files with the folder and the variables unknown),
// and one that wrote nothing there asks if it writes at the end.
func (p *parser) finishSigs(from int) {
	r := p.res
	n := len(r.sigTraps)
	if from >= n {
		return
	}
	claimed := map[string]bool{}
	for i := n - 1; i >= from; i-- {
		s := r.sigTraps[i]
		live := false
		for _, g := range s.sigs {
			if !claimed[g] {
				claimed[g] = true
				live = true
			}
		}
		if !live {
			if len(s.set) > 0 {
				r.over = true
			}
			continue
		}
		if s.text == "" {
			continue
		}
		// The folder changed, or a variable or function did that the string may use.
		if s.moves == r.moves && (s.gen == r.gen || len(r.fns) == 0 && !strings.ContainsAny(s.text, "$`~")) {
			continue
		}
		if len(s.set) > 0 {
			if !p.stateFree(s.text, s.set) {
				r.over = true
			}
			continue
		}
		w0 := r.wrote
		p.readSig(s.text)
		if r.touchFull || r.wrote > w0 {
			r.over = true
		}
	}
}

// subTraps reads the traps a subshell set, where it ends, in the state there,
// and puts the traps back as they were before it: the log of changes from
// the one numbered from holds them (uTrap, uSig). A function's trap set there
// runs where stele does not follow: it asks, as the rollback does.
func (p *parser) subTraps(from int) {
	r := p.res
	if r.muted > 0 {
		return
	}
	end := len(r.undo)
	from = min(from, end)
	first, sig := -1, -1
	for i := from; i < end; i++ {
		switch r.undo[i].kind {
		case uTrap:
			if first < 0 {
				first = i
			}
		case uSig:
			if sig < 0 {
				sig = r.undo[i].n
			}
		}
	}
	if sig >= 0 {
		p.finishSigs(sig)
		r.sigTraps = r.sigTraps[:min(sig, len(r.sigTraps))]
		for i := from; i < end; i++ {
			if r.undo[i].kind == uSig {
				r.undo[i].kind = uSigRead
			}
		}
	}
	if first < 0 {
		return
	}
	cur := r.exitTrap
	if cur != "" && !strings.HasPrefix(cur, strTrap) {
		return // a function: it asks
	}
	before := r.undo[first].name
	for i := first; i < end; i++ {
		if r.undo[i].kind == uTrap {
			r.undo[i].kind = uTrapRead
		}
	}
	r.exitTrap = ""
	if cur != "" {
		p.failedCd()
		p.readTrap(cur[len(strTrap):], false)
	}
	r.exitTrap = before
}

// endTraps runs the traps where the shell ends: the ones for other signals set
// since the one numbered from, then the EXIT trap, in the state there.
func (p *parser) endTraps(from int) {
	r := p.res
	p.failedCd()
	p.finishSigs(from)
	n := r.exitTrap
	r.exitTrap = ""
	switch {
	case n == "":
	case strings.HasPrefix(n, strTrap):
		p.readTrap(n[len(strTrap):], false)
	case r.fns[n]:
		p.callFn(r.bodies[n], false, nil, false) // the trap runs at the end: in the state there
	}
}

// readTrap reads the string of a trap as eval reads one: one that does not parse
// whole, or that is not read, asks.
func (p *parser) readTrap(text string, inPipe bool) {
	if q := p.evalText(text, inPipe); q != nil && q.err {
		p.res.over = true
	}
}

// shellStart is where, in the log of changes, the shell the parser is in began:
// -1 for the shell itself, or the length of the log where the innermost
// subshell (a ( … ), a $( … ), a call in a pipeline) began.
func (p *parser) shellStart() int {
	from := -1
	if k := p.last[kSub]; k > 0 {
		from = p.frames[k-1].undoAt
		for i := len(p.fnScopes) - 1; i >= 0; i-- {
			if sc := p.fnScopes[i]; sc.iso && sc.base > k-1 {
				return sc.undoAt // the call is inside the subshell
			}
		}
		return from
	}
	for i := len(p.fnScopes) - 1; i >= 0; i-- {
		if p.fnScopes[i].iso {
			return p.fnScopes[i].undoAt
		}
	}
	return from
}

// exitHere runs the EXIT trap of the shell where an exit is read, in the state
// there; one that surely runs ends the trap (D121). A subshell has only the trap
// it set.
func (p *parser) exitHere() {
	r := p.res
	if r.muted > 0 || r.sigRead > 0 || r.probing > 0 {
		return
	}
	trap := ""
	if from := p.shellStart(); from < 0 {
		trap = r.exitTrap
	} else {
		for i := min(from, len(r.undo)); i < len(r.undo); i++ {
			if r.undo[i].kind == uTrap || r.undo[i].kind == uTrapRead {
				trap = r.exitTrap
				break
			}
		}
	}
	if trap == "" {
		return
	}
	dir, ok, alts := p.dir, p.dirOK, p.alts
	certain := false // the exit is reached: it follows a cd that fails
	if f := p.flow; f.saved && f.preOK {
		// cd D || exit: the cd failed, and the shell is where it was.
		if l := len(p.frames); l == f.depth || l == f.depth+1 && p.frames[l-1].kind == kGroup {
			p.dir, p.dirOK, p.alts = f.pre, true, nil
			certain = true
		}
	}
	text, t0 := trap, len(r.touches)
	switch {
	case strings.HasPrefix(trap, strTrap):
		text = trap[len(strTrap):]
		p.readSig(text)
	case r.fns[trap]:
		p.readSig(text) // the function is called as the command of its name
	}
	p.dir, p.dirOK, p.alts = dir, ok, alts
	if certain || !p.maybeSkipped() {
		r.setExitTrap("") // it ran: not again at the end
		return
	}
	// The exit may not be reached: the trap runs here or at the end, and what it
	// writes there must not depend on what changed between.
	s := sigTrap{sigs: []string{"EXIT@" + strconv.Itoa(len(r.sigTraps))}, text: text, gen: r.gen, moves: r.moves}
	s.set = slices.Clone(r.touches[min(t0, len(r.touches)):])
	r.undo = append(r.undo, undo{kind: uSig, n: len(r.sigTraps)})
	r.sigTraps = append(r.sigTraps, s)
}

// execTrap is exec of a command: the shell is replaced, and its EXIT trap does not run.
func (p *parser) execTrap(words []word) {
	i := 0
	for i < len(words) && words[i].assign != "" {
		i++
	}
	if i >= len(words) || name(words[i]) != "exec" {
		return
	}
	for i++; i < len(words); i++ {
		switch t := words[i].text; {
		case words[i].dynamic:
			return
		case t == "-a":
			i++
		case t == "-c" || t == "-l" || t == "--":
		default:
			if !p.maybeSkipped() {
				p.res.setExitTrap("")
			}
			return
		}
	}
}

// failedCd puts the folder where the shell is when the last cd failed, as
// the end of the shell or of a subshell finds it: the parser keeps the folder the
// cd named, where what follows && runs.
func (p *parser) failedCd() {
	if f := p.flow; f.failed && !f.armed {
		if f.preOK {
			p.dir, p.dirOK, p.alts = f.pre, true, nil
		} else {
			p.lost()
		}
	}
}
