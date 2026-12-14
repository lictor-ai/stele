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

// cd reads a cd or pushd, and reports whether it named a relative folder.
func (p *parser) cd(pushd bool, args []word) bool {
	rel := true
	if a := operands(args, nil); len(a) == 1 {
		t := a[0].text
		rel = !(t != "" && (t[0] == '/' || t[0] == '~' || windows && (t[0] == '\\' || len(t) >= 2 && letter(t[0]) && t[1] == ':')))
	}
	p.cdTo(pushd, args)
	return rel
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
		if f.iter || f.rel && !f.dead && !(sok && eok && sameDirs(start, end)) {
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
	p.moved(f.rel) // it may itself be in a branch that may not run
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
	if what != "break" && what != "continue" {
		return
	}
	for i := len(p.frames) - 1; i >= 0; i-- {
		f := &p.frames[i]
		if f.kind != kLoop && !(f.kind == kBody && !f.fn) {
			continue
		}
		here, ok := p.here()
		f.take(here, ok)
		if start, sok := f.origin(); what == "continue" && !(ok && sok && sameDirs(here, start)) {
			f.iter = true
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
