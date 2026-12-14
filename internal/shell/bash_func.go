package shell

import (
	"slices"
	"strings"
)

// A bash function runs in the shell that calls it, with that shell's folder,
// variables and stack, not the ones where it was defined (D115, #258, #196):
// `f() { cd internal; }; f; echo > x.go` writes internal/x.go, and
// `X=a; f() { echo > $X/f; }; X=b; f` writes b/f.
//
// So a body is not read where it is defined. The parser reads it there once, to
// find its end, and throws away what that read did (the targets it added, the
// variables, the folder, the stack, the functions it defined): muteStart and
// muteEnd. The text of the body is kept. At each call the body is read again,
// in the state of the call, as if its commands stood where the call does
// (callFn): its writes are placed from the caller's folder and variables, and
// its cd, pushd, popd, assignments and definitions are the caller's from then on.
//
// What is read again is bounded: a total of maxReplay bytes (and readCost for
// each call), maxFnDepth calls inside one another, and a function is not read
// again inside itself. Past those, and for a body that was not kept, the call
// is not read: it asks (Result.Over, the writes of the body were not seen), the
// folder, the stack and cd - are lost (D113: a relative write after it asks) and
// every variable is unknown.

// maxReplay caps the bytes of function bodies read again, in all, as maxNested
// caps those of nested scripts; maxFnDepth, the calls inside one another.
const (
	maxReplay  = maxNested
	maxFnDepth = 8
)

// noBody is the number of braces no function body ends at: the entry in
// parser.bodies of a body being read again, which no } closes.
const noBody = -1 << 30

// fnDef is one definition of a function.
type fnDef struct {
	text       string // the body: between the braces, or the parentheses
	sub        bool   // a ( … ) body, which runs in a subshell
	lost       bool   // the body was not found: a call asks
	gone       bool   // unset -f: not a function
	called     bool   // a call read it again
	busy       bool   // being read again: a call inside it is not read
	positional bool   // the body reads its arguments ($@, $*, $1): what it runs on them is the call's words
	// What the body added where it was defined, which was dropped: kept for a
	// function that is never called where stele can see it (finishFns).
	targets []Target
	at      int // the number of targets there were when it began
	unknown int
}

// fnScope is a body being read again: the variables it declared local, which
// are put back when it ends.
type fnScope struct {
	base   int // frames open when it began: a declaration in a deeper one may not run
	locals []localVar
	seen   map[string]bool
}

type localVar struct {
	name        string
	val         string
	had         bool // was a known variable
	dyn, dynHad bool
	cond        bool // declared where it may not run: unknown afterwards
}

// muteSnap is the state where a function body began, put back when it ends.
type muteSnap struct {
	out, wrote, unknown, touches int
	defs                         int
	touchFull                    bool
	undoAt                       int
	dir                          string
	dirOK                        bool
	alts                         []string
	old                          oldDir
	stk                          []stkEnt
	flow                         cdFlow
}

// muteStart notes the state before a function body is read where it is
// defined: what the read does to it is thrown away at its end.
func (p *parser) muteStart() muteSnap {
	r := p.res
	r.muted++
	return muteSnap{defs: len(r.defs), out: len(r.out), wrote: r.wrote, unknown: r.unknown, touches: len(r.touches), touchFull: r.touchFull,
		undoAt: len(r.undo), dir: p.dir, dirOK: p.dirOK, alts: p.alts, old: p.old, stk: p.stk, flow: p.flow}
}

// muteEnd ends the read of the body of the function name, found where text is:
// the targets, variables, functions and folder are as they were before it, and
// the function is the one that it defines. ok is false when the text was not
// found.
func (p *parser) muteEnd(s muteSnap, name, text string, sub, ok bool) {
	r := p.res
	r.muted--
	fd := &fnDef{text: text, sub: sub, lost: !ok, unknown: r.unknown - s.unknown}
	fd.at = s.out
	fd.targets = append(fd.targets, r.out[min(s.out, len(r.out)):]...)
	for _, t := range r.out[min(s.out, len(r.out)):] {
		delete(r.seen, t.Path)
	}
	r.out = r.out[:min(s.out, len(r.out))]
	r.wrote, r.unknown = s.wrote, s.unknown
	r.touches = r.touches[:min(s.touches, len(r.touches))]
	r.touchFull = s.touchFull
	r.rollback(s.undoAt)
	r.defs = r.defs[:min(s.defs, len(r.defs))] // a function defined in the body is defined by a call
	p.dir, p.dirOK, p.alts, p.old, p.stk, p.flow = s.dir, s.dirOK, s.alts, s.old, s.stk, s.flow
	fd.positional = readsArgs(text)
	if l := len(p.frames); l > 0 && p.frames[l-1].cond > 0 {
		fd.lost = true // defined where it may not run: a call asks
	}
	if name != "" {
		r.setFn(name, fd)
	}
}

// setFn makes fd the definition of name.
func (r *results) setFn(name string, fd *fnDef) {
	if r.bodies == nil {
		r.bodies = map[string]*fnDef{}
	}
	r.undo = append(r.undo, undo{kind: uBody, name: name, fn: r.bodies[name]})
	r.bodies[name] = fd
	r.defs = append(r.defs, fd)
}

// finishFns is called when a command has been read, for the functions it
// defined from the one numbered from on. One that was not called where stele
// could see it may still be, by trap, by export -f and a shell, by a script, so
// it keeps the targets it had where it was defined, where they were, as it did
// before they were read again at each call: they are all stele can say. Its
// unknown targets stay counted.
func (r *results) finishFns(from int) {
	shift := 0
	for _, fd := range r.defs[min(from, len(r.defs)):] {
		if fd.called {
			continue
		}
		fd.called = true
		r.unknown += fd.unknown
		var add []Target
		for _, t := range fd.targets {
			if _, ok := r.seen[t.Path]; ok || slices.ContainsFunc(add, func(a Target) bool { return a.Path == t.Path }) {
				continue
			}
			if len(r.out)+len(add) >= maxTargets {
				r.over = true
				break
			}
			add = append(add, t)
		}
		if len(add) == 0 {
			continue
		}
		r.out = slices.Insert(r.out, min(fd.at+shift, len(r.out)), add...)
		shift += len(add)
		clear(r.seen)
		for i, t := range r.out {
			r.seen[t.Path] = i
		}
	}
}

// callable reports whether the command word w is a call of a function the
// command defines: written as its name, not as a path.
func (p *parser) callable(w word) (*fnDef, bool) {
	if w.dynamic || w.text == "" || !p.res.fns[w.text] {
		return nil, false
	}
	fd := p.res.bodies[w.text]
	switch {
	case fd != nil && fd.gone:
		return nil, false
	case p.res.fnsAny:
		return nil, true // unset -f of a name stele cannot read: it may be this one
	}
	return fd, true
}

// unsetFn is unset -f of the name w. It removes the function when the command
// does it here; in a branch that may not run, or a pipeline, or of a name stele
// cannot read, the function may or may not be there, so a call is not read.
func (p *parser) unsetFn(w word) {
	if w.dynamic || !w.plain() {
		p.res.fnsAny = true
		return
	}
	if !p.res.fns[w.text] {
		return
	}
	fd := &fnDef{gone: true}
	if l := len(p.frames); p.piped || l > 0 && p.frames[l-1].cond > 0 {
		fd = &fnDef{lost: true}
	}
	p.res.setFn(w.text, fd)
}

// dropDef undoes the definition of the function just read: it ran in a
// subshell, as in f() { …; } | cat.
func (p *parser) dropDef() {
	r := p.res
	n := len(r.undo)
	if n == 0 || r.undo[n-1].kind != uBody {
		return
	}
	n--
	if n > 0 && r.undo[n-1].kind == uFn && r.undo[n-1].name == r.undo[n].name {
		n--
	}
	r.rollback(n)
}

// fnLost is the state after a call that was not read: the folder, the stack and
// cd - are not known, and neither is any variable.
func (p *parser) fnLost() {
	p.lost()
	p.forgetAll()
}

// callFn reads the body of fd, called here, as if its commands stood in its
// place. A call in a pipeline or the background, and a body in parentheses,
// run in a subshell: nothing they change stays.
func (p *parser) callFn(fd *fnDef, inPipe bool) {
	r := p.res
	if r.muted > 0 {
		return // a body being defined is not read again: it is thrown away
	}
	if fd == nil || fd.lost || fd.busy || p.fnDepth >= maxFnDepth || r.replayed+len(fd.text)+readCost > maxReplay {
		if fd != nil {
			fd.called = true
		}
		r.over = true // what the body writes is not seen
		p.fnLost()
		return
	}
	fd.called = true
	r.replayed += len(fd.text) + readCost
	isolated := inPipe || fd.sub

	dir, ok, alts, old, stk, flow := p.dir, p.dirOK, p.alts, p.old, p.stk, p.flow
	undoAt := len(r.undo)
	src, i, hd, funcNext, forNext, ended, ret := p.src, p.i, p.heredocs, p.funcNext, p.forNext, p.ended, p.sawReturn
	nBodies := len(p.bodies)

	fd.busy = true
	p.fnDepth++
	p.push(kBody)
	f := &p.frames[len(p.frames)-1]
	f.fn = true
	f.cond = 0 // what it assigns stands, in the branch the call is in
	if l := len(p.frames) - 1; l > 0 {
		f.cond = p.frames[l-1].cond
	}
	p.bodies = append(p.bodies, body{braces: noBody})
	p.fnScopes = append(p.fnScopes, fnScope{base: len(p.frames)})
	p.src, p.i, p.heredocs, p.funcNext, p.forNext, p.ended, p.sawReturn = fd.text, 0, nil, false, false, nil, false
	p.list("")
	returned := p.sawReturn
	changed := len(r.undo) > undoAt || p.dir != dir || p.dirOK != ok || !slices.Equal(p.alts, alts) || p.old != old || !slices.Equal(p.stk, stk)
	failed := p.err
	p.src, p.i, p.heredocs, p.funcNext, p.forNext, p.ended, p.sawReturn = src, i, hd, funcNext, forNext, ended, ret
	p.err = false
	p.pop()
	p.bodies = p.bodies[:nBodies]
	sc := p.fnScopes[len(p.fnScopes)-1]
	p.fnScopes = p.fnScopes[:len(p.fnScopes)-1]
	p.fnDepth--
	fd.busy = false

	p.putLocals(sc)
	if isolated {
		p.dir, p.dirOK, p.alts, p.old, p.stk, p.flow = dir, ok, alts, old, stk, flow
		r.rollback(undoAt)
		if failed {
			r.over = true
		}
		return
	}
	switch {
	case failed:
		r.over = true // the body could not be read whole
		p.fnLost()
	case returned && changed:
		// A return ends the body where it is: what ran after the commands read
		// before it is not known, so what they changed is not either.
		p.lost()
		end := len(r.undo)
		for _, u := range r.undo[min(undoAt, end):end] {
			switch u.kind {
			case uVar, uDyn:
				p.forget(u.name)
			case uClear:
				p.forgetAll()
			}
		}
	}
}

// noteLocal is called for a name local, or declare in a function, declares: it
// is put back when the function ends.
func (p *parser) noteLocal(n string) {
	l := len(p.fnScopes)
	if l == 0 || p.res.muted > 0 {
		return
	}
	sc := &p.fnScopes[l-1]
	if sc.seen[n] {
		return
	}
	if sc.seen == nil {
		sc.seen = map[string]bool{}
	}
	sc.seen[n] = true
	v, had := p.vars[n]
	d, dh := p.dyn[n]
	sc.locals = append(sc.locals, localVar{name: n, val: v, had: had, dyn: d, dynHad: dh, cond: len(p.frames) > sc.base})
}

// putLocals puts back the variables a body declared local.
func (p *parser) putLocals(sc fnScope) {
	for i := len(sc.locals) - 1; i >= 0; i-- {
		v := sc.locals[i]
		p.res.frames++
		switch {
		case v.cond:
			p.forget(v.name)
			continue
		case v.had:
			p.setVar(v.name, v.val)
		default:
			p.delVar(v.name)
		}
		p.setDyn(v.name, v.dynHad && v.dyn)
		p.res.seq++
		if p.res.setAt == nil {
			p.res.setAt = map[string]int{}
		}
		p.res.setAt[v.name] = p.res.seq
	}
}

// endBody ends the read of a function body that a } closes, here.
func (p *parser) endBody(b body) {
	text, ok := "", false
	if p.i > 0 && p.i-1 >= b.start && p.src[p.i-1] == '}' {
		text, ok = p.src[b.start:p.i-1], true
	}
	p.muteEnd(b.snap, b.name, text, false, ok)
	p.defEnd = true
}

// absPath reports whether a path as written is absolute, in either dialect.
func absPath(s string) bool {
	return strings.HasPrefix(s, "/") || len(s) >= 3 && letter(s[0]) && s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}

// readsArgs reports whether the text of a body names its arguments: $@, $*,
// $1 or ${1}.
func readsArgs(text string) bool {
	for i := 0; i+1 < len(text); i++ {
		if text[i] != '$' {
			continue
		}
		c := text[i+1]
		if c == '{' && i+2 < len(text) {
			c = text[i+2]
		}
		if c == '@' || c == '*' || c >= '0' && c <= '9' {
			return true
		}
	}
	return false
}

// dupOrNull reports whether the redirection t writes no file: a duplication of
// a descriptor (>&2, 2>&1, >&-) or /dev/null.
func dupOrNull(t token) bool {
	if !t.w.plain() {
		return false
	}
	if t.op == ">&" {
		w := t.w.text
		if w == "-" {
			return true
		}
		return w != "" && strings.Trim(w, "0123456789") == ""
	}
	return t.w.text == "/dev/null"
}

// unsetPlain is unset NAME, with no option: bash removes the variable, or the
// function when there is no such variable, so a function of that name is not
// known to be there unless the variable is known to be set.
func (p *parser) unsetPlain(w word) {
	if w.dynamic || !w.plain() || !p.res.fns[w.text] {
		return
	}
	if _, set := p.vars[w.text]; set {
		return
	}
	p.res.setFn(w.text, &fnDef{lost: true})
}
