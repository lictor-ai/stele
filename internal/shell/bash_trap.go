package shell

import (
	"slices"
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
	t := strings.ToUpper(strings.TrimPrefix(strings.ToUpper(w.text), "SIG"))
	return isInt(w.text) || signalNames[t] || strings.HasPrefix(t, "RTMIN+") || strings.HasPrefix(t, "RTMAX-")
}

// trapString reads trap ACTION SIGNAL… for an action that is not the name of a
// function the command defines: a string bash runs as commands.
func (p *parser) trapString(act word, sigs []word, inPipe bool) {
	r := p.res
	unreadable := act.dynamic || act.glob || act.param || act.split
	reset := !unreadable && (act.text == "" || act.text == "-")
	text := act.text
	var names []string
	exit := false
	for _, g := range sigs {
		t := strings.ToUpper(g.text)
		switch {
		case g.dynamic || g.glob:
			exit = true
			names = append(names, "\x00")
		case t == "EXIT" || t == "0" || t == "SIGEXIT":
			exit = true
		default:
			names = append(names, strings.TrimPrefix(t, "SIG"))
		}
	}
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
			p.readTrap(text, true)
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
	}
	if len(names) == 0 {
		return
	}
	s := sigTrap{sigs: names, gen: r.gen, moves: r.moves}
	if !reset {
		s.text = text
		t0 := len(r.touches)
		p.readTrap(text, true)
		if r.touchFull {
			r.over = true
		}
		s.set = slices.Clone(r.touches[min(t0, len(r.touches)):])
	}
	r.undo = append(r.undo, undo{kind: uSig, n: len(r.sigTraps)})
	r.sigTraps = append(r.sigTraps, s)
}

// finishSigs ends the traps for other signals set since the one numbered from:
// one that was replaced or reset after it wrote may not run, and one that was
// set where the folder or the variables it uses were not the ones at the end is
// read again there, and asks when what it writes is not the same.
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
		t0 := len(r.touches)
		p.readTrap(s.text, true)
		if r.touchFull {
			r.over = true
		}
		now := r.touches[min(t0, len(r.touches)):]
		if !slices.Equal(now, s.set) {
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
		p.readTrap(cur[len(strTrap):], false)
	}
	r.exitTrap = before
}

// endTraps runs the traps where the shell ends: the ones for other signals set
// since the one numbered from, then the EXIT trap, in the state there.
func (p *parser) endTraps(from int) {
	r := p.res
	p.finishSigs(from)
	n := r.exitTrap
	r.exitTrap = ""
	switch {
	case n == "":
	case strings.HasPrefix(n, strTrap):
		p.readTrap(n[len(strTrap):], false)
	case r.fns[n]:
		p.callFn(r.bodies[n], false, nil) // the trap runs at the end: in the state there
	}
}

// readTrap reads the string of a trap as eval reads one: one that does not parse
// whole, or that is not read, asks.
func (p *parser) readTrap(text string, inPipe bool) {
	if q := p.evalText(text, inPipe); q != nil && q.err {
		p.res.over = true
	}
}
