package shell

import (
	"regexp"
	"strings"
)

// What bash expands inside ${…} runs: the $(…), backticks, <(…) and >(…) of
// ${X:-…}, of a pattern or of an offset (D128, #297). Before, the text ended at
// its first } and none of it was read.

// paramCommands reports whether s, the text of a ${…} up to its first }, may
// hold a command.
func paramCommands(s string) bool {
	return strings.Contains(s, "$(") || strings.ContainsRune(s, '`') ||
		strings.Contains(s, "<(") || strings.Contains(s, ">(") || strings.Contains(s, "${")
}

var paramDefault = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)(:?)([-=?+])`)

// paramRun reads the ${…} whose { is at p.i and whose text holds a command:
// each command the expansion may run is read, as a command in a branch is. It
// returns the index of the closing } from p.i, or -1. None is run where the
// variable is known to take no word; keep is its name when its value is then
// what the expansion gives.
func (p *parser) paramRun(quoted bool) (end int, keep string) {
	if p.res.paramOpen { // an earlier one never closed: not walked, so asked
		p.res.over = true
		return -1, ""
	}
	skipped := false
	m := paramDefault.FindStringSubmatch(p.src[p.i+1 : min(len(p.src), p.i+1+paramWindow)])
	isDefault := m != nil // in double quotes a single quote and >( are text in one
	if isDefault {
		name, colon, op := m[1], m[2] != "", m[3]
		v, known := p.vars[name]
		known = known && !p.dyn[name]
		switch {
		case op != "+" && known && (v != "" || !colon):
			keep, skipped = name, true
		case op == "+" && known && v == "" && colon:
			skipped = true
		}
	}
	var snap dropSnap
	if skipped {
		snap = p.dropStart()
	}
	open := p.i
	end = p.paramEnd(quoted, isDefault)
	p.i = open
	if skipped {
		p.dropQuiet(snap)
	}
	if end < 0 {
		p.res.paramOpen = true
	}
	return end, keep
}

// paramEnd walks the text of the ${ at p.i to its closing }, reading the
// commands on the way, and returns where that } is from p.i, or -1.
func (p *parser) paramEnd(quoted, isDefault bool) int {
	open, depth, dq := p.i, 0, false
	for j := p.i + 1; j < len(p.src) && !p.err; {
		s := p.src[j:]
		switch {
		case s[0] == '\\':
			j += 2
		case s[0] == '\'' && !dq && !(quoted && isDefault):
			k := strings.IndexByte(s[1:], '\'')
			if k < 0 {
				return -1
			}
			j += k + 2
		case s[0] == '"':
			dq = !dq
			j++
		case s[0] == '`':
			p.i = j
			var w word
			p.backtick(&w)
			j = p.i
		case strings.HasPrefix(s, "$(("):
			p.i = j + 3
			p.skipArith(true)
			j = p.i
		case strings.HasPrefix(s, "$("):
			p.i = j + 2
			p.sub()
			j = p.i
		case strings.HasPrefix(s, "${"):
			depth++
			j += 2
		case !dq && !quoted && (strings.HasPrefix(s, "<(") || strings.HasPrefix(s, ">(")):
			p.i = j + 2
			p.sub()
			j = p.i
		case s[0] == '}' && !dq:
			if depth == 0 {
				p.i = open
				return j - open
			}
			depth--
			j++
		default:
			j++
		}
	}
	return -1
}

// dropQuiet throws away what was read since s: commands bash does not run.
func (p *parser) dropQuiet(s dropSnap) {
	r := p.res
	n := min(s.out, len(r.out))
	for _, t := range r.out[n:] {
		delete(r.seen, t.Path)
	}
	r.dropWork += 1 + len(r.out) - n
	r.out = r.out[:n]
	r.wrote, r.unknown = s.wrote, s.unknown
	r.touches = r.touches[:min(s.touches, len(r.touches))]
	r.touchFull, r.over = s.touchFull, s.over
}

// A script read from a process substitution (D128): source <(echo "…").

// sourceProc reads `source <(…)`, inner being what is between the parentheses.
// An echo of plain words is the script itself, read as eval reads it. Another
// echo or a printf builds a script on the line that stele cannot tell, so it
// asks. Anything else (a generator of completions, cat of a file) is a script
// stele does not read, as any file sourced.
func (p *parser) sourceProc(args []word, inPipe bool) {
	inner := args[0].inner
	first := strings.TrimLeft(inner, " \t\n")
	if i := strings.IndexAny(first, " \t\n;|&<>()"); i >= 0 {
		first = first[:i]
	}
	if first != "echo" && first != "printf" {
		p.sourceUnknown(args[0])
		return
	}
	text, ok := p.echoed(inner)
	if ok && len(args) == 1 && !returnWord.MatchString(text) {
		p.evalText(text+"\n", inPipe)
		return
	}
	p.askHere()
	p.res.unknown++
	p.sourceUnknown(args[0])
}

// echoed is what `echo WORD…` writes, when inner is that and every word is
// known.
func (p *parser) echoed(inner string) (string, bool) {
	if !p.res.reread(len(inner)) {
		return "", false
	}
	q := &parser{src: inner, res: p.res, vars: p.vars, dyn: p.dyn, fold: p.fold, dir: p.dir, dirOK: p.dirOK, alts: p.alts, depth: p.depth, since: p.since, args: p.args, zero: p.zero}
	if t := q.next(); t.kind != tWord || !t.w.plain() || t.w.text != "echo" {
		return "", false
	}
	var out []string
	for {
		t := q.next()
		switch {
		case q.err:
			return "", false
		case t.kind == tEOF:
			return strings.Join(out, " "), true
		case t.kind != tWord || t.w.dynamic || t.w.glob || t.w.split || t.w.braced || len(out) == 0 && strings.HasPrefix(t.w.text, "-"):
			return "", false
		}
		out = append(out, t.w.text)
	}
}
