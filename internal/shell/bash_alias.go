package shell

import (
	"slices"
	"strconv"
	"strings"
)

// An alias is expanded in command position, on the lines after the one that
// defines it, when the shell expands aliases (D121, #272). A non-interactive
// shell does that only with `shopt -s expand_aliases`; an agent's shell may
// source a file that sets it, so stele does not know. bash reads a command
// string a line at a time: `alias f='cd d'; f` on one line does not expand f,
// and neither does a compound command that defines it and uses it on its lines.
//
// What the parser does:
//
//   - `alias NAME=VALUE` read where it surely runs, in the script's own list
//     (not in a branch, a subshell, a pipeline, a function, an eval) is queued,
//     and is in effect from the end of the line (armAliases). So are `unalias`
//     and `shopt -s|-u expand_aliases`. Anything else may or may not be, and its
//     name is kept in results.aliasMaybe; `shopt` of it makes the setting unknown.
//   - A word in command position (the first after any assignments) that is such
//     a name is written as its value, in the text, before it is read
//     (aliasWord), so a value that holds `;`, `&&`, a pipe or a redirection reads
//     as it does in bash. A name that is being expanded is not expanded again in
//     its value. When the value ends in a blank, bash also expands the word
//     after it; stele does not follow that, and asks if that word is an alias.
//   - With expand_aliases on, that is exact. Unknown, it is read as the alias
//     and the command asks (Result.Over) unless both readings are the same:
//     the value read with an operand added writes nothing, changes no folder
//     or variable, and the name is not one stele reads itself (`alias ll='ls -l'`).
//   - A value stele cannot read asks when its name is used in command position.
//     Where the line is not known (a function, an eval, a branch or a subshell
//     that defined it) the alias is not written in: the command asks unless it
//     is the same either way.
//
// The cost is counted: the bytes of every value written in are charged to the
// budget of nested scripts, the bytes of the text copied are capped
// (maxAliasWork), and so is the number of expansions (maxAliasExp); past
// either the command asks.

const (
	maxAliasExp  = 256     // aliases written in, in a command
	maxAliasWork = 1 << 20 // bytes of text copied by them, in all
	maxMaybe     = 4       // definitions kept for a name that a branch may define
)

// The settings of expand_aliases.
const (
	aliasUnknown = iota
	aliasOn
	aliasOff
)

// aliasDef is the value of an alias.
type aliasDef struct {
	val   string
	ok    bool // the value is a literal stele can read
	blank bool // it ends in a blank, or is empty: the word after it may be an alias too
}

// The kinds of change waiting for the end of a line.
const (
	opSet = iota
	opDel
	opDelAll
	opMode
)

type aliasOp struct {
	kind int
	name string
	def  *aliasDef
	mode int
}

// aliasReg is where the value of an alias stands in the text being read.
type aliasReg struct {
	name       string
	start, end int
}

// aliasExact reports whether the aliases in effect are known where the parser
// is: the script is read line by line, as bash reads it.
func (p *parser) aliasExact() bool {
	return p.top && p.fnDepth == 0 && p.res.muted == 0 && !p.inEval
}

// aliasLine reports whether a newline here ends a line bash reads.
func (p *parser) aliasLine() bool {
	return p.aliasExact() && len(p.frames) == 0
}

// aliasDefExact reports whether a definition made here surely runs, in the
// shell that reads the lines after it.
func (p *parser) aliasDefExact() bool {
	return p.aliasExact() && !p.maybeSkipped() && p.last[kSub] == 0 && !p.piped
}

// armAliases puts what the line defined in effect.
func (p *parser) armAliases() {
	r := p.res
	if len(r.aliasQ) == 0 {
		return
	}
	for _, o := range r.aliasQ {
		switch o.kind {
		case opSet:
			if r.aliases == nil {
				r.aliases = map[string]*aliasDef{}
			}
			r.aliases[o.name] = o.def
		case opDel:
			delete(r.aliases, o.name)
		case opDelAll:
			clear(r.aliases)
		case opMode:
			r.aliasMode = o.mode
		}
	}
	r.aliasQ = r.aliasQ[:0]
}

// maybeAlias notes a definition that may or may not be made.
func (r *results) maybeAlias(name string, d *aliasDef) {
	if r.aliasMaybe == nil {
		r.aliasMaybe = map[string][]*aliasDef{}
	}
	l := r.aliasMaybe[name]
	if len(l) >= maxMaybe {
		d = &aliasDef{} // too many to tell: not read
		l = l[:0]
	}
	r.aliasMaybe[name] = append(l, d)
}

// aliasCmd reads alias [-p] [NAME[=VALUE]…].
func (p *parser) aliasCmd(args []word, inPipe bool) {
	r := p.res
	if r.probing > 0 {
		r.probeFx = true // read to be thrown away: it would define something
		return
	}
	if inPipe || p.piped || r.muted > 0 {
		return // a subshell's: gone when it ends; a body's: made when it is called
	}
	exact := p.aliasDefExact()
	opts := true
	for _, a := range args {
		if opts && !a.dynamic && strings.HasPrefix(a.text, "-") && !strings.Contains(a.text, "=") {
			if a.text == "--" {
				opts = false
			}
			continue
		}
		name, val, ok := aliasWordSplit(a)
		if name == "" {
			if a.dynamic || a.glob || a.split || a.param {
				if r.aliasMode != aliasOff {
					p.askHere() // a name stele does not know: any later command may be it
				}
			}
			continue
		}
		d := &aliasDef{val: val, ok: ok}
		d.blank = ok && strings.TrimSpace(val) == "" || ok && strings.HasSuffix(val, " ") || ok && strings.HasSuffix(val, "\t")
		if exact {
			r.aliasQ = append(r.aliasQ, aliasOp{kind: opSet, name: name, def: d})
		} else {
			r.maybeAlias(name, d)
		}
	}
}

// aliasWordSplit is the name and the value of an argument of alias, NAME=VALUE.
// The name is "" when the word is only a name or its name is not known; ok is
// false when the value is not.
func aliasWordSplit(a word) (name, val string, ok bool) {
	if a.dynamic || a.glob || a.split || a.param {
		// The name may still be written plainly before the =.
		i := strings.IndexByte(a.raw, '=')
		if i <= 0 || strings.ContainsAny(a.raw[:i], "$`'\"\\*?[{~") {
			return "", "", false
		}
		return a.raw[:i], "", false
	}
	i := strings.IndexByte(a.text, '=')
	if i <= 0 {
		return "", "", true
	}
	return a.text[:i], a.text[i+1:], true
}

// unalias reads unalias [-a] NAME….
func (p *parser) unalias(args []word, inPipe bool) {
	r := p.res
	if r.probing > 0 {
		r.probeFx = true // read to be thrown away: it would define something
		return
	}
	if inPipe || p.piped || r.muted > 0 {
		return
	}
	exact := p.aliasDefExact()
	for _, a := range args {
		switch {
		case a.dynamic || a.glob || a.split:
			if exact {
				r.aliasQ = append(r.aliasQ, aliasOp{kind: opMode, mode: aliasUnknown})
			} else {
				p.aliasGone(a.text, true)
			}
		case a.text == "-a":
			if exact {
				r.aliasQ = append(r.aliasQ, aliasOp{kind: opDelAll})
			} else {
				p.aliasGone("", true)
			}
		case strings.HasPrefix(a.text, "-"):
		case exact:
			r.aliasQ = append(r.aliasQ, aliasOp{kind: opDel, name: a.text})
		default:
			p.aliasGone(a.text, false)
		}
	}
}

// aliasGone notes that a name, or any, may have been removed where stele does
// not follow: a use of it asks, and the setting is not known.
func (p *parser) aliasGone(name string, all bool) {
	r := p.res
	if all {
		r.aliasMode = aliasUnknown
		for n := range r.aliases {
			r.maybeAlias(n, &aliasDef{})
		}
		return
	}
	if _, ok := r.aliases[name]; ok {
		r.maybeAlias(name, &aliasDef{})
	}
}

// shoptAliases reads shopt [-s|-u] expand_aliases.
func (p *parser) shoptAliases(args []word, inPipe bool) {
	r := p.res
	if r.probing > 0 {
		r.probeFx = true // read to be thrown away: it would define something
		return
	}
	if inPipe || p.piped || r.muted > 0 {
		return
	}
	set, unset, named, dyn, o := false, false, false, false, false
	for _, a := range args {
		switch t := a.text; {
		case a.dynamic || a.glob || a.split:
			dyn = true
		case len(t) > 1 && t[0] == '-' || len(t) > 1 && t[0] == '+':
			for _, c := range t[1:] {
				switch c {
				case 's':
					set = set || t[0] == '-'
					unset = unset || t[0] == '+'
				case 'u':
					unset = unset || t[0] == '-'
					set = set || t[0] == '+'
				case 'o':
					o = true
				}
			}
		case t == "expand_aliases":
			named = true
		}
	}
	if o && !dyn || !named && !dyn {
		return
	}
	mode := aliasUnknown
	switch {
	case dyn:
	case set && !unset:
		mode = aliasOn
	case unset && !set:
		mode = aliasOff
	default:
		return // shopt expand_aliases, -p, -q: it only tells
	}
	if p.aliasDefExact() {
		r.aliasQ = append(r.aliasQ, aliasOp{kind: opMode, mode: mode})
		return
	}
	r.aliasMode = aliasUnknown // where it may or may not run
	r.aliasQ = append(r.aliasQ, aliasOp{kind: opMode, mode: aliasUnknown})
}

// aliasWord is called for a plain word w about to be a word of the command c:
// if it is an alias in command position, its value is written in its place and
// the word is read again (it reports true).
func (p *parser) aliasWord(w word, c *command) bool {
	r := p.res
	if len(r.aliases) == 0 && len(r.aliasMaybe) == 0 {
		return false
	}
	if !w.plain() || w.braced || w.text == "" || r.aliasMode == aliasOff {
		return false
	}
	start := p.i - len(w.raw)
	if len(c.words) != c.assigns {
		return false
	}
	name := w.text
	act := r.aliases[name]
	maybe := r.aliasMaybe[name]
	if act == nil && len(maybe) == 0 || r.aliasBusy[name] || p.inAliasReg(name, start) {
		return false
	}
	if start < 0 || start > len(p.src) || p.src[start:p.i] != w.raw {
		p.askHere() // the word is not where it is read: a line continuation in the name
		return false
	}
	if !p.aliasExact() || len(maybe) > 0 {
		// Not known whether, or as what, it is expanded: it asks unless it is the
		// same either way.
		defs := maybe
		if act != nil {
			defs = append(slices.Clone(maybe), act)
		}
		rest, rok := commandRest(p.src, p.i)
		for _, d := range defs {
			if !rok || !p.aliasHarmless(name, d, rest) {
				p.askHere()
				return false
			}
		}
		return false
	}
	if !act.ok {
		p.askHere()
		return false
	}
	if r.aliasMode == aliasUnknown {
		// As the alias, or as the command of that name: the same only when this use,
		// the value and the words after it, writes nothing and moves nothing.
		if rest, ok := commandRest(p.src, p.i); ok && p.aliasHarmless(name, act, rest) {
			return false
		}
		r.over = true
	}
	return p.splice(name, act, start)
}

// splice writes the value of the alias name in the place of the word at start.
func (p *parser) splice(name string, d *aliasDef, start int) bool {
	r := p.res
	r.aliasExp++
	r.aliasWork += len(p.src) + len(d.val)
	if r.aliasExp > maxAliasExp || r.aliasWork > maxAliasWork || !r.reread(len(d.val)) {
		r.over = true
		return false
	}
	end := p.i
	p.src = p.src[:start] + d.val + p.src[end:]
	delta := len(d.val) - (end - start)
	keep := p.aregs[:0]
	for _, g := range p.aregs {
		if g.end <= start {
			continue
		}
		if g.end >= end {
			g.end += delta
		}
		keep = append(keep, g)
	}
	p.aregs = append(keep, aliasReg{name: name, start: start, end: start + len(d.val)})
	p.i = start
	if d.blank {
		// The word after it is expanded too, wherever it is: stele reads it as it is,
		// and asks when it is an alias.
		rest := strings.TrimLeft(p.src[start+len(d.val):], " \t")
		if i := strings.IndexAny(rest, " \t\n;&|<>()"); i >= 0 {
			rest = rest[:i]
		}
		if _, ok := r.aliases[rest]; ok || len(r.aliasMaybe[rest]) > 0 {
			r.over = true
		}
	}
	return true
}

// inAliasReg reports whether the word at pos is in the value of the alias name,
// which that value does not expand again.
func (p *parser) inAliasReg(name string, pos int) bool {
	for _, g := range p.aregs {
		if g.name == name && pos >= g.start && pos < g.end {
			return true
		}
	}
	return false
}

// aliasNames are the commands stele reads by their name: an alias of one of
// them is another command than the name alone, and the name alone is read as
// that command.
var aliasNames = map[string]bool{
	"sed": true, "perl": true, "tee": true, "rm": true, "mv": true, "cp": true, "ln": true,
	"truncate": true, "touch": true, "mkdir": true, "git": true, "xargs": true, "sudoedit": true,
	"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true, "eval": true,
}

// commandRest is the text of the simple command that starts at i, up to its end:
// a ; & && | or newline, or the ) that closes a subshell it is in. ok is false when
// a quote or a substitution is not closed.
func commandRest(s string, i int) (string, bool) {
	depth := 0
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '\'':
			k := strings.IndexByte(s[j+1:], '\'')
			if k < 0 {
				return s[i:], false
			}
			j += k + 1
		case '"':
			for j++; j < len(s) && s[j] != '"'; j++ {
				if s[j] == '\\' {
					j++
				}
			}
			if j >= len(s) {
				return s[i:], false
			}
		case '`':
			k := strings.IndexByte(s[j+1:], '`')
			if k < 0 {
				return s[i:], false
			}
			j += k + 1
		case '$':
			if j+1 < len(s) && s[j+1] == '(' {
				depth++
				j++
			}
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return s[i:j], true
			}
			depth--
		case ';', '\n', '|':
			if depth == 0 {
				return s[i:j], true
			}
		case '&':
			if depth == 0 && !(j > 0 && (s[j-1] == '>' || s[j-1] == '<')) && !(j+1 < len(s) && s[j+1] == '>') {
				return s[i:j], true
			}
		case '#':
			if depth == 0 && j > 0 && (s[j-1] == ' ' || s[j-1] == '\t') {
				return s[i:j], true
			}
		}
	}
	return s[i:], true
}

// aliasHarmless reports whether a use of the alias name = d is read the same
// whether the shell expands it or not: the name is not one stele reads itself,
// and the value with the words of the use after it, read and thrown away, writes
// nothing, changes no folder, variable, function, trap or alias and does not ask.
// rest is the use's words and redirections, up to the end of the command.
func (p *parser) aliasHarmless(name string, d *aliasDef, rest string) bool {
	r := p.res
	if !d.ok || d.blank {
		return false
	}
	if shellBuiltins[name] || aliasNames[name] || xargsWrites[name] || wrappers[name] != nil || r.fns[name] || r.aliasDepth >= 4 || r.aliasBusy[name] {
		return false
	}
	key := ""
	if len(d.val)+len(rest) < 512 {
		key = strings.Join([]string{name, d.val, rest, p.dir, strconv.FormatBool(p.dirOK), strings.Join(p.alts, "\x00"), strconv.Itoa(r.gen), strconv.Itoa(len(r.fns)), strconv.FormatBool(r.fnsAny), strconv.Itoa(r.moves)}, "\x01")
		if v, ok := r.aliasMemo[key]; ok {
			return v
		}
	}
	text := d.val + rest
	r.nested += 2*(len(text)+16) + len(name) // charged by its length: a probe of an alias is small, and often again
	if r.nested > maxNested {
		r.over = true
		return false
	}
	if r.aliasBusy == nil {
		r.aliasBusy = map[string]bool{}
	}
	r.aliasBusy[name] = true
	r.aliasDepth++
	r.probing++
	ifs, ifsEnv, globOpt, noBrace, errexit, fx, gd := r.ifs, r.ifsEnv, r.globOpt, r.noBrace, r.errexit, r.probeFx, r.globDyn
	moves := r.moves
	// The use as written, without the alias, and as the alias reads it: what the
	// words and redirections of the use do by themselves is not the alias's.
	as := p.probeRead(name + rest)
	was := p.probeRead(text)
	r.moves = moves
	r.ifs, r.ifsEnv, r.globOpt, r.noBrace, r.errexit, r.probeFx, r.globDyn = ifs, ifsEnv, globOpt, noBrace, errexit, fx, gd
	r.probing--
	delete(r.aliasBusy, name)
	r.aliasDepth--
	harmless := !as.bad() && !was.bad() && as.same(was)
	if key != "" && len(r.aliasMemo) < 256 {
		if r.aliasMemo == nil {
			r.aliasMemo = map[string]bool{}
		}
		r.aliasMemo[key] = harmless
	}
	return harmless
}

// probeEffect is what a throwaway read of a text did.
type probeEffect struct {
	changed        bool // an ask, a variable, function, trap or alias, a folder, or a text that does not parse
	wrote, unknown int
	ask            bool
	touches        []touch
}

// bad reports a change a harmless alias does not make.
func (e probeEffect) bad() bool { return e.changed }

// same reports that both reads wrote the same files and asked the same.
func (e probeEffect) same(o probeEffect) bool {
	return e.wrote == o.wrote && e.unknown == o.unknown && e.ask == o.ask && slices.Equal(e.touches, o.touches)
}

// probeRead reads text as eval does, in this state, and puts everything back.
func (p *parser) probeRead(text string) probeEffect {
	r := p.res
	s := p.probeStart()
	over, gen, exit, sigs, q := r.over, r.gen, r.exitTrap, len(r.sigTraps), len(r.aliasQ)
	input := r.input
	fx := r.probeFx
	r.probeFx = false
	pr := p.evalBuilt(text, true)
	e := probeEffect{wrote: r.wrote - s.wrote, unknown: r.unknown - s.unknown, ask: r.mutedAsk != s.ask}
	e.changed = pr == nil || pr.err || r.over != over || r.gen != gen || r.exitTrap != exit || len(r.sigTraps) != sigs || len(r.aliasQ) != q || r.probeFx ||
		r.touchFull != s.touchFull || pr.dir != p.dir || pr.dirOK != p.dirOK || !slices.Equal(pr.alts, p.alts)
	e.touches = slices.Clone(r.touches[min(s.touches, len(r.touches)):])
	p.probeEnd(s)
	e.changed = e.changed || r.input != input
	r.over, r.gen, r.input = over, gen, input
	r.probeFx = fx
	return e
}

// probeStart notes the state before a read that is thrown away.
func (p *parser) probeStart() muteSnap {
	r := p.res
	return muteSnap{defs: len(r.defs), out: len(r.out), wrote: r.wrote, unknown: r.unknown, touches: len(r.touches), touchFull: r.touchFull,
		undoAt: len(r.undo), dir: p.dir, dirOK: p.dirOK, alts: p.alts, old: p.old, stk: p.stk, flow: p.flow, args: p.args, ask: r.mutedAsk}
}

// probeEnd puts back what probeStart noted.
func (p *parser) probeEnd(s muteSnap) {
	r := p.res
	for _, t := range r.out[min(s.out, len(r.out)):] {
		delete(r.seen, t.Path)
	}
	r.out = r.out[:min(s.out, len(r.out))]
	r.wrote, r.unknown = s.wrote, s.unknown
	r.touches = r.touches[:min(s.touches, len(r.touches))]
	r.touchFull = s.touchFull
	r.rollback(s.undoAt)
	r.defs = r.defs[:min(s.defs, len(r.defs))]
	p.dir, p.dirOK, p.alts, p.old, p.stk, p.flow, p.args = s.dir, s.dirOK, s.alts, s.old, s.stk, s.flow, s.args
	r.mutedAsk = s.ask
}

// aliasState is what a shell of its own, as bash -c, starts without: the
// aliases are not inherited.
type aliasState struct {
	aliases    map[string]*aliasDef
	maybe      map[string][]*aliasDef
	q          []aliasOp
	mode       int
	exitTrap   string
	sigTraps   int
	busy       map[string]bool
	aliasDepth int
}

// freshAliases saves the aliases and the traps and starts a shell of its own.
func (r *results) freshAliases() aliasState {
	s := aliasState{r.aliases, r.aliasMaybe, r.aliasQ, r.aliasMode, r.exitTrap, len(r.sigTraps), r.aliasBusy, r.aliasDepth}
	r.aliases, r.aliasMaybe, r.aliasQ, r.aliasMode, r.exitTrap, r.aliasBusy = nil, nil, nil, aliasUnknown, "", nil
	return s
}

// restoreAliases puts back what freshAliases saved.
func (r *results) restoreAliases(s aliasState) {
	r.aliases, r.aliasMaybe, r.aliasQ, r.aliasMode, r.exitTrap, r.aliasBusy, r.aliasDepth = s.aliases, s.maybe, s.q, s.mode, s.exitTrap, s.busy, s.aliasDepth
	r.sigTraps = r.sigTraps[:min(s.sigTraps, len(r.sigTraps))]
}
