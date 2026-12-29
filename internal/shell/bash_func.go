package shell

import (
	"regexp"
	"slices"
	"strconv"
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
	shifts     bool   // a loop and a shift or set: the arguments are not the same at each lap
	positional bool   // the body reads its arguments ($@, $*, $1): what it runs on them is the call's words
	loopID     int    // defined in the body of the loop with this frame id: a call inside that loop follows the definition, one outside may not (D120)
	ask        bool   // read where it was defined, it writes to or runs a word made of its arguments: a call is read again with them, but one never called asks (D120)
	// What the body added where it was defined, which was dropped: kept for a
	// function that is never called where stele can see it (finishFns).
	targets []Target
	nested  []*fnDef // functions its body defines, which a call of it defines
	at      int      // the number of targets there were when it began
	unknown int
}

// fnScope is a body being read again: the variables it declared local, which
// are put back when it ends.
type fnScope struct {
	base int // frames open when it began: a declaration in a deeper one may not run
	// The state where the call began, and whether a return was read where it
	// differed from it.
	dir    string
	dirOK  bool
	alts   []string
	old    oldDir
	stk    []stkEnt
	undoAt int
	retDir bool
	loopBase int // the loops open where the call began (D116)
	locals []localVar
	seen   map[string]bool
	iso    bool // the call runs in a subshell
}

type localVar struct {
	name        string
	val         string
	had         bool // was a known variable
	dyn, dynHad bool
	cond        bool // declared where it may not run: unknown afterwards
	read        int  // results.readAt of the name before the declaration, put back with it (D116)
	readHad     bool
	sub         bool   // the caller's variable came from input (D127)
	arr         string // the caller's array and marks (D128)
	isArr       bool
	lost, assoc bool
	gone        bool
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
	args                         []word // the arguments at the definition: not known in the body, read where it is defined
	ask                          bool   // results.mutedAsk before it
}

// muteStart notes the state before a function body is read where it is
// defined: what the read does to it is thrown away at its end.
func (p *parser) muteStart() muteSnap {
	r := p.res
	r.muted++
	s := muteSnap{defs: len(r.defs), out: len(r.out), wrote: r.wrote, unknown: r.unknown, touches: len(r.touches), touchFull: r.touchFull,
		undoAt: len(r.undo), dir: p.dir, dirOK: p.dirOK, alts: p.alts, old: p.old, stk: p.stk, flow: p.flow, args: p.args, ask: r.mutedAsk}
	p.args, r.mutedAsk = nil, false // the body runs with the arguments of its call
	return s
}

// muteEnd ends the read of the body of the function name, found where text is:
// the targets, variables, functions and folder are as they were before it, and
// the function is the one that it defines. ok is false when the text was not
// found.
func (p *parser) muteEnd(s muteSnap, name, text string, sub, ok bool) {
	r := p.res
	r.muted--
	fd := &fnDef{text: text, sub: sub, lost: !ok, unknown: r.unknown - s.unknown, ask: r.mutedAsk}
	p.args, r.mutedAsk = s.args, s.ask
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
	nested := slices.Clone(r.defs[min(s.defs, len(r.defs)):]) // defined by a call of this one, not here
	r.defs = r.defs[:min(s.defs, len(r.defs))]
	p.dir, p.dirOK, p.alts, p.old, p.stk, p.flow = s.dir, s.dirOK, s.alts, s.old, s.stk, s.flow
	fd.positional = readsArgs(text)
	fd.shifts = loopWord.MatchString(text) && shiftWord.MatchString(text)
	if p.maybeSkipped() {
		if f := p.frames[p.frames[len(p.frames)-1].cond-1]; f.kind == kLoop && !f.head {
			fd.loopID = f.id // runs at each pass, before a call after it in the same pass
		} else {
			fd.lost = true // defined where it may not run: a call asks
		}
	}
	fd.nested = append(fd.nested, nested...)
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
	r.gen++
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
	var all []*fnDef
	var walk func(fd *fnDef)
	walk = func(fd *fnDef) {
		all = append(all, fd)
		if !fd.called { // one that is called defines its own
			for _, n := range fd.nested {
				walk(n)
			}
		}
	}
	for _, fd := range r.defs[min(from, len(r.defs)):] {
		walk(fd)
	}
	for _, fd := range all {
		if fd.called {
			continue
		}
		fd.called = true
		r.unknown += fd.unknown
		if fd.ask {
			r.over = true // it writes to or runs its arguments, and was never called where they are known (D120)
		}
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
	case fd != nil && fd.loopID != 0 && !p.inLoop(fd.loopID):
		return &fnDef{lost: true}, true // defined in a loop, called outside it: the loop may not have run
	case fd != nil && fd.gone:
		return nil, false
	case p.res.fnsAny:
		return nil, true // unset -f of a name stele cannot read: it may be this one
	}
	return fd, true
}

// inLoop reports whether the loop whose frame has the number id is still open.
func (p *parser) inLoop(id int) bool {
	for i := len(p.frames) - 1; i >= 0; i-- {
		if p.frames[i].id == id {
			return true
		}
	}
	return false
}

// unsetFn is unset -f of the name w. It removes the function when the command
// does it here; in a branch that may not run, or a pipeline, or of a name stele
// cannot read, the function may or may not be there, so a call is not read.
func (p *parser) unsetFn(w word) {
	if w.dynamic || !w.plain() {
		p.res.setFnsAny()
		return
	}
	if !p.res.fns[w.text] {
		return
	}
	fd := &fnDef{gone: true}
	if p.piped || p.maybeSkipped() {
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

// dropDefs is called where a compound piped into a subshell is undone, with
// the number of definitions it began with: a later call is none of the ones it
// made, so one not called inside it asks, and its targets are not taken as
// those of a function that may still be called (D128).
func (p *parser) dropDefs(from int) {
	for _, fd := range p.res.defs[min(from, len(p.res.defs)):] {
		if !fd.called && !fd.gone {
			fd.called = true
			p.askHere()
		}
	}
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
func (p *parser) callFn(fd *fnDef, inPipe bool, call []word, fed bool) {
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
	retAbove := p.retAbove
	p.retAbove = ret || retAbove // a return in a caller before this call may have skipped it

	fd.busy = true
	p.fnDepth++
	p.push(kBody)
	p.fed = fed // the body's commands read the call's input (#290); pop puts it back
	p.barEnd = 0
	defer func() { p.barEnd = 0 }()
	f := &p.frames[len(p.frames)-1]
	f.fn = true
	f.cond = 0 // what it assigns stands, in the branch the call is in
	if l := len(p.frames) - 1; l > 0 {
		f.cond = p.frames[l-1].cond
	}
	p.bodies = append(p.bodies, body{braces: noBody})
	p.fnScopes = append(p.fnScopes, fnScope{base: len(p.frames), dir: dir, dirOK: ok, alts: alts, old: old, stk: stk, undoAt: undoAt, loopBase: len(r.loops), iso: isolated})
	args := p.args
	p.args = call
	if fd.shifts && call != nil {
		// A loop that shifts reads a different argument at each lap, which one
		// read of the body does not see: they are not known, and it asks.
		p.args = nil
		if fd.positional {
			r.over = true
		}
	}
	p.src, p.i, p.heredocs, p.funcNext, p.forNext, p.ended, p.sawReturn = fd.text, 0, nil, false, false, nil, false
	p.list("")
	returned := p.sawReturn
	dirChanged := p.fnScopes[len(p.fnScopes)-1].retDir || p.dirDiffers(p.fnScopes[len(p.fnScopes)-1])
	p.args = args
	failed := p.err
	p.src, p.i, p.heredocs, p.funcNext, p.forNext, p.ended, p.sawReturn = src, i, hd, funcNext, forNext, ended, ret
	p.err = false
	p.retAbove = retAbove
	p.pop()
	p.bodies = p.bodies[:nBodies]
	sc := p.fnScopes[len(p.fnScopes)-1]
	p.fnScopes = p.fnScopes[:len(p.fnScopes)-1]
	p.fnDepth--
	fd.busy = false

	p.putLocals(sc)
	if isolated {
		p.subTraps(undoAt) // a trap it set runs where its subshell ends: read in the state there (D121)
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
	case returned:
		// A return ends the body where it is: what ran after the commands read
		// before it is not known. The folder is lost when it was not the same
		// where the body returned or ended; a variable it changed is unknown,
		// but for the ones it declared local, which are put back.
		if dirChanged {
			p.lost()
		}
		end := len(r.undo)
		r.quiet++ // the changes were noted as they were made
		for _, u := range r.undo[min(undoAt, end):end] {
			switch u.kind {
			case uVar, uDyn:
				// A local's marks and array are put back too.
				bare := strings.TrimLeft(u.name, subVar+lostVar+arrKey+assocVar+goneArr)
				switch {
				case sc.seen[bare]:
				case u.kind == uVar:
					p.forget(bare) // an array's elements with it (D128)
				default:
					p.forget(u.name)
				}
			case uClear:
				p.forgetAll()
			}
		}
		r.quiet--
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
	p.noteChange(n) // a local in a loop body hides what the loop read of the name: the next lap reads the global again (D116)
	rd, rdh := p.res.readAt[n]
	arr, isArr := p.vars[arrKey+n]
	sc.locals = append(sc.locals, localVar{name: n, val: v, had: had, dyn: d, dynHad: dh, cond: len(p.frames) > sc.base, read: rd, readHad: rdh, sub: p.dyn[subVar+n],
		arr: arr, isArr: isArr, lost: p.dyn[lostVar+n], assoc: p.dyn[assocVar+n], gone: p.dyn[goneArr+n]})
	delete(p.res.readAt, n)
	// The local is a new variable: not the caller's array, nor its marks.
	p.delVar(arrKey + n)
	p.setDyn(lostVar+n, false)
	p.setDyn(goneArr+n, false)
	p.setDyn(assocVar+n, false)
}

// putLocals puts back the variables a body declared local.
func (p *parser) putLocals(sc fnScope) {
	p.res.quiet++ // the shell has the value it had before the call: nothing a loop reads changed
	defer func() { p.res.quiet-- }()
	for i := len(sc.locals) - 1; i >= 0; i-- {
		v := sc.locals[i]
		p.res.frames++
		if v.readHad {
			p.res.readAt[v.name] = v.read
		} else {
			delete(p.res.readAt, v.name)
		}
		// The mark that it came from input goes with the caller's variable: one
		// declared where it may not run leaves either of the two (D127).
		if sub := v.sub || v.cond && p.dyn[subVar+v.name]; sub != p.dyn[subVar+v.name] {
			p.setDyn(subVar+v.name, sub)
		}
		// The caller's array and marks, likewise (D128).
		_, inner := p.vars[arrKey+v.name]
		p.setDyn(lostVar+v.name, v.lost || v.cond && (inner || p.dyn[lostVar+v.name]))
		p.setDyn(assocVar+v.name, v.assoc)
		p.setDyn(goneArr+v.name, v.gone || v.cond && (inner || p.dyn[goneArr+v.name]))
		if v.isArr {
			p.setVar(arrKey+v.name, v.arr)
		} else {
			p.delVar(arrKey + v.name)
		}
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

// dirDiffers reports whether the folder, the stack or cd - is not what it was
// where the call began.
func (p *parser) dirDiffers(sc fnScope) bool {
	return p.dir != sc.dir || p.dirOK != sc.dirOK || !slices.Equal(p.alts, sc.alts) ||
		p.old != sc.old || !slices.Equal(p.stk, sc.stk)
}

// noteReturn is called where a return is read: the function ends there, so the
// state it ends in is also this one, which the join at its end leaves out.
func (p *parser) noteReturn() {
	if p.res.muted > 0 {
		return
	}
	p.sawReturn = true
	l := len(p.fnScopes)
	if l == 0 {
		return
	}
	if sc := &p.fnScopes[l-1]; p.dirDiffers(*sc) {
		sc.retDir = true
	}
}

// maybeSkipped reports whether the innermost frame is a branch that may not run
// where it is: a subshell is not, its own definitions are read in it.
func (p *parser) maybeSkipped() bool {
	l := len(p.frames)
	if l == 0 {
		return false
	}
	c := p.frames[l-1].cond
	return c > 0 && p.frames[c-1].kind != kSub
}

// setFnsAny notes that any function may be gone or different, in the log, so a
// subshell or a body put back.
func (r *results) setFnsAny() {
	if !r.fnsAny {
		r.undo = append(r.undo, undo{kind: uAny})
		r.fnsAny = true
	}
}

// expandArgs replaces the words that are "$@", $@, $* or $N, in a function
// called with arguments stele can read, by them: run() { "$@"; }; run cp a x.go
// runs cp, and wrap() { run "$@"; } passes them on. Words it cannot place stay
// as they are.
func (p *parser) expandArgs(words []word) []word {
	if p.args == nil {
		return words
	}
	var out []word
	for i, w := range words {
		rep, ok := p.argWord(w)
		if !ok {
			if out != nil {
				out = append(out, w)
			}
			continue
		}
		if out == nil {
			out = append(make([]word, 0, len(words)+len(p.args)), words[:i]...)
		}
		out = append(out, rep...)
	}
	if out == nil {
		return words
	}
	return out
}

// argWord is the words the function's arguments give for w, if w is one of them.
func (p *parser) argWord(w word) ([]word, bool) {
	if !w.dynamic {
		return nil, false
	}
	// An argument that is a glob or unknown goes on as the word it was: where
	// it is used, it is read as it was where it was written (D120).
	literal := func(a word, quoted bool) bool {
		return a.dynamic || a.glob || quoted || !p.splits(a.text)
	}
	switch w.raw {
	case `"$@"`, `"${@}"`:
		if !p.chargeArgs(len(p.args)) {
			return nil, false
		}
		for _, a := range p.args {
			if !literal(a, true) {
				return nil, false
			}
		}
		return p.args, true
	case `$@`, `$*`, `${@}`, `${*}`:
		if !p.chargeArgs(len(p.args)) {
			return nil, false
		}
		for _, a := range p.args {
			if !literal(a, false) {
				return nil, false
			}
		}
		return p.args, true
	}
	r := strings.Trim(w.raw, `"`)
	if len(r) >= 2 && r[0] == '$' {
		n := r[1:]
		if len(n) > 2 && n[0] == '{' && n[len(n)-1] == '}' {
			n = n[1 : len(n)-1]
		}
		if len(n) == 1 && n[0] >= '1' && n[0] <= '9' && int(n[0]-'0') <= len(p.args) {
			if a := p.args[n[0]-'1']; literal(a, w.raw[0] == '"') {
				return []word{a}, true
			}
		}
	}
	return nil, false
}

// trapFns reads trap ACTION SIGNAL…, for an action that is the name of a
// function the command defines. At EXIT it runs at the end of the command, in
// the state there (results.exitTrap, read by readCommand); `trap - EXIT` and
// any other action cancel it. In a subshell or a pipeline, or for another
// signal, it runs where stele does not follow: the function keeps the targets
// it had where it was defined, and the command asks. Any other action is a
// string bash runs as a command: trapString (D121).
func (p *parser) trapFns(args []word, inPipe bool) {
	r := p.res
	if r.muted > 0 {
		return
	}
	if len(args) > 0 && !args[0].dynamic && len(args[0].text) > 1 && args[0].text[0] == '-' && args[0].text != "--" {
		return // trap -p, -l, -P: not an action
	}
	if len(args) > 0 && !args[0].dynamic && args[0].text == "--" {
		args = args[1:]
	}
	if len(args) == 1 && sigSpec(args[0]) {
		args = []word{{raw: "-", text: "-"}, args[0]} // trap SIGNAL resets it
	}
	if len(args) < 2 {
		return
	}
	act, sigs := args[0], args[1:]
	exit, other := false, false
	for _, g := range sigs {
		switch t := strings.ToUpper(g.text); {
		case g.dynamic:
			exit, other = true, true
		case g.text == "--":
		case t == "EXIT" || t == "0":
			exit = true
		default:
			other = true
		}
	}
	sub := inPipe || p.last[kSub] > 0
	if act.plain() && r.fns[act.text] {
		if other || sub {
			r.over = true
		}
		if exit && !sub {
			r.setExitTrap(act.text)
		}
		return
	}
	p.trapString(act, sigs, inPipe)
}

// setExitTrap sets the function trap runs at the end, in the log: a subshell, a
// pipeline or the background that set it puts it back, and asks.
func (r *results) setExitTrap(n string) {
	if r.exitTrap != n {
		r.undo = append(r.undo, undo{kind: uTrap, name: r.exitTrap})
		r.exitTrap = n
	}
}

// shiftArgs is shift [N] in a function: the arguments it was called with lose
// their first N. In a branch, a pipeline or with an N stele cannot read they are
// not known any more.
func (p *parser) shiftArgs(args []word, inPipe bool) {
	if p.args == nil || p.res.muted > 0 || inPipe {
		return
	}
	p.res.gen++
	n := 1
	if len(args) > 0 {
		v, err := strconv.Atoi(args[0].text)
		if args[0].dynamic || err != nil || v < 0 {
			p.args = nil
			return
		}
		n = v
	}
	if len(p.frames) > p.argBase() {
		p.args = nil
		return
	}
	if n > len(p.args) {
		return // shift fails and leaves them
	}
	p.args = p.args[n:]
}

// setArgs is set -- WORDS, or set WORDS, in a function: the arguments are those
// words when stele can read them, and not known otherwise.
func (p *parser) setArgs(args []word, inPipe bool) {
	if p.args == nil || p.res.muted > 0 || inPipe {
		return
	}
	p.res.gen++
	ops, found := []word(nil), false
	for i := 0; i < len(args) && !found; i++ {
		a := args[i]
		switch {
		case a.dynamic:
			p.args = nil
			return
		case a.text == "--":
			ops, found = args[i+1:], true
		case a.text == "-" && i+1 < len(args):
			ops, found = args[i+1:], true // a lone - before words acts as --; alone it changes nothing
		case a.text == "-" || a.text == "+":
			// an option
		case len(a.text) > 1 && (a.text[0] == '-' || a.text[0] == '+'):
			if strings.Contains(a.text[1:], "o") && i+1 < len(args) {
				i++ // -o NAME, -euo NAME: the next word is its argument
			}
		default:
			ops, found = args[i:], true
		}
	}
	if !found {
		return
	}
	if len(p.frames) > p.argBase() {
		p.args = nil
		return
	}
	for _, o := range ops {
		if o.dynamic || o.glob {
			p.args = nil
			return
		}
	}
	if !p.chargeArgs(len(ops)) {
		return
	}
	p.args = append([]word{}, ops...)
}

var (
	loopWord  = regexp.MustCompile(`\b(while|until|for|select)\b`)
	shiftWord = regexp.MustCompile(`\b(shift|set)\b`)
)

// loopShifts reports whether the script has a loop and a shift or a set, which
// may make a loop read another argument at each lap (D120).
//
// Only one case is let off: the one loop of the script is a for, whose body
// reads no positional parameter (no $@, $*, $#, $1…, no ${!n}) and runs no code
// stele reads as text (eval, trap, alias, declare). Its list is read once, at
// its head, so nothing that shifts or sets in it can change what it reads. Any
// other loop, or a script that reads them in or after it, keeps the textual
// rule, which also catches a shift spelled in a way stele does not read
// (`builtin "sh"ift`, `$S`, `trap shift DEBUG`).
//
// relaxed is set when that case was let off. It holds only while the loop is
// unrolled: the parser makes the arguments unknown where a for loop is not read
// once for each of its words (forStart, forEach), as the body is then read once
// and a shift in it is not followed.
func loopShifts(script string) (shifts, relaxed bool) {
	l := loopWord.FindAllStringIndex(script, 2)
	if len(l) == 0 || !shiftWord.MatchString(script) {
		return false, false
	}
	j := joinLines(script) // $\<newline>1 is $1
	if len(l) == 1 && strings.HasPrefix(script[l[0][0]:], "for") &&
		!positionalRead.MatchString(j) && !runsText.MatchString(j) {
		return false, true
	}
	return true, false
}

var (
	positionalRead = regexp.MustCompile(`\$\{?[@*#0-9!]`)
	runsText       = regexp.MustCompile(`\b(eval|trap|alias|declare|typeset|source|builtin|command)\b|\$\(\(|/dev/stdin|/dev/fd|(^|[\s;&|(])\.\s`)
)
