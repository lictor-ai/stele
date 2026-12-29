package shell

import (
	"strconv"
	"strings"
)

// Arrays (D128, #297). An indexed array made of words stele knows is kept among
// the variables, so that a subshell, a local and a & put it back as they do a
// variable: parser.vars[arrKey+NAME] holds its elements, each ended by a NUL,
// which no value of bash holds, and parser.vars[NAME] its first, which is what
// $NAME is. An array that stele loses (set in a branch or a loop, by a form it
// does not model, or an associative one) is marked lostVar: a write through it
// asks. One filled from a command or from input is marked subVar, as any
// variable set so (D127). Both marks go when an assignment that surely runs
// replaces the value (parser.settled). NAME=value only replaces the first
// element of an array, so a lost one has a mark of its own, goneArr, which
// NAME=(…) and unset NAME drop: $NAME is then known, "${NAME[@]}" is not.

const (
	arrKey   = "\x07" // + NAME, in parser.vars: the elements of the array NAME
	lostVar  = "\x08" // + NAME, in parser.dyn: NAME is unknown and a write through it asks
	assocVar = "\x0b" // + NAME, in parser.dyn: an associative array, whose keys stele does not follow
	goneArr  = "\x0c" // + NAME, in parser.dyn: an array whose elements stele lost
)

// maxElems is the most elements stele keeps of one array: a longer one is lost.
const maxElems = 256

// encodeElems is the value kept for the elements es.
func encodeElems(es []string) string {
	var b strings.Builder
	for _, e := range es {
		b.WriteString(e)
		b.WriteByte(0)
	}
	return b.String()
}

// elems reads back the elements kept in enc, charged to the budget of
// expansions: an array is read at each use of it. ok is false once the budget
// is spent, which asks.
func (p *parser) elems(enc string) (es []string, ok bool) {
	if !p.res.expand(len(enc)) {
		return nil, false
	}
	if enc == "" {
		return nil, true
	}
	return strings.Split(enc[:len(enc)-1], "\x00"), true
}

// setArray makes name the array of es.
func (p *parser) setArray(name string, es []string) {
	n := 0
	for _, e := range es {
		n += len(e) + 1
	}
	if len(es) > maxElems || !p.res.expand(n) {
		p.res.over = true
		p.loseArray(name, false, false)
		return
	}
	first := ""
	if len(es) > 0 {
		first = es[0]
	}
	p.setDyn(name, false)
	p.setVar(arrKey+name, encodeElems(es))
	p.setVar(name, first)
	p.settled(name)
	// In a branch too: the branch's end forgets the array again.
	if !p.piped && !p.sawReturn && !p.retAbove && p.dyn[goneArr+name] {
		p.setDyn(goneArr+name, false)
	}
	p.assigned(name)
}

// goneArray marks the array name, filled by read or mapfile, as one whose
// elements stele does not know. A word that is no name is none.
func (p *parser) goneArray(name string) {
	if n := nameLen(name); n > 0 && n == len(name) {
		p.setDyn(goneArr+name, true)
	}
}

// loseArray makes the array name unknown: sub when a command's output or input
// fills it, partial when it keeps part of what it held.
func (p *parser) loseArray(name string, sub, partial bool) {
	p.forget(name)
	p.setDyn(goneArr+name, true)
	switch {
	case sub:
		p.setDyn(lostVar+name, false) // the reason to ask is the command's output (D127)
		p.setDyn(subVar+name, true)
	case partial && p.dyn[subVar+name]:
	default:
		if !partial {
			p.settled(name)
		}
		p.setDyn(lostVar+name, true)
	}
}

// arrayBase is what name holds as an array, before a += or an assignment to one
// element: a variable stele knows is its first element, one that is not set
// anywhere holds nothing. ok is false when stele does not know it.
func (p *parser) arrayBase(name string) (es []string, ok bool) {
	if p.dyn[name] || p.dyn[goneArr+name] {
		return nil, false
	}
	if enc, isArr := p.vars[arrKey+name]; isArr {
		return p.elems(enc)
	}
	if v, known := p.vars[name]; known {
		return []string{v}, true
	}
	if p.dyn[allVars] || p.dyn[sourced] || p.folded(name) || p.res.env(name) != "" {
		return nil, false
	}
	return nil, true
}

// modelled reports whether an assignment to the array name is one stele follows.
func (p *parser) modelled(name string) bool {
	return !p.piped && !p.prefixing && !p.dyn[sticky+name] && !p.dyn[nameref+name] && !p.dyn[assocVar+name]
}

// assignArray is NAME=(…) and NAME+=(…).
func (p *parser) assignArray(w word) {
	name := w.assign
	p.useDeps(w)
	indexed := len(w.raw) > len(name) && w.raw[len(name)] == '['
	ok := p.modelled(name) && !indexed
	var es []string
	if ok && w.partial {
		es, ok = p.arrayBase(name)
	}
	sub := false
	for _, el := range w.elems {
		p.useDeps(el)
		sub = sub || el.sub
		if !ok {
			continue
		}
		var vals []string
		vals, ok = p.elemWords(el)
		es = append(es, vals...)
		ok = ok && len(es) <= maxElems
	}
	if !ok {
		p.loseArray(name, sub, w.partial)
		return
	}
	p.setArray(name, es)
}

// assignElem is NAME[i]=v and NAME[i]+=v.
func (p *parser) assignElem(w word) {
	name := w.assign
	p.useDeps(w)
	t := w.text
	end, plus := strings.Index(t, "]="), false
	if j := strings.Index(t, "]+="); j >= 0 && (end < 0 || j < end) {
		end, plus = j, true
	}
	if !p.modelled(name) || w.dynamic || end <= len(name) || t[len(name)] != '[' {
		p.loseArray(name, w.sub, true)
		return
	}
	es, ok := p.arrayBase(name)
	if !ok {
		p.loseArray(name, false, true)
		return
	}
	i, ok := p.arrIndex(&w, t[len(name)+1:end])
	if i < 0 {
		i += len(es)
	}
	if !ok || i < 0 || i > len(es) {
		p.loseArray(name, false, true) // a hole: stele keeps none
		return
	}
	val := t[end+2:]
	if plus {
		val = t[end+3:]
	}
	if i == len(es) {
		es = append(es, "")
	}
	if plus {
		val = es[i] + val
	}
	es[i] = val
	p.setArray(name, es)
}

// defaultIFS reports whether bash splits on spaces, tabs and newlines.
func (p *parser) defaultIFS() bool {
	v, ok := p.vars["IFS"]
	return !p.res.ifsEnv && !p.dyn["IFS"] && !p.dyn[allVars] && !p.dyn[sourced] && (!ok || v == " \t\n")
}

// varOnly is the name when raw is $NAME or ${NAME} and nothing else.
func varOnly(raw string) (string, bool) {
	s, ok := strings.CutPrefix(raw, "$")
	if !ok {
		return "", false
	}
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		s = s[1 : len(s)-1]
	}
	return s, s != "" && nameLen(s) == len(s)
}

// fieldWord is one field of an unquoted expansion.
func fieldWord(f string) word {
	return word{raw: f, text: f, glob: strings.ContainsAny(f, "*?["), blind: strings.IndexByte(f, '\\') >= 0}
}

// elemWords is the elements the word el of NAME=(…) stands for, split and
// globbed as bash does. ok is false when stele cannot say which.
func (p *parser) elemWords(el word) (vals []string, ok bool) {
	var words []word
	switch {
	case el.braced:
		words = el.alts
	case el.listed:
		words, ok = p.listWords(el)
		if !ok {
			return nil, false
		}
	case el.split && !el.sub:
		name, only := varOnly(el.raw)
		v, known := p.vars[name]
		if !only || !known || p.dyn[name] || !p.defaultIFS() || !p.res.expand(len(v)) {
			return nil, false
		}
		for _, f := range strings.Fields(v) {
			words = append(words, fieldWord(f))
		}
	default:
		return p.elemWord(el)
	}
	for _, w := range words {
		vs, ok := p.elemWord(w)
		if !ok || len(vals) > maxElems {
			return nil, false
		}
		vals = append(vals, vs...)
	}
	return vals, true
}

// elemWord is elemWords for a word bash neither splits nor expands further.
func (p *parser) elemWord(w word) ([]string, bool) {
	switch {
	case w.dynamic || w.split || w.procsub || w.tilde:
		return nil, false
	case strings.HasPrefix(w.raw, "[") && strings.Contains(w.raw, "]="):
		return nil, false // [3]=x: an index of its own
	case w.glob:
		return p.forGlob(w)
	case w.text == "" && emptyExpansion(w.raw):
		return nil, true
	}
	return []string{w.text}, true
}

// arrIndex is the value of the subscript s: a number, a variable that holds
// one, or one of those plus or minus another.
func (p *parser) arrIndex(w *word, s string) (int, bool) {
	s = strings.TrimSpace(s)
	if k := strings.LastIndexAny(s, "+-"); k > 0 && len(s) <= 64 {
		a, aok := p.arrIndex(w, s[:k])
		b, bok := p.arrIndex(w, s[k+1:])
		if s[k] == '-' {
			b = -b
		}
		return a + b, aok && bok
	}
	sign := 1
	if t, ok := strings.CutPrefix(s, "-"); ok {
		s, sign = t, -1
	}
	if n, ok := number(s); ok {
		return sign * n, true
	}
	if t, ok := strings.CutPrefix(s, "$"); ok {
		s = strings.TrimSuffix(strings.TrimPrefix(t, "{"), "}")
	}
	if s == "" || nameLen(s) != len(s) {
		return 0, false
	}
	v, known := p.vars[s]
	p.dep(w, s)
	if !known || p.dyn[s] {
		return 0, false
	}
	n, ok := number(v)
	return sign * n, ok
}

// number is s as a decimal number of at most nine digits; one with a leading
// zero is octal to bash, and not read.
func number(s string) (int, bool) {
	if !digits(s) || len(s) > 9 || len(s) > 1 && s[0] == '0' {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// arrayRef writes ${A[…]}, ${#A[@]} and ${!A[@]} to b, for an array or a
// variable stele holds. It reports whether it read the text; if not, the caller
// reads it as before. A form it does not model is an unknown word that asks when
// written through. "${A[@]}" of several words leaves them in w.list, which
// listWords makes words of where the word is that expansion alone.
func (p *parser) arrayRef(b *strings.Builder, w *word, text string, quoted bool) bool {
	s, op := text, byte(0)
	if len(s) > 1 && (s[0] == '#' || s[0] == '!') {
		s, op = s[1:], s[0]
	}
	n := nameLen(s)
	if n == 0 || n >= len(s) || s[n] != '[' {
		return false
	}
	name := s[:n]
	k := strings.IndexByte(s[n:], ']')
	if k < 0 {
		return false
	}
	idx, rest := s[n+1:n+k], s[n+k+1:]
	lost := func() bool {
		w.dynamic, w.param = true, true
		return true
	}
	if p.dyn[nameref+name] {
		return lost()
	}
	all := idx == "@" || idx == "*"
	if p.dyn[goneArr+name] && !(p.dyn[name] && (p.dyn[subVar+name] || p.dyn[lostVar+name])) {
		// NAME=value gave a lost array its first element, and no more. A name
		// still unknown is read below, which asks for its own reason.
		if all || op != 0 || rest != "" {
			return lost()
		}
		if i, ok := p.arrIndex(w, idx); !ok || i != 0 {
			return lost()
		}
	}
	if p.dyn[name] {
		return false
	}
	enc, isArr := p.vars[arrKey+name]
	v, known := p.vars[name]
	if !isArr && !known {
		return false
	}
	p.dep(w, name)
	p.dep(w, arrKey+name)
	es := []string{v}
	if isArr {
		var ok bool
		if es, ok = p.elems(enc); !ok {
			return lost()
		}
	}
	if rest != "" {
		if strings.HasPrefix(rest, "=") || strings.HasPrefix(rest, ":=") {
			p.loseArray(name, false, true) // ${A[1]:=q} assigns an element
		}
		return lost() // an operator or a slice
	}
	switch {
	case op != 0 && !all:
		return lost()
	case op == '#':
		b.WriteString(strconv.Itoa(len(es)))
	case all:
		if op == '!' {
			keys := make([]string, len(es))
			for i := range es {
				keys[i] = strconv.Itoa(i)
			}
			es = keys
		}
		switch {
		case idx == "*" && quoted:
			sep := " "
			if ifs, set := p.vars["IFS"]; set {
				sep = ifs[:min(1, len(ifs))]
			}
			if p.res.ifsEnv || p.dyn["IFS"] {
				return lost()
			}
			size := 0
			for _, e := range es {
				size += len(e) + 1
			}
			if !p.res.expand(size) {
				return lost()
			}
			w.expanded(b, strings.Join(es, sep), true, false, false)
		case len(es) == 1:
			w.expanded(b, es[0], quoted, false, p.splitsFor(w, es[0], quoted))
		default:
			w.list, w.listed = es, true
			return lost()
		}
	default:
		i, ok := p.arrIndex(w, idx)
		if i < 0 {
			i += len(es)
		}
		switch {
		case !ok || i < 0:
			return lost()
		case i < len(es):
			if !p.res.expand(len(es[i])) {
				return lost()
			}
			w.expanded(b, es[i], quoted, false, p.splitsFor(w, es[i], quoted))
		}
	}
	return true
}

// wholeList reports whether raw is ${A[@]}, "${A[@]}", ${A[*]} or the keys
// ${!A[@]}, and nothing else, and whether it is quoted.
func wholeList(raw string) (quoted, ok bool) {
	if len(raw) > 1 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		raw, quoted = raw[1:len(raw)-1], true
	}
	s, ok := strings.CutPrefix(raw, "${")
	if !ok || !strings.HasSuffix(s, "}") {
		return false, false
	}
	s = strings.TrimPrefix(s[:len(s)-1], "!")
	sub := s[nameLen(s):]
	return quoted, sub == "[@]" || sub == "[*]" && !quoted
}

// listWords is the words "${A[@]}" and the like stand for, when w is that alone.
func (p *parser) listWords(w word) ([]word, bool) {
	if !w.listed {
		return nil, false
	}
	quoted, ok := wholeList(w.raw)
	if !ok || !p.chargeArgs(len(w.list)) {
		return nil, false
	}
	out := make([]word, 0, len(w.list))
	for _, e := range w.list {
		switch {
		case quoted:
			out = append(out, word{raw: "'" + e + "'", text: e, deps: w.deps})
		case !p.defaultIFS():
			return nil, false
		default:
			if !p.res.expand(len(e)) {
				return nil, false
			}
			for _, f := range strings.Fields(e) {
				fw := fieldWord(f)
				fw.deps = w.deps
				out = append(out, fw)
			}
		}
	}
	return out, true
}

// expandArrays replaces the words that are "${A[@]}" and the like with the
// array's.
func (p *parser) expandArrays(words []word) []word {
	var out []word
	for i, w := range words {
		rep, ok := p.listWords(w)
		if !ok {
			if out != nil {
				out = append(out, w)
			}
			continue
		}
		if out == nil {
			out = append(make([]word, 0, len(words)+len(rep)), words[:i]...)
		}
		out = append(out, rep...)
	}
	if out == nil {
		return words
	}
	return out
}
