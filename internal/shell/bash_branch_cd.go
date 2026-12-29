package shell

import "slices"

// A cd in a branch that may not run (D111, #253): if, elif, else, a case arm,
// the body of a loop. `if [ -d sub ]; then cd sub; fi; echo > f` ends in the
// old folder or in sub, and stele cannot tell which, so the commands after it
// are placed under each, as after a cd in an && list (D110). The folders after
// the construct are the ones its branches ended in, plus the one where no
// branch ran when there may be none; past maxCands, or when one is not known,
// the folder is lost and a relative target asks.
//
// A frame is marked cd when a cd ran in it (moved). It then keeps in outs the
// folders each branch ended in, as the branch ends (else, elif, ;;), and at its
// end they are joined (joined).

// dstate is a place the commands may be in: the folders, and whether they are known.
type dstate struct {
	dir  string
	ok   bool
	alts []string
}

// closeCompound closes the frame at, an if, a loop or a case, and puts a
// redirection written after it at where the frame began, as for a group:
// bash opens it before the body runs. One that began after a | ran in a
// subshell, unless lastpipe may run it here (D128).
func (p *parser) closeCompound(at, base int) {
	if at <= base {
		return
	}
	f := p.frames[at-1]
	p.closeTo(at, base)
	p.cgen, p.cgenOn = f.gen, true // its heredoc is expanded where it began (D122)
	if f.pipedIn && !p.res.lastpipe {
		p.asSubshell(&f)
		return
	}
	p.ended = &f // a | after it runs it in a subshell
	if f.cd || p.redirFollows() {
		p.readAtStart(&f)
	}
}

// fallsInto is called at ;;, ;& or ;;& of the case at: after the last two the
// next arm may run in the folder this one ended in as well as in the one the
// case began in.
func (p *parser) fallsInto(op string, at, base int) {
	end, eok := p.here()
	p.branch(at, base, false)
	if op == ";;" || at <= base || !p.frames[at-1].cd {
		return
	}
	f := &p.frames[at-1]
	from, fok := f.origin()
	if !eok || !fok {
		p.lost()
		return
	}
	p.setCands(append(slices.Clone(from), end...))
}

// here is where the commands are now: the folders, and whether they are known.
func (p *parser) here() ([]string, bool) {
	if !p.dirOK {
		return nil, false
	}
	return p.cands(), true
}

// start is where the frame began, or where a branch of it that is not taken
// goes on.
func (f *frame) origin() ([]string, bool) {
	if !f.dirOK {
		return nil, false
	}
	return f.cands(), true
}

// take notes the folders a branch ended in.
func (f *frame) take(ds []string, ok bool) {
	if !ok {
		f.bad = true
		return
	}
	f.outs = append(f.outs, ds...)
}

// enter makes ds the folders the commands are in, or none known.
func (p *parser) enter(ds []string, ok bool) {
	if !ok || len(ds) == 0 {
		p.lost()
		return
	}
	p.setCands(ds)
}

// thenAt is called at then: the condition of the if at (an index plus one) has
// run, and may have moved. The branch starts where it ended, and a branch not
// taken goes on from the folders before or after it.
func (p *parser) thenAt(at, base int) {
	if at <= base {
		return
	}
	for len(p.frames) > at {
		p.pop()
	}
	f := &p.frames[at-1]
	if !f.cd {
		return
	}
	from, fok := f.origin()
	here, hok := p.here()
	if !fok || !hok {
		f.dir, f.dirOK, f.alts = missingDir, false, nil
		return
	}
	all := dedup(append(slices.Clone(from), here...))
	f.dir, f.dirOK, f.alts = all[0], true, all[1:]
}

// endBranch is called at else, elif or ;; of frame f: the branch that ends
// notes where it ended, unless it left the construct, and the next one starts
// where the frame's branches that were not taken go on.
func (p *parser) endBranch(f *frame, last bool) {
	if f.kind != kCase || f.armOpen {
		if !f.dead {
			f.take(p.here())
		}
	}
	f.dead, f.armOpen = false, false
	if last {
		f.hasElse = true
	}
	if f.cd {
		p.enter(f.origin())
	}
}

// joined is called when frame f, with a cd in it, ends: the folders are the
// ones its branches ended in.
func (p *parser) joined(f *frame) {
	if f.kind == kSub {
		p.dirOK = false // a subshell's cd stays in it, and the list restores the folder
		return
	}
	start, sok := f.origin()
	end, eok := p.here()
	switch f.kind {
	case kIf:
		if !f.dead {
			f.take(end, eok)
		}
		if !f.hasElse {
			f.take(start, sok)
		}
	case kCase:
		if f.armOpen && !f.dead {
			f.take(end, eok)
		}
		if !f.dflt {
			f.take(start, sok)
		}
	default: // a loop, which may run its body no time or more than once
		if !f.dead {
			f.take(end, eok)
		}
		f.take(start, sok)
		// The folders the body began in again were not the ones it was read in:
		// asked about unless it went to the same folders, or only to full paths
		// and nothing but its first lap is read in another folder than it ends in.
		if f.iter || !f.dead && !(sok && eok && sameDirs(start, end)) {
			p.res.over = true
		}
	}
	if f.bad || len(f.outs) == 0 && !sok {
		p.lost()
	} else if len(f.outs) == 0 {
		p.enter(start, true)
	} else {
		p.setCands(f.outs)
	}
	p.moved() // it may itself be in a branch that may not run
}

// leaves is called for exit, return, break and continue: the branch it is in
// does not go on to the end of its construct. A break or continue notes the
// folders it leaves in, in the innermost loop.
func (p *parser) leaves(what string) {
	if what == "return" && len(p.bodies) == 0 {
		return
	}
	// The branch is the innermost frame that is not a group.
	for i := len(p.frames) - 1; i >= 0; i-- {
		f := &p.frames[i]
		if f.kind == kGroup {
			continue
		}
		if f.kind == kIf || f.kind == kCase || f.kind == kLoop || f.kind == kBody && !f.fn {
			f.dead = true
		}
		break
	}
	if what != "break" && what != "continue" && what != "return" {
		return
	}
	for i := len(p.frames) - 1; i >= 0; i-- {
		f := &p.frames[i]
		if f.kind == kBody && f.fn && p.res.muted == 0 {
			return // a function's own: a break or continue does not reach the loop of the caller
		}
		if f.kind != kLoop && !(f.kind == kBody && !f.fn) {
			continue
		}
		here, ok := p.here()
		if what != "return" {
			f.take(here, ok)
		}
		if start, sok := f.origin(); !(ok && sok && sameDirs(here, start)) {
			f.iter = true // read after the folder changed: the next lap, or the code after, is in another one
		}
		return
	}
}

func dedup(ds []string) []string {
	var out []string
	for _, d := range ds {
		if !hasDir(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// sameDirs reports whether a and b hold the same folders.
func sameDirs(a, b []string) bool {
	for _, d := range a {
		if !hasDir(b, d) {
			return false
		}
	}
	for _, d := range b {
		if !hasDir(a, d) {
			return false
		}
	}
	return true
}
