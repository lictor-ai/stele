package shell

import (
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Brace expansion (D117, #205). bash rewrites a word that holds an unquoted
// {a,b} or {1..3} into several, before it expands anything else, so touch
// {a,b} makes two files. readWord notes the unquoted { } and , it writes (lit);
// when a word holds a { and a }, the pieces between them are put together as
// bash's brace_expand does, within a budget, and the word keeps the words it
// stands for in alts. Quoted braces, ${…}, {} and {a}, which have no comma and
// are not a sequence, stay as they are.
//
// bash's rule is not a plain matching of braces: a { starts an expansion only
// if a } follows it at its own level after a top-level comma or a "..", so in
// {a}b,c} the first } is a character and the group is a}b and c. A { with no
// such } is a character, and the text after it is read again.

// The budgets of brace expansion. A word may become maxBraceWords words, all
// of a command's words maxBraced in all, and a group may nest maxBraceDepth
// deep; the bytes written are counted too, and the steps spent finding the
// braces that match. Past one the word is not read: it is unknown and the
// command is Over.
const (
	maxBraceWords = 1024
	maxBraced     = 16384
	maxBraceDepth = 64
	maxBraceBytes = 1 << 20
	maxBraceScan  = 1 << 16
)

// lit is an unquoted character a word wrote as itself, one of ~ : { } and ,:
// its index in the word's text and in its raw form.
type lit struct {
	at, raw int
	c       byte
}

// litChars are the characters readWord notes in a word's lit.
const litChars = "~:{},"

// bfrag is a piece of a word: its text and its raw form, the indexes of its
// quoted characters and its ~ and : that were written unquoted.
type bfrag struct {
	text, raw string
	quoted    []int
	lit       []lit
}

// cat is a followed by b.
func (a bfrag) cat(b bfrag) bfrag {
	r := bfrag{text: a.text + b.text, raw: a.raw + b.raw}
	r.quoted = slices.Concat(a.quoted, shiftInts(b.quoted, len(a.text)))
	r.lit = slices.Concat(a.lit, shiftLits(b.lit, len(a.text), len(a.raw)))
	return r
}

func shiftInts(s []int, by int) []int {
	if by == 0 || len(s) == 0 {
		return s
	}
	r := make([]int, len(s))
	for i, v := range s {
		r[i] = v + by
	}
	return r
}

func shiftLits(s []lit, text, raw int) []lit {
	if (text == 0 && raw == 0) || len(s) == 0 {
		return s
	}
	r := make([]lit, len(s))
	for i, l := range s {
		r[i] = lit{l.at + text, l.raw + raw, l.c}
	}
	return r
}

// bnode is a part of a word in order: a piece written as it is, a group of
// alternatives or a sequence. n is how many words it stands for, saturated at
// maxBraceWords+1.
type bnode struct {
	piece *bfrag
	alts  [][]bnode
	seq   []string
	n     int
}

func satMul(a, b int) int {
	if a == 0 || b == 0 {
		return 0
	}
	if a > maxBraceWords/b {
		return maxBraceWords + 1
	}
	return a * b
}

func satAdd(a, b int) int { return min(a+b, maxBraceWords+1) }

// count is the number of words items stand for.
func count(items []bnode) int {
	n := 1
	for _, it := range items {
		n = satMul(n, it.n)
	}
	return n
}

// brace reads the braces of one word.
type brace struct {
	w    *word
	toks []lit  // the { } and , written unquoted, in order
	dots []int8 // for the gap before each token (len(toks) is the end): 0 not looked at, 1 holds a .., 2 not, 3 cannot be told
	work int    // bytes copied, a cost tests bound
	scan int    // steps spent finding where a group closes, up to maxBraceScan
	room int    // the words the command may still write
	dynIn bool  // an expansion stele cannot read is inside a group that expands
	bad  bool
}

// expandBraces expands the braces of w, as written, into w.alts. It sets w.braced
// when bash expands any. When the word is too big or not readable it is left as
// one unknown word and the command is Over.
func (p *parser) expandBraces(w *word) {
	var toks []lit
	opens, closes := 0, 0
	for _, l := range w.lit {
		switch l.c {
		case '{':
			opens++
		case '}':
			closes++
		case ',':
		default:
			continue
		}
		toks = append(toks, l)
	}
	if opens == 0 || closes == 0 {
		return
	}
	r := p.res
	if r.braced > maxBraced {
		p.braceOver(w) // the budget of the command is spent: nothing more is generated
		return
	}
	b := &brace{w: w, toks: toks, dots: make([]int8, len(toks)+1), room: maxBraced - r.braced}
	root := b.parse(0, len(toks), 0, 0, len(w.text), len(w.raw), 0)
	r.braceWork += len(toks) + b.work + b.scan
	if b.bad {
		p.braceOver(w)
		return
	}
	expanded := false
	for _, n := range root {
		if n.piece == nil {
			expanded = true
		}
	}
	if !expanded {
		return // nothing to expand: bash leaves the word as it is
	}
	// set +B and set +o braceexpand turn it off: the word is as written, and stele
	// does not follow which commands they reach. An expansion it cannot read inside
	// a group is not one word: the words it stands for are not known.
	if r.noBrace || b.dynIn {
		p.braceOver(w)
		return
	}
	// $x{a,b} is $xa and $xb: bash expands the braces before it reads the
	// name. A { right after a name is not read.
	for _, n := range w.nameAt {
		for _, t := range toks {
			if t.c == '{' && t.at == n {
				p.braceOver(w)
				return
			}
		}
	}
	total := count(root)
	if total > maxBraceWords || r.braced+total > maxBraced {
		r.braced = maxBraced + 1
		p.braceOver(w)
		return
	}
	frags, ok := p.gen(root)
	if !ok {
		p.braceOver(w)
		return
	}
	r.braced += len(frags)
	w.braced = true
	for _, f := range frags {
		if f.raw == "" { // an empty word is gone
			continue
		}
		v := *w
		v.text, v.raw, v.quoted, v.lit = f.text, f.raw, slices.Clone(f.quoted), f.lit
		v.deps = slices.Clone(w.deps)
		v.alts, v.braced, v.nameAt, v.dyn = nil, false, nil, nil
		v.glob = w.glob && strings.ContainsAny(f.text, "*?[")
		p.tail(&v)
		w.alts = append(w.alts, v)
	}
}

// braceOver leaves w as one unknown word: its braces were too many or not
// readable.
func (p *parser) braceOver(w *word) {
	p.res.over = true
	w.dynamic = true
	w.braced = false
	w.alts = nil
}

// piece is the text between two positions, as it was written.
func (b *brace) piece(from, to, rfrom, rto int) bnode {
	w := b.w
	f := bfrag{text: w.text[from:to], raw: w.raw[rfrom:rto]}
	lo := sort.SearchInts(w.quoted, from)
	hi := sort.SearchInts(w.quoted, to)
	if hi > lo {
		f.quoted = shiftInts(w.quoted[lo:hi], -from)
	}
	for i := sort.Search(len(w.lit), func(i int) bool { return w.lit[i].at >= from }); i < len(w.lit) && w.lit[i].at < to; i++ {
		if l := w.lit[i]; l.c == '~' || l.c == ':' {
			f.lit = append(f.lit, lit{l.at - from, l.raw - rfrom, l.c})
		}
	}
	b.work += len(f.text) + len(f.raw)
	return bnode{piece: &f, n: 1}
}

// hasComma reports whether s holds a comma that a backslash does not escape: at
// any depth, and quoted too, as bash looks for one before it decides whether
// the group is a sequence.
func hasComma(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case ',':
			return true
		}
	}
	return false
}

// ws is brace_whitespace: the end of the text or a blank.
func ws(raw string, i int) bool {
	return i < 0 || i >= len(raw) || raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\n'
}

// dotsBefore reports whether the gap before token k holds a "..", which counts
// as a comma to the group around it: one not followed by a }.
func (b *brace) dotsBefore(k int) bool {
	if b.dots[k] == 0 {
		w := b.w
		prev := -1
		if k > 0 {
			prev = b.toks[k-1].raw
		}
		cur, next := len(w.raw), byte(0)
		if k < len(b.toks) {
			cur, next = b.toks[k].raw, b.toks[k].c
		}
		gap := w.raw[prev+1 : cur]
		b.scan += len(gap)
		b.dots[k] = 2
		if strings.Contains(gap, "..") {
			switch dots, ok := unquotedDots(gap, next); {
			case !ok:
				b.dots[k] = 3 // a substitution: which dots are written is not known
			case dots:
				b.dots[k] = 1
			}
		}
	}
	if b.dots[k] == 3 {
		b.bad = true
	}
	return b.dots[k] == 1
}

// unquotedDots reports whether the raw text s, which starts and ends outside any
// quote, holds a ".." that is not quoted or escaped and is not followed by a }
// (next follows s). ok is false when a command substitution makes it unknown.
func unquotedDots(s string, next byte) (dots, ok bool) {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			i++
		case '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return false, false
			}
			i += j + 1
		case '"':
			for i++; i < len(s) && s[i] != '"'; i++ {
				switch {
				case s[i] == '\\':
					i++
				case s[i] == '`' || s[i] == '$' && i+1 < len(s) && s[i+1] == '(':
					return false, false
				}
			}
		case '`':
			return false, false
		case '$', '<', '>':
			if i+1 < len(s) && s[i+1] == '(' {
				return false, false
			}
			if c == '$' && i+1 < len(s) && s[i+1] == '{' { // ${…}: read as one
				j := strings.IndexByte(s[i:], '}')
				if j < 0 {
					return false, false
				}
				i += j
			}
		case '.':
			if i+1 < len(s) && s[i+1] == '.' {
				after := next
				if i+2 < len(s) {
					after = s[i+2]
				}
				if after != '}' {
					dots = true
				}
			}
		}
	}
	return dots, true
}

// close finds the } that closes the { at token k, among the tokens before hi:
// the first at its own level that follows a comma or a .. at its level. -1 if
// there is none.
func (b *brace) close(k, hi int) int {
	level, commas := 0, 0
	for j := k + 1; j < hi; j++ {
		if b.scan++; b.scan > maxBraceScan {
			b.bad = true
			return -1
		}
		if level == 0 && b.dotsBefore(j) {
			commas++
		}
		switch b.toks[j].c {
		case '}':
			if level == 0 && commas > 0 {
				return j
			}
			if level > 0 {
				level--
			}
		case '{':
			level++
		case ',':
			if level == 0 {
				commas++
			}
		}
	}
	return -1
}

// parse reads the tokens lo to hi, the text from tpos to tend and its raw form
// from rpos to rend, as bash's brace_expand reads a string.
func (b *brace) parse(lo, hi, tpos, rpos, tend, rend, depth int) []bnode {
	var out []bnode
	if depth > maxBraceDepth {
		b.bad = true
		return nil
	}
	raw := b.w.raw
	ft, fr := tpos, rpos // where the text not yet in a node starts
	base := rpos         // where the string bash is reading starts: after a group, what follows it
	flush := func(t, r int) {
		if t > ft || r > fr {
			out = append(out, b.piece(ft, t, fr, r))
		}
	}
	for k := lo; k < hi && !b.bad; {
		t := b.toks[k]
		if t.c != '{' {
			k++
			continue
		}
		// A { alone, or before a }, at the start or after a blank, is a character.
		prevWS := t.raw == base || ws(raw, t.raw-1)
		nextWS := t.raw+1 >= rend || ws(raw, t.raw+1) || raw[t.raw+1] == '}'
		if prevWS && nextWS {
			k++
			continue
		}
		c := b.close(k, hi)
		if c < 0 {
			k++ // no } for it: a character, and the text after it is read again
			continue
		}
		// The commas at the group's own level.
		var commas []int
		level := 0
		for j := k + 1; j < c; j++ {
			switch b.toks[j].c {
			case '{':
				level++
			case '}':
				if level > 0 {
					level--
				}
			case ',':
				if level == 0 {
					commas = append(commas, j)
				}
			}
		}
		end := b.toks[c]
		if len(commas) == 0 && !hasComma(raw[t.raw+1:end.raw]) {
			// Only a .. makes it a group: a sequence, or the text as it is. (A comma
			// in a group inside it, or quoted, makes it one alternative instead.)
			if seq, ok := sequence(b.w.text[t.at+1:end.at], raw[t.raw+1:end.raw], min(maxBraceWords, b.room)); ok {
				for _, s := range seq {
					b.work += len(s)
				}
				n := bnode{seq: seq, n: len(seq)}
				if len(seq) == 0 {
					b.bad = true // past the budget
				}
				flush(t.at, t.raw)
				out = append(out, n)
				ft, fr = end.at+1, end.raw+1
			}
			base = end.raw + 1
			k = c + 1
			continue
		}
		for _, d := range b.w.dyn {
			if d[0] > t.raw && d[1] <= end.raw {
				b.dynIn = true
			}
		}
		flush(t.at, t.raw)
		n := bnode{}
		from, rfrom, tfrom := k+1, t.raw+1, t.at+1
		for _, cj := range append(commas, c) {
			e := b.toks[cj]
			alt := b.parse(from, cj, tfrom, rfrom, e.at, e.raw, depth+1)
			n.alts = append(n.alts, alt)
			n.n = satAdd(n.n, count(alt))
			from, rfrom, tfrom = cj+1, e.raw+1, e.at+1
		}
		out = append(out, n)
		ft, fr = end.at+1, end.raw+1
		base = end.raw + 1
		k = c + 1
	}
	flush(tend, rend)
	return out
}

// gen is the words items stand for, in bash's order: the first node varies
// slowest.
func (p *parser) gen(items []bnode) ([]bfrag, bool) {
	acc := []bfrag{{}}
	for _, it := range items {
		var part []bfrag
		switch {
		case it.piece != nil:
			part = []bfrag{*it.piece}
		case it.seq != nil:
			for _, s := range it.seq {
				part = append(part, bfrag{text: s, raw: s})
			}
		default:
			for _, a := range it.alts {
				fs, ok := p.gen(a)
				if !ok {
					return nil, false
				}
				part = append(part, fs...)
			}
		}
		if len(acc)*len(part) > maxBraceWords {
			return nil, false
		}
		next := make([]bfrag, 0, len(acc)*len(part))
		for _, a := range acc {
			for _, b := range part {
				c := a.cat(b)
				p.res.braceWork += len(c.text) + len(c.raw) + 1
				if p.res.braceBytes += len(c.text) + len(c.raw); p.res.braceBytes > maxBraceBytes {
					return nil, false
				}
				next = append(next, c)
			}
		}
		acc = next
	}
	return acc, true
}

// sequence reads the inside of a group as a sequence, {1..3}, {a..e..2},
// {01..10}, as bash does. text is the inside as the word's text holds it, and
// raw as it was written: they must be the same, as {1..$n} is read before $n
// is, so it is no sequence. ok is false for what bash leaves as written; a
// sequence of more than maxBraceWords terms is returned empty, ok set.
func sequence(text, raw string, limit int) (seq []string, ok bool) {
	if text != raw {
		return nil, false
	}
	parts := strings.Split(text, "..")
	if len(parts) < 2 || len(parts) > 3 {
		return nil, false
	}
	lhs, rhs := parts[0], parts[1]
	incr := int64(1)
	if len(parts) == 3 {
		v, ok := parseInt(parts[2])
		if !ok {
			return nil, false
		}
		incr = v
	}
	if incr == 0 {
		incr = 1
	}
	step := uint64(incr)
	if incr < 0 {
		step = -uint64(incr)
	}
	a, aok := parseInt(lhs)
	z, zok := parseInt(rhs)
	switch {
	case aok && zok:
		width := 0
		if len(lhs) > 1 && lhs[0] == '0' || len(lhs) > 2 && lhs[0] == '-' && lhs[1] == '0' {
			width = len(lhs)
		}
		if len(rhs) > 1 && rhs[0] == '0' && width < len(rhs) || len(rhs) > 2 && rhs[0] == '-' && rhs[1] == '0' && width < len(rhs) {
			width = len(rhs)
		}
		return span(uint64(a), uint64(z), a <= z, step, limit, func(v uint64) string {
			s := strconv.FormatInt(int64(v), 10)
			if width > len(s) {
				neg := strings.HasPrefix(s, "-")
				if neg {
					s = s[1:]
				}
				s = strings.Repeat("0", width-len(s)-btoi(neg)) + s
				if neg {
					s = "-" + s
				}
			}
			return s
		}), true
	case !aok && !zok && len(lhs) == 1 && len(rhs) == 1 && letter(lhs[0]) && letter(rhs[0]):
		return span(uint64(lhs[0]), uint64(rhs[0]), lhs[0] <= rhs[0], step, limit, func(v uint64) string { return string(rune(v)) }), true
	}
	return nil, false
}

// parseInt reads an integer as bash does: an optional sign and digits.
func parseInt(s string) (int64, bool) {
	if s == "" || strings.ContainsAny(s[1:], "+-") {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= '0' && s[i] <= '9') && !(i == 0 && (s[i] == '+' || s[i] == '-') && len(s) > 1) {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}

// span is the terms from a to z, step apart, each written by format: none when
// there are more than maxBraceWords.
func span(a, z uint64, up bool, step uint64, limit int, format func(uint64) string) []string {
	var diff uint64
	if up {
		diff = z - a
	} else {
		diff = a - z
	}
	if diff/step >= uint64(limit) {
		return []string{}
	}
	seq := []string{}
	for k := uint64(0); k*step <= diff; k++ {
		if up {
			seq = append(seq, format(a+k*step))
		} else {
			seq = append(seq, format(a-k*step))
		}
	}
	return seq
}
