package shell

import (
	"slices"
	"strings"
)

// A cd after && or || may not have run when the list ends (D110, #256):
// `mkdir -p build && cd build`, then a newline and `cmake .. > log`. The
// commands after it run in the old folder or the new one, and stele cannot
// tell which, so a relative target is placed under each, as a copy's
// destination is taken both ways (D104): a rule on either path applies.
// parser.alts holds the folders besides p.dir. When one is not known, or there
// are more than maxCands, the folder is lost, as after a cd that failed
// (D109): a relative path, $PWD or a glob after it sets Result.Over, which asks.

// maxCands caps the folders a command may be in at once, p.dir and p.alts
// together: each conditional cd in a row can double them, and each folder
// costs a run of every later command.
const maxCands = 4

// maybeMoved is called as an && or || list ends with a cd in it, f being the
// frame of the list: where the commands after it run is where it started, or
// where it went.
func (p *parser) maybeMoved(f *frame) {
	if p.missing() {
		return // already not known: a cd that failed (D109)
	}
	if !p.dirOK || !f.dirOK {
		p.lost() // a folder that is not known: ask, never leave it unknown alone
		return
	}
	p.setCands(append(p.cands(), f.cands()...))
}

// cands are the folders the commands may be in, p.dir first.
func (p *parser) cands() []string {
	return append([]string{p.dir}, p.alts...)
}

func (f *frame) cands() []string {
	return append([]string{f.dir}, f.alts...)
}

// setCands makes ds, each once, the folders the commands may be in, the first
// being p.dir; past maxCands they are lost.
func (p *parser) setCands(ds []string) {
	var out []string
	for _, d := range ds {
		if !hasDir(out, d) {
			out = append(out, d)
		}
	}
	if len(out) > maxCands {
		p.lost()
		return
	}
	p.dir, p.dirOK, p.alts, p.old, p.stk = out[0], true, nil, oldDir{}, nil
	if len(out) > 1 {
		p.alts = out[1:]
	}
}

func hasDir(ds []string, d string) bool {
	for _, e := range ds {
		if e == d || windows && strings.EqualFold(e, d) {
			return true
		}
	}
	return false
}

// finishEach is finish for a command that may run in more than one folder: it
// is read in each, so a target is placed under each. A cd, or an eval of one,
// moves every folder, and the folders it ends in are the ones after it.
func (p *parser) finishEach(c *command, inPipe bool) {
	from := p.cands()
	base := p.flow
	var to, went []string
	var failed *cdFlow
	for _, d := range from {
		p.dir, p.dirOK, p.alts, p.flow = d, true, nil, base
		p.finishIn(c, inPipe)
		if !p.dirOK {
			p.lost() // a cd that went nowhere known, or a popd
			return
		}
		to = append(to, p.cands()...)
		if p.flow.failed && !base.failed { // a cd that failed in this folder (D109)
			f := p.flow
			failed = &f
		} else {
			went = append(went, p.cands()...)
		}
	}
	p.flow = base
	if failed != nil {
		p.flow = *failed
		if len(went) > 0 {
			// It failed in some folders and not others: after an exit only
			// the others go on.
			p.flow.split, p.flow.went = true, slices.Clone(went)
		}
	}
	p.setCands(to)
}

// redirEach is redirTarget for a group's own redirection, which is read when
// the group ends, in the folders the group began in: each of them (D110).
func (p *parser) redirEach(t token) {
	if len(p.alts) == 0 || !p.dirOK {
		p.redirTarget(t)
		return
	}
	dir, alts := p.dir, p.alts
	for _, d := range append([]string{dir}, alts...) {
		p.dir, p.alts = d, nil
		p.redirTarget(t)
	}
	p.dir, p.alts = dir, alts
}
