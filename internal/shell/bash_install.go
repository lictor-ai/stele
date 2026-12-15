package shell

import "strings"

// install and dd write files too (D122, #275).

// copyOpts are the arguments of cp, mv, ln or install, read.
type copyOpts struct {
	ops     []word   // the operands
	dir     *word    // the folder of -t DIR, -tDIR, --target-directory DIR or =DIR
	optForm bool     // dir came attached to its option
	short   string   // the short options, in a cluster or not
	long    []string // the long options, in full
	bad     bool     // an option stele does not know
	opaque  bool     // a word that may hold options: an unquoted $X that is not known, or one bash splits
}

// installOpts are the options of install: those that take a value, and the
// others, short and long. --context and --backup take theirs only attached.
var installOpts = wrapOpt{
	val: "gmoSt", flag: "bCcdDpsTvZPh",
	lval:  []string{"group", "mode", "owner", "strip-program", "suffix", "target-directory"},
	lflag: []string{"backup", "compare", "context", "directory", "create-leading", "preserve-timestamps", "strip", "verbose", "preserve-context", "no-target-directory", "debug", "help", "version"},
}

// cpOpts are those of cp, mv and ln that take a value: -S SUFFIX and -t DIR.
var cpOpts = wrapOpt{val: "St", lval: []string{"suffix", "target-directory"}, lflag: []string{"no-target-directory"}}

// copyArgs reads the arguments of a command that copies, against the options o
// lists. With strict set an option not in o is bad; otherwise it is a flag.
func copyArgs(args []word, o wrapOpt, strict bool) (r copyOpts) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		t := a.text
		switch {
		case t == "--" && !a.dynamic:
			r.ops = append(r.ops, args[i+1:]...)
			return r
		case a.split:
			r.opaque = true // OPTS='-t d'; cp $OPTS s d: a known value of several words
			r.ops = append(r.ops, a)
		case a.dynamic && optionLike(a):
			r.dynOption(a, o, strict) // -t$D, --target-directory=$D, -$U
		case a.dynamic || !strings.HasPrefix(t, "-") || t == "-":
			r.ops = append(r.ops, a)
		case strings.HasPrefix(t, "--"):
			n, v, has := strings.Cut(t[2:], "=")
			full, val, ok := longOpt(n, o)
			if !ok {
				r.bad = r.bad || strict
				continue
			}
			r.long = append(r.long, full)
			switch {
			case full == "target-directory":
				w := a
				switch {
				case has:
					w.text = v
					r.dir, r.optForm = &w, true
				case i+1 < len(args):
					r.dir = &args[i+1]
					i++
				}
			case val && !has && i+1 < len(args):
				i++
			}
		default:
			for j := 1; j < len(t); j++ {
				c := t[j]
				if strings.IndexByte(o.val, c) < 0 {
					if strict && strings.IndexByte(o.flag, c) < 0 {
						r.bad = true
					}
					r.short += string(c)
					continue
				}
				r.short += string(c)
				switch {
				case c == 't' && j+1 < len(t):
					w := a
					w.text = t[j+1:]
					r.dir, r.optForm = &w, true
				case c == 't' && i+1 < len(args):
					r.dir = &args[i+1]
					i++
				case j+1 == len(t) && i+1 < len(args):
					i++ // -S SUFFIX, -m MODE
				}
				break
			}
		}
	}
	return r
}

// longOpt finds the long option n in o by its full name or the prefix only one
// has: its name, and whether it takes a value in a word of its own.
func longOpt(n string, o wrapOpt) (full string, val, ok bool) {
	if n == "" {
		return "", false, false
	}
	var hits []string
	var vals []bool
	for _, l := range []struct {
		list []string
		v    bool
	}{{o.lval, true}, {o.lflag, false}} {
		for _, x := range l.list {
			if x == n {
				return x, l.v && x != "context" && x != "backup", true
			}
			if strings.HasPrefix(x, n) {
				hits, vals = append(hits, x), append(vals, l.v)
			}
		}
	}
	if len(hits) != 1 {
		return "", false, false
	}
	return hits[0], vals[0] && hits[0] != "context" && hits[0] != "backup", true
}

// install adds the files install makes. -d makes folders of its operands; -t
// DIR (or --target-directory) copies each source into DIR, as does a folder
// given as the last operand; otherwise the last operand is the file. -T makes
// it a file whatever it is. -b and -S make a backup of what was there, a name
// stele does not follow: it asks. An option it does not know asks too.
func (p *parser) install(args []word) {
	for _, a := range args {
		p.useDeps(a)
	}
	r := copyArgs(args, installOpts, true)
	if r.bad || r.opaque {
		p.res.unknown++
		p.askHere() // where the operands start is not known
		return
	}
	has := func(s string, l string) bool { return strings.Contains(r.short, s) || slicesHas(r.long, l) }
	switch {
	case has("h", "help") || slicesHas(r.long, "version"):
		return
	case has("b", "backup") || has("S", "suffix"):
		p.askHere()
	}
	if has("d", "directory") {
		for _, o := range r.ops {
			p.add(o, Create)
		}
		return
	}
	if r.dir != nil {
		if has("D", "create-leading") {
			p.add(*r.dir, Create)
		}
		p.copyDest("install", r.ops, r.dir, r.optForm)
		return
	}
	if len(r.ops) < 2 {
		return // a missing destination: install fails
	}
	if has("T", "no-target-directory") {
		p.add(r.ops[len(r.ops)-1], Copy)
		return
	}
	p.copyDest("install", r.ops, nil, false)
}

func slicesHas(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// dd adds the file of of=FILE. A word that may be an operand stele cannot read
// (dd $ARGS) asks, as a command it cannot name does.
func (p *parser) dd(args []word) {
	for _, a := range args {
		p.useDeps(a)
		switch {
		case a.dynamic:
			raw := strings.TrimLeft(a.raw, "\"'")
			head := raw
			if i := strings.IndexAny(raw, "$`"); i >= 0 {
				head = raw[:i]
			}
			switch {
			case strings.HasPrefix(raw, "of="):
				p.add(a, Copy) // unknown
			case !strings.Contains(head, "="):
				// $ARGS may be of=FILE
				p.res.unknown++
				p.askHere()
			}
		case strings.HasPrefix(a.text, "of="):
			w := a
			w.text = a.text[3:]
			if w.text == "" {
				continue
			}
			if w.glob {
				// of=*.txt names a file of that name: bash matches the word, which
				// starts with of=, against the folder, and leaves it as it is.
				p.res.unknown++
				w = asWritten(w)
			}
			p.add(w, Copy)
		}
	}
}

// optPrefix is the text of a word as written up to its first expansion, quotes
// and backslashes left out.
func optPrefix(raw string) string {
	if i := strings.IndexAny(raw, "$`"); i >= 0 {
		raw = raw[:i]
	}
	return strings.NewReplacer(`"`, "", `'`, "", `\`, "").Replace(raw)
}

// optionLike reports whether the word, whose value is not all known, starts
// as an option does: with a - written, or one a variable's known value starts
// with.
func optionLike(a word) bool {
	lit := optPrefix(a.raw)
	if lit == "" {
		return strings.HasPrefix(a.text, "-") && a.text != "-"
	}
	return strings.HasPrefix(lit, "-")
}

// dynOption reads an option whose end is a value stele does not know. The
// folder of -t or --target-directory= is that value, so its targets are
// unknown; the value of an option that takes one (-m$MODE) is not an operand;
// letters that are not known (-$U, A=-t; $A$U) may be any option, and ask.
func (r *copyOpts) dynOption(a word, o wrapOpt, strict bool) {
	lit := optPrefix(a.raw)
	if lit == "" {
		r.opaque = true
		return
	}
	if strings.HasPrefix(lit, "--") {
		n, _, has := strings.Cut(lit[2:], "=")
		full, _, ok := longOpt(n, o)
		switch {
		case !has:
			r.opaque = true
		case ok && full == "target-directory":
			w := a
			r.dir, r.optForm = &w, true
		}
		return
	}
	for j := 1; j < len(lit); j++ {
		if strict && strings.IndexByte(o.val, lit[j]) < 0 && strings.IndexByte(o.flag, lit[j]) < 0 {
			r.bad = true
		}
		if strings.IndexByte(o.val, lit[j]) >= 0 {
			r.short += lit[1 : j+1]
			if lit[j] == 't' {
				w := a
				r.dir, r.optForm = &w, true
			}
			return
		}
	}
	r.opaque = true
}
