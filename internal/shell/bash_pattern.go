package shell

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Parameter operators on a known value (D127): ${v%pat}, ${v%%pat}, ${v#pat},
// ${v##pat}, ${v/pat/rep}, ${v//pat/rep}, ${v/#pat/rep}, ${v/%pat/rep},
// ${v:off}, ${v:off:len}, ${v^}, ${v^^}, ${v,}, ${v,,}, ${v~}, ${v~~} and ${#v}
// are read when the value is known and the pattern is written out: literal
// characters, quotes around them, a backslash before one, and bash's glob (* ?
// and a bracket set). What bash would expand in the pattern or the replacement
// ($, a backtick, ~), an extended glob, a class stele does not know, an unquoted
// & in a replacement (patsub_replacement, bash 5.2), a value that is not ASCII
// (bash counts and cuts by locale) and an operand it cannot read leave the word
// unknown, as before. Checked against Git Bash 5.2.37.

const (
	maxPatValue = 4096    // the longest value an operator is applied to
	maxPatToks  = 256     // the longest pattern, in matchers
	maxPatWork  = 1 << 22 // steps the matching of a command costs, in all
)

// patChar is one character of a pattern or a replacement as written, and whether
// a quote or a backslash quoted it: quoted, it matches itself.
type patChar struct {
	c      byte
	quoted bool
}

// scanPat reads s up to the first unquoted stop (0: to its end) as bash reads a
// pattern or a replacement. n is how much it read, and ok is false when the text
// holds what stele does not follow. outer is set inside double quotes, where a
// single quote is not one in every version of bash.
func scanPat(s string, stop byte, outer, replacement bool) (cs []patChar, n int, ok bool) {
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case stop != 0 && c == stop:
			return cs, i, true
		case c == '\\':
			if i+1 >= len(s) || s[i+1] == '\n' {
				return nil, 0, false
			}
			if replacement && s[i+1] == '&' {
				return nil, 0, false // \& is & in 5.2, \& in an older bash
			}
			cs = append(cs, patChar{s[i+1], true})
			i += 2
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if outer || j < 0 {
				return nil, 0, false
			}
			for _, q := range []byte(s[i+1 : i+1+j]) {
				cs = append(cs, patChar{q, true})
			}
			i += j + 2
		case c == '"':
			j := i + 1
			for j < len(s) && s[j] != '"' {
				if s[j] == '$' || s[j] == '`' || s[j] == '\\' {
					return nil, 0, false
				}
				j++
			}
			if j >= len(s) {
				return nil, 0, false
			}
			for _, q := range []byte(s[i+1 : j]) {
				cs = append(cs, patChar{q, true})
			}
			i = j + 1
		case c == '$' || c == '`' || c == '~':
			return nil, 0, false
		case c == '&' && replacement:
			return nil, 0, false // the matched text, in bash 5.2
		case c >= 0x80 || c == 0:
			return nil, 0, false
		default:
			cs = append(cs, patChar{c, false})
			i++
		}
	}
	return cs, i, true
}

// patTok is one matcher of a compiled pattern.
type patTok struct {
	kind byte // 'l' a character, '?' any one, '*' any run, 's' a set
	c    byte
	set  *[256]bool
}

// patClasses are the character classes of a bracket set, in the C locale.
var patClasses = map[string]func(byte) bool{
	"alpha": func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' },
	"digit": func(c byte) bool { return c >= '0' && c <= '9' },
	"alnum": func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' },
	"upper": func(c byte) bool { return c >= 'A' && c <= 'Z' },
	"lower": func(c byte) bool { return c >= 'a' && c <= 'z' },
	"space": func(c byte) bool { return c == ' ' || c >= '\t' && c <= '\r' },
	"blank": func(c byte) bool { return c == ' ' || c == '\t' },
	"punct": func(c byte) bool {
		return c > ' ' && c < 0x7f && !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9')
	},
	"print":  func(c byte) bool { return c >= ' ' && c < 0x7f },
	"graph":  func(c byte) bool { return c > ' ' && c < 0x7f },
	"cntrl":  func(c byte) bool { return c < ' ' || c == 0x7f },
	"xdigit": func(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' },
}

// compilePat reads cs as a glob. ok is false for what stele does not follow:
// an extended glob, an equivalence class or collating symbol, a class it does not
// know, a range that runs backwards, a pattern past its cap.
func compilePat(cs []patChar) (toks []patTok, ok bool) {
	for i := 0; i < len(cs); {
		c := cs[i]
		if len(toks) >= maxPatToks {
			return nil, false
		}
		if c.quoted {
			toks = append(toks, patTok{kind: 'l', c: c.c})
			i++
			continue
		}
		if strings.IndexByte("?*+@!", c.c) >= 0 && i+1 < len(cs) && !cs[i+1].quoted && cs[i+1].c == '(' {
			return nil, false // an extended glob, which shopt turns on
		}
		switch c.c {
		case '*':
			if len(toks) == 0 || toks[len(toks)-1].kind != '*' {
				toks = append(toks, patTok{kind: '*'})
			}
			i++
		case '?':
			toks = append(toks, patTok{kind: '?'})
			i++
		case '[':
			set, n, found, good := bracketSet(cs[i:])
			if !good {
				return nil, false
			}
			if !found { // no closing ]: a [ is itself
				toks = append(toks, patTok{kind: 'l', c: '['})
				i++
				continue
			}
			toks = append(toks, patTok{kind: 's', set: set})
			i += n
		default:
			toks = append(toks, patTok{kind: 'l', c: c.c})
			i++
		}
	}
	return toks, true
}

// bracketSet reads the set that cs starts, which starts with an unquoted [. found
// is false when nothing closes it. n is its length.
func bracketSet(cs []patChar) (set *[256]bool, n int, found, ok bool) {
	i := 1
	negate := false
	if i < len(cs) && !cs[i].quoted && (cs[i].c == '!' || cs[i].c == '^') {
		negate = true
		i++
		if i < len(cs) && !cs[i].quoted && cs[i].c == ']' {
			return nil, 0, false, false // bash's // does not read [!]x] as a set (checked)
		}
	}
	var in [256]bool
	first := true
	var prev int = -1 // the last member that may start a range
	for ; i < len(cs); i++ {
		c := cs[i]
		if !c.quoted && c.c == ']' && !first {
			if negate {
				for k := range in {
					in[k] = !in[k]
				}
			}
			return &in, i + 1, true, true
		}
		first = false
		if !c.quoted && c.c == '[' && i+1 < len(cs) && !cs[i+1].quoted && strings.IndexByte(":.=", cs[i+1].c) >= 0 {
			if cs[i+1].c != ':' {
				return nil, 0, false, false // [=a=] and [.a.] are collation
			}
			j := i + 2
			var name []byte
			for j < len(cs) && !(cs[j].c == ':' && !cs[j].quoted) {
				if cs[j].quoted {
					return nil, 0, false, false
				}
				name = append(name, cs[j].c)
				j++
			}
			if j+1 >= len(cs) || cs[j+1].c != ']' || cs[j+1].quoted {
				return nil, 0, false, false
			}
			f := patClasses[string(name)]
			if f == nil {
				return nil, 0, false, false
			}
			for k := 0; k < 128; k++ {
				if f(byte(k)) {
					in[k] = true
				}
			}
			i = j + 1
			prev = -1
			continue
		}
		if !c.quoted && c.c == '-' && prev >= 0 && i+1 < len(cs) && !(cs[i+1].c == ']' && !cs[i+1].quoted) {
			hi := cs[i+1]
			if !hi.quoted && hi.c == '[' {
				return nil, 0, false, false
			}
			if int(hi.c) < prev {
				return nil, 0, false, false // a range that runs backwards
			}
			for k := prev; k <= int(hi.c); k++ {
				in[k] = true
			}
			i++
			prev = -1
			continue
		}
		in[c.c] = true
		prev = int(c.c)
	}
	return nil, 0, false, true // not closed
}

// matcher holds patMatch's buffers, used again for each start: allocating them
// per position would cost gigabytes on a long value.
type matcher struct {
	ends, cur, next []bool
	used            int // ends[:used] may hold a true
}

// patMatch reports, for each length k, whether toks match s[start:start+k]
// whole; past the end of what it returns, they do not. The result is m's, good
// until the next call. work counts the steps; past maxPatWork the answer is not
// given (ok false).
func patMatch(toks []patTok, s string, start int, work *int, m *matcher) (ends []bool, ok bool) {
	n := len(toks)
	if *work += n + 1; *work > maxPatWork {
		return nil, false
	}
	if len(m.ends) < len(s)+1 {
		m.ends, m.used = make([]bool, max(len(s)+1, 64)), 0
	}
	if len(m.cur) < n+1 {
		m.cur, m.next = make([]bool, maxPatToks+2), make([]bool, maxPatToks+2)
	}
	clear(m.ends[:m.used])
	m.used = 0
	cur, next := m.cur[:n+1], m.next[:n+1]
	clear(cur)
	cur[0] = true
	closeStars := func(set []bool) {
		for i := 0; i < n; i++ {
			if set[i] && toks[i].kind == '*' {
				set[i+1] = true
			}
		}
	}
	closeStars(cur)
	for pos := start; ; pos++ {
		if cur[n] {
			m.ends[pos-start] = true
			m.used = pos - start + 1
		}
		if pos >= len(s) {
			break
		}
		if *work += n + 1; *work > maxPatWork {
			return nil, false
		}
		c := s[pos]
		clear(next)
		live := false
		for i := 0; i < n; i++ {
			if !cur[i] {
				continue
			}
			t := toks[i]
			switch t.kind {
			case '*':
				next[i], live = true, true
			case '?':
				next[i+1], live = true, true
			case 'l':
				if t.c == c {
					next[i+1], live = true, true
				}
			case 's':
				if t.set[c] {
					next[i+1], live = true, true
				}
			}
		}
		if !live {
			break
		}
		closeStars(next)
		cur, next = next, cur
	}
	return m.ends[:m.used], true
}

// reverseToks is toks in the other order, to match a suffix as a prefix.
func reverseToks(toks []patTok) []patTok {
	r := make([]patTok, len(toks))
	for i, t := range toks {
		r[len(toks)-1-i] = t
	}
	return r
}

func reverseStr(s string) string {
	b := []byte(s)
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

// removePat is ${v#pat}, ${v##pat}, ${v%pat} and ${v%%pat}.
func removePat(v string, toks []patTok, suffix, longest bool, work *int, m *matcher) (string, bool) {
	if len(toks) == 0 {
		return v, true
	}
	s, t := v, toks
	if suffix {
		s, t = reverseStr(v), reverseToks(toks)
	}
	ends, ok := patMatch(t, s, 0, work, m)
	if !ok {
		return "", false
	}
	cut := -1
	for k := 0; k < len(ends); k++ {
		if ends[k] {
			cut = k
			if !longest {
				break
			}
		}
	}
	if cut < 0 {
		return v, true
	}
	if suffix {
		return v[:len(v)-cut], true
	}
	return v[cut:], true
}

// substPat is ${v/pat/rep}, ${v//pat/rep}, ${v/#pat/rep} and ${v/%pat/rep}.
func substPat(v string, toks []patTok, rep string, mode byte, work *int, m *matcher) (string, bool) {
	switch mode {
	case '#':
		if len(toks) == 0 {
			return rep + v, true
		}
		ends, ok := patMatch(toks, v, 0, work, m)
		if !ok {
			return "", false
		}
		for k := len(ends) - 1; k >= 0; k-- {
			if ends[k] {
				return rep + v[k:], true
			}
		}
		return v, true
	case '%':
		if len(toks) == 0 {
			return v + rep, true
		}
		for st := 0; st <= len(v); st++ {
			ends, ok := patMatch(toks, v, st, work, m)
			if !ok {
				return "", false
			}
			if k := len(v) - st; k < len(ends) && ends[k] {
				return v[:st] + rep, true
			}
		}
		return v, true
	}
	if len(toks) == 0 {
		return v, true
	}
	var out strings.Builder
	for i := 0; i < len(v); {
		ends, ok := patMatch(toks, v, i, work, m)
		if !ok {
			return "", false
		}
		best := 0
		for k := len(ends) - 1; k > 0; k-- {
			if ends[k] {
				best = k
				break
			}
		}
		if best == 0 {
			out.WriteByte(v[i])
			i++
			continue
		}
		if *work += len(rep); *work > maxPatWork {
			return "", false // a long replacement, many times
		}
		out.WriteString(rep)
		i += best
		if mode != 'g' { // a single / replaces the first match only
			out.WriteString(v[i:])
			return out.String(), true
		}
	}
	return out.String(), true
}

// asciiOnly reports whether s holds no byte past ASCII.
func asciiOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// intArg reads a plain decimal number, with a sign, as bash's arithmetic does:
// no leading zero (octal), no hex, no expression.
func intArg(s string) (int, bool) {
	s = strings.TrimSpace(s)
	t := strings.TrimPrefix(s, "-")
	if t == "" || len(t) > 6 || (len(t) > 1 && t[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(t); i++ {
		if t[i] < '0' || t[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// substring is ${v:off} and ${v:off:len}.
func substring(v, spec string) (string, bool) {
	offS, lenS, hasLen := strings.Cut(spec, ":")
	off, ok := intArg(offS)
	if !ok {
		return "", false
	}
	n := len(v)
	if off < 0 {
		off += n
		if off < 0 {
			return "", false // bash gives nothing: not read
		}
	}
	if off > n {
		return "", true
	}
	end := n
	if hasLen {
		l, ok := intArg(lenS)
		if !ok {
			return "", false
		}
		if l >= 0 {
			end = min(n, off+l)
		} else {
			end = n + l
			if end < off {
				return "", false // bash fails: "substring expression < 0"
			}
		}
	}
	return v[off:end], true
}

// caseMod is ${v^}, ${v^^}, ${v,}, ${v,,}, ${v~} and ${v~~}: op is the character,
// all is set when it is doubled, toks is the pattern a character must match, if
// one was written.
func caseMod(v string, op byte, all bool, toks []patTok, hasPat bool, work *int, m *matcher) (string, bool) {
	b := []byte(v)
	for i := 0; i < len(b); i++ {
		if hasPat {
			ends, ok := patMatch(toks, string(b[i:i+1]), 0, work, m)
			if !ok {
				return "", false
			}
			if len(ends) < 2 || !ends[1] {
				if !all {
					break
				}
				continue
			}
		}
		c := b[i]
		upper, lower := c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z'
		switch op {
		case '^':
			if lower {
				b[i] = c - 32
			}
		case ',':
			if upper {
				b[i] = c + 32
			}
		case '~':
			switch {
			case lower:
				b[i] = c - 32
			case upper:
				b[i] = c + 32
			}
		}
		if !all {
			break
		}
	}
	return string(b), true
}

// patternEnd is braceEnd within what is left of the work a command may cost:
// a command of nothing but unclosed ${ would else be read once over for each
// (D127). Past it the command asks.
func (p *parser) patternEnd(s string) int {
	left := maxPatWork - p.res.patWork
	if left <= 0 {
		p.res.over = true
		return -1
	}
	cut := len(s) > left
	if cut {
		s = s[:left]
	}
	e := braceEnd(s)
	if e >= 0 {
		p.res.patWork += e + 1
		return e
	}
	p.res.patWork += len(s)
	if cut {
		p.res.patWork = maxPatWork + 1
		p.res.over = true
	}
	return -1
}

// pwdShadow matches a command text that may define something called pwd.
var pwdShadow = regexp.MustCompile(`\bpwd\s*\(|\bfunction\s+pwd\b|\balias\b|\bexpand_aliases\b|\b(hash|enable)\b[^;&|\n]*\bpwd\b`)

// pwdSub reads $(pwd) and $(pwd -L) as $PWD is read, when the folder is one
// stele knows and nothing may have changed what pwd or PWD is (D127). When it
// does not, nothing was written, and the word is a command's output as any.
func (p *parser) pwdSub(b *strings.Builder, w *word, inner string, quoted bool) bool {
	f := strings.Fields(inner)
	if len(f) == 0 || f[0] != "pwd" || len(f) > 2 || len(f) == 2 && f[1] != "-L" {
		return false
	}
	if !p.dirOK || p.missing() || len(p.alts) > 0 || p.flow.failed || p.setHere("PWD") || p.dyn[sourced] || pwdShadow.MatchString(p.res.src) {
		return false
	}
	p.expand(b, w, "PWD", quoted)
	return true
}

// braceEnd is the index of the } that closes a ${ whose text starts s, reading
// quotes, escapes and nested expansions as bash does, or -1.
func braceEnd(s string) int {
	depth := 1
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return -1
			}
			i += j + 1
		case '"':
			j := i + 1
			for j < len(s) && s[j] != '"' {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(s) {
				return -1
			}
			i = j
		case '`':
			j := strings.IndexByte(s[i+1:], '`')
			if j < 0 {
				return -1
			}
			i += j + 1
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				depth++
				i++
			} else if i+1 < len(s) && s[i+1] == '(' {
				d := 0
				j := i + 1
				for ; j < len(s); j++ {
					if s[j] == '(' {
						d++
					} else if s[j] == ')' {
						if d--; d == 0 {
							break
						}
					}
				}
				if j >= len(s) {
					return -1
				}
				i = j
			}
		case '}':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// patternOp reports whether the text of a ${…} is a name or a positional
// parameter followed by one of the operators this file reads, or ${#name}.
func patternOp(t string) bool {
	if t == "" {
		return false
	}
	if t[0] == '#' {
		return len(t) > 1 && (nameLen(t[1:]) == len(t)-1 || isDigits(t[1:]))
	}
	k := nameLen(t)
	if k == 0 {
		k = digitsLen(t)
	}
	return k > 0 && k < len(t) && strings.IndexByte("%#/^,~:", t[k]) >= 0
}

func digitsLen(t string) int {
	if t == "" || t[0] < '1' || t[0] > '9' {
		return 0
	}
	k := 1
	for k < len(t) && t[k] >= '0' && t[k] <= '9' {
		k++
	}
	return k
}

func isDigits(t string) bool { return digitsLen(t) == len(t) }

// paramOp reads ${name OP …}, name a variable or a positional parameter, and
// writes its value to b when the value and the operands are known. It reports
// whether it did; when it did not, nothing was written and the caller reads the
// text as it did before (an unknown word).
func (p *parser) paramOp(b *strings.Builder, w *word, text string, quoted bool) bool {
	if !patternOp(text) {
		return false
	}
	length := text[0] == '#'
	var base, rest string
	if length {
		base = text[1:]
	} else {
		k := nameLen(text)
		if k == 0 {
			k = digitsLen(text)
		}
		base, rest = text[:k], text[k:]
	}
	if rest != "" && rest[0] == ':' && (len(rest) < 2 || strings.IndexByte("-=+?", rest[1]) >= 0) {
		return false // a default or an assignment, which this does not read
	}
	var tw word
	var tb strings.Builder
	if digitsLen(base) == len(base) {
		n, err := strconv.Atoi(base)
		if err != nil || len(base) > 6 {
			return false
		}
		p.positional(&tb, &tw, n, true)
	} else {
		if _, set := p.vars[base]; !set && windows {
			return false // a variable of the environment, whose value Git Bash may convert
		}
		p.expand(&tb, &tw, base, true)
	}
	if tw.dynamic || tw.split || tw.glob || tw.tilde || tw.blind {
		if nameLen(base) == len(base) {
			p.dep(w, base) // a loop that sets it later: read again (D116)
		}
		return false
	}
	v := tb.String()
	if len(v) > maxPatValue || !asciiOnly(v) || strings.ContainsRune(v, 0) {
		return false
	}
	var res string
	ok := false
	switch {
	case length:
		res, ok = strconv.Itoa(len(v)), true
	case rest[0] == '%' || rest[0] == '#':
		suffix := rest[0] == '%'
		longest := len(rest) > 1 && rest[1] == rest[0]
		body := rest[1:]
		if longest {
			body = rest[2:]
		}
		res, ok = p.patOp(v, body, quoted, func(toks []patTok) (string, bool) {
			return removePat(v, toks, suffix, longest, &p.res.patWork, &p.res.pat)
		})
	case rest[0] == '/':
		res, ok = p.substOp(v, rest[1:], quoted)
	case rest[0] == ':':
		res, ok = substring(v, rest[1:])
	case rest[0] == '^' || rest[0] == ',' || rest[0] == '~':
		all := len(rest) > 1 && rest[1] == rest[0]
		body := rest[1:]
		if all {
			body = rest[2:]
		}
		var toks []patTok
		has := body != ""
		if has {
			cs, _, good := scanPat(body, 0, quoted, false)
			if !good {
				return false
			}
			if toks, good = compilePat(cs); !good {
				return false
			}
		}
		res, ok = caseMod(v, rest[0], all, toks, has, &p.res.patWork, &p.res.pat)
	}
	if p.res.patWork > maxPatWork {
		p.res.over = true // the budget is spent: what is written through this is not known
		return false
	}
	if !ok || !p.res.expand(len(res)) {
		return false
	}
	w.deps = append(w.deps, tw.deps...)
	w.expanded(b, res, quoted, false, p.splitsFor(w, res, quoted))
	return true
}

// patOp compiles the pattern body and applies f.
func (p *parser) patOp(v, body string, quoted bool, f func([]patTok) (string, bool)) (string, bool) {
	cs, _, ok := scanPat(body, 0, quoted, false)
	if !ok {
		return "", false
	}
	toks, ok := compilePat(cs)
	if !ok {
		return "", false
	}
	return f(toks)
}

// substOp is the part of ${v/…} after the first slash.
func (p *parser) substOp(v, body string, quoted bool) (string, bool) {
	mode := byte('/') // the first match; g is every one
	switch {
	case strings.HasPrefix(body, "/"):
		mode, body = 'g', body[1:]
	case strings.HasPrefix(body, "#"):
		mode, body = '#', body[1:]
	case strings.HasPrefix(body, "%"):
		mode, body = '%', body[1:]
	}
	cs, n, ok := scanPat(body, '/', quoted, false)
	if !ok {
		return "", false
	}
	toks, ok := compilePat(cs)
	if !ok {
		return "", false
	}
	rep := ""
	if n < len(body) { // the replacement follows the slash
		rcs, _, ok := scanPat(body[n+1:], 0, quoted, true)
		if !ok {
			return "", false
		}
		var rb strings.Builder
		for _, c := range rcs {
			rb.WriteByte(c.c)
		}
		rep = rb.String()
	}
	if v == "" && !((mode == '#' || mode == '%') && len(toks) == 0) {
		return "", false // what bash makes of nothing is not read
	}
	return substPat(v, toks, rep, mode, &p.res.patWork, &p.res.pat)
}

// benignSub reports whether the command text of a substitution is one whose output
// is a timestamp, a counter, a hash, a version or a temporary name, which names a
// file's unknown part (log-$(date +%s).txt, out$(seq 1 3).txt, a temporary file)
// without choosing the folder it is in: date, seq of numbers, nproc, whoami,
// hostname, uname, id, mktemp (alone or -d), git rev-parse of a revision or with
// --short, git describe, git rev-list --count. Written to, such a word is as
// unknown as it was and does not ask (D127). A pipe, a redirection, another
// substitution or a variable in it is not benign.
func benignSub(cmd string) bool {
	if strings.ContainsAny(cmd, "$`|;&<>()\\\n\\") || strings.TrimSpace(cmd) == "" {
		return false
	}
	f := strings.Fields(cmd)
	switch f[0] {
	case "date", "nproc", "whoami", "hostname", "uname", "id":
		return true
	case "mktemp":
		return tempMktemp(f[1:])
	case "seq":
		n := 0
		for _, a := range f[1:] {
			if a == "-w" || a == "--equal-width" {
				continue // zeros in front: -s and -f could make a /
			}
			if _, err := strconv.Atoi(a); err != nil {
				return false
			}
			n++
		}
		return n > 0
	case "git":
		if len(f) < 2 {
			return false
		}
		switch f[1] {
		case "describe":
			return true
		case "rev-list":
			return slices.Contains(f[2:], "--count")
		case "rev-parse":
			for _, a := range f[2:] {
				if a != "HEAD" && a != "--short" && !strings.HasPrefix(a, "--short=") && a != "--abbrev-ref" && a != "--verify" && a != "-q" {
					return false
				}
			}
			return len(f) > 2
		}
	}
	return false
}

// tempMktemp reports whether mktemp with these arguments makes its file in the
// temporary folder: no template, one under /tmp, or a name with -t or --tmpdir.
// A template elsewhere, as ./x.XXXX, is a file of that folder, so not this.
func tempMktemp(args []string) bool {
	underTmp := func(s string) bool {
		return (s == "/tmp" || strings.HasPrefix(s, "/tmp/")) && !strings.Contains(s, "..")
	}
	inTmp, templates := false, []string(nil)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) > 1 && (a[0] == '"' || a[0] == '\'') && a[len(a)-1] == a[0] {
			a = a[1 : len(a)-1]
		}
		if strings.ContainsAny(a, `"'`) {
			return false // a quoted word with a space in it
		}
		switch {
		case a == "--directory" || a == "--quiet" || a == "--dry-run":
		case a == "--tmpdir":
			inTmp = true
		case strings.HasPrefix(a, "--tmpdir="):
			if !underTmp(a[len("--tmpdir="):]) {
				return false
			}
			inTmp = true
		case strings.HasPrefix(a, "--suffix="):
			if strings.Contains(a[len("--suffix="):], "/") {
				return false
			}
		case a == "-p":
			if i+1 >= len(args) || !underTmp(strings.Trim(args[i+1], `"'`)) {
				return false
			}
			inTmp = true
			i++
		case len(a) > 1 && a[0] == '-' && strings.Trim(a[1:], "dqut") == "":
			inTmp = inTmp || strings.ContainsRune(a, 't')
		case strings.HasPrefix(a, "-"):
			return false
		default:
			templates = append(templates, a)
		}
	}
	for _, t := range templates {
		if !underTmp(t) && !(inTmp && !strings.Contains(t, "/")) {
			return false
		}
	}
	return true
}

// dirBaseRe is a substitution of dirname or basename of one word: a variable or
// a literal, and for basename a suffix.
var dirBaseRe = regexp.MustCompile(`^\s*(dirname|basename)\s+(?:"?\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?"?|"([^"$` + "`" + `\\]*)"|([^\s"'$` + "`" + `\\;|&<>()*?\[\]{}~!#]+))(?:\s+("[^"$` + "`" + `\\]*"|[^\s"'$` + "`" + `\\;|&<>()*?\[\]{}~!#]+))?\s*$`)

// dirBase reads $(dirname X) and $(basename X [SUFFIX]) when X is a known word:
// the value, as the commands of GNU coreutils print it, which is the one word an
// agent builds a path with (mkdir -p "$(dirname "$OUT")"). A word with a
// backslash or, on Windows, a drive is not read: Git Bash's dirname follows other
// rules there.
func (p *parser) dirBase(w *word, inner string) (string, bool) {
	m := dirBaseRe.FindStringSubmatch(inner)
	if m == nil {
		return "", false
	}
	arg := m[3] + m[4]
	if m[2] != "" {
		var tw word
		var tb strings.Builder
		if _, set := p.vars[m[2]]; !set && windows {
			return "", false
		}
		p.expand(&tb, &tw, m[2], true)
		if tw.dynamic || tw.split || tw.glob || tw.tilde || tw.blind {
			return "", false
		}
		arg = tb.String()
		w.deps = append(w.deps, tw.deps...)
	}
	if strings.ContainsAny(arg, "\\\n \t*?[") || arg == "" || strings.HasPrefix(arg, "//") || windows && strings.Contains(arg, ":") || len(arg) > 4096 {
		return "", false
	}
	if m[1] == "dirname" {
		if m[5] != "" {
			return "", false
		}
		return shDirname(arg), true
	}
	suffix := strings.Trim(m[5], `"`)
	return shBasename(arg, suffix), true
}

func shDirname(s string) string {
	t := strings.TrimRight(s, "/")
	if t == "" {
		return "/"
	}
	i := strings.LastIndexByte(t, '/')
	if i < 0 {
		return "."
	}
	if d := strings.TrimRight(t[:i], "/"); d != "" {
		return d
	}
	return "/"
}

func shBasename(s, suffix string) string {
	t := strings.TrimRight(s, "/")
	if t == "" {
		return "/"
	}
	b := t[strings.LastIndexByte(t, '/')+1:]
	if suffix != "" && suffix != b && strings.HasSuffix(b, suffix) {
		b = b[:len(b)-len(suffix)]
	}
	return b
}
