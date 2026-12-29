package shell

import (
	"regexp"
	"strconv"
	"strings"
)

// A C-style for loop (D128, #297). When its header is one variable set to a
// number, compared with a number, a variable or an array's size, and stepped by
// a number, the values are those of bash and the body is read once for each, as
// a for loop over words is (D125). Otherwise the variables the header assigns
// are lost: a write through one asks.

// maxLaps is the most values of a C-style loop that are read.
const maxLaps = 256

var (
	cInit     = regexp.MustCompile(`^\s*([A-Za-z_]\w*)\s*=\s*(-?\d{1,9})\s*$`)
	cCond     = regexp.MustCompile(`^\s*\$?([A-Za-z_]\w*)\s*(<=|>=|<|>|!=)\s*(-?\d{1,9}|\$?[A-Za-z_]\w*|\$\{[A-Za-z_]\w*\}|\$\{#[A-Za-z_]\w*\[[@*]\]\})\s*$`)
	cStep     = regexp.MustCompile(`^\s*(?:([A-Za-z_]\w*)\s*(\+\+|--|\+=\s*\d{1,9}|-=\s*\d{1,9})|(\+\+|--)\s*([A-Za-z_]\w*))\s*$`)
	cAssigned = regexp.MustCompile(`([A-Za-z_]\w*)\s*(?:\+\+|--|(?:<<|>>|[-+*/%&|^])?=(?:[^=]|$))|(?:\+\+|--)\s*([A-Za-z_]\w*)`)
)

// cStyle reads the header h of for ((h)).
func (p *parser) cStyle(h string) {
	if b := p.cValues(h); b != nil {
		p.forPend = b
		return
	}
	p.unrolledOnly()
	for _, m := range cAssigned.FindAllStringSubmatch(h, maxLaps) {
		name := m[1] + m[2]
		p.forget(name)
		p.setDyn(lostVar+name, true)
	}
}

// cValues is the loop's variable and its values, or nil.
func (p *parser) cValues(h string) *forBind {
	parts := strings.Split(h, ";")
	if len(parts) != 3 {
		return nil
	}
	in, cond, step := cInit.FindStringSubmatch(parts[0]), cCond.FindStringSubmatch(parts[1]), cStep.FindStringSubmatch(parts[2])
	if in == nil || cond == nil || step == nil {
		return nil
	}
	name := in[1]
	if cond[1] != name || step[1]+step[4] != name || p.dyn[sticky+name] || p.dyn[nameref+name] {
		return nil
	}
	i, ok := signed(in[2])
	if !ok {
		return nil
	}
	by := 1
	switch op := step[2] + step[3]; {
	case op == "--":
		by = -1
	case op != "++":
		if by, ok = signed(strings.TrimSpace(op[2:])); !ok {
			return nil
		}
		if op[0] == '-' {
			by = -by
		}
	}
	b := &forBind{name: name, cstyle: true}
	limit, ok := signed(cond[3])
	if !ok {
		if limit, b.bound, ok = p.cBound(cond[3]); !ok {
			return nil
		}
		b.boundVal = p.vars[b.bound]
	}
	holds := func() bool {
		switch cond[2] {
		case "<":
			return i < limit
		case "<=":
			return i <= limit
		case ">":
			return i > limit
		case ">=":
			return i >= limit
		}
		return i != limit
	}
	for ; holds(); i += by {
		if len(b.vals) >= maxLaps {
			return nil
		}
		b.vals = append(b.vals, strconv.Itoa(i))
	}
	if len(b.vals) == 0 {
		return nil // the body does not run, but is read once: its variable is not known
	}
	return b
}

// signed is number with a sign: a leading zero is octal to bash, and not read.
func signed(s string) (int, bool) {
	t, neg := strings.CutPrefix(s, "-")
	n, ok := number(t)
	if neg {
		n = -n
	}
	return n, ok
}

// cBound is the value of the bound s, a variable or an array's size, and the
// key of parser.vars it was read from.
func (p *parser) cBound(s string) (n int, key string, ok bool) {
	if t, isSize := strings.CutPrefix(s, "${#"); isSize {
		name := t[:nameLen(t)]
		enc, isArr := p.vars[arrKey+name]
		if !isArr || p.dyn[name] {
			return 0, "", false
		}
		es, ok := p.elems(enc)
		return len(es), arrKey + name, ok
	}
	name := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(s, "$"), "{"), "}")
	v, known := p.vars[name]
	if !known || p.dyn[name] {
		return 0, "", false
	}
	n, ok = number(v)
	return n, name, ok
}

// intact reports whether a C-style loop's variable and bound are what the pass
// just read began with: the body did not change how many times it runs.
func (p *parser) intact(f *frame, val string) bool {
	if p.dyn[f.forVar] || p.vars[f.forVar] != val {
		return false
	}
	if f.forBound == "" {
		return true
	}
	return !p.dyn[strings.TrimPrefix(f.forBound, arrKey)] && p.vars[f.forBound] == f.forBoundVal
}
