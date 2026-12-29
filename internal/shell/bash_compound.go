package shell

import "strings"

// A compound and the state it began in (D128, #297). bash expands the
// redirections written after fi, done, esac and } before the body runs, so they
// are read with the variables and arguments of its start. A compound in a
// pipeline runs in a subshell, so what it did is undone. Both come from the log
// of changes (results.undo), from where the compound's frame began. Checked
// against Git Bash 5.2.37.

// maxRedirWork bounds the entries of the log read to put variables back for the
// redirections of compounds, in all: past it the command asks.
const maxRedirWork = 1 << 17

// varSwap is what a variable or a mark is after a compound, while its
// redirections are read with what it was before.
type varSwap struct {
	name string
	dyn  bool // a mark in parser.dyn, else a variable
	val  string
	flag bool
	had  bool
}

// startState puts the variables as they were when frame f began, and returns
// what they are now, which unpost puts back. ok is false past maxRedirWork.
func (p *parser) startState(f *frame) (swaps []varSwap, ok bool) {
	r := p.res
	from := min(f.undoAt, len(r.undo))
	seen := map[varSwap]bool{}
	put := func(name string, dyn bool, val string, flag, had bool) {
		k := varSwap{name: name, dyn: dyn}
		if seen[k] {
			return // the first change of the name holds what it was at the start
		}
		seen[k] = true
		now := k
		if dyn {
			now.flag, now.had = p.dyn[name]
			if had {
				p.dyn[name] = flag
			} else {
				delete(p.dyn, name)
			}
		} else {
			now.val, now.had = p.vars[name]
			if had {
				p.vars[name] = val
			} else {
				delete(p.vars, name)
			}
		}
		swaps = append(swaps, now)
	}
	for _, u := range r.undo[from:] {
		if r.redirWork++; r.redirWork > maxRedirWork {
			return swaps, false
		}
		switch u.kind {
		case uVar:
			put(u.name, false, u.val, false, u.had)
		case uDyn:
			put(u.name, true, "", u.flag, u.had)
		case uClear:
			if r.redirWork += len(u.saved); r.redirWork > maxRedirWork {
				return swaps, false
			}
			for k, v := range u.saved {
				put(k, false, v, false, true)
			}
		}
	}
	return swaps, true
}

// unswap puts back what startState took out.
func (p *parser) unswap(swaps []varSwap) {
	for i := len(swaps) - 1; i >= 0; i-- {
		s := swaps[i]
		switch {
		case s.dyn && s.had:
			p.dyn[s.name] = s.flag
		case s.dyn:
			delete(p.dyn, s.name)
		case s.had:
			p.vars[s.name] = s.val
		default:
			delete(p.vars, s.name)
		}
	}
}

// redirFollows reports whether the next token is a redirection.
func (p *parser) redirFollows() bool {
	i := p.i
	for i < len(p.src) {
		switch {
		case p.src[i] == ' ' || p.src[i] == '\t' || p.src[i] == '\r':
			i++
		case strings.HasPrefix(p.src[i:], "\\\n"):
			i += 2
		default:
			for i < len(p.src) && '0' <= p.src[i] && p.src[i] <= '9' {
				i++
			}
			s := p.src[i:]
			if strings.HasPrefix(s, "&>") {
				return true
			}
			return s != "" && (s[0] == '<' || s[0] == '>') && !strings.HasPrefix(s[1:], "(")
		}
	}
	return false
}

// readAtStart makes ready to read the redirections after the compound of frame
// f, in the folders and with the variables and arguments it began with.
func (p *parser) readAtStart(f *frame) {
	p.post = postState{on: true, dir: p.dir, dirOK: p.dirOK, alts: p.alts, since: p.since, gen: f.gen}
	p.dir, p.dirOK, p.alts = f.begin.dir, f.begin.ok, f.begin.alts
	if !p.redirFollows() {
		return
	}
	swaps, ok := p.startState(f)
	p.post.swaps = swaps
	if !ok {
		p.askHere() // what the redirection names is not known
	}
	p.post.args, p.post.argsOn = p.args, true
	p.args = f.args
}

// asSubshell undoes what the compound of frame f did: it ran in a subshell.
func (p *parser) asSubshell(f *frame) {
	p.subTraps(f.undoAt)
	p.res.aliasQ = p.res.aliasQ[:min(f.aq, len(p.res.aliasQ))] // the aliases it defined are its own
	p.res.rollback(f.undoAt)
	p.dropDefs(f.defs0)
	p.dir, p.dirOK, p.alts = f.begin.dir, f.begin.ok, f.begin.alts
	p.args, p.stk, p.old = f.args, f.stk, f.old
}
