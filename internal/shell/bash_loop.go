package shell

// A loop's next pass reads what this one set (D116, #195), and a heredoc's body
// is expanded when its command runs, not at the end of the line (#204). Both are
// about reading a variable in the state of another moment than the one the
// parser is at.
//
// Loop. `X=a; for i in 1 2; do echo > $X/f; X=b; done` writes a/f and then b/f:
// the body is read once, with X as it is on the first pass. The parser notes
// each read of a known variable inside a loop (noteRead) and, at each change to
// a name (noteChange), whether it was read since a loop that is still open
// began: that loop's next pass reads the new value. The read is found by a
// binary search of the open loops, which are in the order they began, so the
// innermost loop that began before the read is marked stale, and a stale loop
// marks the one around it as it closes (closeLoop). A loop closed stale that
// wrote anything asks (Result.Over) and counts one unknown target: the pass it
// did not read may write elsewhere. A loop that reassigns a name before it reads
// it, or reads a name no pass changes, is not stale, so a loop that does not
// reassign keeps its exact targets. The work is a few steps for each read, each
// change and each loop, however they nest.

// loopRec is a loop that is open: the number of its first read, the targets it
// had written and the unknown ones when it began, and whether a name it read
// was changed after, in it.
type loopRec struct {
	start          int
	wrote, unknown int
	stale          bool
}

// openLoop notes that the frame just pushed is a loop.
func (p *parser) openLoop() {
	r := p.res
	r.clock++
	r.loops = append(r.loops, loopRec{start: r.clock, wrote: r.wrote, unknown: r.unknown})
	p.frames[len(p.frames)-1].loop = true
}

// closeLoop ends the innermost loop.
func (p *parser) closeLoop() {
	r := p.res
	n := len(r.loops)
	if n == 0 {
		return
	}
	rec := r.loops[n-1]
	r.loops = r.loops[:n-1]
	r.loopWork++
	if !rec.stale {
		return
	}
	if n > 1 {
		r.loops[n-2].stale = true // what the next pass of this reads, the next pass of the one around reads too
	}
	if r.muted > 0 {
		return // a function body being read where it is defined: read again at each call
	}
	if r.wrote > rec.wrote || r.unknown > rec.unknown {
		r.over = true
		if r.unknown == rec.unknown {
			r.unknown++ // the pass not read: one target stele did not see, as a word it cannot resolve
		}
	}
}

// A variable counts as read when a word that holds its value is used as a path,
// a folder, a script or the value of an assignment, not when it is only an
// argument of a command that writes nothing with it: `i=0; while [ $i -lt 3 ];
// do echo x >> log; i=$((i+1)); done` reads i in a test, which no target holds,
// and is read in full.

// dep notes that the value of the known variable name went into w.
func (p *parser) dep(w *word, name string) {
	if len(p.res.loops) == 0 || p.res.muted > 0 || p.isLocal(name) {
		return
	}
	w.deps = append(w.deps, name)
}

// useDeps notes the reads of the variables w holds.
func (p *parser) useDeps(w word) {
	for _, n := range w.deps {
		p.noteRead(n)
	}
}

// isLocal reports whether name is a variable the function being read declared
// local: a change to it is not one the loop around the call reads.
func (p *parser) isLocal(name string) bool {
	l := len(p.fnScopes)
	return l > 0 && p.fnScopes[l-1].seen[name]
}

// noteRead notes that the value of the known variable name was used, in a loop.
func (p *parser) noteRead(name string) {
	r := p.res
	if len(r.loops) == 0 || r.muted > 0 || p.isLocal(name) {
		return
	}
	r.clock++
	r.loopWork++
	if r.readAt == nil {
		r.readAt = map[string]int{}
	}
	r.readAt[name] = r.clock
	r.lastRead = r.clock
}

// noteChange notes that variable name was set, changed or made unknown.
func (p *parser) noteChange(name string) {
	r := p.res
	r.gen++
	if len(r.loops) == 0 || r.muted > 0 || r.quiet > 0 || p.isLocal(name) {
		return
	}
	r.loopWork++
	if t, ok := r.readAt[name]; ok {
		r.stale(t)
	}
}

// noteChangeAll is noteChange for every variable at once: a source, an unset of
// a name that is not known, an eval stele cannot read.
func (p *parser) noteChangeAll() {
	r := p.res
	r.gen++
	if len(r.loops) == 0 || r.muted > 0 || r.quiet > 0 || r.lastRead == 0 {
		return
	}
	r.loopWork++
	r.stale(r.lastRead)
}

// stale marks the innermost loop that was open when the read numbered t was
// made, which is the last one that began at or before it.
func (r *results) stale(t int) {
	lo, hi := 0, len(r.loops)
	for lo < hi {
		r.loopWork++
		mid := int(uint(lo+hi) >> 1)
		if r.loops[mid].start <= t {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo > 0 {
		r.loops[lo-1].stale = true
	}
}

// A heredoc's body is expanded when its command runs, with the variables and
// the folder it has then (#204). The folder is kept with the heredoc, and read
// in. The variables are not copied, which a heredoc for each of many variables
// would make quadratic: results.gen counts the changes to the variables, the
// functions and the arguments, and when it is not the number it was when the
// command began, the body is read to find its end and its targets are dropped
// (dropStart, dropEnd): what it wrote is not known, so a body that wrote
// something asks. A body with nothing to write, or none that is expanded, costs
// nothing more.

// dropSnap is the state before a heredoc's body is read in a state that is not
// its own.
type dropSnap struct {
	out, wrote, unknown, touches int
	touchFull, over              bool
}

// dropStart notes the state before such a body is read.
func (p *parser) dropStart() dropSnap {
	r := p.res
	return dropSnap{len(r.out), r.wrote, r.unknown, len(r.touches), r.touchFull, r.over}
}

// dropEnd throws away what the body added, and asks if it added anything: the
// targets, an unknown one, or a reason to ask.
func (p *parser) dropEnd(s dropSnap) {
	r := p.res
	found := len(r.out) > s.out || r.wrote > s.wrote || r.unknown > s.unknown || r.over && !s.over
	n := min(s.out, len(r.out))
	for _, t := range r.out[n:] {
		delete(r.seen, t.Path)
	}
	r.dropWork += 1 + len(r.out) - n
	r.out = r.out[:n]
	r.wrote, r.unknown = s.wrote, s.unknown
	r.touches = r.touches[:min(s.touches, len(r.touches))]
	r.touchFull = s.touchFull
	if found {
		r.over = true
		r.unknown++
	}
}
