package shell

import (
	"strconv"
	"strings"
)

// Positional parameters (D120). The arguments of a function being read at a call,
// of a bash -c script, and of the command itself (none) are known words
// (parser.args), and $1, ${1}, ${10}, ${1:-x} and $# are read as the variables
// are: a redirection, a longer word ("$1/x.go", "out-$1.log"), a local, the
// string of an eval or bash -c all hold their value. Where they are not known (a
// shift or set in a branch, a loop that shifts, a body read where it is defined,
// a glob or a split argument) the word is unknown and says it holds a parameter
// (word.param): used as a write target, a command or a script it asks.

// argsAfter is the arguments of bash -c SCRIPT NAME ARG…: rest is NAME and what
// follows, so $0 is not one of them.
func argsAfter(rest []word) []word {
	if len(rest) <= 1 {
		return []word{}
	}
	return rest[1:]
}

// argBase is the number of frames open where the arguments being read began: a
// shift or set in a deeper one may not run.
func (p *parser) argBase() int {
	if l := len(p.fnScopes); l > 0 {
		return p.fnScopes[l-1].base
	}
	return 0
}

// positional writes the value of $n, from the arguments the shell is read with.
func (p *parser) positional(b *strings.Builder, w *word, n int, quoted bool) {
	if p.args == nil {
		w.dynamic, w.param = true, true
		return
	}
	if n > len(p.args) {
		return // not set: nothing
	}
	a := p.args[n-1]
	switch {
	case a.dynamic:
		w.dynamic = true
		w.param = w.param || a.param
		w.sub = w.sub || a.sub
		w.deps = append(w.deps, a.deps...)
		return
	case a.glob || a.split || a.tilde || a.blind:
		w.dynamic, w.param = true, true // what it stands for is not the word's text
		return
	}
	v := a.text
	if !p.res.expand(len(v)) {
		w.dynamic = true
		return
	}
	w.deps = append(w.deps, a.deps...)
	w.expanded(b, v, quoted, false, p.splitsFor(w, v, quoted))
}

// argCount writes $#.
func (p *parser) argCount(b *strings.Builder, w *word) {
	if p.args == nil {
		w.dynamic = true
		return
	}
	b.WriteString(strconv.Itoa(len(p.args)))
}

// braced reads ${…} whose name is a positional parameter: ${1}, ${10},
// ${1:-x}, ${1-x}, ${#}, ${@}. It reports whether name was one; a form it does
// not read is an unknown word that holds a parameter.
func (p *parser) braced(b *strings.Builder, w *word, name string, quoted bool) bool {
	if name == "" {
		return false
	}
	switch c := name[0]; {
	case c == '@' || c == '*':
		w.dynamic, w.param = true, true
		return true
	case name == "#":
		p.argCount(b, w)
		return true
	case c >= '1' && c <= '9':
		k := 1
		for k < len(name) && name[k] >= '0' && name[k] <= '9' {
			k++
		}
		n, err := strconv.Atoi(name[:k])
		if err != nil || k > 6 {
			w.dynamic, w.param = true, true
			return true
		}
		rest := name[k:]
		if rest == "" {
			p.positional(b, w, n, quoted)
			return true
		}
		colon := strings.HasPrefix(rest, ":")
		if op := strings.TrimPrefix(rest, ":"); strings.HasPrefix(op, "-") && p.args != nil && plainDefault(op[1:]) {
			// ${n:-x} is x when $n is not set or empty, ${n-x} when it is not set.
			if n <= len(p.args) {
				a := p.args[n-1]
				if !a.dynamic && !a.glob && !a.split && !a.tilde && !a.blind && (a.text != "" || !colon) {
					p.positional(b, w, n, quoted)
					return true
				}
				if a.dynamic || a.glob || a.split || a.tilde || a.blind {
					w.dynamic, w.param = true, true
					return true
				}
			}
			d := op[1:]
			w.expanded(b, d, quoted, false, p.splitsFor(w, d, quoted))
			return true
		}
		w.dynamic, w.param = true, true
		return true
	}
	return false
}

// plainDefault reports whether s, the default of ${1:-s}, is text with nothing
// in it to expand or split.
func plainDefault(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._/-+,:=@%^", r))
	}) < 0
}

// A command word stele cannot read hides what it runs (D120): `$CMD a x.go`,
// `"$@"` with arguments it does not know, `$1` after a shift it did not follow
// could each be cp, tee or touch. It asks when the word may be a program that
// writes its arguments: its name is not written (a path is read by its last
// part), and it has an operand to write, or it is made of parameters, which
// bring the operands with them. `$CMD` alone, `$CMD -v` and a command word that
// names a program through a variable (`$PREFIX/bin/tool`) do not ask.
func hidesWriter(w word, args []word) bool {
	if !w.dynamic {
		return false
	}
	if w.param {
		return true
	}
	tail := w.raw
	if i := strings.LastIndexByte(tail, '/'); i >= 0 {
		tail = tail[i+1:]
	}
	if !strings.ContainsAny(tail, "$`") {
		return false
	}
	for _, a := range args {
		if a.dynamic || !strings.HasPrefix(a.text, "-") {
			return true
		}
	}
	return false
}

// emptyExpansion reports whether raw is one unquoted expansion of a variable,
// $X or ${X}: when it is empty, bash drops the word, and the next one is the
// command.
func emptyExpansion(raw string) bool {
	if len(raw) < 2 || raw[0] != '$' {
		return false
	}
	return !strings.ContainsAny(raw, "\"'`\\(") && strings.Count(raw, "$") == 1
}

// prefixVar is a variable as it was before a prefix assignment, X=v cmd, which
// bash makes for cmd only: the value (or none) and whether it was unknown.
type prefixVar struct {
	name, val   string
	had         bool
	dyn, dynHad bool
}

// prefixAssign makes the assignment w for the command that follows it, and
// returns what to put back after it.
func (p *parser) prefixAssign(w word) prefixVar {
	v, had := p.vars[w.assign]
	d, dh := p.dyn[w.assign]
	s := prefixVar{name: w.assign, val: v, had: had, dyn: d, dynHad: dh}
	p.res.pending = append(p.res.pending, w.assign)
	if p.res.pendingN == nil {
		p.res.pendingN = map[string]int{}
	}
	p.res.pendingN[w.assign]++
	p.res.quiet++ // a change only the command reads: nothing a loop read changed
	p.prefixing = true
	p.assign(w)
	p.prefixing = false
	p.res.quiet--
	return s
}

// putPrefix puts back the variables a command's prefix assignments set, as they
// were: bash keeps the old value after X=$(…) cmd (D120).
func (p *parser) putPrefix(vs []prefixVar) {
	if len(vs) == 0 {
		return
	}
	p.res.quiet++
	defer func() { p.res.quiet-- }()
	for i := len(vs) - 1; i >= 0; i-- {
		v := vs[i]
		p.res.frames++
		switch p.res.touched[v.name] {
		case 1:
			continue // a function made it global or exported it: it keeps the value it has after the body
		case 2:
			p.forget(v.name) // an eval did: the value is not known, and what it writes is not read
			p.askHere()
			continue
		}
		if v.had {
			p.setVar(v.name, v.val)
		} else {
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

// maxArgWork caps the words of arguments "$@" and set -- copy, in all: a loop of
// set -- "$@" x would copy a longer list each time. Past it the arguments are
// not known and the command asks (D120).
const maxArgWork = 1 << 18

// chargeArgs counts n words of arguments copied. Past the cap it asks and makes
// the arguments unknown, and reports false.
func (p *parser) chargeArgs(n int) bool {
	r := p.res
	r.argWork += n + 1
	if r.argWork > maxArgWork {
		r.over = true
		p.args = nil
		return false
	}
	return true
}

// zeroOf is $0 of bash -c SCRIPT NAME ARG…, the NAME word, or nil when it is not
// given (bash then uses its own name, which stele does not know).
func zeroOf(rest []word) *word {
	if len(rest) == 0 {
		return nil
	}
	return &rest[0]
}

// zeroWord writes the value of $0.
func (p *parser) zeroWord(b *strings.Builder, w *word, quoted bool) {
	z := p.zero
	if z == nil || z.glob || z.split || z.tilde || z.blind {
		w.dynamic, w.param = true, true
		return
	}
	if z.dynamic {
		w.dynamic = true
		w.param = w.param || z.param
		return
	}
	v := z.text
	if !p.res.expand(len(v)) {
		w.dynamic = true
		return
	}
	w.expanded(b, v, quoted, false, p.splitsFor(w, v, quoted))
}

// noteTouched notes that a body or an eval made the prefix-assigned variable n
// global or exported it.
func (r *results) noteTouched(n string, eval bool) {
	if r.touched == nil {
		r.touched = map[string]int{}
	}
	k := 1
	if eval {
		k = 2
	}
	if old := r.touched[n]; k > old {
		r.undo = append(r.undo, undo{kind: uTouch, name: n, n: old})
		r.touched[n] = k
	}
}

// keepNamed drops from saved the variables the command cmd keeps as the prefix
// assignment set them, or sets itself: export X (not export -n), export X=c,
// readonly X and declare or typeset with an x or r option. declare X, declare -g X,
// declare -p X and local X put the old value back, as bash does.
func keepNamed(cmd string, saved []prefixVar, args []word) []prefixVar {
	if len(saved) == 0 {
		return saved
	}
	names := map[string]bool{}
	opts, rx, n := true, false, false
	for _, a := range args {
		t := a.text
		if opts && !a.dynamic && a.assign == "" && len(t) > 1 && (t[0] == '-' || t[0] == '+') {
			if t == "--" {
				opts = false
			} else if t[0] == '-' {
				rx = rx || strings.ContainsAny(t[1:], "xr")
				n = n || strings.Contains(t[1:], "n")
			}
			continue
		}
		opts = false
		if a.assign != "" {
			names[a.assign] = true
		} else if !a.dynamic {
			names[t] = true
		}
	}
	keeps := false
	switch cmd {
	case "export":
		keeps = !n
	case "readonly":
		keeps = true
	case "declare", "typeset":
		keeps = rx
	}
	if !keeps {
		return saved
	}
	var out []prefixVar
	for _, v := range saved {
		if !names[v.name] {
			out = append(out, v)
		}
	}
	return out
}
