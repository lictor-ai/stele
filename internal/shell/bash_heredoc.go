package shell

import (
	"regexp"
	"strings"
)

// A heredoc given to a shell, and the assignments a body's expansions make
// (D122, #275).
//
// A shell with no script to run reads its commands from its standard input, so
// the body of the heredoc (or the here-string) on it is a script: read as the
// string of bash -c is, in a shell of its own, after the expansion bash makes
// of the body when its delimiter is unquoted. The body is read at the end of
// the line, and the command that decides whether it is a script may be read
// after it (a newline ends it first) or before (a ; does): whichever comes
// second does the reading.

// shellRun is a shell that reads a heredoc: where it runs, and the arguments of
// bash -s ARG….
type shellRun struct {
	dir    string
	dirOK  bool
	chroot string
	args   []word
}

// isWrapper reports whether w names a command that runs another.
func isWrapper(w word) bool {
	_, ok := wrapOpts[name(w)]
	return ok
}

// mayFeed reports whether the heredoc being registered may be on a shell: the
// command has no name yet (<<E bash), or one of its words is a shell or a
// wrapper such as sudo or env. Nothing else is kept or expanded for it.
func (p *parser) mayFeed() bool {
	c := p.cmd
	if p.post.on || c == nil {
		return false
	}
	if len(c.words) == c.assigns {
		return true
	}
	if c.words[c.assigns].dynamic {
		return true // $SHELL <<E
	}
	for _, w := range c.words[c.assigns:] {
		if shellNames[name(w)] || isWrapper(w) || name(w) == "source" || name(w) == "." {
			return true
		}
	}
	return false
}

var shellNames = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true}

// shellStdin reads what a shell with no -c string runs: from its input in
// (#290), or from the <(…) named as its script. bash FILE reads FILE, and its
// input is data; bash -s, bash -e, sh -x and the like read their script from
// the input, and bash -, bash -- and bash /dev/stdin do.
func (p *parser) shellStdin(args []word, in input) {
	rest, script, ok, ask := stdinShell(args)
	if !ok && !ask {
		if script >= 0 && args[script].procsub {
			// bash <(echo …): the script is what the command in it writes.
			p.res.childFed = in.kind != inNone
			p.feed(input{kind: inProc, text: args[script].inner}, args[script+1:])
			p.res.childFed = false
		}
		return
	}
	if in.kind == inNone || in.kind == inFed {
		p.res.stdinShells++ // a redirection read after a compound may feed it
	}
	switch {
	case ask:
		// $F may be a script, or -s: where the shell reads its commands from is
		// not known.
		if in.kind != inNone {
			p.unreadScript()
		}
	default:
		p.feed(in, rest)
	}
}

// stdinShell reads the arguments of a shell that has no -c string: ok when it
// reads its commands from its input, with rest as its arguments; script is the
// index of the script's file when it reads one instead, else -1. ask is set
// when a word stele cannot read may decide it.
func stdinShell(args []word) (rest []word, script int, ok, ask bool) {
	s := false
	i := 0
loop:
	for ; i < len(args); i++ {
		a := args[i]
		t := a.text
		switch {
		case a.procsub:
			break loop // <(…) is the script's file
		case a.dynamic:
			if !s && !scriptPath(a) {
				return nil, -1, false, true
			}
			break loop
		case t == "--" || t == "-":
			i++
			break loop
		case len(t) >= 2 && (t[0] == '-' || t[0] == '+'):
			if strings.HasPrefix(t, "--") {
				switch t {
				case "--rcfile", "--init-file":
					i++
				case "--version", "--help":
					return nil, -1, false, false // prints, runs nothing
				}
				continue
			}
			for j := 1; j < len(t); j++ {
				switch t[j] {
				case 'c':
					if t[0] == '-' {
						return nil, -1, false, false // bash -c: the string is its script
					}
				case 'n':
					if t[0] == '-' {
						return nil, -1, false, false // bash -n reads the script and runs nothing
					}
				case 's':
					s = s || t[0] == '-'
				case 'o', 'O':
					if t[j] == 'o' && t[0] == '-' && i+1 < len(args) && args[i+1].text == "noexec" {
						return nil, -1, false, false
					}
					i++
				}
			}
		default:
			break loop // the script's file: the input is its data
		}
	}
	// The loop ended at a file name, or after -- or -: with -s the words that
	// follow are the arguments, without it the first is the script's file.
	if s || i >= len(args) {
		if i < len(args) {
			rest = args[i:]
		}
		return rest, -1, true, false
	}
	if stdinFiles[args[i].text] && !args[i].dynamic {
		return args[i+1:], -1, true, false // the script's file is the input
	}
	return nil, i, false, false
}

// runBody reads the script a shell reads from the heredoc h, in the folder and
// jail it runs in.
func (p *parser) runBody(h *heredoc, r shellRun) {
	if !h.scriptOK {
		p.res.unknown++
		p.askHere() // what the shell runs is not known
		return
	}
	if h.script == "" {
		return
	}
	dir, ok, alts, chroot := p.dir, p.dirOK, p.alts, p.res.chroot
	p.dir, p.dirOK, p.alts, p.res.chroot = r.dir, r.dirOK, nil, r.chroot
	defer func() { p.dir, p.dirOK, p.alts, p.res.chroot = dir, ok, alts, chroot }()
	p.nestedScript(h.script, r.args, nil)
}

// bodyScript is the text of a heredoc body with an unquoted delimiter as the
// shell gets it, after the expansion: a backslash before $, ` or \ is gone, and
// $NAME, ${NAME}, $1 and $0 are the variable's value. Anything else that
// expands (a substitution, arithmetic, ${X:-y}, $?) is not known, as a
// variable that is not: ok is false. Its substitutions were read for what they write when
// the body was.
func (p *parser) bodyScript(body string) (script string, ok bool) {
	if !strings.ContainsAny(body, "$`\\") {
		return body, true
	}
	var b strings.Builder
	var w word
	for i := 0; i < len(body); {
		c := body[i]
		switch c {
		case '\\':
			if i+1 < len(body) && strings.IndexByte("$`\\", body[i+1]) >= 0 {
				b.WriteByte(body[i+1])
				i += 2
				continue
			}
			b.WriteByte(c)
			i++
		case '`':
			return "", false
		case '$':
			if i+1 >= len(body) {
				b.WriteByte(c)
				i++
				continue
			}
			switch d := body[i+1]; {
			case nameStart(d):
				n := nameLen(body[i+1:])
				p.expandSlash(&b, &w, body[i+1:i+1+n])
				i += 1 + n
			case d == '{':
				n := nameLen(body[i+2:])
				if n == 0 || i+2+n >= len(body) || body[i+2+n] != '}' {
					return "", false
				}
				p.expandSlash(&b, &w, body[i+2:i+2+n])
				i += 3 + n
			case '1' <= d && d <= '9':
				p.positional(&b, &w, int(d-'0'), true) // $1 of the function or of the command
				i += 2
			case d == '0':
				p.zeroWord(&b, &w, true)
				i += 2
			case d == '(' || d == '[' || strings.IndexByte("@*#?-$!", d) >= 0:
				return "", false
			default:
				b.WriteByte(c)
				i++
			}
		default:
			b.WriteByte(c)
			i++
		}
		if w.dynamic {
			return "", false
		}
	}
	return b.String(), true
}

// bodySet notes that a body's expansion assigned a variable, which bash does
// when the command runs, before what follows it on the line. The variable is
// not known from here on, and the command asks (D122). A program's own heredoc
// is expanded in its process, so nothing of the shell's changes (hdExt).
func (p *parser) bodySet() {
	if !p.hdExt {
		p.askHere()
	}
}

// builtinWords are all of bash 5.2's builtins (compgen -b in Git Bash 5.2.37),
// and coproc: a heredoc given to one is expanded by the shell itself. A name
// missing from it would be taken for a program.
var builtinWords = map[string]bool{
	".": true, ":": true, "[": true, "alias": true, "bg": true, "bind": true, "break": true,
	"builtin": true, "caller": true, "cd": true, "command": true, "compgen": true,
	"complete": true, "compopt": true, "continue": true, "declare": true, "dirs": true,
	"disown": true, "echo": true, "enable": true, "eval": true, "exec": true, "exit": true,
	"export": true, "false": true, "fc": true, "fg": true, "getopts": true, "hash": true,
	"help": true, "history": true, "jobs": true, "kill": true, "let": true, "local": true,
	"logout": true, "mapfile": true, "popd": true, "printf": true, "pushd": true, "pwd": true,
	"read": true, "readarray": true, "readonly": true, "return": true, "set": true,
	"shift": true, "shopt": true, "source": true, "suspend": true, "test": true, "times": true,
	"trap": true, "true": true, "type": true, "typeset": true, "ulimit": true, "umask": true,
	"unalias": true, "unset": true, "wait": true, "coproc": true,
}

// extCmd reports whether the command being read is a program that stele knows
// is one: bash forks it before it opens the heredoc, so what the body assigns
// is lost with its process. A builtin, a function, a command stele cannot name
// and a redirection with no command (a group's) are the shell's own.
func (p *parser) extCmd() bool {
	c := p.cmd
	if c == nil || p.post.on || p.res.fnsAny || len(c.words) == c.assigns {
		return false
	}
	w := c.words[c.assigns]
	if w.dynamic || !w.plain() {
		return false
	}
	n := name(w)
	return !shellBuiltins[n] && !builtinWords[n] && !p.res.fns[n] && !p.res.fns[w.text] && !keywords[w.text]
}

// paramWindow is how far into a ${…} a body's expansion is looked at for the
// name it may assign.
const paramWindow = 256

// bodyParam reads the ${ of a heredoc body, at p.i just after it, for an
// assignment: ${X=v}, ${X:=v}, ${a[i=1]} and ${s:i=1}.
func (p *parser) bodyParam(end int) {
	s := p.src[p.i:min(end, p.i+paramWindow)]
	indirect := strings.HasPrefix(s, "!")
	s = strings.TrimPrefix(s, "!")
	n := nameLen(s)
	if n == 0 {
		return
	}
	name, rest := s[:n], s[n:]
	g := p.res.gen
	if strings.HasPrefix(rest, "[") {
		k := strings.IndexByte(rest, ']')
		if k < 0 {
			p.bodySet() // not read to its end: it may assign
			return
		}
		p.arith(rest[1:k])
		rest = rest[k+1:]
	}
	switch {
	case strings.HasPrefix(rest, ":=") || strings.HasPrefix(rest, "="):
		if indirect {
			p.forgetAll() // the variable it names assigns
		} else {
			p.forget(name)
		}
		p.bodySet()
	case strings.HasPrefix(rest, ":") && len(rest) > 1 && strings.IndexByte("-+?", rest[1]) < 0:
		p.arith(rest[1:]) // ${s:i=1}
	}
	if p.res.gen != g {
		p.bodySet()
	}
}

// expandSlash writes the value of the variable name, as p.expand does; on
// Windows $HOME and $PWD are written with slashes, as Git Bash's are, not as
// the path stele holds them.
func (p *parser) expandSlash(b *strings.Builder, w *word, name string) {
	if !windows || name != "HOME" && name != "PWD" {
		p.expand(b, w, name, true)
		return
	}
	var t strings.Builder
	p.expand(&t, w, name, true)
	b.WriteString(strings.ReplaceAll(t.String(), `\`, "/"))
}

// stdinFiles are the names a sourced file has when it is the shell's input.
var stdinFiles = map[string]bool{"/dev/stdin": true, "/dev/fd/0": true, "/proc/self/fd/0": true}

// sourceUnknown notes a script sourced that stele does not read: it may set any
// variable. HOME is taken to stay as it was: a script such as venv/bin/activate
// doesn't move it.
func (p *parser) sourceUnknown(cmd word) {
	p.clearVars("HOME")
	p.setDyn(sourced, true)
	p.res.ifs = p.res.ifs || p.res.muted == 0 // the script may set IFS (#224); a body being defined is read again at a call
	p.res.globDyn = p.res.globDyn || p.res.muted == 0
	p.args = nil                              // and shift or set the arguments (D120)
	if !cmd.dynamic {
		p.res.setFnsAny() // and define or remove functions (D115)
	}
}

// sourceStdin reads . /dev/stdin <<E and source /dev/stdin <<<TEXT, the file
// being the shell's input: its commands run in this shell, as eval's string
// does, so its variables, folder and functions carry on (D123). It reports
// whether it read the script; if not, the caller treats the file as one it
// cannot read. The body is read when the newline ending the command's line was
// reached before the command was: after a ; or && it is read later, and not
// here.
func (p *parser) sourceStdin(c *command, args []word) bool {
	if len(args) != 1 || args[0].dynamic || !stdinFiles[args[0].text] || p.post.on {
		return false
	}
	var in *token
	for i := len(c.redirs) - 1; i >= 0; i-- {
		if r := c.redirs[i]; (r.fd == "" || r.fd == "0") && strings.HasPrefix(r.op, "<") {
			in = &c.redirs[i]
			break
		}
	}
	if in == nil {
		return false
	}
	var script string
	switch in.op {
	case "<<<":
		if !in.hasWord || in.w.dynamic {
			return false
		}
		script = in.w.text + "\n"
	case "<<", "<<-":
		h := in.hd
		if h == nil || !h.cand || !h.got || !h.scriptOK {
			return false
		}
		script = h.script
	default:
		return false
	}
	if returnWord.MatchString(script) {
		return false // a return ends the sourced file only, and what follows it does not run: not read
	}
	if script == "" {
		return true
	}
	// A return, in whatever spelling (r\eturn, $R, an eval or an alias), ends
	// the sourced file only: what stele read after it did not run. It is read
	// to find that out, then forgotten, with the variables, folder and
	// functions it changed.
	var ret bool
	old := p.srcRet
	p.srcRet = &ret
	q := p.evalText(script, false)
	p.srcRet = old
	if q == nil {
		p.sourceUnknown(args[0])
	} else if ret {
		p.forgetAll()
		p.dirOK = false
		p.sourceUnknown(args[0])
	}
	return true
}

// returnWord finds a return in a sourced script.
var returnWord = regexp.MustCompile(`\breturn\b`)
