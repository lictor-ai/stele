package shell

import "strings"

// A list followed by & runs entirely in a subshell (D114, #257, #199): in
// `cd a && b &` the cd, like an assignment, a function it defines or a pushd,
// is not made in the shell that goes on. The parser notes the state where each
// list starts (listMark) and puts it back at the &; what the list writes is
// placed before that, in the folder the list is in.

// listMark is the state where the list being read started: the folders, the
// stack and cd - (D113), a cd that failed (D109), and how far the log of
// changes to variables and functions had got.
type listMark struct {
	dir    string
	dirOK  bool
	alts   []string
	old    oldDir
	stk    []stkEnt
	flow   cdFlow
	undoAt int
	aq     int // the aliases waiting for a line's end (D121)
}

// markList notes the state as a list starts. A list that no other list holds
// open can never be put back to an earlier mark, so the log is cut there.
func (p *parser) markList() {
	if p.res.lists == 1 && len(p.frames) == 0 {
		p.res.undo = p.res.undo[:0]
	}
	p.mk = listMark{p.dir, p.dirOK, p.alts, p.old, p.stk, p.flow, len(p.res.undo), len(p.res.aliasQ)}
}

// background puts the state back to where the list that ends in & started: it
// ran in a subshell.
func (p *parser) background() {
	m := p.mk
	p.subTraps(m.undoAt) // what it set runs where it ends: read there (D121)
	p.res.aliasQ = p.res.aliasQ[:min(m.aq, len(p.res.aliasQ))]
	p.dir, p.dirOK, p.alts, p.old, p.stk, p.flow = m.dir, m.dirOK, m.alts, m.old, m.stk, m.flow
	p.res.rollback(m.undoAt)
}

// maxUndoWork bounds the variables copied into the log by clears, and so put
// back by the & that follows them, in all.
const maxUndoWork = 1 << 17

// The kinds of change the log holds.
const (
	uVar   = iota // a variable set or removed
	uDyn          // a variable made unknown, or known again
	uClear        // every variable removed: saved holds them
	uFn           // a function defined
	uBody         // the text of a function's body set (D115)
	uAny          // fnsAny set (D115)
	uTrap         // the EXIT trap set; name is the one before it
	uTrapRead     // a uTrap read where its subshell ended: put back as it was, and no ask (D121)
	uSig          // a trap for another signal set: n is the length of results.sigTraps before it
	uSigRead      // a uSig that was read where its subshell ended
	uTouch        // a prefix-assigned variable noted as kept: val is not used, n is the count before
)

// undo is one change to the variables or the functions, with what it replaced.
type undo struct {
	kind  int
	name  string
	val   string
	had   bool
	flag  bool
	vars  map[string]string
	dyn   map[string]bool
	saved map[string]string
	fn    *fnDef // uBody: the definition it replaced, if any
	n     int    // uTouch: the count before
}

// rollback undoes the changes made since the log was n long.
func (r *results) rollback(n int) {
	n = min(n, len(r.undo))
	if n < len(r.undo) {
		r.gen++ // variables or functions are not as they were
	}
	for i := len(r.undo) - 1; i >= n; i-- {
		u := r.undo[i]
		switch u.kind {
		case uVar:
			if u.had {
				u.vars[u.name] = u.val
			} else {
				delete(u.vars, u.name)
			}
		case uDyn:
			if u.had {
				u.dyn[u.name] = u.flag
			} else {
				delete(u.dyn, u.name)
			}
		case uClear:
			clear(u.vars)
			for k, v := range u.saved {
				u.vars[k] = v
			}
		case uFn:
			delete(r.fns, u.name)
		case uTrap:
			r.exitTrap = u.name
			r.over = true // it was set where stele does not follow: in a subshell, a pipeline or the background
		case uTrapRead:
			r.exitTrap = u.name
		case uSig:
			r.sigTraps = r.sigTraps[:min(u.n, len(r.sigTraps))]
			r.over = true
		case uTouch:
			if u.n == 0 {
				delete(r.touched, u.name)
			} else {
				r.touched[u.name] = u.n
			}
		case uAny:
			r.fnsAny = false
		case uBody:
			if u.fn == nil {
				delete(r.bodies, u.name)
			} else {
				r.bodies[u.name] = u.fn
			}
		}
	}
	r.undo = r.undo[:n]
}

// setVar makes name known, as value.
func (p *parser) setVar(name, value string) {
	old, had := p.vars[name]
	p.res.undo = append(p.res.undo, undo{kind: uVar, name: name, val: old, had: had, vars: p.vars})
	p.vars[name] = value
	if !had || old != value {
		p.noteChange(name)
	}
}

// delVar removes name from the known variables.
func (p *parser) delVar(name string) {
	if old, had := p.vars[name]; had {
		p.res.undo = append(p.res.undo, undo{kind: uVar, name: name, val: old, had: true, vars: p.vars})
		delete(p.vars, name)
		p.noteChange(name)
	}
}

// setDyn marks name unknown, or known again when on is false.
func (p *parser) setDyn(name string, on bool) {
	if name != "" && name[0] != numeric[0] && p.dyn[numeric+name] {
		p.setDyn(numeric+name, false) // what it was set from is no longer what it holds
	}
	old, had := p.dyn[name]
	if had == on && (!on || old) {
		return // already as it is
	}
	p.res.undo = append(p.res.undo, undo{kind: uDyn, name: name, flag: old, had: had, dyn: p.dyn})
	if on {
		p.dyn[name] = true
	} else {
		delete(p.dyn, name)
	}
	if name == allVars || name == sourced {
		p.noteChangeAll()
	} else {
		p.noteChange(name)
	}
}

// clearVars removes every known variable, but keep when it is a name.
func (p *parser) clearVars(keep string) {
	if len(p.vars) == 0 {
		return
	}
	p.noteChangeAll()
	for k := range p.vars {
		if name, isArr := strings.CutPrefix(k, arrKey); isArr {
			p.setDyn(goneArr+name, true) // after source and the like, an array stele lost (D128)
		}
	}
	home, ok := p.vars[keep]
	// Saving the variables costs one for each, and so does putting them back at
	// a &, which may then be followed by another clear: the work of all of them is
	// bounded. Past it the clear is not logged, so a & does not put the variables
	// back, and the command asks.
	if p.res.undoWork += len(p.vars); p.res.undoWork > maxUndoWork {
		p.res.over = true
		clear(p.vars)
		if ok && keep != "" {
			p.vars[keep] = home
		}
		return
	}
	saved := make(map[string]string, len(p.vars))
	for k, v := range p.vars {
		saved[k] = v
	}
	p.res.undo = append(p.res.undo, undo{kind: uClear, vars: p.vars, saved: saved})
	clear(p.vars)
	if ok && keep != "" {
		p.vars[keep] = home
	}
}

// chdirOpt reads an option of env or sudo that sets the folder the command
// runs in: -C and --chdir for env, -D and --chdir for sudo (#259), as a word of
// its own or with its value attached. It reports the folder, how many words of
// rest it took, and whether the option was one. takes are the options of the
// wrapper that take a value.
func chdirOpt(wrapper string, opt word, rest []word, takes map[string]bool) (dir word, used int, ok bool) {
	if wrapper != "env" && wrapper != "sudo" {
		return word{}, 0, false
	}
	short := "-C"
	if wrapper == "sudo" {
		short = "-D"
	}
	t := opt.text
	value := func(attached string, hasAttached bool) (word, int, bool) {
		switch {
		case hasAttached:
			if opt.dynamic || opt.glob || opt.split || strings.HasPrefix(attached, "~") {
				return word{dynamic: true}, 0, true
			}
			return word{raw: attached, text: attached}, 0, true
		case len(rest) > 0:
			return rest[0], 1, true
		}
		return word{}, 0, false // an option with no value: the command fails
	}
	switch {
	case strings.HasPrefix(t, "--"):
		// getopt takes any prefix of a long option that no other one shares.
		n, v, has := strings.Cut(t[2:], "=")
		if n != "" && strings.HasPrefix("chdir", n) {
			return value(v, has)
		}
	case len(t) > 1:
		// A cluster of short options: the first that takes a value takes the
		// rest of the word, or the next word.
		for j := 1; j < len(t); j++ {
			key := "-" + t[j:j+1]
			if !takes[key] {
				continue
			}
			if key == short {
				return value(t[j+1:], j+1 < len(t))
			}
			return word{}, 0, false // another option's value, not a folder
		}
	}
	return word{}, 0, false
}

// chdirInner moves the folder to where env -C or sudo -D runs its command, one
// folder after another, each from the one before. A folder stele cannot name
// is not known, as after a cd to one (D113): a relative path in the command
// asks. The caller puts the folder back.
func (p *parser) chdirInner(dirs []word) {
	for _, w := range dirs {
		to, ok := "", false
		if !w.dynamic && !w.glob {
			p.quiet = true
			to, ok = p.resolve(w)
			p.quiet = false
		}
		if ok {
			p.dir, p.dirOK, p.alts = to, true, nil
		} else {
			p.dir, p.dirOK, p.alts = missingDir, false, nil
		}
	}
}

// chrootOpt reads sudo's -R and --chroot: the root folder the command runs in
// (D119). It reports the folder and how many words of rest it took, as
// chdirOpt does for -D.
func chrootOpt(opt word, rest []word, takes map[string]bool) (dir word, used int, ok bool) {
	return valueOpt(opt, rest, takes, "-R", "chroot", 3)
}

// valueOpt reads the option short, or long (a prefix of at least minLong
// letters), that takes a value: attached, or in the next word of rest, as for
// chdirOpt. A value stele cannot name is a dynamic word. Another option's
// value is not this one's: not ok.
func valueOpt(opt word, rest []word, takes map[string]bool, short, long string, minLong int) (dir word, used int, ok bool) {
	t := opt.text
	value := func(attached string, hasAttached bool) (word, int, bool) {
		switch {
		case hasAttached:
			if opt.dynamic || opt.glob || opt.split || opt.braced || strings.HasPrefix(attached, "~") {
				return word{dynamic: true}, 0, true
			}
			return word{raw: attached, text: attached}, 0, true
		case len(rest) > 0:
			return rest[0], 1, true
		}
		return word{dynamic: true}, 0, true // no value: the command fails; not a name stele has
	}
	switch {
	case strings.HasPrefix(t, "--"):
		n, v, has := strings.Cut(t[2:], "=")
		if len(n) >= minLong && strings.HasPrefix(long, n) {
			return value(v, has)
		}
	case len(t) > 1:
		for j := 1; j < len(t); j++ {
			key := "-" + t[j:j+1]
			if !takes[key] {
				continue
			}
			if key == short {
				return value(t[j+1:], j+1 < len(t))
			}
			return word{}, 0, false
		}
	}
	return word{}, 0, false
}

// editOpt reports whether the sudo option opt is -e or --edit: sudo edits the
// files that follow, which it writes.
func editOpt(opt string, takes map[string]bool) bool {
	if strings.HasPrefix(opt, "--") {
		n, _, _ := strings.Cut(opt[2:], "=")
		return len(n) >= 2 && strings.HasPrefix("edit", n)
	}
	for j := 1; j < len(opt); j++ {
		switch {
		case opt[j] == 'e':
			return true
		case takes["-"+opt[j:j+1]]:
			return false
		}
	}
	return false
}
