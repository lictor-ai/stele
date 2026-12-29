package shell

import (
	"regexp"
	"slices"
	"strings"
)

// Where a shell's input comes from (#290). A shell with no script to run reads
// its commands from its input: a heredoc or a here-string (D122), a pipe or a
// file. What stele knows of them is read as the script; what it does not know
// asks.
//
// A command after | reads what the one before wrote: known for echo and
// printf, and for cat and tee, which pass their own input on. A compound after
// |, a function called, eval and bash -c run their commands with that input
// too: which of them reads it is not followed, so a shell in them asks. The
// same goes for a shell in a compound whose redirection, read after it, gives
// it its input.

type inputKind int

const (
	inNone    inputKind = iota // nothing stele knows of: the tool's own input
	inFed                      // the input of what runs the command: a pipe or a file
	inUnknown                  // its own pipe or file, whose text is not known
	inText                     // a here-string
	inWords                    // what echo or printf writes
	inHeredoc
	inProc // <(…): read only if a shell takes its script from it
)

// input is what a command reads on its standard input.
type input struct {
	kind  inputKind
	text  string
	words []word // echo or printf and their arguments
	h     *heredoc
}

// stdinRedir is the last redirection of c that gives it its input.
func stdinRedir(c *command) *token {
	for i := len(c.redirs) - 1; i >= 0; i-- {
		if r := c.redirs[i]; (r.fd == "" || r.fd == "0") && strings.HasPrefix(r.op, "<") {
			return &c.redirs[i]
		}
	}
	return nil
}

// feeds reports whether the redirection t gives a shell something to read.
func feeds(t token) bool {
	if (t.fd != "" && t.fd != "0") || !strings.HasPrefix(t.op, "<") {
		return false
	}
	switch t.op {
	case "<":
		return t.w.text != "/dev/null"
	case "<&":
		return t.w.text != "-"
	}
	return true
}

// stdin is what the command c reads: its own redirection, else the pipe
// before it, else the input of what runs it.
func (p *parser) stdin(c *command, piped bool, pipe input) input {
	if t := stdinRedir(c); t != nil {
		switch {
		case !feeds(*t):
			return input{}
		case t.op == "<<" || t.op == "<<-":
			return input{kind: inHeredoc, h: t.hd}
		case t.op == "<<<" && t.hasWord && !t.w.dynamic:
			return input{kind: inText, text: t.w.text + "\n"}
		case t.op == "<" && t.w.procsub:
			return input{kind: inProc, text: t.w.inner}
		}
		return input{kind: inUnknown}
	}
	switch {
	case piped:
		return pipe
	case p.fed:
		return input{kind: inFed}
	}
	return input{}
}

// output is what the command c, reading in, writes into a pipe after it.
func (p *parser) output(c *command, in input) input {
	unknown := input{kind: inUnknown}
	ws := c.words[c.assigns:]
	if len(ws) == 0 || !ws[0].plain() || p.res.fns[ws[0].text] || p.res.fns[name(ws[0])] {
		return unknown
	}
	for _, r := range c.redirs {
		if strings.HasPrefix(r.op, "&>") || strings.HasPrefix(r.op, ">") && (r.fd == "" || r.fd == "1") {
			return unknown // its output goes elsewhere
		}
	}
	switch name(ws[0]) {
	case "echo", "printf":
		if p.res.xpgEcho {
			return unknown // echo reads escapes
		}
		return input{kind: inWords, words: slices.Clone(ws)}
	case "cat":
		for _, a := range ws[1:] {
			if a.text != "-" || a.dynamic {
				return unknown
			}
		}
	case "tee":
		for _, a := range ws[1:] {
			if strings.HasPrefix(a.text, "-") && a.text != "-a" && a.text != "--append" {
				return unknown
			}
		}
	default:
		return unknown
	}
	if in.kind == inNone || in.kind == inFed {
		return unknown
	}
	return in
}

// renderWritten is the text echo or printf writes, as far as stele renders it
// exactly: plain words, and the escapes \n \t \r \\ where they are read, with
// %s and %% in a format.
func renderWritten(ws []word) (string, bool) {
	for _, a := range ws {
		if a.dynamic || a.glob || a.split || a.procsub || a.isArray {
			return "", false
		}
	}
	if name(ws[0]) == "echo" {
		return echoWritten(ws[1:])
	}
	return printfWritten(ws[1:])
}

var echoOption = regexp.MustCompile(`^-[neE]+$`)

func echoWritten(args []word) (string, bool) {
	escapes, newline := false, true
	for len(args) > 0 && echoOption.MatchString(args[0].text) {
		for _, c := range args[0].text[1:] {
			switch c {
			case 'n':
				newline = false
			case 'e':
				escapes = true
			case 'E':
				escapes = false
			}
		}
		args = args[1:]
	}
	var b strings.Builder
	for i, a := range args {
		if i > 0 {
			b.WriteByte(' ')
		}
		s := a.text
		if escapes {
			var ok bool
			if s, ok = unescape(s, ""); !ok {
				return "", false
			}
		}
		b.WriteString(s)
	}
	if newline {
		b.WriteByte('\n')
	}
	return b.String(), true
}

func printfWritten(args []word) (string, bool) {
	if len(args) > 0 && args[0].text == "--" {
		args = args[1:]
	} else if len(args) > 0 && strings.HasPrefix(args[0].text, "-") {
		return "", false // printf -v writes a variable
	}
	if len(args) == 0 {
		return "", true
	}
	// The format, in pieces between its %s.
	format, args := args[0].text, args[1:]
	var pieces []string
	from := 0
	for i := 0; i+1 < len(format); i++ {
		switch {
		case format[i] == '\\':
			i++
		case format[i] == '%' && format[i+1] == 's':
			pieces = append(pieces, format[from:i])
			from = i + 2
			i++
		case format[i] == '%' && format[i+1] == '%':
			i++
		}
	}
	pieces = append(pieces, format[from:])
	for i, s := range pieces {
		if strings.Contains(strings.ReplaceAll(s, "%%", ""), "%") {
			return "", false // another directive
		}
		var ok bool
		if pieces[i], ok = unescape(strings.ReplaceAll(s, "%%", "%"), `"'`); !ok {
			return "", false
		}
	}
	// The format is used again while arguments are left.
	var b strings.Builder
	for {
		for i, s := range pieces {
			if i > 0 && len(args) > 0 {
				b.WriteString(args[0].text)
				args = args[1:]
			}
			b.WriteString(s)
			if b.Len() > maxCommand {
				return "", false
			}
		}
		if len(args) == 0 || len(pieces) == 1 {
			return b.String(), true
		}
	}
}

// unescape reads \n, \t, \r, \\ and a backslash before a character of also in
// s: ok is false for any other backslash.
func unescape(s, also string) (string, bool) {
	if !strings.Contains(s, `\`) {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i++; i == len(s) {
			return "", false
		}
		switch c := s[i]; {
		case c == 'n':
			b.WriteByte('\n')
		case c == 't':
			b.WriteByte('\t')
		case c == 'r':
			b.WriteByte('\r')
		case c == '\\' || strings.IndexByte(also, c) >= 0:
			b.WriteByte(c)
		default:
			return "", false
		}
	}
	return b.String(), true
}

// procInput is what `<(…)` gives, inner being what is between the
// parentheses: one command whose output stele knows.
func (p *parser) procInput(inner string) input {
	unknown := input{kind: inUnknown}
	if !p.res.reread(len(inner)) {
		return unknown
	}
	q := &parser{src: inner, res: p.res, vars: p.vars, dyn: p.dyn, fold: p.fold, dir: p.dir, dirOK: p.dirOK, alts: p.alts, depth: p.depth, since: p.since, args: p.args, zero: p.zero, cmd: &command{}}
	var c command
	ended := false
	for {
		t := q.next()
		switch {
		case q.err:
			return unknown
		case t.kind == tEOF:
			in := q.stdin(&c, false, input{})
			if in.kind == inProc || in.kind == inHeredoc && (in.h == nil || !in.h.got) {
				return unknown
			}
			return q.output(&c, in)
		case t.kind == tOp && t.op == "\n":
			ended = true
		case ended || t.kind == tOp:
			return unknown // more than one command
		case t.kind == tRedir:
			c.redirs = append(c.redirs, t)
		default:
			c.add(t.w)
		}
	}
}

// feed reads the script a shell takes from in, with rest as its arguments.
func (p *parser) feed(in input, rest []word) {
	if rest == nil {
		rest = []word{} // no arguments, known
	}
	switch in.kind {
	case inNone:
		return
	case inProc:
		if got := p.procInput(in.text); got.kind != inNone {
			p.feed(got, rest)
			return
		}
	case inText:
		p.nestedScript(in.text, rest, nil)
		return
	case inWords:
		if s, ok := renderWritten(in.words); ok {
			if s != "" {
				p.nestedScript(s, rest, nil)
			}
			return
		}
	case inHeredoc:
		h := in.h
		if h == nil || !h.cand {
			break
		}
		r := shellRun{p.dir, p.dirOK, p.res.chroot, rest}
		if h.got {
			p.runBody(h, r)
		} else {
			h.runs = append(h.runs, r)
		}
		return
	}
	p.unreadScript()
}

// unreadScript notes a shell that runs commands stele cannot read.
func (p *parser) unreadScript() {
	p.res.unknown++
	p.askHere()
}

// pipedCat reports whether the heredoc being registered is one of cat or tee
// whose line has a pipe after it: a shell may read it from there.
func (p *parser) pipedCat() bool {
	c := p.cmd
	if p.post.on || c == nil || len(c.words) == c.assigns {
		return false
	}
	if n := name(c.words[c.assigns]); n != "cat" && n != "tee" {
		return false
	}
	// The line's last |, found once a line.
	if p.i >= p.barEnd {
		e := lineEnd(p.src, p.i)
		p.barAt, p.barEnd = -1, e+1
		if i := strings.LastIndexByte(p.src[p.i:e], '|'); i >= 0 {
			p.barAt = p.i + i
		}
	}
	return p.barAt >= p.i
}

// shellVar are the words that name the user's shell, or the one running.
var shellVar = map[string]bool{"$SHELL": true, "${SHELL}": true, "$BASH": true, "${BASH}": true}

// dynShell reads a command named by a word stele cannot read, which reads in:
// it returns the shell it is by the way it is written, or "". One that may be
// a shell asks.
func (p *parser) dynShell(w word, args []word, in input) string {
	raw := strings.Trim(w.raw, `"`)
	if shellVar[raw] {
		return "sh"
	}
	last := raw[strings.LastIndexByte(raw, '/')+1:]
	switch {
	case shellNames[last]:
		return last
	case !strings.ContainsAny(last, "$`"):
		return "" // $BIN/tool: the program is named
	case in.kind == inFed:
		return ""
	}
	if _, _, ok, _ := stdinShell(args); ok {
		p.unreadScript()
	}
	return ""
}

// catHead is the start of "$(cat <<E", a -c string given as a heredoc.
var catHead = regexp.MustCompile(`^"\$\([ \t]*cat[ \t]+<<(-?)[ \t]*('[^'\n]*'|"[^"\n]*"|\\?[A-Za-z0-9_.-]+)[ \t]*\n`)

// catHeredoc is the text of s, a word written "$(cat <<E … E)": ok when stele
// knows it, which needs a quoted delimiter or a body with nothing to expand.
func catHeredoc(s word) (string, bool) {
	m := catHead.FindStringSubmatch(s.raw)
	if m == nil {
		return "", false
	}
	delim, quoted := unquoteDelim(m[2]), strings.ContainsAny(m[2], `'"\`)
	rest := s.raw[len(m[0]):]
	var body strings.Builder
	for rest != "" {
		line, after, _ := strings.Cut(rest, "\n")
		if m[1] == "-" {
			line = strings.TrimLeft(line, "\t")
		}
		if line == delim {
			text := body.String()
			ok := strings.TrimSpace(after) == `)"` && (quoted || !strings.ContainsAny(text, "$`\\"))
			return text, ok
		}
		body.WriteString(line)
		body.WriteByte('\n')
		rest = after
	}
	return "", false
}

// wholeSub reports whether the word is a command's output and nothing else.
func wholeSub(w word) bool {
	s := strings.Trim(w.raw, `"`)
	return strings.HasPrefix(s, "$(") && !strings.HasPrefix(s, "$((") && strings.HasSuffix(s, ")") ||
		len(s) > 1 && s[0] == '`' && s[len(s)-1] == '`'
}

// scriptPath reports whether a word stele cannot read still names a script's
// file, not an option: "$DIR/run.sh".
func scriptPath(w word) bool {
	s := strings.Trim(w.raw, `"`)
	return !strings.HasPrefix(s, "-") && !strings.Contains(s, "$(") && !strings.Contains(s, "`") &&
		(strings.Contains(s, "/") || strings.HasSuffix(s, ".sh"))
}
