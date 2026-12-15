package shell

import "slices"

// A cd to a folder that is not there fails and the folder stays (D109, #246).
// The reader looks at the disk as it does for PowerShell (D106). What runs
// after a failed cd depends on how it is joined to it: after && it does not,
// after ; a newline or & it does, after || it does but for an exit.

// missingDir stands for the folder when it is not known because a cd to a
// folder that is not there failed: a relative path is placed nowhere, and asks.
// It is set only with dirOK false, so no path is ever built from it.
const missingDir = "\x00missing"

// cdFlow is a cd to a folder that is not there, read and not yet followed to
// where the commands after it run. The parser keeps the folder as if it had
// succeeded, which is where what follows && runs; the folder where what
// follows ; or || runs is not known (missingDir).
type cdFlow struct {
	failed bool // a cd that fails was read, in this list
	at     int  // frames open when it was read: the list ends when they close to it
	armed  bool // a || followed it
	saved  bool // dir and ok are the folder had it succeeded, to go back to at an exit
	dir    string
	ok     bool
	depth  int      // frames open after the ||
	alts   []string // the other folders at the ||, as dir (D110)
	// went are the folders the cd went in, when it failed in some of the folders
	// the commands were in and not others: only they go on after an exit.
	went  []string
	split bool
	// pre is the folder before the cd, the one the shell is in when it fails.
	pre   string
	preOK bool
}

// missing reports whether the folder is not known because a cd failed.
// It is also the state when a cd in a && or || list, or the folders it may
// have left (D110), were not known, or too many.
func (p *parser) missing() bool { return !p.dirOK && (p.dir == missingDir || len(p.alts) > 0) }

// lost makes the folder not known, as after a failed cd.
func (p *parser) lost() {
	p.res.moves++
	p.dir, p.dirOK, p.alts, p.old, p.stk = missingDir, false, nil, oldDir{}, nil
}

// chain is called at && or || read after l frames are open: a command that
// is not the first after the first || may not be run when the cd failed, so an
// exit after it does not end the failure.
func (f *cdFlow) chain(op string, l int) {
	if f.saved && (op == "&&" || op == "||") && l == f.depth {
		f.saved = false
	}
}

// afterOp follows a failed cd across the operator op just read, which has
// pushed or popped its frame. After && the next command is skipped, so the
// folder it runs in is the one named. After || it runs in the folder before
// the cd. At ; a newline, & or ;; of the list the cd is in, what follows runs
// whether it failed or not: the folder is the one named or not.
func (p *parser) afterOp(op string) {
	f := &p.flow
	if !f.failed {
		return
	}
	switch op {
	case "||":
		if !f.armed {
			f.armed, f.saved = true, true
			f.dir, f.ok, f.alts, f.depth = p.dir, p.dirOK, p.alts, len(p.frames)
			if f.split {
				f.dir, f.alts = f.went[0], f.went[1:]
			}
		}
		p.lost()
	case ";", "&", "\n", ";;", ";&", ";;&":
		if len(p.frames) <= f.at {
			p.lost()
			p.flow = cdFlow{}
		}
	}
}

// exits is called for an exit, or a return in a function. When it is the whole
// of what follows the first ||, or in a { … } that follows it, a failed cd ends
// the command or the function, and what follows runs only after one that went:
// the folder is the one named. In an if, after && or || within the group, or
// after other commands joined to it, it may not run, and the folder stays not known.
func (p *parser) exits() {
	f := &p.flow
	if !f.saved {
		return
	}
	l := len(p.frames)
	if l == f.depth || l == f.depth+1 && p.frames[l-1].kind == kGroup {
		p.dir, p.dirOK, p.alts = f.dir, f.ok, f.alts
		if i := f.depth - 1; i >= 0 && i < len(p.frames) && p.frames[i].kind == kAndOr {
			p.frames[i].cd = false // what follows ran only after every cd in the list went (D110)
		}
		p.flow = cdFlow{}
	}
}

// cdFails reports whether a cd to to, a folder stele can place, fails because
// it is not there. As for PowerShell (D106) it looks at the disk within the
// budget of looks, past which the folder is taken as missing; it does not when
// the command could have made it (an earlier target is it, in it or above it),
// or for a network path, which it does not look at: the cd is taken to
// succeed, as before. An unplaced target before it, a sourced script and CDPATH
// do not stop the look: a folder that is not there and that no target stele
// placed made is taken as missing, which asks.
func (p *parser) cdFails(to string) bool {
	r := p.res
	if r.gaveUp() {
		return true
	}
	if networkPath(to) {
		return false
	}
	if made, removed := r.madeOrRemoved(to); made {
		return false
	} else if removed {
		return true // the command removed it, or a folder above it
	}
	is, known := r.exists(to)
	return !is || !known
}

// oldDir is the folder the last cd left and the one it went to, which is what
// cd - goes back to (OLDPWD), while the command is still where that cd put it
// and in the frame it was read in: a cd in a subshell, a group, a branch, a
// list, or in more than one folder at once does not leave it (D113).
type oldDir struct {
	from, to string
	frames   int
}

// setOld notes the cd from from, which was known when ok, to to.
func (p *parser) setOld(from string, ok bool, to string) {
	p.old = oldDir{}
	if ok && !p.flow.failed {
		p.old = oldDir{from, to, len(p.frames) + 1}
	}
}

// back is the folder cd - goes to, when it is known.
func (p *parser) back() (string, bool) {
	o := p.old
	l := len(p.frames)
	if o.frames != l+1 || o.to != p.dir || !p.dirOK || p.missing() || len(p.alts) > 0 || p.flow.failed ||
		l > 0 && p.frames[l-1].kind == kAndOr || p.setHere("OLDPWD") || p.dyn[sourced] {
		return "", false
	}
	return o.from, true
}

// stkEnt is a folder pushd pushed, with the frame depth it was read at (plus
// one, so the zero value is none). The stack is followed within the command
// (D113): a popd returns to the folder of the pushd it pairs with, in the
// same frame or in the && or || list the pushd began; one whose pushd was in
// another frame (a subshell, a branch, a function) or is not known is lost.
type stkEnt struct {
	dir    string
	frames int
}

// pushed notes the folder a pushd left, once it went somewhere: from, when it
// was known. An unknown stack, which a later popd reads as such, is none.
func (p *parser) pushed(from string, ok bool) {
	if ok && !p.flow.failed {
		p.stk = append(slices.Clone(p.stk), stkEnt{from, len(p.frames) + 1})
		return
	}
	p.stk = nil
}

// popd goes back to the folder the last pushd left, or loses the folder: a
// pop of an empty or unknown stack, or one with an option or a +N or -N, which
// bash reads from the stack's other end.
func (p *parser) popd(args []word) {
	n := len(p.stk)
	if len(args) != 0 || n == 0 || len(p.alts) > 0 || p.flow.failed || p.dyn[sourced] || p.dyn[allVars] || p.setHere("DIRSTACK") {
		p.lost()
		return
	}
	e, l := p.stk[n-1], len(p.frames)
	ok := e.frames == l+1
	if e.frames < l+1 {
		ok = true
		for _, f := range p.frames[e.frames-1 : l] {
			ok = ok && f.kind == kAndOr
		}
	}
	if !ok {
		p.lost()
		return
	}
	stk := p.stk[:n-1]
	p.dir, p.dirOK, p.alts, p.old = e.dir, true, nil, oldDir{}
	p.stk = stk
	if p.cdFails(e.dir) {
		p.flow = cdFlow{failed: true, at: len(p.frames)}
	}
}

// defines notes a function the command defines, by name.
func (r *results) defines(name string) {
	if r.fns == nil {
		r.fns = map[string]bool{}
	}
	if !r.fns[name] {
		r.undo = append(r.undo, undo{kind: uFn, name: name})
		r.gen++
	}
	r.fns[name] = true
}

// dirTilde reports whether the word starts with ~+ or ~-, as a whole or
// before a slash.
func dirTilde(raw string) bool {
	return len(raw) >= 2 && raw[0] == '~' && (raw[1] == '+' || raw[1] == '-') && (len(raw) == 2 || raw[2] == '/')
}

// stackTilde reports whether the word starts with ~+, ~-, ~N, ~+N or ~-N, as a
// whole or before a slash: $PWD, $OLDPWD or a folder of the stack, which stele
// places only for the first two, when it knows them.
func stackTilde(raw string) bool {
	if len(raw) < 2 || raw[0] != '~' {
		return false
	}
	i := 1
	if raw[i] == '+' || raw[i] == '-' {
		i++
	}
	j := i
	for j < len(raw) && raw[j] >= '0' && raw[j] <= '9' {
		j++
	}
	return (i > 1 || j > i) && (j == len(raw) || raw[j] == '/')
}
