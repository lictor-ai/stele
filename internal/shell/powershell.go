package shell

import (
	"encoding/base64"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// PowerShellTargets returns the files a PowerShell command writes, resolved
// from cwd, in the order they appear, each once, as Targets does for bash
// (D77). Codex's shell runs PowerShell on Windows. It is best effort: what it
// cannot follow it counts as unknown, and stele check in CI is the catch.
//
// It reads redirections (> >> *> n>), after any word; Set-Content,
// Add-Content, Out-File, Tee-Object, New-Item (files, folders and links),
// mkdir, Clear-Content, Copy-Item, Move-Item, Rename-Item, Remove-Item,
// Export-Csv, Export-Clixml, Start-Transcript and Invoke-WebRequest -OutFile,
// by any alias or module-qualified name, with abbreviated and colon-joined
// parameters and the common ones; [IO.File]'s write, copy, move and delete
// methods, their Async forms, and an IO.StreamWriter made on a path, which
// place a relative path in the process's folder, not the location (#234). It
// follows Set-Location, Push-Location and Pop-Location, and variables set to
// a string at the top level, in quotes or joined by +: one set in a block, from
// a command, to anything else, or added to, is unknown from then on. A word
// that has more after its closing quote, 'a'b or 'a'+'b' as an argument, is
// unknown: PowerShell reads it as two. In an expression 'a'+'b' is ab (#226).
// A command assigned, cast, or in parentheses is read as a command. A parameter may start with an en dash, em dash or
// horizontal bar, as PowerShell allows. Here-strings, array literals, nested
// powershell, pwsh (-EncodedCommand too), bash, sh, zsh and cmd commands with
// a literal script, and Invoke-Expression of a literal string are read, and
// git's commands that make a repository, as in bash.
// A wildcard in a path is matched as PowerShell matches it, within the
// budgets bash's globs share; what stele cannot match as PowerShell does,
// -Include, -Exclude and -Filter among them, is unknown (#210).
// $env:NAME and ${env:NAME} expand from the environment (the name's case
// matters where it does to the OS: on Windows not), $HOME to the user's home
// and $PWD to the directory the command has moved to, within the budget
// bash's variables share; one the command sets is unknown from then on, in a
// nested bash too: by assignment, any cmdlet on env: or variable:,
// Set-Variable and its kin, foreach, [Environment]::SetEnvironmentVariable,
// or a write after cd env: (#181). A cmdlet that writes items given a name
// stele cannot read sets every one (#226), as does code it cannot read that
// runs in the session: a script, Import-Module, $ExecutionContext, a script
// block made from a string or kept in a variable (#228). A variable written
// by -OutVariable and its kin, a scope, a drive, an assignment in an
// argument or a group, or the object Get-Variable gives, is unknown (#228).
// A cmd /c script with %VAR% is unknown.
// A script block a job runs (Start-Job, Start-ThreadJob, Invoke-Command -AsJob or
// on another machine) is read in a state of its own: a relative path in it asks
// unless the block sets its own folder (D107).
// Expressions as paths ($x.Name too), splatting, $(...), other automatic variables such as
// $PSHOME, unknown variables, paths bound from the pipeline, any other
// Invoke-Expression, Start-Process and scripts are unknown or not seen.
func PowerShellTargets(command, cwd string) (ts []Target, unknown int) {
	r := ReadPowerShell(command, cwd)
	return r.Targets, r.Unknown
}

// ReadPowerShell is PowerShellTargets with the cost of the read made known:
// see Result.
func ReadPowerShell(command, cwd string) Result {
	return ReadPowerShellIn(command, cwd, true)
}

// ReadPowerShellIn is ReadPowerShell for a shell whose process may be older
// than the command. netKnown is whether the process starts as the command's
// own: true for a command run in a new process, as Codex's is; false for one
// run in a session that lives between commands, as Claude Code's PowerShell
// tool is (D104). An earlier call may then have moved the .NET folder, set an
// $env: variable or any other, or made a drive: a path that depends on one is
// not placed and not read in full, so the hook asks (see start).
func ReadPowerShellIn(command, cwd string, netKnown bool) Result {
	if len(command) > maxCommand {
		return Result{Unknown: 1, Over: true}
	}
	r := &results{seen: map[string]int{}}
	// A bash -c in it sources BASH_ENV first, which the command may set
	// ($env:BASH_ENV), and which may set IFS (#224); readBash looks for
	// one in the environment.
	r.ifs = strings.Contains(command, "BASH_ENV")
	r.ifsEnv = r.ifs
	from := r.ifs
	fromEnv := r.ifsEnv
	p := &psReader{res: r, vars: map[string]string{}, set: map[string]bool{}, dir: clean(cwd), dirOK: cwd != "", net: clean(cwd), netOK: cwd != "" && netKnown, persist: !netKnown}
	p.start()
	p.run(command)
	if r.ifs && !from || r.ifsEnv && !fromEnv {
		// A bash script in it noted IFS as set: read it again with IFS
		// set from the start, as Targets does (#224).
		r = &results{seen: map[string]int{}, ifs: true, ifsEnv: r.ifsEnv, globDyn: r.globDyn}
		p = &psReader{res: r, vars: map[string]string{}, set: map[string]bool{}, dir: clean(cwd), dirOK: cwd != "", net: clean(cwd), netOK: cwd != "" && netKnown, persist: !netKnown}
		p.start()
		p.run(command)
	}
	return Result{Targets: r.out, Unknown: r.unknown, Over: r.over || r.sessOver != 0, NetFolder: !r.over && r.sessOver&sessNet != 0, SessionSet: !r.over && r.sessOver&sessSet != 0}
}

// psKind is what a token is.
type psKind int

const (
	psWordK  psKind = iota // a word, quoted parts and variables in it
	psRedirK               // a redirection operator: > >> 2> *>
	psMergeK               // a stream merge, 2>&1: no file
	psGroupK               // ( … ), @( … ): what is inside
)

// psTok is one token of a statement.
type psTok struct {
	kind    psKind
	text    string // a word's text, variables as \x00name\x00
	quoted  bool   // some of it was quoted
	dynamic bool   // it holds what stele cannot know: $(...), a splat
	param   bool   // -Name, a parameter, maybe -Name:value
	comma   bool   // followed by a comma: an array goes on
	array   bool   // a group written @( … )
	group   []psStmt
	// lit is a string written whole in quotes (or a here-string), with
	// nothing glued to it: in an expression it is that string. chain is
	// 'a'+'b'+$x written with no spaces, text holding the joined string: in
	// an expression it is that string, as a command's argument it is
	// several (PowerShell ends a word that starts with a quote at the
	// closing one), so it is dynamic there and read only by exprValue.
	lit   bool
	chain bool
	unary bool // a comma that starts an array, ,'a'
	// subs are the statements a word holds that run when it is evaluated:
	// $(...), in the word or in a string in it, and the arguments of a method
	// called on a variable, $x.Set(($n = 'b')). deep is set for what is nested
	// too far to read: it may do anything (#228).
	subs []psStmt
	deep bool
}

// maxSubNest is how deep $(...) and method arguments are read inside one
// another; one deeper is not read, and runs as code stele cannot see.
const maxSubNest = 8

// psUnary reports whether a comma after t starts an array: t is an operator
// or a comma that did, not a value.
func psUnary(t psTok) bool {
	if t.unary || t.comma {
		return true
	}
	if t.kind == psRedirK || t.kind == psMergeK {
		return true
	}
	if t.kind != psWordK || t.quoted || t.dynamic || t.param {
		return false
	}
	return psAssign[t.text] || t.text == "+" || t.text == "-" || t.text == "*" || t.text == "/" || t.text == "%"
}

// psStmt is one statement: its tokens, how deep in blocks it is, and
// whether it reads the pipeline.
type psStmt struct {
	toks  []psTok
	depth int
	piped bool
	out   bool // its output goes to a pipe: $n = 'a' | % { $_ + 'b' }
	blk   bool // a block follows it: $s = { … }, function f { … }, if (…) { … }
	// later is set in a block that runs when something calls it, not where
	// it is written: a function's body, a script block kept in a variable.
	// What it reads is not what is known where it is written (#228).
	later bool
	// async is set in a block that runs when an event fires, a breakpoint hits
	// or a method is called: Register-*, -Action. It is no folder's but its own.
	async bool
	// top is set for the first statement of a command: a param(…) there is the
	// command's own parameter block (D105).
	top bool
	// job is the script block of a job the statement is in, nil for none (D107).
	// inh is set for a statement read out of a word or a string, $(…) or a
	// method's argument: it is read in the block of the statement it is in.
	job *psJob
	inh bool
	// conds are the blocks that may not run, or run more than once, the
	// statement is in, outermost first (D111).
	conds []psCond
	// grp is set for a statement read inside ( … ), $( … ) or @( … ): it is part of
	// the statement it is in.
	grp bool
}

// psLexer splits a command into statements.
type psLexer struct {
	s     string
	i     int
	depth int
	nest  int    // how deep this reads inside $(...) and method arguments
	kept  []int8 // for each block open: 0 runs here, 1 when called, 2 when something fires
	// jobs is, for each block open, the job it is in, opens the job it opens, if
	// it is a job's; cont is the job whose block was closed just before the
	// statement being read, which may go on with more of its parameters (D107).
	jobs, opens []*psJob
	cont        *psJob
	contOpen    bool
	inherit     bool // it reads what a word holds: its statements are in the job the word is in
	// conds are the blocks open that may not run (D111); condOpen is, for each
	// block open, whether it is one of them; closed is the last of them to
	// close, which an else, elseif, catch or finally goes on; seq numbers them.
	conds     []psCond
	condOpen  []bool
	closed    psClosed
	// elem are the pipes of the blocks that may not run that closed in the pipeline element being
	// read, at the group depth elemGroups: a | that ends the element pipes them all, whatever words
	// follow the blocks (#262). A ;, a newline, && , || and the | itself end the element.
	elem       []*psPipe
	elemGroups int
	elemDepth  int // the block depth the element is at: a ; in a block of it does not end it
	// feElem is set while the element is a ForEach-Object, at group depth feGroups: a block that
	// starts with no word before it is one of its positional blocks.
	feElem     bool
	feGroups   int
	feDepth    int
	groups    int  // groups open: a block that starts a statement in one is a method's argument, .ForEach({ … })
	argBlocks bool // a method's arguments: a block in them runs for each element, .ForEach({ … })
}

// job is the job the block being read is in.
func (l *psLexer) job() *psJob {
	if len(l.jobs) == 0 {
		return nil
	}
	return l.jobs[len(l.jobs)-1]
}

// top is how the block being read runs: 0 here, 1 when it is called, 2 when an
// event fires or the like, at a time and in a folder no one can tell.
func (l *psLexer) top() int8 {
	if len(l.kept) == 0 {
		return 0
	}
	return l.kept[len(l.kept)-1]
}

// defers reports whether a block that follows a statement with these words
// is kept to run later: function f { … }, filter f { … }, $s = { … }.
func defers(toks []psTok) int8 {
	if len(toks) == 0 {
		return 0
	}
	if f := toks[0]; f.kind == psWordK && !f.quoted {
		switch l := strings.ToLower(f.text); {
		case l == "function", l == "filter", l == "workflow":
			return 1
		case strings.HasPrefix(l, "register-"), l == "add-member", l == "set-psbreakpoint":
			return 2 // an event's action, a script method, a breakpoint's: run when it fires
		}
	}
	last := toks[len(toks)-1]
	if last.kind != psWordK || last.quoted {
		return 0
	}
	if last.param && len(last.text) > 2 && strings.HasPrefix("-action", strings.ToLower(last.text)) {
		return 2
	}
	if psAssign[last.text] {
		return 1
	}
	return 0
}

// statements reads statements up to the end, or up to a ) that closes a
// group when inGroup.
func (l *psLexer) statements(inGroup bool) []psStmt {
	var out []psStmt
	cur := psStmt{depth: l.depth, later: l.top() != 0, async: l.top() == 2, job: l.job(), conds: l.conds}
	end := func(piped bool) {
		if len(cur.toks) > 0 {
			cur.inh = l.inherit
			out = append(out, cur)
			if l.contOpen && cur.toks[0].kind == psWordK && cur.toks[0].param {
				l.cont.tail = append(l.cont.tail, cur.toks...) // -ArgumentList x, after the block
			}
		}
		l.contOpen = false
		cur = psStmt{depth: l.depth, piped: piped, later: l.top() != 0, async: l.top() == 2, job: l.job(), conds: l.conds}
	}
	for l.i < len(l.s) {
		s, i := l.s, l.i
		c := s[i]
		switch {
		case c == ')' && inGroup:
			l.i++
			end(false)
			return out
		case c == ')':
			l.i++
		case c == '\n' || c == '\r' || c == ';':
			l.endElem()
			end(false)
			l.i++
		case c == '{':
			k := max(l.top(), defers(cur.toks))
			job, opened := l.job(), l.jobBlock(cur.toks, l.job())
			if opened != nil {
				k, job = 0, opened // run in the job, in a state of its own (D107)
			}
			cur.blk = true
			cond, isCond := l.classify(cur.toks, opened)
			end(false)
			l.depth++
			l.condOpen = append(l.condOpen, isCond)
			if isCond {
				l.conds = append(slices.Clone(l.conds), cond)
			}
			l.kept = append(l.kept, k)
			l.jobs, l.opens = append(l.jobs, job), append(l.opens, opened)
			cur.depth, cur.later, cur.async, cur.job, cur.conds = l.depth, k != 0, k == 2, job, l.conds
			l.i++
		case c == '}':
			end(false)
			if l.depth > 0 {
				l.depth--
				l.kept = l.kept[:max(0, len(l.kept)-1)]
				l.closeCond()
				if n := len(l.jobs); n > 0 {
					l.cont, l.jobs, l.opens = l.opens[n-1], l.jobs[:n-1], l.opens[:n-1]
					l.contOpen = l.cont != nil
				}
			}
			cur.depth, cur.later, cur.async, cur.job, cur.conds = l.depth, l.top() != 0, l.top() == 2, l.job(), l.conds
			l.i++
		case c == '|' && i+1 < len(s) && s[i+1] == '|', c == '&' && i+1 < len(s) && s[i+1] == '&':
			l.endElem()
			end(false)
			l.i += 2
		case c == '|':
			if l.groups == l.elemGroups && l.depth <= l.elemDepth {
				out := !neverStops(s[i+1:]) // } | Select-Object -First 1: it may stop the block
				for _, pp := range l.elem {
					pp.out = out
				}
			}
			l.endElem()
			cur.out = true
			end(true)
			l.i++
		case c == ' ' || c == '\t':
			l.i++
		case c == '#':
			for l.i < len(s) && s[l.i] != '\n' {
				l.i++
			}
		case c == '<' && i+1 < len(s) && s[i+1] == '#':
			j := strings.Index(s[i+2:], "#>")
			if j < 0 {
				l.i = len(s)
			} else {
				l.i += j + 4
			}
		case c == ',':
			// A comma after a word ends an element; a leading one, after
			// nothing, an operator or another comma, makes an array of what
			// follows: ,'a'+'b' is ('a','b'), not ab. It is a word of its
			// own that no value reads (#226).
			if n := len(cur.toks); n > 0 && !psUnary(cur.toks[n-1]) {
				cur.toks[n-1].comma = true
			} else {
				cur.toks = append(cur.toks, psTok{text: ",", dynamic: true, unary: true})
			}
			l.i++
		case c == '`' && i+1 < len(s) && (s[i+1] == '\n' || s[i+1] == '\r'):
			l.i += 2 // a line continued
			if l.i < len(s) && s[l.i] == '\n' {
				l.i++
			}
		case c == '(' || (c == '@' && i+1 < len(s) && s[i+1] == '('):
			array := c == '@'
			l.i += 1 + btoi(array)
			l.groups++
			g := l.statements(true)
			l.groups--
			for i := range g {
				g[i].grp = true
			}
			cur.toks = append(cur.toks, psTok{kind: psGroupK, group: g, array: array})
		case c == '@' && i+1 < len(s) && s[i+1] == '{':
			// A hash table: its keys and values are no command.
			end(false)
			l.depth++
			l.kept = append(l.kept, l.top())
			l.condOpen = append(l.condOpen, false)
			l.jobs, l.opens = append(l.jobs, l.job()), append(l.opens, nil)
			cur.depth = l.depth
			l.i += 2
		case c == '@' && i+1 < len(s) && psQuoteClass(s, i+1) != 0 && hereOpens(s[i+1+psQuoteLen(s, i+1):]):
			cur.toks = append(cur.toks, l.hereString())
		case c == '@' && i+1 < len(s) && (letter(s[i+1]) || s[i+1] == '_'):
			// Splatting: @args passes what stele cannot see.
			j := i + 1
			for j < len(s) && (letter(s[j]) || s[j] == '_' || ('0' <= s[j] && s[j] <= '9')) {
				j++
			}
			cur.toks = append(cur.toks, psTok{text: s[i:j], dynamic: true})
			l.i = j
		default:
			if t, n := psRedirect(s[i:]); n > 0 {
				cur.toks = append(cur.toks, t)
				l.i += n
				continue
			}
			t, n := psWord(s[i:], l.nest)
			if n == 0 {
				l.i++
				continue
			}
			cur.toks = append(cur.toks, t)
			l.i += n
		}
	}
	end(false)
	return out
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// hereOpens reports whether what follows @' or @" opens a here-string: the
// rest of its line is blank.
func hereOpens(s string) bool {
	for _, c := range s {
		switch c {
		case ' ', '\t', '\r':
		case '\n':
			return true
		default:
			return false
		}
	}
	return false
}

// hereString reads a here-string from its @: its body is every line up to
// one that starts with a quote of the opening kind and @: '@ or "@, or with
// the curly quotes PowerShell reads as these, @‘ ends at ’@ or '@ (checked
// against Windows PowerShell 5.1; ‘ with ” is no here-string).
func (l *psLexer) hereString() psTok {
	cls := psQuoteClass(l.s, l.i+1)
	nl := strings.IndexByte(l.s[l.i:], '\n')
	start := l.i + nl + 1
	t := psTok{quoted: true}
	body := l.s[start:]
	pb := "\n" + body
	end, qlen := -1, 0
	for j := 0; j < len(pb); j++ {
		k := strings.IndexByte(pb[j:], '\n')
		if k < 0 {
			break
		}
		j += k
		if j+1 < len(pb) && psQuoteClass(pb, j+1) == cls {
			if n := psQuoteLen(pb, j+1); j+1+n < len(pb) && pb[j+1+n] == '@' {
				end, qlen = j, n
				break
			}
		}
	}
	if end < 0 {
		t.text, t.dynamic, l.i = body, true, len(l.s) // unclosed: not a value to trust
		return t
	}
	text := strings.TrimSuffix(body[:max(0, end-1)], "\r")
	if end == 0 {
		text = ""
	}
	if cls == '"' {
		// An expandable one: its quotes are text, escaped for psWord.
		var b strings.Builder
		b.WriteByte('"')
		for k := 0; k < len(text); k++ {
			if psQuoteClass(text, k) == '"' {
				b.WriteByte('`')
			}
			b.WriteByte(text[k])
		}
		b.WriteByte('"')
		w, _ := psWord(b.String(), l.nest)
		t.text, t.dynamic, t.subs, t.deep = w.text, w.dynamic, w.subs, w.deep
	} else {
		t.text = text
	}
	t.lit = !t.dynamic
	l.i = start + end + qlen + 1
	return t
}

// psRedirect reads a redirection operator at the start of s: > >> *> *>>,
// or a stream number before either. 2>&1 and the like merge streams.
func psRedirect(s string) (psTok, int) {
	i := 0
	if len(s) > 0 && (s[0] == '*' || ('1' <= s[0] && s[0] <= '6')) {
		i = 1
	}
	if i >= len(s) || s[i] != '>' {
		return psTok{}, 0
	}
	i++
	if i < len(s) && s[i] == '>' {
		i++
	}
	if i < len(s) && s[i] == '&' {
		j := i + 1
		for j < len(s) && '0' <= s[j] && s[j] <= '9' {
			j++
		}
		return psTok{kind: psMergeK}, j
	}
	return psTok{kind: psRedirK, text: s[:i]}, i
}

// psWord reads one word: bare text, with quoted parts, up to a space, an
// operator or a redirection. Single quotes are literal, '' a quote; double
// quotes take ` escapes and variables; outside quotes ` escapes the next
// character. A word that is only a variable ends before = so $x='a' is an
// assignment.
func psWord(s string, nest int) (psTok, int) {
	var t psTok
	var b strings.Builder
	i := 0
	for _, op := range []string{"??=", "+=", "-=", "*=", "/=", "%=", "="} {
		if strings.HasPrefix(s, op) {
			return psTok{text: op}, len(op)
		}
	}
	if n := psDash(s); n > 0 && len(s) > n && letter(s[n]) {
		// -Name, or –Name, —Name or ―Name, which PowerShell takes as -Name.
		t.param = true
		b.WriteByte('-')
		i = n
	}
	lone := func() bool { // the word so far is one variable
		w := b.String()
		return len(w) > 2 && w[0] == 0 && strings.IndexByte(w[1:], 0) == len(w)-2
	}
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ';' || c == '|' || c == ',' ||
			c == '{' || c == '}' || c == '(' || c == ')':
			t.text = b.String()
			return t, i
		case c == '>' && (b.Len() > 0 || t.quoted || t.dynamic):
			t.text = b.String()
			return t, i
		case c == '&' && i+1 < len(s) && s[i+1] == '&':
			t.text = b.String()
			return t, i
		case lone() && !t.quoted && (c == '=' || (strings.ContainsRune("+-*/%?", rune(c)) && i+1 < len(s) && (s[i+1] == '=' || s[i+1] == '?'))):
			t.text = b.String()
			return t, i
		case psQuoteClass(s, i) != 0:
			// A word that starts with a quote, or -Name:'…', ends at the
			// closing one: 'a'b is two arguments, a and b, and 'a'+'b' is a and
			// +b. As an expression, 'a'+'b' is ab, and 'a'.b a member. Which
			// it is depends on where the word is, so one with anything glued
			// to it is dynamic, but for a + chain, which an expression reads
			// (exprValue).
			starts := !t.quoted && !t.dynamic && (b.Len() == 0 || (t.param && strings.Count(b.String(), ":") == 1 && strings.HasSuffix(b.String(), ":")))
			var dyn bool
			if psQuoteClass(s, i) == '\'' {
				i, dyn = psSingle(s, i, &b)
			} else {
				i, dyn = psDouble(s, i, &b, &t, nest)
			}
			t.dynamic = t.dynamic || dyn
			t.quoted = true
			if starts && !t.dynamic && i < len(s) && !psEnds(s, i) {
				if j, text, ok := psChain(s, i, b.String()); ok && !t.param {
					t.text, t.chain, t.dynamic = text, true, true
					return t, j
				}
				t.dynamic = true
			} else if starts && !t.dynamic && !t.param {
				t.lit = true
			}
		case c == '`' && i+1 < len(s):
			b.WriteByte(s[i+1])
			i += 2
		case c == '$' && i+1 < len(s) && s[i+1] == '(':
			t.dynamic = true
			i = psSubExpr(s, i+1, nest, &t)
		case c == '$' && i+1 < len(s) && psVarStart(s[i+1]):
			first := b.Len() == 0 && !t.quoted && !t.dynamic
			name, n := psVarName(s[i+1:])
			b.WriteString("\x00" + name + "\x00")
			i += 1 + n
			if j := psMembers(s, i); first && j > i {
				// $x.bak, $env:X.Length, $x[0]: an argument that starts with a
				// variable and a member or an index is an expression, not
				// "<x>.bak", and it ends after its members (#181).
				b.WriteString(s[i:j])
				t.text, t.dynamic = b.String(), true
				psMemberSubs(s[i:j], nest, &t)
				return t, j
			}
		default:
			b.WriteByte(c)
			i++
		}
	}
	t.text = b.String()
	return t, i
}

// psQuoteClass is ' or " when a quote of that kind starts at s[i], else 0.
// PowerShell reads U+2018 to U+201B as ' and U+201C to U+201E as " too, and
// any of a kind closes a string of it, ASCII or not (checked against Windows
// PowerShell 5.1: ‘x' is x, 'it’s' is no string, "p’q" is p’q but "p“q"
// is no string).
func psQuoteClass(s string, i int) byte {
	switch c := s[i]; {
	case c == '\'' || c == '"':
		return c
	case c == 0xE2 && i+2 < len(s) && s[i+1] == 0x80:
		switch {
		case 0x98 <= s[i+2] && s[i+2] <= 0x9B:
			return '\''
		case 0x9C <= s[i+2] && s[i+2] <= 0x9E:
			return '"'
		}
	}
	return 0
}

// psQuoteLen is the length of the quote at s[i], 1 or 3 bytes.
func psQuoteLen(s string, i int) int {
	if s[i] < 0x80 {
		return 1
	}
	return 3
}

// psSingle reads a single-quoted string from its quote at i into b, and
// returns the index after it; two quotes in a row are a quote. dynamic is set
// when that quote is not an ASCII one: stele does not know which character
// PowerShell keeps.
func psSingle(s string, i int, b *strings.Builder) (end int, dynamic bool) {
	i += psQuoteLen(s, i)
	for i < len(s) {
		if psQuoteClass(s, i) == '\'' {
			n := psQuoteLen(s, i)
			if i+n < len(s) && psQuoteClass(s, i+n) == '\'' {
				if n != 1 || psQuoteLen(s, i+n) != 1 {
					dynamic = true
				}
				b.WriteByte('\'')
				i += n + psQuoteLen(s, i+n)
				continue
			}
			return i + n, dynamic
		}
		b.WriteByte(s[i])
		i++
	}
	return i, dynamic
}

// psDouble reads a double-quoted string from its quote at i into b, variables
// as \x00name\x00, and returns the index after it. dynamic is set when it
// holds a $(...), or a doubled quote that is not an ASCII one.
func psDouble(s string, i int, b *strings.Builder, t *psTok, nest int) (end int, dynamic bool) {
	i += psQuoteLen(s, i)
	for i < len(s) {
		switch {
		case psQuoteClass(s, i) == '"':
			n := psQuoteLen(s, i)
			if i+n < len(s) && psQuoteClass(s, i+n) == '"' {
				// "" in a string is a quote.
				if n != 1 || psQuoteLen(s, i+n) != 1 {
					dynamic = true
				}
				b.WriteByte('"')
				i += n + psQuoteLen(s, i+n)
				continue
			}
			return i + n, dynamic
		case s[i] == '`' && i+1 < len(s):
			b.WriteByte(psEscape(s[i+1]))
			i += 2
		case s[i] == '$' && i+1 < len(s) && s[i+1] == '(':
			dynamic = true
			if t == nil {
				return i, true // psChain only asks whether the string is plain
			}
			i = psSubExpr(s, i+1, nest, t)
		case s[i] == '$' && i+1 < len(s) && psVarStart(s[i+1]):
			name, n := psVarName(s[i+1:])
			b.WriteString("\x00" + name + "\x00")
			i += 1 + n
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return i, dynamic
}

// psSubExpr reads the $( ... ) whose ( is at s[i], into t.subs, and returns the
// index after it. Statements nested more than maxSubNest deep are not read: t
// is marked deep.
func psSubExpr(s string, i, nest int, t *psTok) int {
	if nest >= maxSubNest {
		t.deep = true
		return psSkipParen(s, i)
	}
	l := &psLexer{s: s[i+1:], nest: nest + 1, inherit: true}
	t.subs = append(t.subs, l.statements(true)...)
	return i + 1 + l.i
}

// psMemberSubs reads the members written after a variable, .Set(($n = 'b')),
// into t.subs: what is in their parentheses and brackets runs.
func psMemberSubs(members string, nest int, t *psTok) {
	if !strings.ContainsAny(members, "([") {
		return
	}
	if nest >= maxSubNest {
		t.deep = true
		return
	}
	l := &psLexer{s: members, nest: nest + 1, inherit: true, argBlocks: true}
	t.subs = append(t.subs, l.statements(false)...)
}

// psEnds reports whether the word being read ends at s[i], after a quoted
// part: where psWord stops.
func psEnds(s string, i int) bool {
	switch s[i] {
	case ' ', '\t', '\n', '\r', ';', '|', ',', '{', '}', '(', ')', '>':
		return true
	case '&':
		return i+1 < len(s) && s[i+1] == '&'
	}
	return false
}

// psChain reads the rest of 'a'+'b'+$x from the + at i, after the first
// string, whose text is first: more strings, single or double quoted without
// $(...), and variables with no member or index, joined by +, up to the end
// of the word. It returns the index after it and the joined text. ok is
// false for anything else, as 'a'+1, 'a'*2 or 'a'+'b'.Length: in an
// expression the operator's precedence and the types matter, and stele reads
// none of it.
func psChain(s string, i int, first string) (end int, text string, ok bool) {
	var b strings.Builder
	b.WriteString(first)
	for i < len(s) && s[i] == '+' {
		i++
		if i >= len(s) {
			return 0, "", false
		}
		switch {
		case psQuoteClass(s, i) == '\'':
			var dyn bool
			if i, dyn = psSingle(s, i, &b); dyn {
				return 0, "", false
			}
		case psQuoteClass(s, i) == '"':
			var dyn bool
			if i, dyn = psDouble(s, i, &b, nil, 0); dyn {
				return 0, "", false
			}
		case s[i] == '$' && i+1 < len(s) && psVarStart(s[i+1]):
			name, n := psVarName(s[i+1:])
			i += 1 + n
			if psMembers(s, i) > i {
				return 0, "", false
			}
			b.WriteString("\x00" + name + "\x00")
		default:
			return 0, "", false
		}
		if i < len(s) && !psEnds(s, i) && s[i] != '+' {
			return 0, "", false
		}
	}
	if i < len(s) && !psEnds(s, i) {
		return 0, "", false
	}
	return i, b.String(), true
}

// psMembers is the end of the members and indexes after a variable at i, as
// PowerShell reads them in an argument: .name, .$name, ."name", .name(…),
// [i] and ::name, one after another; i when there is none.
func psMembers(s string, i int) int {
	ident := func(j int) int {
		for j < len(s) && (letter(s[j]) || s[j] == '_' || ('0' <= s[j] && s[j] <= '9')) {
			j++
		}
		return j
	}
	start, member := i, false
	for i < len(s) {
		c := s[i]
		var next byte
		if i+1 < len(s) {
			next = s[i+1]
		}
		switch {
		case c == '.' && (letter(next) || next == '_' || ('0' <= next && next <= '9')):
			i, member = ident(i+1), true
		case c == '.' && next == '$' && i+2 < len(s) && psVarStart(s[i+2]):
			_, n := psVarName(s[i+2:])
			i, member = i+2+n, true
		case c == '.' && (next == '\'' || next == '"'):
			j := strings.IndexByte(s[i+2:], next)
			if j < 0 {
				return len(s)
			}
			i, member = i+3+j, true
		case c == ':' && next == ':' && i+2 < len(s) && (letter(s[i+2]) || s[i+2] == '_'):
			i, member = ident(i+2), true
		case c == '[':
			depth := 0
			for ; i < len(s); i++ {
				if s[i] == '[' {
					depth++
				} else if s[i] == ']' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			if i >= len(s) {
				return len(s)
			}
			i, member = i+1, false
		case c == '(' && member && i > start:
			i, member = psSkipParen(s, i), false
		default:
			return i
		}
	}
	return i
}

// psDash is the length of the dash s starts with: 1 for -, 3 for the en
// dash, em dash and horizontal bar (U+2013 to U+2015) in UTF-8, which
// PowerShell reads as -; else 0.
func psDash(s string) int {
	switch {
	case strings.HasPrefix(s, "-"):
		return 1
	case strings.HasPrefix(s, "\u2013"), strings.HasPrefix(s, "\u2014"), strings.HasPrefix(s, "\u2015"):
		return 3
	}
	return 0
}

// psEscape is what `c means inside double quotes.
func psEscape(c byte) byte {
	switch c {
	case 'n':
		return '\n'
	case 't':
		return '\t'
	case '0':
		return 0
	}
	return c
}

// psSkipParen skips a $( ... ) from its ( at i, nested, and returns the index
// after it.
func psSkipParen(s string, i int) int {
	depth := 0
	for ; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(s)
}

func psVarStart(c byte) bool { return letter(c) || c == '_' || c == '{' }

// psVarName reads a variable's name: name, env:NAME, or ${any}.
func psVarName(s string) (string, int) {
	if s[0] == '{' {
		if j := strings.IndexByte(s, '}'); j > 0 {
			return s[1:j], j + 1
		}
		return s[1:], len(s)
	}
	i := 0
	for i < len(s) && (letter(s[i]) || s[i] == '_' || ('0' <= s[i] && s[i] <= '9') || s[i] == ':') {
		i++
	}
	return strings.TrimSuffix(s[:i], ":"), i
}

// psReader reads statements, keeping the directory, its stack and the
// variables.
type psReader struct {
	res   *results
	vars  map[string]string
	set   map[string]bool // $env: and automatic variables the command sets: unknown; "env:\x00" for every $env:
	dir   string
	dirOK bool
	// quiet is set while a change of folder is placed: a path stele cannot
	// place only makes the folder unknown then, and asks when it is used (D118).
	quiet bool
	// cmdScript is set while the script of cmd /c is read as bash's (D118).
	cmdScript bool
	// qualSeen is set once a cd was given a provider-qualified path
	// (FileSystem::C:\x): \x is then relative to the process's folder (D118).
	qualSeen bool
	loc   string  // the drive the command moved to when it is no disk: "env", "variable", "hklm" …; "" for files
	stk   psStacks // the location stacks (D108)
	depth int     // nested shells read
	wild  psWild  // how the command being read takes a wildcard
	expr  bool    // the words read are an expression's, as a method's arguments: a + chain is one string
	// typed are the variables that may not hold what is assigned to them as
	// written: [int]$n, [string[]]$a, [ValidateLength(5,9)]$n, or New-Variable
	// -Option ReadOnly. $n='01' makes 1, $a='x' makes an array, a refused
	// assignment keeps the old value: such a variable is never a known string.
	// typedAll is every variable, for a name stele cannot read (#226).
	typed    map[string]bool
	typedAll bool
	// later is above 0 while a block that runs when it is called is read, a
	// function's body: what it reads is not what is known here, and the
	// directory it changes is not changed here (#228).
	later int
	// async is above 0 in a block that runs when an event fires: a relative
	// path in it is placed in no folder (D102).
	async int
	// fns are the functions the command defines, lower case; blocks the
	// variables that hold a script block. A call or a mention may run it.
	fns, blocks map[string]bool
	// alias is set once the command makes an alias or a function by
	// name: a command it does not know may be one. drives is set once it
	// makes a drive, which may be on the environment or on variables.
	alias, drives bool
	// pathSet is set once the command changes $env:PATH or $env:PSModulePath: a
	// command found there may be a script. dirLost, once code that may have
	// moved the folder ran (D102), and moves, once a body that is not run
	// here may move it.
	pathSet, dirLost, moves bool
	// dirMissing is set once a change of folder went to one that is not there
	// and that nothing in the command could have made: it failed, the folder is
	// where it was, and stele does not place a relative path in either (D106).
	dirMissing bool
	// blind is set once code stele cannot read ran here and may have set any
	// variable, or moved the folder: a path it then cannot place is not read in
	// full (D102). writes is set once a body that is not run here sets a
	// variable or the environment; deferred, once one wrote a relative path,
	// placed in the folder as it is: moving the folder then is not read in full.
	blind, writes, deferred, hidden bool
	// net is the folder .NET places a relative path in, the process's:
	// [IO.File]::WriteAllText('a') writes there, not where Set-Location is.
	// It starts as the folder the command starts in, which a cd, Push-Location
	// and Pop-Location do not move; [IO.Directory]::SetCurrentDirectory and
	// [Environment]::CurrentDirectory do. A powershell the command starts is a
	// new process, started in the location (#234). useNet is set while a .NET
	// path is read.
	net         string
	netOK       bool
	useNet      bool
	netDeferred bool
	netMissing  bool // the same for [IO.Directory]::SetCurrentDirectory and [Environment]::CurrentDirectory = (D106)
	// persist is set when the process may be older than the command (D104):
	// see start. touched are the variables the command assigns, tainted the
	// ones it assigns a value taken from one an earlier call may have set. pend is set while the path being read
	// depends on such a value, dirSess once a cd went to one.
	persist, pend, dirSess bool
	touched, tainted       map[string]bool
	// params are the parameters of the functions, script blocks and param(…)
	// blocks being read (D105). pendParam is set while the path being read
	// depends on one, dirParam once a cd went to one: such a path is not
	// placed, and asks, in a new process and in a session.
	params              []psFrame
	pendParam, dirParam bool
	ptaint              map[string]bool // variables assigned a value taken from a parameter
	// cur is the job whose script block is being read, nil for none, frames the
	// states of the blocks it is written in, remote above 0 in a block that runs
	// on another machine, netTouched set once the block set the .NET folder (D107).
	cur        *psJob
	frames     []jobFrame
	remote     int
	netTouched bool
	// chains are the blocks that may not run the statement being read is in,
	// outermost first (D111).
	chains []*psBranches
	// pconds and pcont are the blocks, and whether it goes on an if or a try, of the
	// statement whose groups and substitutions are being read.
	pconds []psCond
	pcont  bool
}

// start is the state of a process older than the command (D104). Code stele
// never saw ran in it, so it asks (the session causes) for four things only:
// a relative .NET path while the process folder is unknown, an $env: value, a
// variable the command never assigns, and a path on a named drive that is no
// known non-folder one. Anything else is read as for a new process: a
// function, an alias, a typed variable, a drive letter and subst an earlier
// call made are a documented gap.
func (p *psReader) start() {
	p.stk = newStacks(p.persist)
	if !p.persist {
		return
	}
	p.res.sess = true
	p.res.fold("\x00") // a bash it runs reads no environment variable of the hook's
}

// sessVar reports whether the variable name, lower case, may hold a value an
// earlier call set: one this command does not assign, or assigns from such a
// value, and that PowerShell does not set itself (D104).
func (p *psReader) sessVar(name string) bool {
	if p.tainted[name] || p.tainted[unscoped(name)] {
		return true
	}
	for _, f := range p.params {
		if f.names[name] {
			return false
		}
	}
	if psAutomatic[name] || name == "home" || name == "pwd" || p.touched[name] || p.touched[unscoped(name)] {
		return false
	}
	_, known := p.vars[name]
	return !known
}

// tokSess reports whether a token names a variable an earlier call may have
// set, in a string, a member access, an index, a cast, a splat, or a group.
func (p *psReader) tokSess(t psTok) bool {
	return p.persist && p.tokVar(t, p.sessVar)
}

// tokVar reports whether a token names a variable that is, in a string, a
// member access, an index, a cast, a splat, or a group.
func (p *psReader) tokVar(t psTok, is func(name string) bool) bool {
	switch t.kind {
	case psGroupK:
		for _, st := range t.group {
			for _, u := range st.toks {
				if p.tokVar(u, is) {
					return true
				}
			}
		}
		return false
	case psWordK:
		parts := strings.Split(t.text, "\x00")
		for i := 1; i < len(parts); i += 2 {
			if is(strings.ToLower(parts[i])) {
				return true
			}
		}
		if n, ok := strings.CutPrefix(t.text, "@"); ok && !t.quoted && n != "" && !strings.ContainsAny(n, "(){}@") {
			return is(strings.ToLower(n)) // @p: a splat
		}
		for _, st := range t.subs {
			for _, u := range st.toks {
				if p.tokVar(u, is) {
					return true
				}
			}
		}
	}
	return false
}

// Causes of a path stele cannot place that a persistent session adds.
const (
	sessNet = 1 << iota // a relative .NET path, the process folder unknown
	sessSet             // a value an earlier call may have set
)

// psAutomatic are the variables PowerShell sets itself in every scope: no
// earlier call set them.
var psAutomatic = map[string]bool{"_": true, "args": true, "input": true, "null": true, "true": true, "false": true,
	"psitem": true, "psscriptroot": true, "pscommandpath": true, "pshome": true, "pid": true, "error": true,
	"matches": true, "lastexitcode": true, "host": true, "myinvocation": true, "this": true, "foreach": true,
	"switch": true, "psboundparameters": true, "profile": true, "psversiontable": true, "shellid": true,
	"iswindows": true, "islinux": true, "ismacos": true, "iscoreclr": true, "psedition": true, "psculture": true,
	"psuiculture": true, "psstyle": true, "nestedpromptlevel": true, "stacktrace": true, "event": true,
	"sender": true, "eventargs": true, "eventsubscriber": true, "^": true, "$": true, "pscmdlet": true,
	"psdefaultparameterexpression": true, "executioncontext": true, "consolefilename": true,
	"confirmpreference": true, "debugpreference": true, "erroractionpreference": true,
	"errorview": true, "formatenumerationlimit": true, "informationpreference": true,
	"progresspreference": true, "verbosepreference": true, "warningpreference": true,
	"whatifpreference": true, "outputencoding": true, "maximumhistorycount": true}

// psWild is how a command takes a wildcard: force matches hidden entries too
// (-Force); one takes the single match, as Out-File and > do, and never a
// hidden one; twice resolves the path it found as a wildcard again, as
// Set-Content and Add-Content do without -LiteralPath.
type psWild struct{ force, one, twice bool }

// psLoc is a location Push-Location saved.
type psLoc struct {
	dir, loc string
	ok, lost bool
	missing  bool // dirMissing (D106)
	// sess and param are dirSess and dirParam (D104, D105, D112): a pop restores
	// the location with the cause it was not known for.
	sess, param bool
	// unsure is set for a pushd that may have failed, or that follows one: a
	// popd of it returns to a folder that is not known (D106).
	unsure bool
	qual   bool // qualSeen (D118)
}

// run reads a command's statements.
func (p *psReader) run(command string) {
	l := &psLexer{s: command}
	first := true
	outer := p.chains
	p.chains = nil
	for _, st := range l.statements(false) {
		st.top = first
		first = first && attrsOnly(st.toks) // [CmdletBinding()] on a line of its own
		p.statement(st)
	}
	p.joinTo(0) // the blocks that may not run, which the last statement was in (D111)
	p.chains = outer
}

// value expands the variables in a word. ok is false when it holds one
// stele does not know, or what it cannot know.
func (p *psReader) value(t psTok) (string, bool) {
	if (t.dynamic && !(t.chain && p.expr)) || t.kind != psWordK {
		return "", false
	}
	if !strings.Contains(t.text, "\x00") {
		return t.text, true
	}
	// The length first: the values are counted against the budget before
	// the string is built, so many copies of a long variable are not (#171).
	// A token read twice, as a path and as a nested bash or wsl script, is
	// counted twice: that errs toward unknown.
	parts := strings.Split(t.text, "\x00")
	n, grown := 0, 0
	for i, part := range parts {
		if i%2 == 0 {
			n += len(part)
			continue
		}
		v, ok := p.lookup(part)
		if !ok {
			return "", false
		}
		if grown <= maxExpand {
			grown += len(v)
		}
	}
	if !p.res.expand(grown) {
		return "", false
	}
	var b strings.Builder
	b.Grow(n + grown)
	for i, part := range parts {
		if i%2 == 0 {
			b.WriteString(part)
		} else {
			v, _ := p.lookup(part) // the environment's value is cached
			b.WriteString(v)
		}
	}
	return b.String(), true
}

// lookup is the value of the variable named name, as written: one set to a
// literal earlier in the command, $env:NAME from the environment, $HOME, the
// user's home, or $PWD, the directory the command has moved to. ok is false
// for any other, one the command set otherwise, and an empty one, which
// stele cannot tell from an unset one. The environment is read once a name
// (results.env), and not at all once the budget is spent.
func (p *psReader) lookup(name string) (string, bool) {
	if p.later > 0 {
		return "", false // read where it is written, run where it is called
	}
	lower := strings.ToLower(name)
	if p.isParam(lower) {
		return "", false // a parameter, not the outer variable of its name (D105)
	}
	if p.typed[unscoped(lower)] || p.set[lower] || (p.set[allEnv] && strings.HasPrefix(lower, "env:")) {
		return "", false
	}
	if v, ok := p.vars[lower]; ok {
		return v, true
	}
	if p.persist && p.sessVar(lower) {
		return "", false // not set by this command: an earlier call may have (D104)
	}
	if p.res.grown > maxExpand {
		p.res.over = true
		return "", false
	}
	var v string
	switch {
	case strings.HasPrefix(lower, "env:"):
		// Windows' environment ignores case; elsewhere $env:Path is not $env:PATH.
		env := name[len("env:"):]
		if windows {
			env = strings.ToUpper(env)
		}
		if env != "" {
			v = p.res.env(env)
		}
	case lower == "home":
		v = p.home()
	case lower == "pwd":
		if p.dirOK {
			v = p.dir
		}
	}
	return v, v != ""
}

// home is PowerShell's $HOME and ~: the user's profile folder on Windows,
// HOME elsewhere, as os.UserHomeDir reads them.
func (p *psReader) home() string {
	if windows {
		return p.res.env("USERPROFILE")
	}
	return p.res.env("HOME")
}

// unset marks a variable the command sets in a way stele does not follow.
func (p *psReader) unset(name string) {
	if p.set == nil {
		p.set = map[string]bool{}
	}
	if p.set[name] {
		return
	}
	p.set[name] = true
	p.bodyWrites()
	if name == "env:path" || name == "env:psmodulepath" || name == allEnv {
		p.pathSet = true // a command it finds may be a script or a module that loads
	}
	if env, ok := strings.CutPrefix(name, "env:"); ok {
		p.res.fold(env)
	}
}

// allEnv in psReader.set stands for every $env: variable: the command set
// one stele cannot name.
const allEnv = "env:\x00"

// setItem marks the item of a drive that holds variables as set by the
// command: env:X, variable:x. An item stele cannot name, a wildcard, or the
// drive itself, marks them all.
func (p *psReader) setItem(drive, item string) {
	p.bodyWrites()
	item = strings.ToLower(strings.TrimLeft(item, `/\`))
	all := item == "" || strings.ContainsAny(item, "*?[")
	switch drive {
	case "env":
		if all {
			p.unset(allEnv)
		} else {
			p.unset("env:" + item)
		}
	case "variable":
		if all {
			p.forgetAll()
			return
		}
		delete(p.vars, item)
		if p.touched == nil {
			p.touched = map[string]bool{}
		}
		p.touched[item] = true // Set-Item variable:f 'a' assigns it
		if automatic(item) {
			p.unset(item)
		}
	case "alias", "function":
		p.alias = true // a name for a command stele does not know
	default:
		if p.drives {
			p.unknownItem() // a drive the command made: on the environment or on variables
		}
	}
}

// forgetAll forgets every variable but $env:, as when Remove-Variable * runs.
func (p *psReader) forgetAll() {
	if len(p.vars) > 0 { // clear costs the map's size, even when it is empty
		clear(p.vars)
	}
	p.unset("home")
	p.unset("pwd")
}

// psProvider splits a path on a drive or provider that is no disk: env:X,
// Variable:\x, HKLM:\…, Microsoft.PowerShell.Core\Environment::X. drive is
// its name in lower case, env and variable for those two whatever they are
// called; item is what follows. ok is false for a file system path: C:\x,
// FileSystem::C:\x, a relative one.
func psProvider(v string) (prefix, drive, item string, ok bool) {
	if i := strings.Index(v, "::"); i >= 0 {
		name := strings.ToLower(v[:i])
		if j := strings.LastIndexAny(name, `\/`); j >= 0 {
			name = name[j+1:]
		}
		switch name {
		case "filesystem":
			return psProvider(v[i+2:])
		case "environment":
			name = "env"
		}
		return v[:i+2], name, v[i+2:], true
	}
	if j := strings.IndexByte(v, ':'); j > 1 && !strings.ContainsAny(v[:j], `/\`) {
		return v[:j+1], strings.ToLower(v[:j]), v[j+1:], true
	}
	return "", "", "", false
}

// markItems marks every env: and variable: item a statement names as set,
// whatever the command: Set-Item, si, Clear-Item, Rename-Item, New-Item and
// the rest write them in ways stele does not follow one by one (#181). Its
// arguments, -Path:x included, and the elements of an array are read.
//
// A command that writes items (wide) may be given a name stele cannot read:
// a group or expression it cannot evaluate, a $(...), a splat, a variable it
// does not know, or none, as the pipeline gives it. That is any item of any
// drive, so every environment variable and variable is unknown from then on,
// BASH_ENV included (#226). Only the arguments that name a path are asked:
// the first (the second for a copy, move or rename), and the values of
// -Path, -LiteralPath, -Name, -Destination and -NewName.
func (p *psReader) markItems(args []psTok, wide, two, piped bool) {
	var path map[int]bool
	if wide {
		path = pathArgs(args, two)
		if piped && len(path) == 0 {
			p.unknownItem()
		}
	}
	for i, t := range args {
		p.markItem(t, path[i])
	}
}

// unknownItem is a write to an item stele cannot name: of any drive.
func (p *psReader) unknownItem() {
	p.setItem("env", "")
	p.setItem("variable", "")
}

// markItem is markItems for one argument; wide when it names a path of a
// command that writes items.
func (p *psReader) markItem(t psTok, wide bool) {
	if t.kind == psGroupK {
		switch {
		case t.array:
			for _, e := range groupArgs(t) {
				p.markItem(e, wide)
			}
		case len(t.group) == 1:
			// ('env:'+'X'): the string it holds, as a word.
			if v, ok := p.concat(t.group[0].toks); ok {
				if _, drive, item, ok := psProvider(v); ok {
					p.setItem(drive, item)
				}
				return
			}
			fallthrough
		default:
			if wide {
				p.unknownItem()
			}
		}
		return
	}
	if t.kind != psWordK {
		return
	}
	if t.param { // -Path:env:X
		_, rest, has := strings.Cut(t.text, ":")
		if !has {
			return
		}
		t.text, t.param = rest, false
	}
	if !p.mayName(t) && !(wide && (t.dynamic || strings.IndexByte(t.text, 0) >= 0)) {
		return
	}
	v, ok, long := p.peek(t)
	if !ok {
		// env:$x, env:$(…): an item of the drive stele cannot name. $x, "$x\a"
		// or $(…) with nothing before it that tells the drive may name any.
		lit := t.text
		if j := strings.IndexByte(lit, 0); j >= 0 {
			lit = lit[:j]
		}
		if _, drive, _, ok := psProvider(lit); ok {
			p.setItem(drive, "")
		} else if wide && !long && (t.dynamic || !strings.Contains(lit, ":")) {
			// (a word too long for an item's name is not one)
			p.unknownItem()
		}
		return
	}
	if _, drive, item, ok := psProvider(v); ok {
		p.setItem(drive, item)
	} else if wide && p.loc != "" && !filepath.IsAbs(psPath(v)) {
		p.setItem(p.loc, v) // after cd env:, Set-Item BASH_ENV x names an item there
	} else if wide && p.drives && len(v) >= 2 && v[1] == ':' && letter(v[0]) {
		p.unknownItem() // V:\n, a drive the command made on variables
	}
}

// psPathParams are the parameters, by full name, that take the path or name
// of an item.
var psPathParams = []string{"path", "literalpath", "filepath", "name", "destination", "newname", "target"}

// psParamNames are the parameters stele knows, of every kind of command.
var psParamNames = func() []string {
	var out []string
	for _, ps := range psParams {
		out = append(out, ps...)
	}
	out = append(out, psCommon...)
	slices.Sort(out)
	return slices.Compact(out)
}()

// pathArgs are the indexes in args of the arguments that name a path of a
// command that writes items: the first positional one, or the first two when
// the command takes a source and a destination, and the values of the path
// parameters. A parameter stele does not know takes the next argument, which
// is counted too.
func pathArgs(args []psTok, two bool) map[int]bool {
	out := map[int]bool{}
	positional := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		take := false
		if a.unary {
			out[i] = true // ,$x: an array of what follows
			continue
		}
		if a.kind == psWordK && a.param {
			name, _, inline, known := psParam(a.text, psParamNames)
			if inline && strings.HasSuffix(a.text, ":") {
				inline = false // -Path:('a'+'b'): the value is the next word
			}
			if !known && psSwitches[name] && !inline {
				continue
			}
			if inline {
				if !known || slices.Contains(psPathParams, name) {
					out[i] = true
				}
				continue
			}
			take = !known || slices.Contains(psPathParams, name)
			if i+1 < len(args) && !args[i+1].param {
				i++
				for {
					if take {
						out[i] = true
					}
					if !args[i].comma || i+1 >= len(args) {
						break
					}
					i++
				}
			}
			continue
		}
		// A positional argument, and the elements an array of commas makes.
		for {
			if positional < btoi(two)+1 {
				out[i] = true
			}
			if !args[i].comma || i+1 >= len(args) {
				break
			}
			i++
		}
		positional++
	}
	return out
}

// maxItem is the longest word markItems reads as an item: a variable's name
// is short, and a longer word is not expanded twice.
const maxItem = 4 << 10

// peek is value for markItems: a word up to maxItem bytes, not counted
// against the budget, which reading it as a path counts. long is set for a
// word that is longer: no name of an item, but one a variable's value may
// have made.
func (p *psReader) peek(t psTok) (v string, ok, long bool) {
	if t.dynamic {
		return "", false, false
	}
	if len(t.text) > maxItem {
		return "", false, true
	}
	parts := strings.Split(t.text, "\x00")
	n := 0
	for i, part := range parts {
		if i%2 == 0 {
			n += len(part)
			continue
		}
		v, ok := p.lookup(part)
		if !ok {
			return "", false, false
		}
		if n += len(v); n > maxItem {
			return "", false, true
		}
	}
	var b strings.Builder
	for i, part := range parts {
		if i%2 == 0 {
			b.WriteString(part)
		} else {
			v, _ := p.lookup(part)
			b.WriteString(v)
		}
	}
	return b.String(), true, false
}

// mayName reports whether a word may name a drive: a colon written in it,
// or a variable set to a literal, which may hold one. Others are not
// expanded twice.
func (p *psReader) mayName(t psTok) bool {
	s := t.text
	for i := 0; ; i++ {
		j := strings.IndexByte(s, 0)
		part := s
		if j >= 0 {
			part = s[:j]
		}
		if i%2 == 0 {
			if strings.IndexByte(part, ':') >= 0 {
				return true
			}
		} else if _, ok := p.vars[strings.ToLower(part)]; ok {
			return true
		}
		if j < 0 {
			return false
		}
		s = s[j+1:]
	}
}

// automatic reports whether name, lower case, is a variable whose value
// stele reads from outside the command: $env:NAME, $HOME, $PWD.
func automatic(name string) bool {
	return strings.HasPrefix(name, "env:") || name == "home" || name == "pwd"
}

// varName returns the name of a token that is one variable.
func varName(t psTok) (string, bool) {
	w := t.text
	if t.kind != psWordK || t.quoted || len(w) < 3 || w[0] != 0 || w[len(w)-1] != 0 || strings.Count(w, "\x00") != 2 {
		return "", false
	}
	return strings.ToLower(w[1 : len(w)-1]), true
}

// exprValue is value for a word read as an expression: a + chain is its
// joined string there.
func (p *psReader) exprValue(t psTok) (string, bool) {
	was := p.expr
	p.expr = true
	defer func() { p.expr = was }()
	return p.value(t)
}

// concat evaluates an expression that is strings: quoted strings, + chains,
// variables and groups of the same, joined by +, with spaces or none. The
// first must be a string, as a number or an array on the left makes + add or
// join: 1+'a' fails, 'a','b'+'c' is an array, 1+1 is 2. A comma, any other
// operator, a member or an index, a bare word, which is a command, or a
// variable stele does not know is not read (ok false): the value is unknown,
// never the text as written (#226).
func (p *psReader) concat(ts []psTok) (string, bool) {
	if len(ts) == 0 || len(ts)%2 == 0 {
		return "", false
	}
	var parts []string
	for i, t := range ts {
		if t.comma {
			return "", false
		}
		if i%2 == 1 {
			if t.kind != psWordK || t.quoted || t.dynamic || t.text != "+" {
				return "", false
			}
			continue
		}
		var v string
		var ok bool
		switch {
		case t.kind == psGroupK:
			if t.array || len(t.group) != 1 {
				return "", false
			}
			v, ok = p.concat(t.group[0].toks)
		case t.lit || t.chain:
			v, ok = p.exprValue(t)
		default:
			name, isVar := varName(t)
			if !isVar {
				return "", false
			}
			if _, known := p.vars[name]; i == 0 && len(ts) > 1 && !known && !strings.HasPrefix(name, "env:") && name != "home" {
				return "", false // its type is not known to be a string
			}
			v, ok = p.value(t)
		}
		if !ok {
			return "", false
		}
		parts = append(parts, v)
	}
	return strings.Join(parts, ""), true
}

// psAssign are the assignment operators.
var psAssign = map[string]bool{"=": true, "+=": true, "-=": true, "*=": true, "/=": true, "%=": true, "??=": true}

// psCommands are the cmdlets, by every name and alias, that touch files.
var psCommands = map[string]string{
	"set-content": "set", "sc": "set",
	"add-content": "set", "ac": "set",
	"out-file":   "out",
	"tee-object": "tee", "tee": "tee",
	"export-csv": "out", "epcsv": "out", "export-clixml": "out", "start-transcript": "out",
	"new-item": "new", "ni": "new", "mkdir": "mkdir", "md": "mkdir",
	"clear-content": "clear", "clc": "clear",
	"copy-item": "copy", "cp": "copy", "copy": "copy", "cpi": "copy",
	"move-item": "move", "mv": "move", "move": "move", "mi": "move",
	"rename-item": "rename", "ren": "rename", "rni": "rename",
	"remove-item": "remove", "rm": "remove", "del": "remove", "ri": "remove", "erase": "remove", "rd": "remove", "rmdir": "remove",
	"set-location": "cd", "cd": "cd", "sl": "cd", "chdir": "cd",
	"push-location": "pushd", "pushd": "pushd",
	"pop-location": "popd", "popd": "popd",
	"expand-archive": "expand", "invoke-webrequest": "web", "iwr": "web", "curl": "web", "wget": "web", "invoke-restmethod": "web", "irm": "web",
	"new-object": "object",
	"powershell": "pwsh", "powershell.exe": "pwsh", "pwsh": "pwsh", "pwsh.exe": "pwsh",
	"cmd": "cmd", "cmd.exe": "cmd",
	"bash": "bash", "bash.exe": "bash", "sh": "bash", "zsh": "bash", "dash": "bash", "ksh": "bash", "wsl": "wsl", "wsl.exe": "wsl",
	"invoke-expression": "iex", "iex": "iex", "start-process": "opaque", "saps": "opaque", "start": "opaque",
	"invoke-command": "opaque", "icm": "opaque",
	"git": "git", "git.exe": "git",
	"set-variable": "var", "sv": "var", "new-variable": "var", "nv": "var",
	"clear-variable": "var", "clv": "var", "remove-variable": "var", "rv": "var",
}

// psItemKinds are the kinds of command in psCommands that may write the items
// of a drive: env:, variable:.
var psItemKinds = map[string]bool{"set": true, "new": true, "mkdir": true, "clear": true, "copy": true, "move": true, "rename": true, "remove": true}

// psItemCmds are the cmdlets, by every name and alias, that write items and
// are no other kind of command here: Set-Item env:X v, Clear-Item, and the
// item properties.
var psItemCmds = map[string]bool{"set-item": true, "si": true, "clear-item": true, "cli": true,
	"set-itemproperty": true, "sp": true, "new-itemproperty": true, "clear-itemproperty": true, "clp": true,
	"remove-itemproperty": true, "rp": true, "rename-itemproperty": true, "rnp": true,
	"copy-itemproperty": true, "cpp": true, "move-itemproperty": true, "mp": true}

// psReadOnly are common commands that read env: and variable: without
// setting them, as in Get-ChildItem env:.
var psReadOnly = map[string]bool{"get-childitem": true, "gci": true, "dir": true, "ls": true,
	"get-item": true, "gi": true, "get-itemproperty": true, "gp": true, "get-content": true, "gc": true,
	"cat": true, "type": true, "test-path": true, "resolve-path": true, "rvpa": true,
	"write-output": true, "echo": true, "write": true, "write-host": true}

// psCommon are the parameters every cmdlet takes a value for.
var psCommon = []string{"erroraction", "ea", "warningaction", "wa", "errorvariable", "ev", "warningvariable", "wv",
	"outvariable", "ov", "outbuffer", "ob", "pipelinevariable", "pv", "informationaction", "infa", "informationvariable", "iv"}

// psSwitches are the switches stele knows: any other parameter it does not
// know is taken to take a value, and counted as unknown.
var psSwitches = map[string]bool{"force": true, "recurse": true, "nonewline": true, "append": true, "passthru": true,
	"whatif": true, "confirm": true, "verbose": true, "debug": true, "noclobber": true, "raw": true, "asbytestream": true,
	"container": true, "notypeinformation": true, "usebasicparsing": true, "includeheader": true, "noprofile": true,
	"noninteractive": true, "nologo": true}

// psParams are, per kind of command, its parameters that take a value.
var psParams = map[string][]string{
	"set":    {"path", "literalpath", "value", "encoding", "stream", "filter", "include", "exclude", "credential", "itemtype", "delimiter"},
	"out":    {"filepath", "path", "literalpath", "inputobject", "encoding", "width", "delimiter", "depth", "outputdirectory"},
	"tee":    {"filepath", "literalpath", "inputobject", "variable", "encoding"},
	"new":    {"path", "name", "itemtype", "type", "value", "credential", "target"},
	"mkdir":  {"path", "name", "value", "credential"},
	"clear":  {"path", "literalpath", "filter", "include", "exclude", "stream", "credential"},
	"copy":   {"path", "literalpath", "destination", "filter", "include", "exclude", "credential", "tosession", "fromsession"},
	"move":   {"path", "literalpath", "destination", "filter", "include", "exclude", "credential"},
	"rename": {"path", "literalpath", "newname", "credential"},
	"remove": {"path", "literalpath", "filter", "include", "exclude", "stream", "credential"},
	"expand": {"path", "literalpath", "destinationpath", "force"},
	"cd":     {"path", "literalpath", "stackname"},
	"pushd":  {"path", "literalpath", "stackname"},
	"popd":   {"stackname"},
	"web":    {"uri", "outfile", "method", "body", "headers", "contenttype", "infile", "credential", "useragent", "timeoutsec"},
	"object": {"typename", "argumentlist", "comobject", "property"},
	"pwsh":   {"command", "c", "file", "f", "executionpolicy", "ep", "encodedcommand", "e", "ec", "workingdirectory"},
	"iex":    {"command"},
	"opaque": {"redirectstandardoutput", "redirectstandarderror", "redirectstandardinput"},
	"var":    {"name", "value", "scope", "option", "visibility", "description", "include", "exclude"},
}

// psParam resolves a parameter as written, -Pa or -Path:x, to its full name
// among names: PowerShell takes any unique prefix. ok is false for none, or
// more than one.
func psParam(word string, names []string) (name, inline string, hasInline, ok bool) {
	word = strings.TrimPrefix(word, "-")
	word, inline, hasInline = strings.Cut(word, ":")
	word = strings.ToLower(word)
	var found []string
	for _, n := range names {
		if n == word {
			return n, inline, hasInline, true
		}
		if strings.HasPrefix(n, word) {
			found = append(found, n)
		}
	}
	if len(found) == 1 {
		return found[0], inline, hasInline, true
	}
	return word, inline, hasInline, false
}

// read reads one statement's command: statement reads what its words do first.
func (p *psReader) read(st psStmt) {
	for n := len(p.params); n > 0 && st.depth < p.params[n-1].depth; n-- {
		p.params = p.params[:n-1] // the body the parameters belong to is over
	}
	if i := paramAt(st.toks); i >= 0 {
		// param($o) Set-Content $o x: what follows the group is the next
		// statement, read as one (D105).
		p.bindParams(st, st.toks[i+1])
		if len(st.toks) > i+2 {
			p.read(psStmt{toks: st.toks[i+2:], depth: st.depth, piped: st.piped})
		}
		return
	}
	// Redirections first: they write whatever the command is.
	var words []psTok
	for i := 0; i < len(st.toks); i++ {
		t := st.toks[i]
		switch {
		case t.kind == psMergeK:
		case t.kind == psRedirK:
			if i+1 < len(st.toks) {
				i++
				p.wild = psWild{one: true}
				p.addTok(st.toks[i], Redirect, false)
				p.wild = psWild{}
			}
		default:
			words = append(words, t)
		}
	}
	// [int]$n = 0, [ValidateLength(5,9)]$n = 'x', $y, [int]$n = 1, 0: what is
	// before the = are the variables assigned, and one may have a type.
	opIdx, lead := len(words), 0
	for i, w := range words {
		if w.kind == psWordK && !w.quoted && psAssign[w.text] {
			opIdx = i
			break
		}
	}
	for lead < len(words) && isCast(words[lead]) {
		lead++
	}
	targets := words
	if opIdx < len(words) {
		targets = words[:opIdx]
	}
	for i, w := range targets {
		if i > 0 && opIdx == len(words) {
			break // with no =, only a statement that starts with a type or an attribute
		}
		if w.kind == psWordK && strings.HasPrefix(w.text, "[") && !strings.Contains(w.text, "]::") {
			p.constrain(targets)
			break
		}
	}
	multi := opIdx < len(words) && opIdx-lead >= 2
	for _, w := range targets[min(lead, len(targets)):] {
		multi = multi && (w.kind == psGroupK || strings.IndexByte(w.text, 0) >= 0) // all variables
	}
	if multi {
		// $y, $n = 1, 2 assigns each of them, what stele does not follow: after
		// the right side, which may assign them too, as ($n = 'q'), 'b'.
		p.read(psStmt{toks: words[opIdx+1:], depth: st.depth, piped: st.piped})
		for _, w := range targets {
			p.forgetTarget(w)
		}
		return
	}
	if len(words) > 0 && !envSetHead(words[0]) {
		for _, w := range words {
			if w.kind == psWordK && strings.Contains(strings.ToLower(w.text), "setenvironmentvariable") {
				// [Environment]::SetEnvironmentVariable.Invoke(…), an
				// assembly-qualified or spaced type: not read as a call.
				p.setItem("env", "")
				break
			}
		}
	}
	// A cast, [void](…), and a parenthesised command are read as the
	// command inside.
	for len(words) > 0 && isCast(words[0]) {
		words = words[1:]
	}
	if len(words) == 0 {
		return
	}
	if words[0].kind == psGroupK {
		// (its group, and any other, was read with the statement's words)
		if len(words) > 1 && strings.HasPrefix(words[1].text, "::") {
			p.setItem("env", "") // ([Environment])::SetEnvironmentVariable(…): a type stele does not name
		}
		if opIdx == 1 {
			p.forgetAll() // ($a, $b) = 1, 2, after the right side, which may assign them
		}
		return
	}
	// An assignment: a literal sets the variable at the top level; anything
	// else leaves it unknown, and a command on its right is read.
	if len(words) >= 2 && words[1].kind == psWordK && psAssign[words[1].text] {
		if name, ok := varName(words[0]); ok {
			rhs := words[2:]
			// A value taken from one an earlier call may have set, or added to it.
			dep := false
			if p.persist {
				dep = p.sessVar(name) && words[1].text != "="
				for _, u := range rhs {
					dep = dep || p.tokSess(u)
				}
			}
			// $env:X = …, or $HOME, which PowerShell refuses: unknown from
			// then on, rather than read from outside. $script:n = … is n.
			p.forgetVar(name)
			if dep {
				if p.tainted == nil {
					p.tainted = map[string]bool{}
				}
				p.tainted[name], p.tainted[unscoped(name)] = true, true
			} else {
				delete(p.tainted, name)
				delete(p.tainted, unscoped(name))
			}
			// A value taken from a parameter is one too: $d = $o.
			dparam := words[1].text != "=" && p.isParam(name)
			for _, u := range rhs {
				dparam = dparam || p.tokParam(u)
			}
			if dparam {
				if p.ptaint == nil {
					p.ptaint = map[string]bool{}
				}
				p.ptaint[name], p.ptaint[unscoped(name)] = true, true
			} else {
				delete(p.ptaint, name)
				delete(p.ptaint, unscoped(name))
			}
			p.fileVar(words[0])
			if len(rhs) == 0 && st.blk {
				// $s = { … }: the block runs where it is called.
				if p.blocks == nil {
					p.blocks = map[string]bool{}
				}
				p.blocks[unscoped(name)] = true
			}
			// A string, written in quotes or joined by +, or a variable's value;
			// a bare word is a command, a number a number (#226).
			// Not one whose output is piped on, not a typed or constrained one.
			if v, ok := p.concat(rhs); ok && words[1].text == "=" && st.depth == 0 && !strings.Contains(name, ":") && !st.out && !p.typed[unscoped(name)] && !p.typedAll && !psImplicit[name] {
				if _, cmd := psCommands[strings.ToLower(v)]; !cmd || rhs[0].quoted {
					p.vars[name] = v
					p.unparam(name)
					return
				}
			}
			p.read(psStmt{toks: rhs, depth: st.depth, piped: st.piped, blk: st.blk})
			// A group on the right may have assigned it: $n = ($n = 'q') + 'r'.
			p.forgetVar(name)
			return
		}
	}
	// & cmd, . cmd: the command is the next word.
	viaOp := false
	if (words[0].text == "&" || words[0].text == ".") && !words[0].quoted && len(words) > 1 {
		words = words[1:]
		viaOp = true
	}
	head := words[0]
	p.startJob(st, words)
	p.callee(head, words, viaOp)
	if head.kind == psGroupK && len(words) > 1 {
		// & (Get-Command Set-Item) env:X v: a command stele cannot name.
		p.markItems(words[1:], true, true, st.piped)
	}
	if head.kind == psWordK && head.dynamic && strings.Contains(head.text, "::") {
		p.setItem("env", "") // $t::SetEnvironmentVariable(…): a type in a variable (#226)
		p.netLost()          // or $t::SetCurrentDirectory(…) (#234)
	}
	if head.kind != psWordK || head.dynamic {
		return
	}
	if h := strings.ToLower(head.text); strings.HasPrefix(h, "[") && strings.Contains(h, "environment]") && !strings.Contains(h, "]::") {
		p.setItem("env", "") // [Environment].GetMethod(…).Invoke(…): reflection
		p.netLost()
	}
	name := head.text
	if !head.quoted {
		name = stripCasts(name) // [void][IO.File]::Create('a'), [void]New-Object …
	}
	if strings.EqualFold(name, "foreach") && !head.quoted && len(words) > 1 && words[1].kind == psGroupK {
		// foreach ($x in …) sets $x, $env:X too, to each item (#181).
		if g := words[1].group; len(g) > 0 && len(g[0].toks) > 1 && strings.EqualFold(g[0].toks[1].text, "in") {
			if v, ok := varName(g[0].toks[0]); ok {
				p.forgetVar(v)
			}
		}
		return
	}
	if l := strings.ToLower(name); (l == "function" || l == "filter") && !head.quoted {
		// function f($p) { … }: the variables are bound when it is called, not
		// set by an earlier call, nor the outer variable of that name. They
		// are known inside that body only (D104, D105).
		for _, w := range words[1:] {
			if w.kind == psGroupK {
				p.frame(st.depth+1, w, nil)
			}
		}
	}
	if strings.HasPrefix(name, "[") && strings.Contains(name, "]::") {
		p.dotnet(name, words[1:])
		return
	}
	// Module-qualified: Microsoft.PowerShell.Management\Remove-Item.
	if i := strings.LastIndexAny(name, `\/`); i >= 0 && !strings.ContainsAny(name[:i], ":") && strings.Contains(name[:i], ".") {
		name = name[i+1:]
	}
	kind, ok := psCommands[strings.ToLower(name)]
	if !psReadOnly[strings.ToLower(name)] && kind != "cd" && kind != "pushd" && kind != "popd" {
		wide := psItemKinds[kind] || (!ok && (psItemCmds[strings.ToLower(name)] || strings.IndexByte(name, 0) >= 0))
		p.markItems(words[1:], wide, kind == "copy" || kind == "move" || kind == "rename" || (!ok && wide), st.piped)
	}
	if !ok {
		// A program run by its path, such as C:\Windows\System32\cmd.exe.
		if k, ok2 := psCommands[strings.ToLower(filepath.Base(strings.ReplaceAll(name, `\`, "/")))]; ok2 && (k == "pwsh" || k == "cmd" || k == "bash" || k == "wsl" || k == "git") {
			kind, ok = k, true
		}
	}
	if !ok {
		p.psFormat(name, words[1:]) // gofmt -w, prettier --write, black: a native command (D127)
		return
	}
	p.cmdlet(kind, words[1:], st)
}

// constrain marks the variables in the words of a statement that starts with
// a type or an attribute as ones that may not hold what is assigned to them.
func (p *psReader) constrain(words []psTok) {
	if p.typed == nil {
		p.typed = map[string]bool{}
	}
	for _, w := range words {
		if w.kind != psWordK {
			continue
		}
		parts := strings.Split(w.text, "\x00")
		for i := 1; i < len(parts); i += 2 {
			name := unscoped(strings.ToLower(parts[i]))
			p.typed[name] = true
			delete(p.vars, name)
		}
	}
}

// unscoped is a variable's name, lower case, without a scope: global:n, and
// ${script:n}, are n for a variable that was given a type.
func unscoped(name string) string {
	if s, rest, ok := strings.Cut(name, ":"); ok && psScope[s] {
		return rest
	}
	return name
}

// forgetTarget makes the variables a word assigns unknown.
func (p *psReader) forgetTarget(w psTok) {
	if w.kind != psWordK {
		if w.kind == psGroupK {
			p.forgetAll()
		}
		return
	}
	parts := strings.Split(w.text, "\x00")
	for i := 1; i < len(parts); i += 2 {
		p.forgetVar(strings.ToLower(parts[i]))
	}
}

// isEnvType reports whether a type name written in brackets, without them,
// is System.Environment: in any case, with or without System., assembly
// qualified, or with spaces around it.
func isEnvType(typ string) bool {
	typ, _, _ = strings.Cut(typ, ",")
	typ = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(typ)), "system.")
	return typ == "environment"
}

// envSetHead reports whether a word is [Environment]::SetEnvironmentVariable
// exactly, which dotnet reads by the name it is given.
func envSetHead(w psTok) bool {
	if w.kind != psWordK || w.quoted {
		return false
	}
	typ, method, ok := strings.Cut(w.text, "]::")
	return ok && strings.HasPrefix(typ, "[") && isEnvType(typ[1:]) && strings.EqualFold(method, "setenvironmentvariable")
}

func firstOr(ts []psTok) psTok {
	if len(ts) > 0 {
		return ts[0]
	}
	return psTok{dynamic: true}
}

// stripCasts drops the casts written in front of a command's name with no space
// between: [void][IO.File]::Create, [void][int]New-Object. A type that is
// called, [IO.File]::, is not one (D106).
func stripCasts(s string) string {
	for strings.HasPrefix(s, "[") {
		j := strings.IndexByte(s, ']')
		if j < 0 || j+1 >= len(s) || strings.HasPrefix(s[j+1:], "::") || strings.ContainsAny(s[1:j], "[(") {
			break
		}
		s = s[j+1:]
	}
	return s
}

// isCast reports whether t is a type in brackets, [void], before a value.
func isCast(t psTok) bool {
	return t.kind == psWordK && !t.quoted && strings.HasPrefix(t.text, "[") && strings.HasSuffix(t.text, "]") && !strings.Contains(t.text, "::")
}

// groups reads the commands inside a group.
func (p *psReader) groups(g psTok, depth int) {
	for _, st := range g.group {
		st.depth += depth
		p.statement(st)
	}
}

// cmdlet reads a cmdlet's arguments: named ones, then positional.
func (p *psReader) cmdlet(kind string, args []psTok, st psStmt) {
	if (kind == "iex" || kind == "pwsh" || kind == "bash" || kind == "wsl" || kind == "cmd") && p.res.nested > maxNested {
		p.res.unknown++ // past the budget of nested scripts: not read
		p.res.over = true
		if kind == "iex" {
			p.opaque() // and it may set any variable
		}
		return
	}
	if kind == "bash" || kind == "wsl" {
		// bash -c '…', sh -lc '…', wsl -e sh -c '…': read the script as bash.
		ws := make([]word, len(args))
		for i, a := range args {
			v, ok := p.value(a)
			ws[i] = word{text: v, dynamic: !ok}
		}
		if kind == "wsl" {
			// wsl's own options, then the shell it runs and its arguments.
			n := wslShell(ws)
			if n < 0 {
				p.res.unknown++
				return
			}
			args, ws = args[n:], ws[n:]
		}
		if i, ok := shellScript(ws); ok {
			p.nested(args[i:i+1], true)
			return
		}
		p.res.unknown++
		return
	}
	if kind == "git" {
		// git init, clone, worktree add and submodule add, read as in bash.
		ws := make([]word, len(args))
		for i, a := range args {
			v, ok := p.value(a)
			ws[i] = word{text: v, dynamic: !ok}
		}
		made, unknown := gitMakes(ws)
		p.res.unknown += unknown
		for _, w := range made {
			p.addTok(psTok{text: w.text, quoted: true}, Create, true)
		}
		return
	}
	names := append(append([]string{}, psParams[kind]...), psCommon...)
	named := map[string][]psTok{}
	given := map[string]bool{} // the parameters written, with a value or not
	var pos [][]psTok
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.param && a.kind == psWordK {
			name, inline, hasInline, known := psParam(a.text, names)
			if !known && psSwitches[name] && !hasInline {
				given[name] = true
				continue
			}
			var vals []psTok
			if hasInline && inline == "" {
				hasInline = false // -Path:('a'+'b'): the value is the next word
			}
			switch {
			case hasInline:
				v := a
				v.text, v.param = inline, false
				vals = append(vals, v)
				for v.comma && i+1 < len(args) {
					i++
					v = args[i]
					vals = append(vals, v)
				}
			case i+1 < len(args) && !args[i+1].param:
				for i+1 < len(args) {
					i++
					vals = append(vals, args[i])
					if !args[i].comma {
						break
					}
				}
			}
			if !known {
				p.res.unknown++ // a parameter stele does not know: its value is no path stele can place
				continue
			}
			named[name] = append(named[name], vals...)
			given[name] = true
			continue
		}
		group := []psTok{a}
		for a.comma && i+1 < len(args) {
			i++
			a = args[i]
			group = append(group, a)
		}
		pos = append(pos, group)
	}
	at := func(n int) []psTok {
		if n < len(pos) {
			return pos[n]
		}
		return nil
	}
	path := func(first int) ([]psTok, bool) {
		if v := named["literalpath"]; v != nil {
			return v, true
		}
		if v := named["path"]; v != nil {
			return v, false
		}
		if v := named["filepath"]; v != nil {
			return v, false
		}
		return at(first), false
	}
	// A cmdlet that writes with no path takes it from the pipeline: unknown.
	needPath := func(ps []psTok) bool {
		if len(ps) == 0 {
			p.res.unknown++
			return false
		}
		return true
	}
	itemType := ""
	if v := append(named["itemtype"], named["type"]...); len(v) > 0 {
		itemType, _ = p.value(v[0])
		itemType = strings.ToLower(itemType)
	}
	switch kind {
	case "set", "clear", "remove", "copy", "move":
		// -Include, -Exclude and -Filter choose among the paths, a
		// literal one too, as stele does not: unknown (#210).
		if given["include"] || given["exclude"] || given["filter"] {
			p.res.unknown++
			return
		}
	}
	p.wild = psWild{force: given["force"], one: kind == "out" || kind == "tee"}
	defer func() { p.wild = psWild{} }()
	switch kind {
	case "set", "out":
		if ps, lit := path(0); needPath(ps) {
			p.wild.twice = kind == "set" && !lit
			p.addAll(ps, Redirect, lit)
		}
	case "tee":
		if named["variable"] != nil {
			return
		}
		if ps, lit := path(0); needPath(ps) {
			p.addAll(ps, Redirect, lit)
		}
	case "new", "mkdir":
		k := Redirect
		switch {
		case kind == "mkdir" || strings.HasPrefix("directory", itemType) && itemType != "":
			k = Create // a folder: no content, but a .git or one of stele's own names matters
		case itemType == "" || strings.HasPrefix("file", itemType):
		case strings.HasPrefix("symboliclink", itemType), strings.HasPrefix("hardlink", itemType), strings.HasPrefix("junction", itemType):
			k = Copy // a link at the path: what is there now
		default:
			return // a registry key or the like: no file
		}
		// New-Item's path is literal: New-Item a[1].txt makes a[1].txt.
		ps, _ := path(0)
		if name := named["name"]; name != nil {
			if ps == nil {
				p.addAll(name, k, true)
				return
			}
			for _, d := range ps {
				dv, ok := p.value(d)
				for _, n := range name {
					nv, nok := p.value(n)
					if !ok || !nok {
						if p.tokSess(d) || p.tokSess(n) {
							p.res.sessOver |= sessSet
						}
						if p.tokParam(d) || p.tokParam(n) {
							p.res.over = true
						}
						p.unplaced()
						continue
					}
					p.addTok(psTok{text: filepath.Join(psPath(dv), psPath(nv)), quoted: true}, k, true)
				}
			}
			return
		}
		if needPath(ps) {
			p.addAll(ps, k, true)
		}
	case "clear":
		if ps, lit := path(0); needPath(ps) {
			p.addAll(ps, Copy, lit)
		}
	case "remove":
		if ps, lit := path(0); needPath(ps) {
			p.addAll(ps, Remove, lit)
		}
	case "copy", "move":
		ps, lit := path(0)
		if !needPath(ps) {
			return
		}
		if kind == "move" {
			p.addAll(ps, Remove, lit)
		}
		dest := p.second(named, "destination", at)
		if len(dest) == 0 {
			// Into the current directory, each under its own name.
			for _, s := range ps {
				if n, ok := p.name(s, lit); ok {
					p.addTok(psTok{text: n, quoted: true}, Copy, true)
				}
			}
			return
		}
		provSrc := false // Copy-Item env:A B: B is no file stele can place
		for _, s := range ps {
			if v, ok := p.value(s); ok {
				_, _, _, prov := psProvider(v)
				provSrc = provSrc || prov
			}
		}
		for _, d := range dest {
			dv, ok := p.value(d)
			if ok && d.kind == psWordK && strings.ContainsAny(dv, "*?") {
				// A destination is literal: * and ? are no name Windows
				// takes, and on Unix stele does not know the name (#210).
				p.res.unknown++
				continue
			}
			if _, _, _, prov := psProvider(dv); provSrc && ok && !prov && d.kind == psWordK {
				p.res.unknown++
				continue
			}
			dir, known := false, true
			dpath, dok := p.abs(dv)
			if ok && dok {
				dir, known = p.res.isDir(dpath)
			}
			if !known {
				// Past the budget it may be a directory or not: both are
				// targets. A copy only asks for stele's own files, so one
				// too many is harmless (#209).
				p.res.unknown++
				p.addTok(d, Copy, true)
			}
			if dir || !known {
				// Into a directory: each under its own name.
				for _, s := range ps {
					if n, ok := p.name(s, lit); ok {
						p.res.add(filepath.Join(dpath, n), Copy)
					}
				}
				continue
			}
			p.addTok(d, Copy, true)
		}
	case "rename":
		ps, lit := path(0)
		if !needPath(ps) {
			return
		}
		p.addAll(ps, Remove, lit)
		nn := p.second(named, "newname", at)
		for _, src := range ps {
			sv, sok := p.value(src)
			for _, n := range nn {
				nv, ok := p.value(n)
				if !ok || !sok {
					if p.tokSess(src) || p.tokSess(n) {
						p.res.sessOver |= sessSet
					}
					if p.tokParam(src) || p.tokParam(n) {
						p.res.over = true
					}
					p.res.unknown++
					if _, drive, _, prov := psProvider(sv); sok && prov {
						p.setItem(drive, "") // Rename-Item env:A ('B'+$x): an item stele cannot name
					} else if sok && p.loc != "" && !filepath.IsAbs(psPath(sv)) {
						p.setItem(p.loc, "")
					}
					continue
				}
				if _, drive, _, prov := psProvider(sv); prov || (p.loc != "" && !filepath.IsAbs(psPath(sv))) {
					// Rename-Item env:FOO BAR sets env:BAR: no file (#181).
					if !prov {
						drive = p.loc
					}
					p.setItem(drive, nv)
					continue
				}
				// The new name is in the item's directory, unless it is a path.
				if !strings.ContainsAny(nv, `/\`) {
					nv = filepath.Join(filepath.Dir(psPath(sv)), psPath(nv))
				}
				p.addTok(psTok{text: nv, quoted: true}, Copy, true)
			}
		}
	case "cd", "pushd":
		if p.later > 0 {
			p.moves = true
			return // in a block that runs when it is called: not moved here
		}
		p.moved()
		ps, _ := path(0)
		name, nameOK := p.stackName(named["stackname"], given["stackname"])
		pushed, pushOK := "", false
		if kind == "pushd" {
			pushed, pushOK = p.stk.push(name, nameOK, psLoc{p.dir, p.loc, p.dirOK, p.dirLost, p.dirMissing, p.dirSess, p.dirParam, false, p.qualSeen})
		} else if given["stackname"] {
			// Set-Location -StackName s makes s the current stack and moves
			// nowhere; with a path it fails, and nothing changes (D108).
			if len(ps) == 0 {
				p.stk.current(name, nameOK)
			}
			return
		}
		if len(ps) == 0 {
			return
		}
		v, ok := p.value(ps[0])
		if !ok {
			v, ok = p.repoTarget(ps[0]) // the root of the repository the command is in (D113)
		}
		if ok && (v == "-" || v == "+") {
			ok = false // the location before, or after, in a history stele does not follow (D113)
		}
		if !ok {
			sess, param := p.tokSess(ps[0]), p.tokParam(ps[0])
			p.dirOK = false
			p.dirSess = p.dirSess || sess
			p.dirParam = param
			if !sess && !param {
				p.dirMissing = true // a folder stele cannot name: a relative path after it asks (D113)
			}
			return
		}
		if _, drive, _, ok := psProvider(v); ok {
			// cd env:, HKLM:\…: a drive that is no disk. A relative path
			// names its items from then on, not files (#181).
			p.loc, p.dirOK = drive, false
			return
		}
		qualified := false
		if strings.Contains(v, "::") { // FileSystem::C:\x
			v = v[strings.Index(v, "::")+2:]
			qualified = true // a provider path: \x is a name in the process's folder (D118)
		}
		if d, ok := p.place(v); ok {
			if p.gone(d) {
				// The change fails and the folder stays, and a pushd pushes nothing,
				// as far as the look at the disk says; it was made before the
				// command ran, so the entry stays and a popd of it is unknown.
				if kind == "pushd" && pushOK {
					p.stk.unsure(pushed)
				}
				p.dirOK, p.dirMissing = false, true
				return
			}
			p.dir, p.loc = d, ""
			if filepath.IsAbs(psPath(v)) {
				p.qualSeen = qualified // a path with a drive names a location of its own
				// It names the folder, as it is: whatever made the location unknown is
				// over (D112), a path stele cannot read (cd $v), a drive (cd env:), code
				// it cannot read (D102), a folder that is not there (D106), a variable
				// an earlier call set (D104) or a parameter (D105).
				p.dirOK, p.dirLost, p.dirMissing, p.dirSess, p.dirParam = true, false, false, false, false
			}
		} else {
			p.dirOK = false
			if dropsDir(p.dir, v) {
				p.res.over = true // a directory too long to follow
			} else {
				p.dirMissing = true // a folder stele cannot place: a relative path after it asks (D113)
			}
		}
	case "popd":
		if p.later > 0 {
			p.moves = true
			return
		}
		p.moved()
		name, nameOK := p.stackName(named["stackname"], given["stackname"])
		l, res := p.stk.pop(name, nameOK)
		switch res {
		case popOK:
			p.dir, p.loc, p.dirOK, p.dirLost, p.dirMissing = l.dir, l.loc, l.ok, l.lost, l.missing
			p.dirSess, p.dirParam, p.qualSeen = l.sess, l.param, l.qual
			if l.unsure {
				// It returns to the folder before it, or to the one before that.
				p.stk.markUnsure()
				p.dirOK, p.dirMissing = false, true
			}
		case popNone:
			// An empty stack: the pop fails, and the location stays (D108).
		case popSess:
			// An earlier call may have pushed: where it returns is not known, and
			// is one an earlier call set (D108).
			// An absolute cd after it names the folder again, as after D106's.
			p.dirOK, p.dirSess, p.dirMissing = false, true, true
		default:
			p.dirOK, p.dirMissing = false, true
		}
	case "expand":
		// Expand-Archive makes the destination folder (D106).
		if dest := p.second(named, "destinationpath", at); len(dest) > 0 {
			p.addTok(dest[0], Create, true)
		} else if src := append(append([]psTok{}, named["path"]...), named["literalpath"]...); len(src) > 0 || len(at(0)) > 0 {
			// With no destination it is the archive's name, without its
			// extension, in the location.
			if len(src) == 0 {
				src = at(0)
			}
			if v, ok := p.value(src[0]); ok && src[0].kind == psWordK {
				b := filepath.Base(psPath(v))
				if b = strings.TrimSuffix(b, filepath.Ext(b)); b != "" && b != "." && b != ".." {
					p.addTok(psTok{text: b, quoted: true}, Create, true)
				}
			}
		}
	case "web":
		if out := named["outfile"]; out != nil {
			p.addAll(out, Redirect, true)
		}
	case "object":
		typ := named["typename"]
		if typ == nil {
			typ = at(0)
		}
		if named["comobject"] != nil {
			p.setItem("env", "") // WScript.Shell sets the environment
		}
		if len(typ) == 0 || !streamType(typ[0].text) {
			return
		}
		argl := named["argumentlist"]
		if argl == nil {
			argl = at(1)
			if named["typename"] != nil {
				argl = at(0)
			}
		}
		if len(argl) > 0 && argl[0].kind == psGroupK {
			argl = groupArgs(argl[0])
		}
		if len(argl) > 0 {
			p.addNet(argl[0], Redirect)
		}
	case "pwsh":
		script := named["command"]
		if script == nil {
			script = named["c"]
		}
		if named["file"] != nil || named["f"] != nil {
			p.res.unknown++
			return
		}
		if enc := append(append(named["encodedcommand"], named["e"]...), named["ec"]...); enc != nil {
			v, ok := p.value(enc[0])
			if script, ok2 := decodeCommand(v); ok && ok2 {
				p.nestedText(script, false)
			} else {
				p.res.unknown++
			}
			return
		}
		if script == nil {
			script = at(0)
		}
		p.nested(script, false)
	case "cmd":
		// cmd /c "…": its redirections and commands read as bash's. cmd's
		// own %VAR%, and !VAR! after /v:on, expand to what stele does not
		// read: such a script is unknown, not a literal path (#181).
		delayed := false
		for i, g := range pos {
			if len(g) > 0 {
				if o := strings.ToLower(g[0].text); o == "/v" || strings.HasPrefix(o, "/v:on") {
					delayed = true
				}
			}
			if len(g) > 0 && (strings.EqualFold(g[0].text, "/c") || strings.EqualFold(g[0].text, "/k")) {
				var rest []string
				for _, h := range pos[i+1:] {
					for _, w := range h {
						if v, ok := p.value(w); ok {
							rest = append(rest, v)
						} else {
							if p.persist && p.tokSess(w) {
								p.res.sessOver |= sessSet // "echo x > $o": an earlier call may have set it
							}
							if p.tokParam(w) {
								p.res.over = true // a parameter gives it (D105)
							}
							p.res.unknown++
							return
						}
					}
				}
				script := strings.Join(rest, " ")
				if cmdExpands(script, '%') || (delayed && cmdExpands(script, '!')) {
					if p.persist {
						p.res.sessOver |= sessSet // %VAR% may be one an earlier call set
					}
					p.res.unknown++
					return
				}
				p.cmdScript = true
				p.nestedText(script, true)
				p.cmdScript = false
				return
			}
		}
		p.res.unknown++
	case "iex":
		// Invoke-Expression 'literal': its statements run here, as a group's.
		script := named["command"]
		if script == nil {
			script = at(0)
		}
		v, ok := "", false
		if len(script) == 1 {
			v, ok = p.value(script[0])
		}
		if p.depth >= maxDepth {
			p.res.over = true // not read
		}
		if !ok || p.depth >= maxDepth || !p.res.reread(len(v)) {
			p.res.unknown++ // from the pipeline, or what stele cannot know
			p.opaque()      // and it may set any variable (#226), or change the directory
			return
		}
		p.depth++
		l := &psLexer{s: v, inherit: true}
		for _, inner := range l.statements(false) {
			if p.res.nested > maxNested {
				p.res.unknown++ // past the budget: the rest is not read
				p.res.over = true
				p.opaque()
				break
			}
			inner.depth += st.depth
			p.statement(inner)
		}
		p.depth--
	case "opaque":
		p.res.unknown++ // Start-Process, Invoke-Command: stele cannot see what runs
		// Start-Process writes the files its output and error are sent to (-RedirectStandardInput is a read).
		for _, n := range []string{"redirectstandardoutput", "redirectstandarderror"} {
			for _, t := range named[n] {
				p.addTok(t, Redirect, true)
			}
		}
	case "var":
		// Set-Variable, New-Variable, Clear-Variable, Remove-Variable: the
		// variables they name are unknown from then on (#181). A name stele
		// cannot read, a wildcard, -Include or -Exclude, or names from the
		// pipeline: every variable is.
		ns := named["name"]
		if ns == nil {
			ns = at(0)
		}
		// -Option ReadOnly, Constant or Private, and -Visibility, make a later
		// assignment fail and keep the value: the variable is no known string.
		constrained := named["option"] != nil || named["visibility"] != nil
		if len(ns) == 0 || named["include"] != nil || named["exclude"] != nil {
			p.typedAll = p.typedAll || constrained
			p.forgetAll()
			return
		}
		for _, n := range ns {
			v, ok := "", false
			if n.kind == psWordK {
				v, ok = p.value(n)
			}
			if !ok {
				p.typedAll = p.typedAll || constrained
				p.forgetAll()
				return
			}
			// A scope before the name, global:x, is no part of it.
			if s, rest, has := strings.Cut(v, ":"); has && psScope[strings.ToLower(s)] {
				v = rest
			}
			p.setItem("variable", v)
			if constrained {
				if p.typed == nil {
					p.typed = map[string]bool{}
				}
				p.typed[strings.ToLower(v)] = true
				p.typedAll = p.typedAll || strings.ContainsAny(v, "*?[")
			}
		}
	}
}

// psScope are the scopes a variable's name may start with.
var psScope = map[string]bool{"global": true, "local": true, "script": true, "private": true}

// cmdExpands reports whether a cmd script holds a variable between two of
// mark: %NAME%, !NAME!.
func cmdExpands(script string, mark byte) bool {
	i := strings.IndexByte(script, mark)
	return i >= 0 && strings.IndexByte(script[i+1:], mark) > 0
}

// decodeCommand decodes the script of -EncodedCommand: base64 of UTF-16LE.
func decodeCommand(s string) (string, bool) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b)%2 != 0 {
		return "", false
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	// A byte order mark before the script is no part of it.
	return strings.TrimPrefix(string(utf16.Decode(u)), "\uFEFF"), true
}

// wslOptions are the options of wsl that take a value.
var wslOptions = map[string]bool{"-d": true, "--distribution": true, "-u": true, "--user": true, "--cd": true, "--shell-type": true}

// wslShell skips wsl's options, up to -e, --exec or --, and returns the index
// of the arguments after the shell wsl runs, or -1 when that is no shell
// whose -c stele reads.
func wslShell(ws []word) int {
	i := 0
	for i < len(ws) && !ws[i].dynamic && strings.HasPrefix(ws[i].text, "-") {
		t := ws[i].text
		i++
		if t == "-e" || t == "--exec" || t == "--" {
			break
		}
		if wslOptions[t] {
			i++
		}
	}
	if i >= len(ws) || ws[i].dynamic {
		return -1
	}
	switch name(ws[i]) {
	case "bash", "sh", "zsh", "dash", "ksh":
		return i + 1
	}
	return -1
}

// nested reads a nested shell's script, given as a literal.
func (p *psReader) nested(script []psTok, bash bool) {
	if len(script) == 0 {
		p.res.unknown++
		return
	}
	p.pend, p.pendParam = p.tokSess(script[0]), p.tokParam(script[0])
	v, ok := p.value(script[0])
	if !ok {
		p.unplaced()
		return
	}
	p.pend, p.pendParam = false, false
	p.nestedText(v, bash)
}

// nestedText reads a nested shell's script, in the directory as it is.
func (p *psReader) nestedText(script string, bash bool) {
	if p.depth >= maxDepth {
		p.res.over = true // not read
	}
	if p.depth >= maxDepth {
		p.res.unknown++
		return
	}
	dirOK := p.dirOK && p.remote == 0 // a folder on another machine is not one stele looks at
	if p.later > 0 {
		// A script a body starts runs when the body is called, in the folder it
		// is called from: its relative targets are placed as the body's own are,
		// and moving the folder after it asks. One a body that moves the folder
		// made is placed in neither (D106).
		if p.moves || !dirOK {
			p.unplaced()
			p.res.over = true
			return
		}
		wrote := p.res.wrote
		defer func() {
			if p.res.wrote != wrote {
				p.deferred = true // it wrote a path: relative, or $PWD\a.go, which is the folder it is written in
			}
		}()
	}
	if !dirOK && (bash || !p.dirLost) {
		if p.dirSess {
			p.pend = true
		}
		if p.dirParam {
			p.pendParam = true
		}
		// A script run where the folder is not known places no relative path.
		// After code that may have moved it, that is not read in full (D102).
		p.unplaced()
		if p.dirLost {
			p.res.over = true
		}
		return
	}
	if bash {
		// Its depth adds to this one's; a script it cannot read whole is
		// unknown. An environment variable this command set is unknown there,
		// in any case: bash's names are the same ones (#181).
		// The set is kept as the command sets, not built for each read, which
		// would cost the variables set times the scripts read (#226).
		if p.res.foldIFS {
			p.res.ifs, p.res.ifsEnv = true, true
		}
		if p.res.foldGlob {
			p.res.globOpt = true
		}
		if p.cmdScript {
			script = cmdAsBash(script, p.dir)
		}
		if !readBash(p.res, script, p.dir, p.dirOK, p.depth, map[string]bool{}, p.res.folded, nil, nil) {
			p.res.unknown++
			if p.cmdScript {
				p.res.over = true // a script read as bash's that bash cannot read: not a path stele knows (D118)
			}
		}
		return
	}
	if !p.res.reread(len(script)) {
		p.res.unknown++
		return
	}
	if p.set == nil {
		p.set = map[string]bool{}
	}
	// The environment variables set so far, and any the script sets, stay
	// unknown on both sides.
	q := &psReader{res: p.res, vars: map[string]string{}, set: p.set, dir: p.dir, dirOK: dirOK, net: p.dir, netOK: dirOK, depth: p.depth + 1,
		blind: p.blind, dirLost: p.dirLost}
	q.run(script)
}

// streamType reports whether a type name is one whose constructor opens a
// file for writing.
func streamType(name string) bool {
	switch strings.ToLower(strings.Trim(name, "[]")) {
	case "io.streamwriter", "system.io.streamwriter", "io.filestream", "system.io.filestream":
		return true
	}
	return false
}

// groupArgs are the comma-separated arguments in a group, a method call's or
// an array's. One written as an expression of several words, 'a' + 'b' or
// Get-Item x, is one dynamic word: it is not the first of them.
func groupArgs(g psTok) []psTok { return argsOf(g, nil) }

// methodArgs is groupArgs for a method call's arguments, where a comma ends
// an argument and + joins strings within it: an argument that is strings
// joined is their string.
func (p *psReader) methodArgs(g psTok) []psTok { return argsOf(g, p) }

func argsOf(g psTok, p *psReader) []psTok {
	var out []psTok
	for _, st := range g.group {
		var cur []psTok
		emit := func() {
			switch {
			case len(cur) == 1:
				out = append(out, cur[0])
			case len(cur) > 1:
				arg := psTok{kind: psWordK, dynamic: true}
				if p != nil {
					cur[len(cur)-1].comma = false // what ended the argument
					if v, ok := p.concat(cur); ok {
						arg = psTok{kind: psWordK, text: v, quoted: true, lit: true}
					}
				}
				out = append(out, arg)
			}
			cur = nil
		}
		for _, t := range st.toks {
			if cur = append(cur, t); t.comma {
				emit()
			}
		}
		emit()
	}
	return out
}

// second is a command's second argument, a destination or a new name: the
// parameter name, or else the first positional one when the path was named,
// the second when it was not.
func (p *psReader) second(named map[string][]psTok, name string, at func(int) []psTok) []psTok {
	if v := named[name]; v != nil {
		return v
	}
	if named["path"] != nil || named["literalpath"] != nil {
		return at(0)
	}
	return at(1)
}

// dotnet reads a call of a .NET method: [IO.File]'s writes, copies, moves
// and deletes, their Async forms, and [IO.StreamWriter]::new(path). Its
// arguments are the group after the method.
func (p *psReader) dotnet(head string, rest []psTok) {
	typ, method, _ := strings.Cut(head, "]::")
	typ = strings.ToLower(strings.TrimPrefix(typ, "["))
	method = strings.TrimSuffix(strings.ToLower(method), "async")
	var args []psTok
	if len(rest) > 0 && rest[0].kind == psGroupK {
		// A method's arguments are an expression each, a comma between
		// them: 'a'+'b' is one string.
		args = p.methodArgs(rest[0])
		was := p.expr
		p.expr = true
		defer func() { p.expr = was }()
	} else {
		args = rest
	}
	if isEnvType(typ) {
		switch {
		case method == "currentdirectory":
			// [Environment]::CurrentDirectory = 'C:\x'
			if len(args) >= 2 && !args[0].quoted && args[0].text == "=" {
				v, ok := p.concat(args[1:])
				p.setNet(v, ok)
			} else {
				p.netLost() // += or a read
			}
		case method == "setenvironmentvariable":
			// [Environment]::SetEnvironmentVariable('X', …) sets $env:X.
			name := ""
			if len(args) > 0 {
				name, _ = p.value(args[0])
			}
			p.setItem("env", name) // a name stele cannot read: every one
		case method == "" || strings.Contains(method, "\x00"):
			// [Environment]::('Set'+'EnvironmentVariable')(…), ::$m(…): a
			// method stele cannot name may set any (#226).
			p.setItem("env", "")
			p.netLost()
		}
		return
	}
	if strings.Contains(method, "currentdirectory") && !(isEnvType(typ) && method == "currentdirectory") &&
		!((typ == "io.directory" || typ == "system.io.directory") && method == "setcurrentdirectory") {
		p.netLost() // another type's, or one stele reads another way
	}
	if typ == "io.directory" || typ == "system.io.directory" {
		switch {
		case method == "createdirectory":
			// [IO.Directory]::CreateDirectory(path) makes the folder (D106).
			if len(args) > 0 {
				p.addNet(args[0], Create)
			} else {
				p.res.unknown++
			}
		case method == "setcurrentdirectory":
			v, ok := "", false
			if len(args) > 0 {
				v, ok = p.value(args[0])
			}
			p.setNet(v, ok)
		case method == "" || strings.Contains(method, "\x00"):
			p.netLost() // [IO.Directory]::('Set'+'CurrentDirectory')(…)
		}
		return
	}
	var kinds []Kind
	switch {
	case streamType(typ) && method == "new":
		kinds = []Kind{Redirect}
	case typ != "io.file" && typ != "system.io.file":
		return
	default:
		switch method {
		case "writealltext", "writealllines", "writeallbytes", "appendalltext", "appendalllines", "create", "createtext", "appendtext", "open", "openwrite":
			kinds = []Kind{Redirect}
		case "copy":
			kinds = []Kind{-1, Copy}
		case "move":
			kinds = []Kind{Remove, Copy}
		case "replace":
			kinds = []Kind{Remove, Redirect}
		case "delete":
			kinds = []Kind{Remove}
		default:
			return
		}
	}
	for i, k := range kinds {
		if i >= len(args) {
			p.res.unknown++
			return
		}
		if k >= 0 {
			p.addNet(args[i], k)
		}
	}
}

// addNet adds a path .NET places: a relative one in the process's folder, not
// the location, and a ~ is no home (#234).
func (p *psReader) addNet(t psTok, k Kind) {
	was := p.useNet
	p.useNet = true
	p.addTok(t, k, true)
	p.useNet = was
}

// setNet notes that the .NET folder is set to v, a path as written, or to
// one stele cannot read. It does not move the location. A relative path is
// taken from the .NET folder, as Path.GetFullPath takes it. In a body that is
// not run here it is set when the body is called (#234).
func (p *psReader) setNet(v string, known bool) {
	if p.later > 0 {
		p.moves = true
		return
	}
	p.netTouched = true
	if p.netDeferred {
		p.res.over = true // a body wrote a path placed in the folder it was written in
	}
	if !known {
		p.netOK = false
		return
	}
	was := p.useNet
	p.useNet = true
	d, ok := p.place(v)
	p.useNet = was
	if ok && p.gone(d) {
		p.netOK, p.netMissing = false, true // it throws, and the folder stays (D106)
		return
	}
	p.net, p.netOK = d, ok
	if ok {
		p.netMissing = false
	}
}

// netLost notes that the .NET folder may have been set to a folder stele
// does not know: a relative .NET path after it is not placed (#234).
func (p *psReader) netLost() {
	if p.later > 0 {
		p.moves = true
		return
	}
	p.netTouched = true
	p.netOK = false
}

// addAll adds each path of an array.
func (p *psReader) addAll(ts []psTok, k Kind, literal bool) {
	for _, t := range ts {
		p.addTok(t, k, literal)
	}
}

// addTok adds the file a token names: a word, or each element of an array
// literal. Any other group is an expression: unknown.
func (p *psReader) addTok(t psTok, k Kind, literal bool) {
	p.pend = p.tokSess(t)
	p.pendParam = p.tokParam(t)
	if t.kind == psGroupK {
		if !t.array {
			p.unplaced()
			return
		}
		// An array's elements bind commas tighter than +: 'a','b'+'c' is
		// an array of three.
		was := p.expr
		p.expr = false
		for _, e := range groupArgs(t) {
			p.addTok(e, k, literal)
		}
		p.expr = was
		return
	}
	if strings.EqualFold(t.text, "\x00null\x00") {
		return // $null: the output goes nowhere
	}
	v, ok := p.value(t)
	if !ok {
		p.unplaced()
		return
	}
	p.pendParam = false // it is a string: a default of a parameter, or one set after it
	if v == "" {
		return
	}
	// A provider path: FileSystem::C:\x is the file; env:, variable:,
	// function: … are drives that are no disk. Writing env:X or variable:x
	// sets the variable: unknown from then on.
	if _, drive, item, ok := psProvider(v); ok {
		p.setItem(drive, item)
		if p.persist && !psItemDrive[drive] {
			p.pend = true
			p.unplaced() // src:a.go: a drive an earlier call may have mapped to a folder
		}
		return
	}
	if i := strings.Index(v, "::"); i >= 0 { // FileSystem::C:\x
		v = v[i+2:]
	}
	if psDevice(v) {
		return
	}
	if !windows {
		if u := strings.ReplaceAll(v, `\`, "/"); strings.HasPrefix(u, "/") && pseudo(path.Clean(u)) == pseudoDeep {
			p.res.unknown++
			p.res.over = true // /dev/fd/3/x, /proc/self/cwd/x: files and folders stele does not place (D117, D118)
			return
		}
	}
	if pv := psPath(v); p.loc != "" && !p.useNet && !filepath.IsAbs(pv) && (!psRootRel(pv) || strings.HasPrefix(pv, string(filepath.Separator))) {
		// After cd env: or the like, a relative path is an item there.
		p.setItem(p.loc, v)
		if strings.HasPrefix(pv, string(filepath.Separator)) && !psItemDrive[p.loc] {
			p.res.over = true // \x: the root of a drive that is no disk, or of a disk the location is not on (D118)
		}
		if p.loc != "env" && p.loc != "variable" {
			p.res.unknown++ // HKLM:\…: no file stele can place
		}
		return
	}
	path, ok := p.abs(v)
	if !ok {
		p.unplaced()
		if (p.async > 0 || p.later > 0) && !psRooted(v) {
			p.res.over = true // in a body or an event's action: the folder it runs in is not known
		}
		return
	}
	if !literal && strings.ContainsAny(v, "*?[`") {
		p.glob(v, path, k)
		return
	}
	p.add(path, k)
}

// add adds a path the command resolved. Set-Content and Add-Content resolve
// it again as a wildcard, the current directory's part too, and write what
// that matches: q[1].txt found by q?1?.txt, or a.go in a directory fx[1],
// is written as q1.txt or fx1\a.go. A path with [ in it, on Unix with any
// of * ? [, is unknown to them; -LiteralPath writes the path as it is (#210).
func (p *psReader) add(path string, k Kind) {
	chars := "*?["
	if windows {
		chars = "["
	}
	if p.wild.twice && strings.ContainsAny(path, chars) {
		p.res.unknown++
		return
	}
	p.res.add(path, k)
}

// glob adds what a PowerShell wildcard matches, as PowerShell matches it, in
// the budgets bash's globs share (#210). v is the path as written and path
// it resolved. A backtick escape, a wildcard character from outside v (the
// directory's own, or one .. dropped), a pattern stele does not read as
// PowerShell does, or a budget spent is unknown. Out-File and > take one
// match: none or more than one write nothing.
func (p *psReader) glob(v, path string, k Kind) {
	if strings.Contains(v, "`") || psWilds(path) != psWilds(v) {
		p.res.unknown++
		return
	}
	matches, ok := p.wildcard(path)
	if !ok {
		p.res.unknown++
		return
	}
	if p.wild.one && len(matches) > 1 {
		p.res.unknown++ // PowerShell refuses it; unknown rather than guessed
		return
	}
	for _, m := range matches {
		if p.res.globbed >= maxGlob {
			p.res.unknown++
			p.res.over = true
			return
		}
		p.res.globbed++
		p.add(m, k)
	}
}

// psWilds counts the wildcard characters in s.
func psWilds(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '*' || s[i] == '?' || s[i] == '[' {
			n++
		}
	}
	return n
}

// psWildSeg reports whether a path segment has a wildcard.
func psWildSeg(seg string) bool { return strings.ContainsAny(seg, "*?[") }

// maxGlobMatch caps the characters a command's PowerShell wildcards compare,
// in all: a pattern of many stars compares each name about its length times
// the pattern's. An ordinary wildcard over 2,000 names takes a tenth of it.
// Tests lower it.
var maxGlobMatch = 1 << 22

// step spends n of the glob steps; false once they are spent.
func (r *results) step(n int) bool {
	if r.steps += n; r.steps > maxGlobSteps {
		r.steps = maxGlobSteps + 1 // where a step at a time stops
		r.over = true
		return false
	}
	return true
}

// wildcard expands abs, an absolute pattern, segment by segment as the bash
// glob does, within the same budgets of entries and steps. A wildcard
// segment matches names as PowerShell does (psPattern), and leaves out a
// hidden entry unless the command has -Force; a fixed segment is taken as
// written, and a fixed last part must exist. ok is false past a budget and
// for a pattern or a name stele cannot match as PowerShell would.
func (p *psReader) wildcard(abs string) (matches []string, ok bool) {
	r := p.res
	if r.entries > maxGlobEntries || r.steps > maxGlobSteps || r.matched > maxGlobMatch {
		r.over = true
		return nil, false
	}
	vol := filepath.VolumeName(abs)
	sep := string(filepath.Separator)
	rest := strings.TrimPrefix(abs[len(vol):], sep)
	segs := strings.Split(rest, sep)
	first, end := 0, 0
	for first < len(segs)-1 && !psWildSeg(segs[first]) {
		end += len(segs[first]) + 1
		first++
	}
	base := vol + sep
	if first > 0 {
		base += rest[:end-1]
	}
	if !r.step(first) {
		return nil, false
	}
	bases := []string{base}
	for i := first; i < len(segs); i++ {
		seg := segs[i]
		var next []string
		if !psWildSeg(seg) {
			// A run of fixed segments, joined once, a step a segment, as in
			// the bash glob (#141, #143).
			j := i + 1
			for j < len(segs) && !psWildSeg(segs[j]) {
				j++
			}
			if slices.ContainsFunc(segs[i:j], tooLong) {
				n := j - i
				if j < len(segs) {
					n++
				}
				if !r.step(n * len(bases)) {
					return nil, false
				}
				return nil, true
			}
			run := strings.Join(segs[i:j], sep)
			for _, b := range bases {
				if !r.step(j - i) {
					return nil, false
				}
				c := child(b, run)
				if j == len(segs) {
					if _, err := os.Lstat(c); err != nil {
						continue
					}
				}
				next = append(next, c)
			}
			if bases, i = next, j-1; len(bases) == 0 {
				return nil, true
			}
			continue
		}
		pat, ok := psCompile(seg)
		if !ok {
			return nil, false
		}
		for _, b := range bases {
			if !r.step(1) {
				return nil, false
			}
			f, err := os.Open(b)
			if err != nil {
				continue
			}
			es, _ := f.ReadDir(maxGlobEntries - r.entries + 1)
			f.Close()
			if r.entries += len(es); r.entries > maxGlobEntries {
				r.over = true
				return nil, false
			}
			for _, e := range es {
				m, ok := pat.match(e.Name(), r)
				if !ok {
					return nil, false
				}
				if !m {
					continue
				}
				if !p.wild.force || p.wild.one {
					// Out-File leaves a hidden file out even with -Force.
					h, ok := hiddenEntry(e)
					if !ok {
						return nil, false
					}
					if h {
						continue
					}
				}
				next = append(next, child(b, e.Name()))
			}
		}
		if bases = next; len(bases) == 0 {
			return nil, true
		}
	}
	sort.Strings(bases)
	return bases, true
}

// psPattern is one segment of a PowerShell wildcard: * any run of
// characters, ? one, [abc] and [a-c] one of a set. Unlike bash's, ^ and !
// in a set are members. stele reads only what it has checked against
// PowerShell: a [ with no ], an empty set, a [ or a ] where it is no set,
// a - at a set's edge, and a range other than of digits, lowercase or
// uppercase letters, in order, are not read.
type psPattern struct {
	toks  []psPatTok
	fixed int  // tokens that are not *: a name shorter matches nothing
	units bool // it has ? or a set, which match one UTF-16 unit
	ascii bool
}

type psPatTok struct {
	op     byte // '*', '?', '[' or 'l', a literal
	r      rune
	chars  []rune
	ranges [][2]rune
}

func psCompile(seg string) (psPattern, bool) {
	var pt psPattern
	pt.ascii = true
	for i := 0; i < len(seg); {
		r, size := utf8.DecodeRuneInString(seg[i:])
		if r == utf8.RuneError && size <= 1 {
			return pt, false
		}
		if r >= utf8.RuneSelf {
			pt.ascii = false
		}
		switch r {
		case '*':
			if n := len(pt.toks); n == 0 || pt.toks[n-1].op != '*' {
				pt.toks = append(pt.toks, psPatTok{op: '*'})
			}
			i++
			continue
		case '?':
			pt.toks = append(pt.toks, psPatTok{op: '?'})
			pt.units = true
		case ']':
			return pt, false
		case '[':
			end := strings.IndexByte(seg[i+1:], ']')
			if end < 0 {
				return pt, false
			}
			body := []rune(seg[i+1 : i+1+end])
			if len(body) == 0 || slices.Contains(body, '[') {
				return pt, false
			}
			t := psPatTok{op: '['}
			for j := 0; j < len(body); {
				switch {
				case j+2 < len(body) && body[j+1] == '-':
					lo, hi := body[j], body[j+2]
					if lo > hi || !(psIn(lo, '0', '9') && psIn(hi, '0', '9') || psIn(lo, 'a', 'z') && psIn(hi, 'a', 'z') || psIn(lo, 'A', 'Z') && psIn(hi, 'A', 'Z')) {
						return pt, false
					}
					t.ranges = append(t.ranges, [2]rune{lo, hi})
					j += 3
				case body[j] == '-':
					return pt, false
				default:
					if body[j] >= utf8.RuneSelf {
						pt.ascii = false
					}
					t.chars = append(t.chars, body[j])
					j++
				}
			}
			pt.toks = append(pt.toks, t)
			pt.units = true
			i += end + 2
			pt.fixed++
			continue
		default:
			pt.toks = append(pt.toks, psPatTok{op: 'l', r: r})
		}
		pt.fixed++
		i += size
	}
	return pt, true
}

func psIn(c, lo, hi rune) bool { return lo <= c && c <= hi }

// The ways a name is compared: as written; ASCII letters in either case;
// any letter whose lower or upper case is the same.
const (
	psExact = iota
	psFoldASCII
	psFoldAll
)

// match reports whether name matches, as PowerShell matches it: case does
// not matter on Windows. ok is false when stele cannot tell, and once the
// command's comparisons are spent (maxGlobMatch). Only ASCII letters' case
// is folded for certain, as .NET folds some other letters and not others
// (É matches é, the Kelvin sign does not match k): a name that matches with
// one folding and not the other is not known. On Unix, whether pwsh folds
// case is not known to stele: a name must match the same either way. ? and a
// set match one UTF-16 unit, so a name with a character outside the BMP is
// not known to them.
func (pt *psPattern) match(name string, r *results) (m, ok bool) {
	if r.matched > maxGlobMatch {
		r.over = true
		return false, false
	}
	if !utf8.ValidString(name) {
		return false, false
	}
	rs := []rune(name)
	ascii := pt.ascii
	for _, c := range rs {
		if c >= utf8.RuneSelf {
			ascii = false
			if c > 0xFFFF && pt.units {
				return false, false
			}
		}
	}
	modes := []int{psFoldASCII, psFoldAll}
	if !windows {
		modes = []int{psExact, psFoldASCII, psFoldAll}
	}
	if ascii {
		modes = modes[:len(modes)-1] // ASCII folds the same both ways
	}
	for i, mode := range modes {
		got := pt.run(rs, mode, r)
		if i > 0 && got != m {
			return false, false
		}
		m = got
	}
	return m, true
}

// run matches rs one way: a star backtracks to the last one only, which is
// enough for * and single-character tokens. Each step is counted.
func (pt *psPattern) run(rs []rune, mode int, r *results) bool {
	if pt.fixed > len(rs) {
		r.matched++
		return false
	}
	pi, ni, star, starN := 0, 0, -1, 0
	for ni < len(rs) {
		r.matched++
		if pi < len(pt.toks) {
			if t := &pt.toks[pi]; t.op == '*' {
				star, starN = pi, ni
				pi++
				continue
			} else if t.one(rs[ni], mode, r) {
				pi++
				ni++
				continue
			}
		}
		if star < 0 {
			return false
		}
		pi, starN = star+1, starN+1
		ni = starN
	}
	for pi < len(pt.toks) && pt.toks[pi].op == '*' {
		pi++
	}
	return pi == len(pt.toks)
}

// one reports whether a token other than * matches c. A set's members are
// counted as compared.
func (t *psPatTok) one(c rune, mode int, r *results) bool {
	r.matched += len(t.chars) + len(t.ranges)
	switch t.op {
	case '?':
		return true
	case 'l':
		return psSame(t.r, c, mode)
	}
	for _, m := range t.chars {
		if psSame(m, c, mode) {
			return true
		}
	}
	for _, rg := range t.ranges {
		if psIn(c, rg[0], rg[1]) {
			return true
		}
		switch {
		case mode == psExact, mode == psFoldASCII && c >= utf8.RuneSelf:
		default:
			if l, u := unicode.ToLower(c), unicode.ToUpper(c); psIn(l, rg[0], rg[1]) || psIn(u, rg[0], rg[1]) {
				return true
			}
		}
	}
	return false
}

// psSame compares two characters one way.
func psSame(a, b rune, mode int) bool {
	if a == b {
		return true
	}
	switch mode {
	case psFoldASCII:
		return a < utf8.RuneSelf && b < utf8.RuneSelf && unicode.ToLower(a) == unicode.ToLower(b)
	case psFoldAll:
		return unicode.ToLower(a) == unicode.ToLower(b) || unicode.ToUpper(a) == unicode.ToUpper(b)
	}
	return false
}

// name is the name a source of Copy-Item or Move-Item is copied under. One
// not known is unknown, and so is a wildcard unless lit: stele does not match
// wildcards as PowerShell does here, and the name as written is not what is
// copied (#208). So is . or .., ~ or a root: what is copied is the
// directory, under its own name (#210).
func (p *psReader) name(s psTok, lit bool) (string, bool) {
	v, ok := p.value(s)
	if !ok || !lit && strings.ContainsAny(v, "*?[") {
		p.res.unknown++
		return "", false
	}
	b := filepath.Base(psPath(v))
	if b == "." || b == ".." || b == "~" || b == string(filepath.Separator) || strings.HasSuffix(b, ":") {
		p.res.unknown++
		return "", false
	}
	return b, true
}

// psPath is a PowerShell path in the OS's separators: PowerShell takes \ and
// / as separators on every OS, pwsh on Linux and macOS too.
func psPath(v string) string { return filepath.FromSlash(strings.ReplaceAll(v, `\`, "/")) }

// abs resolves a PowerShell path against the directory: absolute, ~ for the
// home directory, else relative. A path from the current drive's root, \x, is
// unknown, as is one with no directory to resolve against.
func (p *psReader) abs(v string) (string, bool) {
	v = psPath(v)
	if p.remote > 0 && !filepath.IsAbs(v) {
		p.res.over = true // on another machine: a relative path, or ~, is not a folder of this one's (D107)
		return "", false
	}
	if !p.useNet && (v == "~" || strings.HasPrefix(v, "~"+string(filepath.Separator))) {
		home := p.home()
		if home == "" || p.homeSet() || !p.res.expand(len(home)) {
			return "", false
		}
		return short(filepath.Join(home, v[1:]))
	}
	if filepath.IsAbs(v) {
		return short(filepath.Clean(v))
	}
	rooted := psRootRel(v)
	if !rooted && (strings.HasPrefix(v, string(filepath.Separator)) || (len(v) >= 2 && v[1] == ':')) {
		return "", false // not on Windows: a:b is a name there
	}
	dir, known := p.dir, p.dirOK
	if p.useNet {
		dir, known = p.net, p.netOK // .NET does not read ~, and its folder is the process's
	}
	if rooted && strings.HasPrefix(v, `\\`) {
		p.rootAsk(true) // \\host with no share: not a path stele reads (D118)
		return "", false
	}
	qual := false
	if rooted && !p.useNet && p.dirOK && (p.qualSeen || networkPath(p.dir)) {
		// A UNC, \\?\ or FileSystem:: location is a provider path: \x is
		// then the name x in the process's folder itself, as .NET has it
		// (D104, D118). C:x is relative to drive C's own last location, which
		// stele does not track here.
		if !strings.HasPrefix(v, string(filepath.Separator)) || p.later > 0 || p.async > 0 {
			p.rootAsk(true)
			return "", false
		}
		qual = true
		dir, known = p.net, p.netOK
		if !known {
			if p.persist {
				if !p.quiet {
					p.res.sessOver |= sessNet
				}
			} else {
				p.rootAsk(true)
			}
			return "", false
		}
	} else if rooted && (!known || p.async > 0) {
		// \x and C:x are placed by the drive of the location, which is not
		// known: a path the hook cannot place asks. A session's own causes are
		// asked as they are, below and in unplaced (D104, D118).
		p.rootAsk(known && p.async == 0 || !(p.persist && (p.useNet || p.dirSess)))
	}
	if !known || p.async > 0 {
		if !known && !p.useNet && p.dirSess {
			p.pend = true // the folder is one an earlier call may have set
		}
		if !known && !p.useNet && p.dirParam {
			p.pendParam = true // the folder is one a parameter gives
		}
		return "", false // (in an event's action, no folder is the one it runs in)
	}
	if p.later > 0 {
		if p.moves {
			return "", false // a body moved the folder: the one this runs in is not this
		}
		if p.useNet {
			p.netDeferred = true // the same, for the .NET folder (#234)
		} else {
			p.deferred = true // placed where it is written; moving the folder after it asks
		}
	}
	if qual {
		t := filepath.Clean(strings.TrimLeft(v, string(filepath.Separator)))
		if t == "." {
			return short(dir)
		}
		if t == ".." || strings.HasPrefix(t, ".."+string(filepath.Separator)) {
			p.rootAsk(true)
			return "", false
		}
		return join(dir, t, p.res)
	}
	if rooted {
		return p.rooted(dir, v)
	}
	return join(dir, v, p.res)
}

// cmdAsBash writes a cmd script as bash reads it, for the paths it names.
// cmd's \ is a separator, and a name that starts with one is from the root of
// the drive of the folder, which stele writes out when it is a letter;
// without a known drive it stays //x, which bash's reader asks about on
// Windows. A single & runs the next command after the first, and /d of cd
// only lets it change the drive. An apostrophe, $ and a backtick mean
// nothing to cmd and are written escaped, so they stay text (D118).
func cmdAsBash(script, dir string) string {
	if !windows {
		return script
	}
	vol := filepath.VolumeName(dir)
	if len(vol) != 2 {
		vol = ""
	}
	var b strings.Builder
	quoted := false
	for i := 0; i < len(script); i++ {
		c := script[i]
		switch {
		case c == '"':
			quoted = !quoted
			b.WriteByte(c)
		case c == '\\':
			rootStart := !quoted && i+1 < len(script) && script[i+1] != '\\' && (i == 0 || strings.IndexByte(" \t\n>\"'(", script[i-1]) >= 0)
			if rootStart {
				if vol == "" {
					b.WriteByte('/') // //x: a UNC path, which bash's reader asks about; /x would be the drive X there
				}
				b.WriteString(vol)
			}
			b.WriteByte('/')
		case c == '\'' && quoted:
			b.WriteByte(c) // literal inside bash's double quotes too
		case c == '\'' || c == '$' || c == '`':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '&' && !quoted:
			prev := byte(0)
			if i > 0 {
				prev = script[i-1]
			}
			switch {
			case i+1 < len(script) && script[i+1] == '&':
				b.WriteString("&&")
				i++
			case prev == '>' || prev == '<':
				b.WriteByte(c) // 2>&1
			default:
				b.WriteByte(';')
			}
		default:
			b.WriteByte(c)
		}
	}
	return cmdCdD.ReplaceAllString(b.String(), "${1}cd ")
}

// cmdCdD is cmd's cd /d, which also changes the drive: a cd for bash.
var cmdCdD = regexp.MustCompile(`(?i)(^|[\s;&|(])cd\s+/d\s+`)

// rootAsk asks for a root-relative or drive-relative path stele cannot
// place, unless a folder is being placed (D118). When ask is false, the cause
// is one the session asks as it does for any path.
func (p *psReader) rootAsk(ask bool) {
	if ask && !p.quiet {
		p.res.over = true
	}
}

// place is abs for the folder a change of folder gives: a path it cannot
// place does not ask, the folder is only unknown after it.
func (p *psReader) place(v string) (string, bool) {
	was := p.quiet
	p.quiet = true
	defer func() { p.quiet = was }()
	return p.abs(v)
}

// psRootRel reports whether v is a path on Windows that is neither absolute
// nor relative to the location alone: \x and /x, from the root of the
// location's drive (or its UNC share), and C:x, from the last location on
// drive C (D118). On Unix / is absolute and C:x a name.
func psRootRel(v string) bool {
	if !windows || filepath.IsAbs(v) {
		return false
	}
	return strings.HasPrefix(v, string(filepath.Separator)) || len(v) >= 2 && v[1] == ':' && letter(v[0])
}

// rooted places the root-relative or drive-relative path v, against dir, a
// known location. \x is on dir's drive or share; C:x is relative to dir on
// the same drive, and on another is relative to a location stele does not
// know, unless the command set it: it asks.
func (p *psReader) rooted(dir, v string) (string, bool) {
	vol := filepath.VolumeName(dir)
	if vol == "" {
		p.rootAsk(true)
		return "", false
	}
	if strings.HasPrefix(v, string(filepath.Separator)) {
		return short(vol + filepath.Clean(v))
	}
	if !strings.EqualFold(v[:2], vol) {
		p.rootAsk(true) // that drive's last location: not known (D118)
		return "", false
	}
	if v[2:] == "" {
		return short(dir)
	}
	return join(dir, v[2:], p.res)
}

// psRooted reports whether a path names its folder, or one that is no
// relative path's: C:\x, \x, ~.
func psRooted(v string) bool {
	return strings.HasPrefix(v, "~") || strings.ContainsAny(v[:1], `\/`) || (len(v) > 1 && v[1] == ':')
}

// unplaced counts a path the reader cannot place. After code it cannot read
// ran, the path may be one a rule covers: it is not read in full (D102).
func (p *psReader) unplaced() {
	p.res.unknown++
	if !p.useNet && !p.dirOK {
		// A path that may be relative to a folder an earlier call set, or a
		// parameter gives, as $PWD is, asks for that cause (D104, D105, D113).
		p.pend = p.pend || p.dirSess
		p.pendParam = p.pendParam || p.dirParam
	}
	if p.cur != nil {
		p.res.over = true // in a job's block: where it runs is not here (D107)
	}
	if p.blind || (p.useNet && p.netMissing) || (!p.useNet && p.dirMissing) {
		p.res.over = true
	}
	if p.persist && p.useNet && !p.netOK {
		p.res.sessOver |= sessNet // a .NET path, the process's folder not known (D104)
	}
	if p.persist && p.pend {
		p.res.sessOver |= sessSet // a path written that an earlier call may have set
	}
	if p.pendParam {
		p.res.over = true // a path a parameter gives: not the one written, and not read in full (D105)
	}
	p.pend, p.pendParam = false, false
}

// gone reports whether a change of folder to d, which stele can place, fails
// because d is not there. It looks at the disk, within the budget of looks: past
// it, the folder is taken as missing, which asks. It does not when the command
// could have made d (an earlier target is d, in it or above it), or for a
// network path, which it does not look at: the change is taken to succeed, as
// before. Code stele cannot read and a target not placed do not stop the look
// (D106, D109).
func (p *psReader) gone(d string) bool {
	if p.res.gaveUp() {
		return true
	}
	if networkPath(d) {
		return false
	}
	if made, removed := p.res.madeOrRemoved(d); made {
		return false
	} else if removed {
		return true // the command removed it, or a folder above it
	}
	is, known := p.res.exists(d)
	return !is || !known
}

// moved notes a change of the folder: a relative path a body wrote was
// placed in the one before it, and may run in this one (D102).
func (p *psReader) moved() {
	if p.deferred {
		p.res.over = true
	}
}

// bodyWrites notes that a body that is not run here sets a variable or the
// environment, which its call does.
func (p *psReader) bodyWrites() {
	if p.later > 0 {
		p.writes = true
	}
}

// psItemDrive are the drives that are no folder, whatever an earlier call
// did: a path on one is an item, not a file.
var psItemDrive = map[string]bool{"env": true, "variable": true, "function": true, "alias": true,
	"hklm": true, "hkcu": true, "cert": true, "wsman": true}

// psFrame holds the parameters of a function or script block, known while the
// statements at depth or deeper are read.
type psFrame struct {
	depth int
	names map[string]bool
}

// attrsOnly reports whether a statement is attributes alone, [CmdletBinding()]:
// the param(…) after it is still the first statement's.
func attrsOnly(toks []psTok) bool {
	attr := false
	for _, t := range toks {
		switch {
		case t.kind == psGroupK:
		case t.kind == psWordK && !t.quoted && strings.HasPrefix(t.text, "["):
			attr = true
		case t.kind == psWordK && !t.quoted && strings.HasPrefix(t.text, "]"):
		default:
			return false
		}
	}
	return attr
}

// paramAt is the index of the param word, whose group follows, in the words of
// a statement that starts with param(…), or attributes before it:
// [CmdletBinding()]param($o). It is -1 for any other statement.
func paramAt(words []psTok) int {
	for i, w := range words {
		if w.kind == psWordK && !w.quoted && !w.dynamic {
			if l := strings.ToLower(w.text); (l == "param" || strings.HasSuffix(l, "]param")) && i+1 < len(words) && words[i+1].kind == psGroupK {
				return i
			}
		}
		if w.kind != psGroupK && !(w.kind == psWordK && !w.quoted && (strings.HasPrefix(w.text, "[") || strings.HasPrefix(w.text, "]"))) {
			return -1
		}
	}
	return -1
}

// frame adds the variables a parameter group names to the frame of the body
// at depth, a new one when there is none yet. A name in skip is not added: at
// the top level, a parameter with a default that is a string is that string.
func (p *psReader) frame(depth int, g psTok, skip map[string]string) {
	n := len(p.params)
	if n == 0 || p.params[n-1].depth != depth {
		p.params = append(p.params, psFrame{depth: depth, names: map[string]bool{}})
		n++
	}
	for name := range p.groupNames(g) {
		if _, ok := skip[name]; !ok {
			p.params[n-1].names[name] = true
		}
	}
}

// groupNames are the variables a parameter group names, but for the ones of a
// drive: $env:TEMP in a default is no parameter.
func (p *psReader) groupNames(g psTok) map[string]bool {
	names := map[string]bool{}
	p.paramNames(g, names)
	for name := range names {
		if strings.Contains(name, ":") {
			delete(names, name)
		}
	}
	return names
}

// bindParams reads a param(…) block (D105). Inside a function or a script
// block it names the parameters its body is called with. As the first
// statement of a command, it is the command's own: nothing is passed, so a
// parameter is its default, or $null, which is no file. stele places a default
// that is a string and takes any other as a value it cannot place, and a
// target made of it asks. A param(…) that is not the first statement is no
// parameter block, PowerShell fails it, and the variable keeps its value
// (checked in Windows PowerShell 5.1).
func (p *psReader) bindParams(st psStmt, g psTok) {
	if st.depth > 0 {
		p.frame(st.depth, g, nil)
		return
	}
	if !st.top {
		// The variable keeps the value it had, which the group's own
		// assignments made unknown: a target made of it asks.
		for name := range p.groupNames(g) {
			if p.ptaint == nil {
				p.ptaint = map[string]bool{}
			}
			p.ptaint[name] = true
		}
		return
	}
	defs := paramDefaults(g)
	for name, v := range defs {
		if psImplicit[name] || p.typed[name] || p.typedAll || p.blind {
			delete(defs, name)
			continue
		}
		p.vars[name] = v
	}
	p.frame(0, g, defs)
}

// paramDefaults are the parameters of a param(…) group whose default is a
// string written whole: param($o = 'a.go'). A group with a type or an
// attribute in it has none: [int]$n = '01' is 1.
func paramDefaults(g psTok) map[string]string {
	var toks []psTok
	for _, st := range g.group {
		toks = append(toks, st.toks...)
	}
	for _, t := range toks {
		if t.kind != psWordK || strings.HasPrefix(t.text, "[") {
			return nil
		}
	}
	out := map[string]string{}
	for i := 0; i+2 < len(toks); i++ {
		name, ok := varName(toks[i])
		d := toks[i+2]
		if !ok || toks[i+1].quoted || toks[i+1].text != "=" || !d.lit || d.dynamic || strings.Contains(d.text, "\x00") {
			continue
		}
		if i+3 < len(toks) {
			// 'a', $p is the next parameter; 'a', 'b' is an array, 'a' + 'b' a sum.
			if next := toks[i+3]; !d.comma || next.kind != psWordK || !strings.HasPrefix(next.text, "\x00") {
				continue
			}
		} else if d.comma {
			continue
		}
		out[name] = d.text
	}
	return out
}

// isParam reports whether the variable name, lower case, is a parameter of
// the function or script block being read, or one of the command's own with no
// default string: its value is not one stele knows. $args is a function's.
func (p *psReader) isParam(name string) bool {
	if (name == "args" && (p.later > 0 || p.cur != nil)) || p.ptaint[name] || p.ptaint[unscoped(name)] {
		return true
	}
	for _, f := range p.params {
		if f.names[name] {
			return true
		}
	}
	return false
}

// unparam notes that the command at the top level sets the variable: it is no
// longer what the command's own parameter block bound.
func (p *psReader) unparam(name string) {
	for _, f := range p.params {
		if f.depth == 0 {
			delete(f.names, unscoped(name))
		}
	}
}

// tokParam reports whether a token names a parameter: its value is whatever
// the function or script block is called with (D105).
func (p *psReader) tokParam(t psTok) bool {
	if len(p.params) == 0 && len(p.ptaint) == 0 && p.later == 0 {
		return false
	}
	return p.tokVar(t, p.isParam)
}

// paramNames adds the variables a parameter group names, lower case.
func (p *psReader) paramNames(g psTok, names map[string]bool) {
	for _, st := range g.group {
		for _, u := range st.toks {
			if u.kind == psGroupK {
				p.paramNames(u, names)
				continue
			}
			parts := strings.Split(u.text, "\x00")
			for i := 1; i < len(parts); i += 2 {
				names[strings.ToLower(parts[i])] = true
			}
		}
	}
}
