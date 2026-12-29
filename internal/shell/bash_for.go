package shell

import (
	"path/filepath"
	"strings"
)

// A for loop's variable (D125, #277). `for v in LIST; do BODY; done` gives the
// targets and the asks of running BODY once for each word of LIST, with that
// word in v. Before, v was unknown in the body, so `for f in a b; do touch $f;
// done` wrote nothing stele saw.
//
// The list is read when the for command is. When every word of it is known, the
// body is read once, as it is reached, with v the first word; at the done that
// ends it, the text of the body is read again for each of the other words, in
// the state the pass before left, as a function's body is at each call (D115):
// what it assigns, its cd and its writes follow one another. The variable is
// set in between without noting a change (a change to it is not one a pass
// reads in the next: the loop sets it first), and unknown once the loop ends,
// as every variable a loop sets is: a break, or a loop in a pipeline, leaves it
// at another word. The passes read again are charged to results.unrolled, as
// function bodies are to results.replayed; past maxReplay the passes not read
// ask. A body that reads a variable before it changes it is stale as before
// (D116), and asks if it wrote anything.
//
// A word of the list is known when it is a literal, a variable stele holds, a
// known argument, or a glob stele can match: the matches are the glob a writer
// has as an operand (p.glob), relative to the folder the command is in, as bash
// gives them; a pattern that matches nothing is the word as written, which is
// what a loop gives its variable, and which is then read as the writer would
// read it (D117). A list with a word stele cannot read leaves the variable
// unknown: `$(…)`, an unknown variable, a pattern stele cannot match, a word
// bash splits, an argument it does not know. A write through the variable then
// is read as the same write through that word: `for f in "$@"; do touch "$f";
// done` asks as `touch "$@"` does (word.param), and `$(…)` is unknown as it is
// in `touch $(…)`.

// forCost is what one more pass of a loop costs beyond the bytes of its body: a
// list, its commands. A pass is charged to results.unrolled, which maxReplay caps.
const forCost = 32

// askVar is the key of parser.dyn that marks a variable, unknown, whose words
// ask when used as a target, as the word it was made from does: a positional
// parameter stele does not know, a word bash splits, a glob stele cannot match.
const askVar = "\x05"

// forBind is the variable and the words of the for command just read, which
// the do after it starts the loop with.
type forBind struct {
	name string
	vals []string
	// A C-style loop's (D128): the variable its bound was read from, and it.
	cstyle   bool
	bound    string
	boundVal string
}

// forStart reads a for command's head: the variable and its list.
func (p *parser) forStart(isFor bool, args []word) {
	p.forPend = nil
	p.forHead = &forHeadState{len(p.res.undo), p.piped}
	cfor := p.cfor
	p.cfor = nil
	if len(args) == 0 {
		if cfor == nil {
			p.unrolledOnly()
			return
		}
		p.cStyle(*cfor) // for ((…)) (D128)
		return
	}
	defer func() {
		if isFor && p.forPend == nil {
			p.unrolledOnly()
		}
	}()
	v := args[0]
	p.forgetWord(v)
	if !isFor || v.dynamic || !v.plain() || nameLen(v.text) != len(v.text) {
		return
	}
	name := v.text
	if p.dyn[sticky+name] || p.dyn[nameref+name] {
		return // declare -i, -l, -u or -n: what it is set to is not what is written
	}
	var list []word
	switch {
	case len(args) == 1: // for v; do: the arguments
		if p.args == nil {
			p.setDyn(askVar+name, true)
			return
		}
		list = p.args
	case args[1].plain() && args[1].text == "in":
		list = args[2:]
	default:
		return
	}
	var vals []string
	known, ask, sub := true, false, false
	for _, w := range list {
		p.useDeps(w)
		switch {
		case w.dynamic || w.split || w.procsub || w.tilde:
			known = false
			sub = sub || w.sub
			ask = ask || w.param || w.split || w.tilde && !w.dynamic
		case w.glob:
			ms, ok := p.forGlob(w)
			known = known && ok
			ask = ask || !ok
			vals = append(vals, ms...)
		case w.text == "" && emptyExpansion(w.raw):
			// an unquoted empty expansion is no word
		default:
			vals = append(vals, w.text)
		}
	}
	if !sub && p.dyn[subVar+name] {
		// The loop replaces what the variable held in its body, and after it a
		// write through it asks whatever it held (D125).
		p.setDyn(subVar+name, false)
	}
	switch {
	case !known:
		if ask {
			p.setDyn(askVar+name, true)
		}
		if sub {
			p.setDyn(subVar+name, true) // $(git ls-files): a write to each asks (D127)
		}
	case len(vals) > 0:
		p.forPend = &forBind{name: name, vals: vals}
	}
}

// unrolledOnly is called where a for loop is not read once for each of its words:
// a command whose arguments were let off for its one for loop (loopShifts) has
// them unknown from here, as the body is read once and a shift in it is not seen.
func (p *parser) unrolledOnly() {
	if p.relaxed {
		p.args = nil
	}
}

// forGlob is the words the glob w stands for in a for's list. ok is false when
// stele cannot say which: the matching is not as stele does it, or the budget is
// spent, or the names are not ones it can write as bash does.
func (p *parser) forGlob(w word) (vals []string, ok bool) {
	if p.globOpts() || w.dynamic || p.res.chroot != "" {
		return nil, false
	}
	ms, ok := p.glob(w)
	if !ok {
		return nil, false
	}
	if len(ms) == 0 {
		return []string{w.text}, true // as written, which is what bash gives the variable
	}
	for _, seg := range strings.FieldsFunc(w.text, func(r rune) bool { return r == '/' || r == '\\' && windows }) {
		if seg == "." || seg == ".." {
			return nil, false // the match is cleaned: it would not be as written
		}
	}
	here, hok := p.abs(word{text: "."})
	for _, m := range ms {
		switch {
		case relative(w.text):
			if !hok || !p.dirOK {
				return nil, false
			}
			rel, found := strings.CutPrefix(m, here)
			rel = strings.TrimLeft(rel, `/\`)
			if !found || rel == "" {
				return nil, false
			}
			vals = append(vals, filepath.ToSlash(rel))
		case !windows && strings.HasPrefix(w.text, "/"):
			vals = append(vals, m)
		default:
			return nil, false
		}
	}
	return vals, true
}

// forDo is called where the do of a for loop is read, with its frame the last:
// the variable is the first word.
func (p *parser) forDo() {
	pe := p.forPend
	p.forPend = nil
	if pe == nil || len(p.frames) == 0 {
		return
	}
	f := &p.frames[len(p.frames)-1]
	f.forVar, f.forVals, f.forAt = pe.name, pe.vals, p.i
	f.names = append(f.names, pe.name) // unknown from the loop's end
	f.cstyle, f.forBound, f.forBoundVal = pe.cstyle, pe.bound, pe.boundVal
	p.forSet(pe.name, pe.vals[0])
}

// forSet makes the loop variable name the word v: no read of it in the pass
// before is a read of a value this changes, since each pass sets it first.
func (p *parser) forSet(name, v string) {
	p.res.quiet++
	p.setVar(name, v)
	p.setDyn(name, false)
	p.setDyn(askVar+name, false)
	p.setDyn(lostVar+name, false)
	p.res.quiet--
}

// forEach reads the body of the for loop at frame at, as the done that ends it is
// read, once for each word after the first.
func (p *parser) forEach(at, base int) {
	if at <= base {
		return
	}
	f := p.frames[at-1] // a copy: the passes read may move the frames
	if f.forVar == "" || len(f.forVals) < 2 && !f.cstyle {
		return
	}
	r := p.res
	skipped, changed := false, false
	if len(f.forVals) > 1 {
		end := p.i - len("done")
		if at != len(p.frames) || end < f.forAt || end > len(p.src) || p.src[end:p.i] != "done" {
			p.askHere() // the loop is not closed where it began, or the text is not found
			return
		}
		body := p.src[f.forAt:end]
		for i, v := range f.forVals[1:] {
			// A C-style loop's body that sets its variable or bound runs
			// another number of times (D128).
			if f.cstyle && !p.intact(&f, f.forVals[i]) {
				changed = true
				break
			}
			cost := len(body) + forCost
			if r.unrolled+cost > maxReplay {
				skipped = true
				break
			}
			r.unrolled += cost
			p.forSet(f.forVar, v)
			if !p.readAgain(body) {
				skipped = true
				break
			}
		}
	}
	if f.cstyle && !skipped && !changed {
		changed = !p.intact(&f, f.forVals[len(f.forVals)-1])
	}
	if skipped || changed && (r.wrote > f.wrote0 || r.unknown > f.unknown0) {
		p.unrolledOnly()
		p.askHere() // the passes not read may write elsewhere
		r.unknown++
	}
}

// readAgain reads the text of a body once more, here, in the state the commands
// before it left, as a function's body is read at a call. It reports whether it
// read all of it. Nothing it changes is noted as a change a loop around reads: the
// first pass noted what the text does.
func (p *parser) readAgain(text string) bool {
	src, i, hd, funcNext, forNext, ended := p.src, p.i, p.heredocs, p.funcNext, p.forNext, p.ended
	nBodies, forPend := len(p.bodies), p.forPend
	p.src, p.i, p.heredocs, p.funcNext, p.forNext, p.ended, p.forPend = text, 0, nil, false, false, nil, nil
	head := p.forHead
	p.forHead = nil
	p.res.quiet++
	p.list("")
	p.res.quiet--
	failed := p.err
	p.src, p.i, p.heredocs, p.funcNext, p.forNext, p.ended, p.forPend = src, i, hd, funcNext, forNext, ended, forPend
	p.forHead = head
	p.err = false
	p.bodies = p.bodies[:nBodies]
	return !failed
}
