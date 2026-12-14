package shell

import (
	"slices"
	"strings"
)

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
}

// psClosed is the last block that may not run to close.
type psClosed struct {
	valid bool
	depth int
	cond  psCond
}

// classify says whether the block opened after the words toks may not run, or
// runs more than once.
func (l *psLexer) classify(toks []psTok) (psCond, bool) {
	h := 0
	for i, t := range toks {
		if t.kind == psWordK && !t.quoted && psAssign[t.text] {
			h = i + 1 // $x = if ($c) { … }
			break
		}
	}
	if h >= len(toks) {
		return psCond{}, false
	}
	t := toks[h]
	if t.kind != psWordK || t.quoted || t.dynamic {
		return psCond{}, false
	}
	var c psCond
	cont := false
	switch w := strings.ToLower(t.text); {
	case w == "if":
	case w == "elseif":
		cont = true
	case w == "else":
		cont, c.els = true, true
	case w == "try":
		c.touch = true
	case w == "catch", w == "finally":
		cont, c.touch = true, true
	case w == "while", w == "for", w == "foreach", w == "until", w == "do", w == "switch", w == "trap",
		w == "foreach-object", w == "where-object", w == "%", w == "?", w == "where":
		c.touch, c.over = true, true
	case t.param:
		c.touch, c.over = true, true // ForEach-Object -Begin {…} -Process {…}
	default:
		return psCond{}, false
	}
	l.seq++
	c.id = l.seq
	if cont && l.closed.valid && l.closed.depth == l.depth && l.closed.cond.touch == c.touch {
		c.chain = l.closed.cond.chain
		c.over = l.closed.cond.over
	} else {
		l.seq++
		c.chain = l.seq
	}
	l.closed.valid = false
	return c, true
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
}

func (p *psReader) snap() psSnap {
	return psSnap{p.dir, p.loc, p.net, p.dirOK, p.dirLost, p.dirMissing, p.dirSess, p.dirParam, p.netOK, p.netMissing, cloneStacks(p.stk)}
}

func (p *psReader) restore(s psSnap) {
	p.dir, p.loc, p.net, p.dirOK, p.dirLost, p.dirMissing, p.dirSess, p.dirParam, p.netOK, p.netMissing = s.dir, s.loc, s.net, s.dirOK, s.dirLost, s.dirMissing, s.dirSess, s.dirParam, s.netOK, s.netMissing
	p.stk = cloneStacks(s.stk)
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
	return a.cur == b.cur && a.base == b.base && a.unk == b.unk && a.defExists == b.defExists &&
		a.pushedU == b.pushedU && a.pushedN == b.pushedN && a.curKnown == b.curKnown
}

// sameDir and the like report whether two states place a relative path alike.
func (a psSnap) sameDir(b psSnap) bool {
	return a.dir == b.dir && a.loc == b.loc && a.dirOK == b.dirOK && a.dirLost == b.dirLost &&
		a.dirMissing == b.dirMissing && a.dirSess == b.dirSess && a.dirParam == b.dirParam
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
	exh       bool // an else was read: one block always runs
	s0        psSnap
	outs      []psSnap
	changed   bool
	cur       *psJob
	started   bool
}

// sync is called before a statement is read: it follows the blocks the statement
// is in, those it left, and those it entered.
func (p *psReader) sync(st psStmt) {
	n := len(st.conds)
	i := 0
	for i < n && i < len(p.chains) && p.chains[i].id == st.conds[i].chain {
		i++
	}
	keep := i
	if i == n && len(p.chains) > n && continues(st.toks) {
		keep++ // } else {: the blocks before it are one with it
	}
	p.joinTo(keep)
	for j := 0; j < n; j++ {
		cd := st.conds[j]
		if j >= len(p.chains) {
			p.chains = append(p.chains, &psBranches{id: cd.chain, block: cd.id, touch: cd.touch, over: cd.over, s0: p.snap(), cur: p.cur, started: true})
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

// note sees whether a touch chain has moved anything so far.
func (p *psReader) note(c *psBranches) {
	if !c.touch {
		return
	}
	if s := p.snap(); !s.same(c.s0) {
		if !c.changed && c.over {
			p.res.over = true // a later lap, or arm, reads its paths in another folder
		}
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
			c.outs = append(c.outs, p.snap())
		}
		p.note(c)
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
