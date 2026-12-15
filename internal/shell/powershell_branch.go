package shell

import (
	"slices"
	"strings"
	"sync/atomic"
)

// psSeq numbers the blocks and chains of every lexer: a block read out of a word
// or a string is in the chain of the statement it is in.
var psSeq atomic.Int64

// A change of folder in a block that may not run, or may run more than once
// (D111, #253): if, elseif, else, switch, foreach, for, while, do, try, catch,
// finally, trap, and the block of ForEach-Object or Where-Object. The reader
// reads the statements in order, as if each block ran: `if ($c) { cd .. };
// Set-Content x.go y` would be placed in the parent folder. The state after the
// blocks is the join of what they may do: the location, the .NET folder and
// the location stacks. When the blocks end in the same state it is that one;
// when they differ it is not known, as after a cd that failed (D106): a relative
// path after it asks, in a new process and in a session. A block that moves
// nothing leaves everything as it was.
//
// Variables are not joined: one set in a block is unknown after it already
// (it is set at the top level only, D102).

// psCond is a block that may not run, or may run more than once, as the lexer
// found it: chain numbers the if or try it belongs to, id the block.
type psCond struct {
	chain, id int
	// touch is a block that may run with any of its statements stopped, or run
	// more than once, or together with another of its chain: the state after it
	// is the old one or any state it passed through. over is set for one whose
	// later statements may run in another folder than they are read in: a
	// loop, a switch, a trap.
	touch, over bool
	els         bool // an else: an if with one always runs one of its blocks
	// once is a block of & or . that runs once and to its end, unless it is piped
	// to a command that stops it: it is then read as a try is, from pipe.out.
	once bool
	// pipe is set when the block is followed by a |, and leaves is set for a
	// method's block: the body may be left at any statement, by a break or
	// continue in a function it calls, or by a command downstream that stops it.
	pipe   *psPipe
	leaves bool
}

// psPipe is read when the statements are, after the whole command was lexed.
type psPipe struct{ out bool }

// psClosed is the last block that may not run to close.
type psClosed struct {
	valid bool
	depth int
	cond  psCond
}

// classify says whether the block opened after the words toks may not run, or
// runs more than once.
func (l *psLexer) classify(toks []psTok, job *psJob) (psCond, bool) {
	if len(toks) == 0 && l.feElem && l.groups == l.feGroups {
		// % { … } { … } { … }, % -Begin { … } { … }: a positional block of a ForEach-Object. PowerShell
		// takes the first as -Begin and the last as -End, the others as -Process, but a named
		// -Begin or -End moves them, so each is read as a loop that the pipeline may stop.
		l.closed.valid = false
		return psCond{id: int(psSeq.Add(1)), chain: int(psSeq.Add(1)), touch: true, over: true, pipe: &psPipe{}}, true
	}
	h := 0
	for i, t := range toks {
		if t.kind == psWordK && !t.quoted && psAssign[t.text] {
			h = i + 1 // $x = if ($c) { … }
			break
		}
	}
	for h < len(toks) && toks[h].kind == psWordK && !toks[h].quoted && len(toks[h].text) > 1 && toks[h].text[0] == ':' {
		h++ // :outer foreach (…) { … }: a label
	}
	if h >= len(toks) {
		if len(toks) == 0 && (l.argBlocks || l.groups > 0) {
			return psCond{id: int(psSeq.Add(1)), chain: int(psSeq.Add(1)), touch: true, over: true, leaves: true}, true // .ForEach({ … })
		}
		return psCond{}, false
	}
	t := toks[h]
	if t.kind != psWordK || t.quoted || t.dynamic {
		return psCond{}, false
	}
	var c psCond
	cont := false
	switch w := strings.ToLower(t.text); {
	case job != nil && job.cmd == jobInvoke && !job.remote():
		// Invoke-Command { … } that runs here runs once, as & { … } does (#262).
		c.touch, c.once = true, true
	case w == "if":
	case w == "elseif":
		cont = true
	case w == "else":
		cont, c.els = true, true
	case w == "try":
		c.touch = true
	case w == "catch", w == "finally":
		cont, c.touch = true, true
	case (w == "&" || w == ".") && len(toks) == h+1:
		// & { … } and . { … } run once, to the end, unless a command downstream
		// stops them (#262): the block is left partway only when pipe.out is set.
		c.touch, c.once = true, true
	case w == "foreach-object", w == "%", w == "foreach":
		l.feElem, l.feGroups, l.feDepth = true, l.groups, l.depth
		// -Begin and -End run once, -Process once for each input.
		if h+1 < len(toks) && oneShot(toks[len(toks)-1]) {
			if !endBlock(toks[len(toks)-1]) {
				return psCond{}, false // -Begin runs once, first
			}
			c.touch, c.once = true, true // -End runs once, unless the pipeline stops it first
			break
		}
		c.touch, c.over = true, true
	case w == "while", w == "for", w == "until", w == "do", w == "switch", w == "trap",
		w == "where-object", w == "?", w == "where":
		c.touch, c.over = true, true
	case t.param:
		if oneShot(t) {
			if !endBlock(t) {
				return psCond{}, false
			}
			c.touch, c.once = true, true
			break
		}
		c.touch, c.over = true, true // ForEach-Object -Begin {…} -Process {…}
	default:
		return psCond{}, false
	}
	c.id = int(psSeq.Add(1))
	c.pipe = &psPipe{}
	if cont && l.closed.valid && l.closed.depth == l.depth && l.closed.cond.touch == c.touch {
		c.chain = l.closed.cond.chain
		c.over = l.closed.cond.over
	} else {
		c.chain = int(psSeq.Add(1))
	}
	l.closed.valid = false
	return c, true
}

// oneShot reports whether t is -Begin or -End, the blocks of ForEach-Object that
// run once, as PowerShell takes any prefix of a parameter's name.
func oneShot(t psTok) bool {
	if t.kind != psWordK || !t.param || t.quoted {
		return false
	}
	w := strings.ToLower(t.text)
	if i := strings.IndexByte(w, ':'); i > 0 {
		w = w[:i]
	}
	return len(w) > 1 && (strings.HasPrefix("-begin", w) || strings.HasPrefix("-end", w))
}

// endElem ends the pipeline element a block closed in.
func (l *psLexer) endElem() {
	if l.groups <= l.elemGroups && l.depth <= l.elemDepth {
		l.elem = nil
	}
	if l.groups <= l.feGroups && l.depth <= l.feDepth {
		l.feElem = false
	}
}

// endBlock reports whether the one-shot parameter t is -End.
func endBlock(t psTok) bool {
	w := strings.ToLower(t.text)
	if i := strings.IndexByte(w, ':'); i > 0 {
		w = w[:i]
	}
	return len(w) > 1 && strings.HasPrefix("-end", w) && !strings.HasPrefix("-begin", w)
}

// closeCond is called as a block closes, after the depth is lowered.
func (l *psLexer) closeCond() {
	n := len(l.condOpen)
	if n == 0 {
		return
	}
	open := l.condOpen[n-1]
	l.condOpen = l.condOpen[:n-1]
	if !open {
		return
	}
	m := len(l.conds)
	l.closed = psClosed{valid: true, depth: l.depth, cond: l.conds[m-1]}
	if len(l.elem) == 0 || l.groups < l.elemGroups || l.depth < l.elemDepth {
		l.elem, l.elemGroups, l.elemDepth = nil, l.groups, l.depth
	}
	if l.groups == l.elemGroups {
		l.elem = append(l.elem, l.conds[m-1].pipe)
	}
	l.conds = l.conds[:m-1]
}

// psSnap is the part of the reader's state that says where a relative path is
// placed.
type psSnap struct {
	dir, loc, net              string
	dirOK, dirLost, dirMissing bool
	dirSess, dirParam          bool
	netOK, netMissing          bool
	stk                        psStacks
	qual                       bool
}

func (p *psReader) snap() psSnap {
	return psSnap{p.dir, p.loc, p.net, p.dirOK, p.dirLost, p.dirMissing, p.dirSess, p.dirParam, p.netOK, p.netMissing, cloneStacks(p.stk), p.qualSeen}
}

func (p *psReader) restore(s psSnap) {
	p.dir, p.loc, p.net, p.dirOK, p.dirLost, p.dirMissing, p.dirSess, p.dirParam, p.netOK, p.netMissing = s.dir, s.loc, s.net, s.dirOK, s.dirLost, s.dirMissing, s.dirSess, s.dirParam, s.netOK, s.netMissing
	p.stk = cloneStacks(s.stk)
	p.qualSeen = s.qual
}

func cloneStacks(s psStacks) psStacks {
	if s.m != nil {
		m := make(map[string][]psLoc, len(s.m))
		for k, v := range s.m {
			m[k] = slices.Clone(v)
		}
		s.m = m
	}
	return s
}

func sameStacks(a, b psStacks) bool {
	if len(a.m) != len(b.m) {
		return false
	}
	for k, v := range a.m {
		if !slices.Equal(v, b.m[k]) {
			return false
		}
	}
	// What the stacks hold, not how they were got to it: a push and its pop leave
	// them as they were (the flags are joined in merge).
	return a.cur == b.cur && a.base == b.base && a.unk == b.unk
}

// sameDir and the like report whether two states place a relative path alike.
func (a psSnap) sameDir(b psSnap) bool {
	return a.dir == b.dir && a.loc == b.loc && a.dirOK == b.dirOK && a.dirLost == b.dirLost &&
		a.dirMissing == b.dirMissing && a.dirSess == b.dirSess && a.dirParam == b.dirParam && a.qual == b.qual
}

func (a psSnap) same(b psSnap) bool {
	return a.sameDir(b) && a.net == b.net && a.netOK == b.netOK && a.netMissing == b.netMissing && sameStacks(a.stk, b.stk)
}

// psBranches is the blocks of one if or try, or one loop, open while the
// statements being read are in them.
type psBranches struct {
	id, block int
	touch     bool
	over      bool
	once      bool // a block of & or ., which runs to its end unless it is piped to a command that stops it
	exh       bool // an else was read: one block always runs
	s0        psSnap
	outs      []psSnap
	changed   bool
	cur       *psJob
	started   bool
	// endDiff is set once a block ended in another state than the chain began in;
	// leaves is set when the body of a loop may be left partway, so that the states
	// it passes through go on after it.
	endDiff bool
	leaves  bool
	pipe    *psPipe
}

// canLeave reports whether the loop c may stop at any statement of its body.
func (c *psBranches) canLeave() bool { return c.leaves || c.pipe != nil && c.pipe.out }

// neverStops reports whether the rest of a command, after a |, begins with an
// element that never stops what feeds it and is the last of its pipeline:
// Out-Null and Out-Default read all their input (#262). Out-Null | Select -First 1
// is no such case, and nor is Out-Null with an argument: both ask.
func neverStops(rest string) bool {
	rest = strings.TrimLeft(rest, " \t\r\n")
	j := 0
	for j < len(rest) && (letter(rest[j]) || rest[j] == '-' || rest[j] == '.' || rest[j] == '\\') {
		j++
	}
	w := strings.ToLower(rest[:j])
	if k := strings.LastIndexByte(w, '\\'); k >= 0 && strings.Contains(w[:k], ".") {
		w = w[k+1:] // Microsoft.PowerShell.Core\Out-Null
	}
	if w != "out-null" && w != "out-default" {
		return false
	}
	spaced := j < len(rest) && (rest[j] == ' ' || rest[j] == '\t')
	rest = strings.TrimLeft(rest[j:], " \t")
	if rest == "" {
		return true
	}
	switch rest[0] {
	case '#':
		return spaced // a comment, to the end of the line
	case ';', '\n', '\r', '}', ')':
		return true
	case '&':
		return len(rest) > 1 && rest[1] == '&'
	}
	return false
}

// leavable is called for what may leave the body of a loop partway, without an
// error: a call of a function or script block the command defined, which may
// break or continue the caller's loop, and code stele cannot read.
func (p *psReader) leavable() {
	for _, c := range p.chains {
		if c.over && c.cur == p.cur {
			c.leaves = true
		}
	}
}

// sync is called before a statement is read: it follows the blocks the statement
// is in, those it left, and those it entered.
func (p *psReader) sync(st psStmt, conds []psCond, cont bool) {
	n := len(conds)
	i := 0
	for i < n && i < len(p.chains) && p.chains[i].id == conds[i].chain {
		i++
	}
	keep := i
	if i == n && len(p.chains) > n && cont {
		keep++ // } else {: the blocks before it are one with it
	}
	p.joinTo(keep)
	if leavesBlock(st.toks) {
		// A break, continue, return or throw after the state changed: what follows
		// it, a later lap or the code after, is read in another state than it runs in.
		for _, c := range p.chains {
			if c.over && c.cur == p.cur && !p.snap().same(c.s0) {
				p.res.over = true
			}
		}
	}
	for j := 0; j < n; j++ {
		cd := conds[j]
		if j >= len(p.chains) {
			p.chains = append(p.chains, &psBranches{id: cd.chain, block: cd.id, touch: cd.touch, over: cd.over, once: cd.once, s0: p.snap(), cur: p.cur, started: true, leaves: cd.leaves, pipe: cd.pipe})
			continue
		}
		c := p.chains[j]
		if c.cur != p.cur {
			continue
		}
		if c.block != cd.id {
			p.nextBlock(c, cd)
		} else {
			p.note(c)
		}
	}
}

// continues reports whether a statement goes on an if or a try that was read:
// else, elseif, catch, finally.
func continues(toks []psTok) bool {
	if len(toks) == 0 || toks[0].kind != psWordK || toks[0].quoted {
		return false
	}
	switch strings.ToLower(toks[0].text) {
	case "else", "elseif", "catch", "finally":
		return true
	}
	return false
}

// leavesBlock reports whether a statement is break, continue, return, throw or exit.
func leavesBlock(toks []psTok) bool {
	if len(toks) == 0 || toks[0].kind != psWordK || toks[0].quoted {
		return false
	}
	switch strings.ToLower(toks[0].text) {
	case "break", "continue", "return", "throw", "exit":
		return true
	}
	return false
}

// note sees whether a try has moved anything so far: it may stop at any
// statement, so every state it passed through goes on after it. A loop's body is
// read in the state it starts in, and what goes on after it is where it ends.
func (p *psReader) note(c *psBranches) {
	if !c.touch || (c.over || c.once) && !c.canLeave() {
		return
	}
	if s := p.snap(); !s.same(c.s0) {
		c.changed = true
		if n := len(c.outs); n == 0 || !c.outs[n-1].same(s) {
			c.outs = append(c.outs, s) // a state it passed through: the block may stop there
		}
	}
}

// nextBlock is called at the first statement of another block of the chain c.
func (p *psReader) nextBlock(c *psBranches, cd psCond) {
	end := p.snap()
	if c.started {
		c.outs = append(c.outs, end)
		c.endDiff = c.endDiff || !end.same(c.s0)
	}
	p.note(c)
	if cd.els {
		c.exh = true
	}
	c.block, c.started = cd.id, true
	if c.touch {
		if c.changed {
			p.merge(append(slices.Clone(c.outs), c.s0)) // a catch, a finally: the try may have stopped anywhere
		}
		return
	}
	p.restore(c.s0) // an if: the condition before was false
}

// joinTo ends the chains from the n-th on, innermost first.
func (p *psReader) joinTo(n int) {
	for len(p.chains) > n {
		c := p.chains[len(p.chains)-1]
		p.chains = p.chains[:len(p.chains)-1]
		if c.cur != p.cur {
			continue // read in a job's state, which is gone
		}
		if c.started {
			end := p.snap()
			c.outs = append(c.outs, end)
			c.endDiff = c.endDiff || !end.same(c.s0)
		}
		p.note(c)
		if c.over {
			// A loop, a switch, a trap: the state is the start or where a lap ended,
			// and where it ended is not where the next lap or arm was read. One that
			// may be left partway also goes on from the states it passed through.
			if c.endDiff {
				p.res.over = true
			}
			if c.endDiff || c.changed {
				p.merge(append(c.outs, c.s0))
			}
			continue
		}
		if c.touch {
			if c.changed {
				p.merge(append(c.outs, c.s0))
			}
			continue
		}
		states := c.outs
		if !c.exh {
			states = append(states, c.s0)
		}
		p.merge(states)
	}
}

// merge makes the state the join of states: where they agree it is that state,
// where they do not it is not known, and a relative path there asks.
func (p *psReader) merge(states []psSnap) {
	if len(states) == 0 {
		return
	}
	dirs, nets, stks := true, true, true
	var lost, sess, param bool
	for _, s := range states {
		dirs = dirs && s.sameDir(states[0])
		nets = nets && s.net == states[0].net && s.netOK == states[0].netOK && s.netMissing == states[0].netMissing
		stks = stks && sameStacks(s.stk, states[0].stk)
		lost, sess, param = lost || s.dirLost, sess || s.dirSess, param || s.dirParam
	}
	if dirs && nets && stks {
		p.restore(states[0])
		for _, s := range states[1:] {
			p.stk.defExists = p.stk.defExists || s.stk.defExists
			p.stk.pushedU = p.stk.pushedU || s.stk.pushedU
			p.stk.pushedN = p.stk.pushedN || s.stk.pushedN
			p.stk.curKnown = p.stk.curKnown && s.stk.curKnown
		}
		return
	}
	if !dirs {
		p.dirOK, p.dirMissing, p.loc = false, true, ""
		p.dirLost, p.dirSess, p.dirParam = lost, sess, param
	}
	if !nets {
		p.netOK, p.netMissing = false, true
	}
	if !stks {
		p.stk.unk = true
	}
}
