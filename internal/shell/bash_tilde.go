package shell

import "strings"

// Tilde expansion (D113, D117, #268). bash expands a ~ at the start of a word and,
// in a word that is NAME=value, at the start of the value and after each
// unquoted : in it, where x=~/a:~/b is two homes. The tilde-prefix is what
// stands from the ~ to the first unquoted /, or in a value to the first
// unquoted : too; a quote or an expansion in it, as in ~+"/a b" or ~$x/a, stops
// the expansion, and the ~ is a character.

// tildeKind says what a tilde-prefix is.
type tildeKind int

const (
	tildeLiteral tildeKind = iota // quoted: not expanded
	tildeHome                     // ~ and ~/…: $HOME
	tildePWD                      // ~+: $PWD
	tildeOld                      // ~-: $OLDPWD
	tildeOther                    // ~N, ~+N, ~-N, ~user: not known
)

// tildePrefix classifies the tilde-prefix of the ~ at raw[at]. n is its length,
// the ~ included. In a value (assign), a : ends it too.
func tildePrefix(raw string, at int, assign bool) (kind tildeKind, n int) {
	end := at + 1
	for end < len(raw) && raw[end] != '/' && !(assign && raw[end] == ':') {
		if strings.IndexByte("'\"\\$`", raw[end]) >= 0 {
			return tildeLiteral, 0
		}
		end++
	}
	name := raw[at+1 : end]
	switch {
	case name == "":
		return tildeHome, 1
	case name == "+":
		return tildePWD, 2
	case name == "-":
		return tildeOld, 2
	}
	return tildeOther, end - at
}

// rep is a replacement of n bytes of a word's text at an index by s.
type rep struct {
	at, n int
	s     string
}

// replace writes the replacements, in order, into w's text, as quoted when
// they are a folder or a home: a * ? or [ in one is a character, not a glob.
// The indexes of the characters quoted before move with the text.
func (w *word) replace(reps []rep) {
	var b strings.Builder
	var quoted []int
	qi, delta, pos := 0, 0, 0
	for _, r := range reps {
		for qi < len(w.quoted) && w.quoted[qi] < r.at {
			quoted = append(quoted, w.quoted[qi]+delta)
			qi++
		}
		b.WriteString(w.text[pos:r.at])
		n := b.Len()
		b.WriteString(r.s)
		for i := n; i < b.Len(); i++ {
			if c := b.String()[i]; strings.IndexByte(quotable, c) >= 0 && (!windows || c != '\\') {
				quoted = append(quoted, i)
			}
		}
		for qi < len(w.quoted) && w.quoted[qi] < r.at+r.n {
			qi++
		}
		pos, delta = r.at+r.n, delta+len(r.s)-r.n
	}
	for ; qi < len(w.quoted); qi++ {
		quoted = append(quoted, w.quoted[qi]+delta)
	}
	b.WriteString(w.text[pos:])
	w.text, w.quoted = b.String(), quoted
}

// tilde is what the tilde-prefix of kind k stands for, when stele knows. ok is
// false when it does not: ~user and ~N, ~+ and ~- where the folder is not known.
func (p *parser) tilde(w *word, k tildeKind) (s string, ok bool) {
	switch k {
	case tildeHome:
		home := p.home()
		if home == "" || !p.res.expand(len(home)) {
			return "", false
		}
		p.dep(w, "HOME")
		return home, true
	case tildePWD, tildeOld:
		// ~+ is $PWD, and ~- is $OLDPWD: where the command is, or where the last cd
		// came from, when stele knows (D113).
		known := p.dirOK && !p.missing() && len(p.alts) == 0 && !p.setHere("PWD")
		folder := p.dir
		if k == tildeOld {
			folder, known = p.back()
		}
		if !known || !p.res.expand(len(folder)) {
			return "", false
		}
		return folder, true
	}
	return "", false
}

// msys is the folder p, native to Windows, as Git Bash writes it: C:\Users\u is
// /c/Users/u. A path with no drive is returned as it is.
func msys(p string) string {
	if len(p) < 2 || !letter(p[0]) || p[1] != ':' || len(p) > 2 && p[2] != '\\' && p[2] != '/' {
		return p
	}
	return "/" + strings.ToLower(p[:1]) + strings.ReplaceAll(p[2:], "\\", "/")
}

// tail finishes a word read, or one of the words its braces stand for: it
// notes the assignment, expands the tilde, and writes the glob's pattern.
func (p *parser) tail(w *word) {
	w.assign, w.value, w.partial = "", "", false
	if end, partial := assignEnd(w.raw); end > 0 {
		w.assign, w.partial = w.raw[:nameLen(w.raw)], partial
		p.valueTildes(w, end)
		if !partial {
			w.value = w.text[end+1:]
		}
	}
	// ~ or ~/… is the home directory; ~user/… is not known. bash globs
	// none of the home's characters.
	if strings.HasPrefix(w.raw, "~") && len(w.lit) > 0 && w.lit[0].at == 0 && w.lit[0].c == '~' {
		kind, n := tildePrefix(w.raw, 0, false)
		if kind != tildeLiteral {
			if s, ok := p.tilde(w, kind); ok {
				w.replace([]rep{{0, n, s}})
			} else {
				w.dynamic, w.tilde = true, true
			}
		}
	}
	if w.split && w.assign == "" {
		w.dynamic = true
	}
	if w.glob && len(w.quoted) > 0 {
		pat := []byte(w.text)
		for _, i := range w.quoted {
			if windows && pat[i] == '\\' {
				w.blind = true
			}
			pat[i] = byte(strings.IndexByte(quotable, pat[i]) + 1)
		}
		w.pat = string(pat)
	}
	w.quoted, w.lit = nil, nil
}

// valueTildes expands the tildes of the value of the assignment w, whose = is at
// end in its raw form: the first character of the value and the one after each
// unquoted :. A tilde stele cannot place makes the word unknown, and the command
// is Over: an assignment is not a path, and what it sets is used later.
func (p *parser) valueTildes(w *word, end int) {
	var reps []rep
	for _, l := range w.lit {
		if l.c != '~' || l.at < end+1 {
			continue
		}
		after := l.at == end+1 // the value's first character
		if !after {
			for _, m := range w.lit { // the : just before it
				if m.c == ':' && m.at == l.at-1 {
					after = true
					break
				}
			}
		}
		if !after {
			continue
		}
		if w.text[:end+1] != w.raw[:end+1] {
			// A subscript with a quote or an expansion in it: where the value
			// starts in the text is not known.
			w.dynamic = true
			p.res.over = true
			return
		}
		kind, n := tildePrefix(w.raw, l.raw, true)
		if kind == tildeLiteral {
			continue
		}
		s, ok := p.tilde(w, kind)
		if !ok {
			w.dynamic = true
			p.res.over = true
			return
		}
		if windows {
			// Git Bash has the home and the folder as /c/Users/u, not C:\Users\u: a
			// value is a path list or a name, and a colon in it would split it.
			s = msys(s)
		}
		reps = append(reps, rep{l.at, n, s})
	}
	if len(reps) > 0 {
		w.replace(reps)
	}
}
