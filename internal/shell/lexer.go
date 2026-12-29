package shell

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// parser reads one command line: a list of pipelines of simple commands. It
// lexes and acts in one pass, so a cd changes the directory of the commands
// after it.
type parser struct {
	src   string
	i     int
	depth int
	err   bool // a syntax error: nothing after it is guessed

	res  *results
	vars map[string]string // NAME=literal assignments seen so far
	// dyn are the variables set to something unknown. allVars stands for
	// every variable not in vars, sourced for all but HOME; sticky+NAME and
	// nameref+NAME mark names
	// whose later assignments are unknown too.
	dyn map[string]bool
	// fold are the environment variables a PowerShell command around this
	// script set, lower case: unknown here in any case. "\x00" stands for all.
	fold map[string]bool

	dir   string // the directory relative paths resolve against
	dirOK bool   // false once a cd went somewhere unknown, or to a folder that is not there: a relative path then asks (D109, D113)
	old   oldDir // what cd - goes back to (D113)
	stk   []stkEnt // the folders pushd pushed, that popd goes back to (D113)
	quiet bool   // a cd is resolving its folder: a relative one is no target
	// flow is a cd to a folder that is not there, read and not yet followed
	// to where the commands after it run (D109).
	flow cdFlow

	// alts are the other folders the commands may run in, after a cd in a
	// && or || list that may not have run, when the list ended (D110): dir and
	// they are each one it may be, and a target is placed under each. Only
	// with dirOK; never mutated in place, so a copy is a slice header.
	alts []string

	// mk is the state where the list being read started, which a & puts back:
	// the list runs in a subshell (D114).
	mk listMark

	heredocs []*heredoc // pending, read at the next newline
	cmd      *command   // the simple command being read in the list: what a heredoc may feed (D122)
	hdExt    bool       // the body being read is an external command's: its assignments are not the shell's (D122)
	cgen     int        // results.gen when the compound just closed began, while its redirections are read (D122)
	cgenOn   bool

	// A function body runs only when the function is called: its cd does not
	// move the directory of what follows it.
	funcNext bool   // the next { … } is a function body
	defName  string // the function funcNext is for (D115)
	braces   int    // { … } groups open
	bodies   []body // function bodies open, innermost last
	// A function called is read again where it is called (D115): the calls
	// inside one another, the variables each declared local, and whether a
	// return was read in the body being read again.
	fnDepth   int
	fnScopes  []fnScope
	sawReturn bool
	srcRet    *bool // set while a sourced body is read: a return in it is noted here, not as the function's (D123)
	retAbove  bool // a return was read before the call of the function being read, in a caller
	args      []word // the arguments of the function being read again, or of the command, nil when not known (D120)
	inEval    bool   // the script is an eval's (D120)
	zero      *word  // $0: the name word of bash -c SCRIPT NAME, nil when not known (D120)
	prefixing bool   // a prefix assignment is being made, for the command that follows it (D120)
	loopArgs  bool   // the command has a loop and a shift or set: its own arguments are not the same at each lap
	relaxed   bool   // loopArgs was let off for its one for loop, which holds if the loop is read once for each word (D125)
	bak       string // the backup suffix of the sed -i or perl -i being read: the files it edits leave one (D125)
	bakPerl   bool   // bak is perl's
	defEnd    bool // a function's definition was just read: a redirection after it is run by each call (D115)
	top       bool // the script is the command's own or a bash -c's, read line by line: the aliases in effect are known (D121)
	aregs     []aliasReg // the values of aliases being read, which their own name does not expand (D121)

	// frames are the bodies open that may not run, or run in a subshell:
	// what they assign is unknown once they end (#193). last maps a kind
	// to its innermost frame, as an index plus one; 0 is none.
	frames  []frame
	last    [kinds]int
	forNext bool     // the next { … } is the body of a for or select
	markSub bool     // forget marks the variable as set from input (read), for D127
	forPend *forBind // the for command just read: the do after it starts its loop (D125)
	piped   bool     // the command finished is in a pipeline or the background
	// log are the assignments made while a { … } group is open, which a |
	// or & after it puts in a subshell. ended is the group just closed,
	// while what follows it is still to be read.
	log   []string
	ended *frame
	// prevPipe is set as a compound's frame is opened after a |: it runs in a
	// subshell. forHead is what a for command just read began with, which its
	// frame takes at do; cfor, the header of for ((…)) just read (D128).
	prevPipe bool
	forHead  *forHeadState
	cfor     *string
	// in is what the command being finished reads; fed, that what runs the
	// commands here reads a pipe or a file; closedShell, that a shell in the
	// compound just closed reads its input (#290). barEnd and barAt are the
	// line searched for a | and where its last one is.
	in            input
	fed           bool
	closedShell   bool
	barEnd, barAt int
	// since is set while the redirections after a { … } group are read,
	// which bash opens before the group runs (#198): a variable assigned
	// since then, its number in results.setAt since or more, is unknown in
	// them. 0 is none.
	since int
	// post is on while those redirections are read: p.dir and p.since are
	// then the group's start, and post holds what they are after it, put
	// back at the first token that is not a redirection. Each list has its
	// own: it is saved as one starts and put back as it ends.
	post postState
}

// postState is the state after a { … } group whose redirections are read.
type postState struct {
	on    bool
	dir   string
	dirOK bool
	alts  []string
	since int
	gen   int // results.gen when the group began: its heredoc is expanded then (D122)
	// swaps are the variables after it, and args the arguments, put back
	// with the folders (D128).
	swaps  []varSwap
	args   []word
	argsOn bool
}

// forHeadState is the state before a for command read its variable and list.
type forHeadState struct {
	undoAt int
	piped  bool
}

// unpost ends the reading of a group's redirections: the state is the one
// after the group again.
func (p *parser) unpost() {
	if p.post.on {
		p.dir, p.dirOK, p.alts, p.since = p.post.dir, p.post.dirOK, p.post.alts, p.post.since
		p.unswap(p.post.swaps)
		if p.post.argsOn {
			p.args = p.post.args
		}
		p.post = postState{}
	}
}

// The kinds of frame.
const (
	kIf    = iota // if … fi: its condition too
	kLoop         // while, until: from the keyword; for, select: from do
	kCase         // case … esac
	kBody         // a function's { … }, or a for's
	kGroup        // { … }: it runs, so its assignments stand
	kSub          // ( … ), $( … ), ` … `: a subshell
	kAndOr        // what follows && or ||, up to the list's end
	kinds
)

// frame is a body being read. Its assignments are recorded in names, in the
// innermost frame that may not run: cond, an index plus one.
type frame struct {
	id   int // the number of the frame among those opened, to tell it from another at the same depth (D120)
	kind int
	head bool // a while or until whose do is still to come
	fn   bool // a function's body: its cd is undone at its end
	cd   bool // a cd ran in it: the directory is unknown at its end
	// A branch's (D111): the folders its branches ended in, the ones that go on
	// after it; bad when one is not known. dir, dirOK and alts are where it
	// started, and for an if, where a branch that is not taken goes on.
	outs    []string
	bad     bool
	dead    bool   // the branch being read ended in exit, return, break or continue
	hasElse bool   // an if with an else
	armOpen bool   // a case arm is being read
	dflt    bool   // a case with a * arm
	iter    bool   // a loop: a break, continue or return read after the folder changed
	loop    bool   // a loop, with a record in results.loops (D116)
	forVar  string   // a for loop whose words are all known: the variable, its words and where its body starts (D125)
	forVals []string
	forAt   int
	// A C-style loop's (D128): the variable its bound is read from, and its
	// value; wrote0 and unknown0 are what was written when the loop began.
	cstyle           bool
	forBound         string
	forBoundVal      string
	wrote0, unknown0 int
	// A compound's (D128): whether it runs in a subshell, after a |, and the
	// arguments, stack and cd - it began with.
	pipedIn bool
	args    []word
	stk     []stkEnt
	old     oldDir
	begin   dstate // where it began, as it was read: a redirection of the whole is placed there
	cond    int
	prev    int // the frame of this kind it hides, as in last
	names   []string

	// A group's: where its assignments start in log, the directory it
	// started in, and whether it is in a pipeline; seq is the number its
	// first assignment would get in results.setAt.
	start int
	seq   int
	gen    int // results.gen when it opened (D122)
	undoAt int // the length of the undo log when it opened
	aq     int // the length of the aliases waiting for a line's end when it opened (D121)
	defs0  int // the length of results.defs when it opened (D128)
	dir   string
	dirOK bool
	alts  []string
	piped bool

	// outer is the list mark when the frame was opened, which is the one of the
	// list it is in again when it closes (D114); an && or || frame has none.
	outer    listMark
	hasOuter bool

	fed    bool // parser.fed and results.stdinShells when it opened (#290)
	shells int
}

// body is a function body being read: where it began, and the directory to
// go back to at its end.
type body struct {
	braces int
	dir    string
	dirOK  bool
	alts   []string
	// The function it is the body of, where its text begins, and the state it
	// began in (D115).
	name  string
	start int
	snap  muteSnap
}

// The states of a case … esac being read.
const (
	caseHead    = iota // the subject, up to in
	casePattern        // a pattern, up to its )
	caseBody           // the commands of a pattern, up to ;; or esac
)

type heredoc struct {
	delim  string
	strip  bool // <<-: leading tabs are not part of a line
	expand bool // the delimiter is unquoted: the body's substitutions run
	// cand is set when the command it is on may be a shell it feeds, whose
	// body is then a script (D122): got is set once the body is read, script
	// its text as the shell gets it, scriptOK when that is known; runs are the
	// shells that read it, found before the body was.
	cand     bool
	got      bool
	script   string
	scriptOK bool
	runs     []shellRun
	ext      bool // its command is a program: it expands the body in its own process (D122)
	// pre: a { … } group's own, whose body is read in the state from before
	// the group, kept here (#198).
	pre   bool
	gen   int // results.gen when its command began (D116)
	dir   string
	dirOK bool
	alts  []string
	since int
}

// word is one shell word, quotes removed and what can be expanded expanded.
type word struct {
	raw     string // as written
	text    string
	dynamic bool // holds an expansion stele cannot resolve
	glob    bool // holds an unquoted * ? or [, written or from an unquoted expansion
	// pat is text as a glob matches it, each quotable character written
	// quoted as its mark; "" when none was (#211). quoted holds their
	// indexes in text while the word is read. blind is set when stele
	// cannot write the glob: an unquoted expansion wrote a backslash, which
	// bash's glob reads as an escape, or on Windows a backslash was quoted,
	// a character to bash's glob but a separator to Git Bash's file calls.
	pat    string
	quoted []int
	blind  bool
	// split is set when an unquoted expansion holds a space, tab or
	// newline, or the command names IFS: bash splits the word in fields
	// stele does not follow (#224). As an assignment, which bash does not
	// split, the word is kept; as a path it is unknown.
	split   bool
	procsub bool   // <(…) or >(…): a file descriptor, not a file
	inner   string // what is between the parentheses of a procsub
	// isArray is set for NAME=(…), elems its words. listed is set when the
	// word holds "${A[@]}" of several elements, list them (D128).
	isArray bool
	elems   []word
	listed  bool
	list    []string
	assign  string // NAME, when the word is NAME=value, NAME+=value or NAME[i]=value
	value   string // the value, when assign is set and partial is not
	partial bool   // NAME+= or NAME[i]=: NAME keeps part of what it held
	// deps are the known variables, in a loop, whose value the word holds: read
	// when the word is used as a path or a value (D116).
	deps []string
	// lit are the unquoted ~ : { } and , the word wrote itself, while it is read
	// (D117). braced is set when bash expands braces in it: alts are the words it
	// stands for, as written (none when they are all empty), and the word itself
	// stays as it is, for where bash does not expand braces: an assignment.
	lit    []lit
	braced bool
	alts   []word
	// dyn are the raw ranges of the expansions stele cannot read, while braces are read.
	dyn    [][2]int
	nameAt []int // where a { follows an unbraced variable name: text indexes
	// tilde is set when the word starts with a ~ stele cannot place: ~user, ~N, or
	// ~+ with the folder not known. Used as a path, it is Over.
	tilde bool
	// synth is set for a word read from an env -S string, not from the command's text (D119).
	synth bool
	// param is set when the word holds a positional parameter ($1, $@, ${10}) whose
	// value stele does not know: used as a write target, a command or a script, it
	// is a write stele did not see, so the read asks (D120).
	param bool
	idx   int // PowerShell: 1 + the index of the token a formatter's word came from (D127)
	// sub is set when the word holds the output of a command, $(…) or `…`, or a
	// variable `read` set, whose value stele does not know: used as the target of
	// a command that writes, it asks (D127).
	sub bool
}

// plain reports whether the word is written as its text: no quote, no
// expansion. Only a plain word can be a keyword.
func (w word) plain() bool { return w.raw == w.text && !w.dynamic }

// quotable are the characters a glob's matcher may read as special. In a
// glob's pattern a quoted one is written as its mark, the byte one past its
// index here: a quoted * ? [ or ] matches itself, and in a set a quoted ] closes
// nothing, ! or ^ negates nothing and - makes no range, as in bash (#211).
const quotable = "*?[]\\!^-"

// unmark is the character the byte m marks, or 0 if it marks none.
func unmark(m byte) byte {
	if m >= 1 && int(m) <= len(quotable) {
		return quotable[m-1]
	}
	return 0
}

// hasMarks reports whether s holds a byte that is a mark.
func hasMarks(s string) bool {
	for i := 0; i < len(s); i++ {
		if unmark(s[i]) != 0 {
			return true
		}
	}
	return false
}

// literal is s with each mark written as the character it marks.
func literal(s string) string {
	if !hasMarks(s) {
		return s
	}
	b := []byte(s)
	for i, c := range b {
		if u := unmark(c); u != 0 {
			b[i] = u
		}
	}
	return string(b)
}

// marked is s with each of the characters in set written as its mark.
func marked(s, set string) string {
	b := []byte(s)
	for i, c := range b {
		if strings.IndexByte(set, c) >= 0 {
			b[i] = byte(strings.IndexByte(quotable, c) + 1)
		}
	}
	return string(b)
}

// quote records the quotable characters b holds from n on as quoted. In a
// path stele writes for one Git Bash writes with slashes, the home or the
// directory on Windows, a backslash separates: stand is set for it.
func (w *word) quote(b *strings.Builder, n int, stand bool) {
	s := b.String()
	for i := n; i < len(s); i++ {
		if strings.IndexByte(quotable, s[i]) >= 0 && (!stand || s[i] != '\\') {
			w.quoted = append(w.quoted, i)
		}
	}
}

// expanded writes v, a variable's value, to b. Quoted, its characters match
// themselves in a glob; unquoted, bash globs its * ? and [, reads a
// backslash as an escape, unless stand is set as for quote, and splits the
// word on IFS: split is set when bash may split v (parser.splits).
func (w *word) expanded(b *strings.Builder, v string, quoted, stand, split bool) {
	n := b.Len()
	b.WriteString(v)
	switch {
	case quoted:
		w.quote(b, n, stand)
	default:
		if split {
			w.split = true
		}
		if strings.ContainsAny(v, "*?[") {
			w.glob = true
		}
		if !stand && strings.IndexByte(v, '\\') >= 0 {
			w.blind = true
		}
	}
}

// pattern is w's glob as glob matches it: its text, with the characters
// written quoted as their marks. ok is false when stele cannot write it: w is
// blind, its text holds a byte that is a mark, or the text was cut other than
// at its start, so the marks no longer line up.
func (w word) pattern() (string, bool) {
	if w.blind || w.split {
		return "", false
	}
	if w.pat == "" {
		return w.text, !hasMarks(w.text)
	}
	// An option's value, as --target-directory=x, is the end of the word.
	n := len(w.pat) - len(w.text)
	if n < 0 || literal(w.pat[n:]) != w.text {
		return "", false
	}
	return w.pat[n:], true
}

type tokKind int

const (
	tEOF tokKind = iota
	tWord
	tOp    // ; & && || | |& ;; newline ( ) ((
	tRedir // a redirection with its fd and target word
)

type token struct {
	kind    tokKind
	op      string
	fd      string
	w       word
	hasWord bool
	hd      *heredoc // the heredoc of a << or <<-
}

// command is one simple command being read.
type command struct {
	words   []word
	redirs  []token
	assigns int // how many words start it that are assignments
}

// reset empties c, keeping its arrays for the next command.
func (c *command) reset() {
	c.words, c.redirs, c.assigns = c.words[:0], c.redirs[:0], 0
}

// add appends a word.
func (c *command) add(w word) {
	if w.assign != "" && c.assigns == len(c.words) {
		c.assigns++
	}
	c.words = append(c.words, w)
}

// keywords may stand before a command; they are not its name.
var keywords = map[string]bool{
	"!": true, "if": true, "then": true, "else": true, "elif": true, "fi": true,
	"do": true, "done": true, "while": true, "until": true, "time": true, "esac": true,
}

// list reads commands until the end, or until term (")") closes them.
func (p *parser) list(term string) {
	p.res.lists++
	savedMk := p.mk
	defer func() { // after the frames the list opened are closed
		p.res.lists--
		p.mk = savedMk
	}()
	p.depth++
	base := len(p.frames) // the frames this list opens are above it
	defer func() {
		p.depth--
		for len(p.frames) > base {
			p.pop()
		}
	}()
	if p.depth > maxDepth {
		p.err = true
		p.res.over = true // what follows is not read
		return
	}
	p.markList()
	var c command
	savedCmd := p.cmd
	p.cmd = &c
	defer func() { p.cmd = savedCmd }()
	var cases []int // the case … esac open in this list, innermost last
	// cont: the last token was |, |&, && or ||, which a newline doesn't end.
	prevPipe, fnName, cont := false, false, false
	p.prevPipe = false // a pipe before the list is not one before what it holds
	var pipeIn input   // what the command before the | wrote (#290)
	finish := func(inPipe bool) {
		p.in = p.stdin(&c, prevPipe, pipeIn)
		p.finish(&c, inPipe)
	}
	afterDef := false // the token is the first after a function's definition
	saved := p.post
	p.post.on = false
	defer func() {
		p.unpost()
		p.post = saved
	}()
	lineEnd := false // the last token ended a line bash reads (D121)
	for !p.err {
		if lineEnd {
			lineEnd = false
			if p.aliasLine() {
				p.armAliases() // what the line defined is in effect on the next
			}
		}
		p.prevPipe = prevPipe // a $(…) in the next word reads the pipe's input too (#290)
		t := p.next()
		if p.err {
			return // the command being read is dropped
		}
		n := len(cases)
		if t.kind == tOp && t.op == "\n" && cont {
			continue
		}
		prevCont := cont
		cont = t.kind == tOp && (t.op == "|" || t.op == "|&" || t.op == "&&" || t.op == "||")
		lineEnd = t.kind == tOp && t.op == "\n"
		if t.kind != tRedir {
			p.unpost()
			p.cgenOn = false
			p.closedShell = false
			p.prevPipe = prevPipe
			p.groupEnd(t)
			afterDef = p.defEnd
			p.defEnd = false
		}
		// A list starts at its first word, redirection or (: a & after it puts
		// the state back to here (D114).
		if !prevCont && len(c.words) == 0 && len(c.redirs) == 0 && !p.post.on && !p.funcNext && !p.forNext &&
			p.ended == nil && p.forHead == nil && // the log they are put back from is kept (D128)
			(t.kind == tWord || t.kind == tRedir || t.kind == tOp && (t.op == "(" || t.op == "((")) {
			p.markList()
		}
		switch t.kind {
		case tEOF:
			finish(prevPipe)
			return
		case tWord:
			if !t.w.plain() || t.w.text != "{" {
				p.forNext = false
			}
			// for ((…)) do, for NAME do: the head ends at do or {.
			if t.w.plain() && (t.w.text == "do" || t.w.text == "{") && c.assigns == 0 && forHead(c.words) {
				finish(prevPipe)
				prevPipe = false
			}
			if n > 0 && cases[n-1] != caseBody {
				// The subject or a pattern: not a command.
				switch {
				case !t.w.plain():
				case cases[n-1] == caseHead && t.w.text == "in":
					cases[n-1] = casePattern
				case cases[n-1] == casePattern && t.w.text == "*":
					if at := p.last[kCase]; at > base {
						p.frames[at-1].dflt = true
					}
				case cases[n-1] == casePattern && t.w.text == "esac":
					cases = cases[:n-1]
					p.closeCompound(p.last[kCase], base)
				}
				continue
			}
			if fnName {
				fnName = false // function NAME
				p.res.defines(t.w.text)
				p.defName = t.w.text
				continue
			}
			if len(c.words) == 0 && t.w.plain() {
				switch t.w.text {
				case "case":
					p.funcNext = false
					cases = append(cases, caseHead)
					p.push(kCase)
					prevPipe = false // the pipe is the compound's, not of what it holds (D128)
					continue
				case "esac":
					if n > 0 {
						cases = cases[:n-1]
					}
					p.closeCompound(p.last[kCase], base)
					continue
				case "function":
					p.funcNext, fnName = true, true
					continue
				case "{":
					switch {
					case p.funcNext:
						p.bodies = append(p.bodies, body{braces: p.braces, dir: p.dir, dirOK: p.dirOK, alts: p.alts,
							name: p.defName, start: p.i, snap: p.muteStart()})
						p.funcNext = false
						p.push(kBody)
						p.frames[len(p.frames)-1].fn = true
					case p.forNext:
						p.forNext = false
						if pe := p.forPend; pe != nil && pe.cstyle {
							p.forget(pe.name) // read once: a write through the variable asks (D128)
							p.setDyn(lostVar+pe.name, true)
						}
						p.forPend, p.forHead = nil, nil // for X in …; { …; }: read once, as before
						p.unrolledOnly()
						p.push(kBody)
						p.openLoop()
					default:
						p.push(kGroup)
						g := &p.frames[len(p.frames)-1]
						g.start, g.dir, g.dirOK, g.alts, g.piped = len(p.log), p.dir, p.dirOK, p.alts, prevPipe
						g.seq = p.res.seq + 1
					}
					prevPipe = false
					p.braces++
					continue
				case "}":
					p.braces--
					var closed *body
					if b := len(p.bodies); b > 0 && p.bodies[b-1].braces == p.braces {
						bd := p.bodies[b-1]
						closed = &bd
						p.dir, p.dirOK, p.alts = bd.dir, bd.dirOK, bd.alts
						p.bodies = p.bodies[:b-1]
					}
					at := max(p.last[kGroup], p.last[kBody])
					if at > base && p.frames[at-1].kind == kGroup {
						g := p.frames[at-1]
						p.closeTo(at, base)
						if !g.piped { // else undone as it closed
							p.ended = &g
						}
						p.readAtStart(&g)
					} else {
						p.closeTo(at, base)
					}
					if closed != nil {
						p.endBody(*closed) // after the frames it closes
					}
					continue
				case "[[":
					p.funcNext = false
					p.skipWords("]]")
					continue
				}
				if keywords[t.w.text] {
					switch t.w.text {
					case "time":
						p.skipTimeOptions()
					case "if":
						p.push(kIf)
						prevPipe = false
					case "while", "until":
						p.push(kLoop)
						p.frames[len(p.frames)-1].head = true
						prevPipe = false
					case "do":
						if l := len(p.frames); l > base && p.frames[l-1].kind == kLoop && p.frames[l-1].head {
							p.frames[l-1].head = false
						} else {
							h := p.forHead
							p.forHead = nil
							p.push(kLoop) // for, select
							if h != nil {
								f := &p.frames[len(p.frames)-1]
								f.undoAt, f.pipedIn = h.undoAt, h.piped
								p.fed = p.fed || h.piped
							}
							p.forDo()
						}
					case "done":
						p.forEach(p.last[kLoop], base)
						p.closeCompound(p.last[kLoop], base)
					case "fi":
						p.closeCompound(p.last[kIf], base)
					case "then":
						p.thenAt(p.last[kIf], base)
					case "else", "elif":
						p.branch(p.last[kIf], base, t.w.text == "else")
					}
					continue
				}
			}
			p.funcNext = false
			if t.w.braced && !(t.w.assign != "" && c.assigns == len(c.words)) {
				// bash expands the braces into words, but not those of an assignment
				// that comes before the command (D117).
				for _, a := range t.w.alts {
					c.add(a)
				}
				continue
			}
			if p.aliasWord(t.w, &c) {
				continue // an alias was written in its place (D121)
			}
			if n := nameLen(t.w.raw); n > 0 && len(c.words) == c.assigns && n < len(t.w.raw) && t.w.raw[n] == '[' && !strings.Contains(t.w.raw[n:], "]") {
				p.loseArray(t.w.raw[:n], false, true) // A[ 1 ]=x: spaces in a subscript, not read (D128)
			}
			c.add(t.w)
		case tRedir:
			if p.closedShell && feeds(t) {
				p.unreadScript() // { bash; } <<E: the compound's shell reads it (#290)
			}
			if p.post.on {
				p.redirEach(t) // now, from the directory the group began in
				continue
			}
			if p.defEnd && strings.Contains(t.op, ">") && !dupOrNull(t) && !(t.w.plain() && absPath(t.w.text)) {
				// f() { …; } > $X/log opens the file at each call, in the folder and
				// with the variables of the call: not known here (D115).
				p.res.over = true
			}
			c.redirs = append(c.redirs, t)
		case tOp:
			if n > 0 {
				switch st := cases[n-1]; {
				case st == casePattern && t.op == ")":
					cases[n-1] = caseBody
					if at := p.last[kCase]; at > base {
						p.frames[at-1].armOpen = true
					}
					c.reset()
					continue
				case st == casePattern && (t.op == "(" || t.op == "|" || t.op == "\n"):
					continue // (a|b): parts of the pattern
				case st == caseBody && (t.op == ";;" || t.op == ";&" || t.op == ";;&"):
					finish(prevPipe)
					prevPipe = false
					cases[n-1] = casePattern
					p.afterOp(";")
					p.fallsInto(t.op, p.last[kCase], base)
					continue
				case st == caseHead:
					continue
				}
			}
			switch t.op {
			case "(":
				var fnBody bool // a function's body in a subshell
				var fnSnap muteSnap
				var fnStart int
				switch {
				case p.arrayStart(&c):
					elems := p.array()
					w := &c.words[len(c.words)-1]
					w.dynamic, w.isArray, w.elems = true, true, elems
					continue
				case len(c.words) > 0:
					// NAME(): a function definition.
					p.res.defines(c.words[len(c.words)-1].text)
					p.defName = c.words[len(c.words)-1].text
					if q := p.next(); q.kind != tOp || q.op != ")" {
						p.err = true
						return
					}
					c.reset()
					p.funcNext = true
					continue
				case p.funcNext:
					// function NAME(), or a function's body in a subshell.
					p.skipBlanks()
					if p.has(")") {
						p.i++
						continue
					}
					p.funcNext = false
					fnBody, fnSnap, fnStart = true, p.muteStart(), p.i
				}
				dir, ok, alts, flow, stk, args := p.dir, p.dirOK, p.alts, p.flow, p.stk, p.args
				p.flow = cdFlow{}
				undoAt := len(p.res.undo)
				p.push(kSub)
				p.list(")")
				p.subTraps(undoAt)
				p.pop()
				if !fnBody { // a function body is rolled back by muteEnd
					p.res.rollback(undoAt) // a subshell's variables and functions are its own (D115)
				}
				p.dir, p.dirOK, p.alts, p.flow, p.stk, p.args = dir, ok, alts, flow, stk, args // a subshell's cd and shift stay in it
				if fnBody {
					// f() ( … ): read where it is called, not here (D115).
					found := !p.err && p.i > fnStart && p.src[p.i-1] == ')'
					text := ""
					if found {
						text = p.src[fnStart : p.i-1]
					}
					p.muteEnd(fnSnap, p.defName, text, true, found)
					p.defEnd = true
				}
			case "((":
				p.funcNext = false
				start := p.i
				p.skipArith(false)
				if c.assigns == 0 && len(c.words) == 1 && forHead(c.words) {
					// for ((…)): what follows is its body.
					if !p.err && p.i-2 >= start {
						h := joinLines(p.src[start : p.i-2])
						p.cfor = &h
					}
					finish(prevPipe)
					prevPipe = false
				}
			case ")":
				if term == ")" {
					finish(prevPipe)
					return
				}
				c.reset() // a case pattern, such as a)
			case ";;", ";&", ";;&":
				// Outside a case's arm this is a syntax error: bash runs nothing
				// of the line, and stele does not read it as two commands (D117).
				// Commands of lines before it ran, and the ones of its own line that
				// were read are asked for, as it is not known which ran.
				p.res.over = true
				p.err = true
				return
			default:
				pipe := t.op == "|" || t.op == "|&"
				if pipe && afterDef {
					p.dropDef() // f() { …; } | cat: it was defined in a subshell
				}
				p.in = p.stdin(&c, prevPipe, pipeIn)
				if pipe {
					pipeIn = p.output(&c, p.in)
				}
				p.finish(&c, prevPipe || pipe || t.op == "&")
				prevPipe = pipe
				l := len(p.frames)
				top := l > base && p.frames[l-1].kind == kAndOr
				p.flow.chain(t.op, l)
				switch {
				case t.op == "&&" || t.op == "||":
					if !top {
						p.push(kAndOr)
						a := &p.frames[len(p.frames)-1]
						a.dir, a.dirOK, a.alts = p.dir, p.dirOK, p.alts // where the cd, if any, starts
					}
				case top && (t.op == ";" || t.op == "&" || t.op == "\n"):
					p.pop() // the list ends
				}
				p.afterOp(t.op)
				if t.op == "&" {
					p.background() // the list before it ran in a subshell (D114)
				}
			}
		}
	}
}

// declarations are the builtins whose arguments may be arrays.
var declarations = map[string]bool{
	"alias": true, "declare": true, "eval": true, "export": true,
	"let": true, "local": true, "readonly": true, "typeset": true,
}

// arrayStart reports whether the ( just read opens an array: it touches c's
// last word, which is NAME= or the like, and that word stands where an
// assignment can. Anywhere else bash calls it a syntax error.
func (p *parser) arrayStart(c *command) bool {
	last := len(c.words) - 1
	if last < 0 {
		return false
	}
	j := p.i - 2 // the byte before the (, line continuations left out
	for j > 0 && p.src[j-1] == '\\' && p.src[j] == '\n' {
		j -= 2
	}
	if j < 0 || p.src[j] != '=' {
		return false
	}
	if end, _ := assignEnd(c.words[last].raw); end == 0 || end != len(c.words[last].raw)-1 {
		return false
	}
	if c.assigns >= last {
		return true
	}
	first := c.words[c.assigns]
	return first.plain() && declarations[first.text]
}

// array reads the elements of NAME=(…), after the opening paren, up to its
// closing one. Reading a word runs its substitutions; only words may stand
// there.
func (p *parser) array() (elems []word) {
	for !p.err {
		switch t := p.next(); {
		case t.kind == tWord:
			elems = append(elems, t.w)
		case t.kind == tOp && t.op == "\n":
		case t.kind == tOp && t.op == ")":
			return elems
		default:
			p.err = true
		}
	}
	return elems
}

// skipTimeOptions skips what the time keyword takes: one -p, then one --.
// Anything else after it is the command, even a word starting with -.
func (p *parser) skipTimeOptions() {
	for _, opt := range []string{"-p", "--"} {
		p.skipBlanks()
		a := p.ahead(2)
		if !a.has(opt) {
			continue
		}
		end := a.end[1]
		for strings.HasPrefix(p.src[end:], "\\\n") {
			end += 2
		}
		if end == len(p.src) || strings.IndexByte(" \t\r\n;&|()<>", p.src[end]) >= 0 {
			p.i = end
		}
	}
}

// skipWords reads tokens up to a plain word end: [[ … ]], whose < and >
// compare.
func (p *parser) skipWords(end string) {
	for !p.err {
		t := p.next()
		if t.kind == tEOF || t.kind == tWord && t.w.plain() && t.w.text == end {
			return
		}
	}
}

// skipArith skips an arithmetic command after its "((", up to "))". The
// variables it assigns are unknown from then on. bash reads $((…)) whole
// first, leaving its line continuations out, so one may split its )); in
// ((…)) it looks for the second ) at once, and one does not.
func (p *parser) skipArith(dollar bool) {
	depth, start := 0, p.i
	for p.i < len(p.src) {
		switch p.src[p.i] {
		case '(':
			depth++
		case ')':
			end := -1
			switch {
			case depth != 0:
			case dollar:
				if a := p.ahead(2); a.has("))") {
					end = a.end[1]
				}
			case p.has("))"):
				end = p.i + 2
			}
			if end >= 0 {
				p.arith(joinLines(p.src[start:p.i]))
				p.i = end
				return
			}
			depth--
		}
		p.i++
	}
	p.err = true
}

// next returns the next token.
func (p *parser) next() token {
	for {
		p.skipBlanks()
		if p.i >= len(p.src) {
			return token{kind: tEOF}
		}
		c := p.src[p.i]
		switch c {
		case '#':
			for p.i < len(p.src) && p.src[p.i] != '\n' {
				p.i++
			}
			continue
		case '\n':
			p.i++
			p.readHeredocs()
			return token{kind: tOp, op: "\n"}
		case ';':
			return p.op(";;&", ";;", ";&", ";")
		case '&':
			if p.ahead(2).has("&>") {
				return p.redirect("")
			}
			return p.op("&&", "&")
		case '|':
			return p.op("||", "|&", "|")
		case '(':
			return p.op("((", "(")
		case ')':
			return p.op(")")
		case '<', '>':
			if a := p.ahead(2); a.has("<(") || a.has(">(") {
				p.i = a.end[1]
				start := p.i
				fed := p.fed
				p.fed = fed || a.has(">(") // >(sh) reads what is written into it (#290)
				p.sub()
				p.fed = fed
				return token{kind: tWord, w: word{dynamic: true, procsub: true, inner: p.src[start:max(start, p.i-1)]}}
			}
			return p.redirect("")
		}
		w := p.readWord()
		if p.err {
			return token{kind: tEOF}
		}
		if digits(w.raw) && p.i < len(p.src) && (p.src[p.i] == '<' || p.src[p.i] == '>') {
			return p.redirect(w.text)
		}
		return token{kind: tWord, w: w}
	}
}

// skipBlanks skips spaces, tabs, carriage returns and line continuations.
func (p *parser) skipBlanks() {
	for p.i < len(p.src) {
		switch {
		case p.src[p.i] == ' ' || p.src[p.i] == '\t' || p.src[p.i] == '\r':
			p.i++
		case p.has("\\\n"):
			p.i += 2
		default:
			return
		}
	}
}

func (p *parser) has(s string) bool { return strings.HasPrefix(p.src[p.i:], s) }

// lookahead is the next bytes of the input with the line continuations
// between them left out, as bash leaves them out before it reads an operator
// (#197): >\<newline>> is >>. end[k] is where byte k ends in the input.
type lookahead struct {
	b   [3]byte
	end [3]int
	n   int
}

// ahead reads up to n bytes, at most 3, from p.i.
func (p *parser) ahead(n int) (a lookahead) {
	for j := p.i; a.n < n && j < len(p.src); {
		if a.n > 0 && strings.HasPrefix(p.src[j:], "\\\n") {
			j += 2
			p.res.conts += 2
			continue
		}
		a.b[a.n] = p.src[j]
		j++
		a.end[a.n] = j
		a.n++
	}
	return a
}

// has reports whether the bytes read start with s.
func (a lookahead) has(s string) bool { return len(s) <= a.n && string(a.b[:len(s)]) == s }

// op returns the first of ops that the input starts with.
func (p *parser) op(ops ...string) token {
	a := p.ahead(3)
	for _, o := range ops {
		if a.has(o) {
			p.i = a.end[len(o)-1]
			return token{kind: tOp, op: o}
		}
	}
	return token{kind: tEOF} // not reached: the caller saw ops' first byte
}

// redirect reads a redirection operator and its word, after an fd if any.
func (p *parser) redirect(fd string) token {
	t := token{kind: tRedir, fd: fd}
	a := p.ahead(3)
	for _, o := range []string{"&>>", "&>", ">>", ">|", ">&", "<<<", "<<-", "<<", "<>", "<&", ">", "<"} {
		if a.has(o) {
			t.op = o
			p.i = a.end[len(o)-1]
			break
		}
	}
	p.skipBlanks()
	if p.i >= len(p.src) || strings.IndexByte(" \t\n;&|()<>", p.src[p.i]) >= 0 {
		return t // no word: nothing to write
	}
	t.w, t.hasWord = p.readWord(), true
	if t.w.braced && strings.Contains(t.op, ">") {
		// A redirection to several words is an ambiguous redirect, which runs
		// nothing; stele asks rather than guess (D117).
		p.res.over = true
		t.w.dynamic = true
	}
	if t.op == "<<" || t.op == "<<-" {
		// The delimiter is not expanded: <<$X ends at a line $X, and is
		// unquoted.
		delim, quoted := t.w.raw, strings.ContainsAny(t.w.raw, `'"\`)
		if quoted {
			delim = unquoteDelim(t.w.raw)
			if strings.Contains(t.w.raw, "$'") {
				delim = t.w.text
			}
			if t.w.dynamic && strings.Contains(t.w.raw, "$'") {
				// $'…' with an escape stele cannot decode: where the
				// heredoc ends is not known, nor what runs after it.
				p.res.unknown++
				p.err = true
			}
		}
		h := &heredoc{delim: delim, strip: t.op == "<<-", expand: !quoted, cand: p.mayFeed() || p.pipedCat(),
			pre: p.post.on, gen: p.res.gen, dir: p.dir, dirOK: p.dirOK, alts: p.alts, since: p.since, ext: p.extCmd()}
		switch {
		case p.post.on:
			h.gen = p.post.gen // a group's heredoc is expanded where the group begins (D122)
		case p.cgenOn:
			h.gen = p.cgen // and a compound's
		}
		p.heredocs = append(p.heredocs, h)
		t.hd = h
	}
	return t
}

// unquoteDelim is a heredoc's delimiter as written with its quotes removed and
// nothing expanded: <<"$X" ends at a line $X (D117).
func unquoteDelim(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; c {
		case '\\':
			if i+1 < len(raw) {
				i++
				b.WriteByte(raw[i])
			}
		case '\'':
			j := strings.IndexByte(raw[i+1:], '\'')
			if j < 0 {
				j = len(raw) - i - 1
			}
			b.WriteString(raw[i+1 : i+1+j])
			i += j + 1
		case '"':
			for i++; i < len(raw) && raw[i] != '"'; i++ {
				if raw[i] == '\\' && i+1 < len(raw) && strings.IndexByte("$`\"\\", raw[i+1]) >= 0 {
					i++
				}
				b.WriteByte(raw[i])
			}
		case '$':
			if i+1 < len(raw) && raw[i+1] == '"' { // $"…" is "…"
				continue
			}
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// readHeredocs reads the bodies of the heredocs pending at a newline. A body
// is text, not commands; but when its delimiter is unquoted, its $(…) and
// backticks run, so they are read for targets, and a backslash-newline
// joins two lines into one, which may be the delimiter.
func (p *parser) readHeredocs() {
	pending := p.heredocs
	p.heredocs = nil
	dir, ok, alts, since := p.dir, p.dirOK, p.alts, p.since
	defer func() { p.dir, p.dirOK, p.alts, p.since = dir, ok, alts, since }()
	gen := p.res.gen
	for _, h := range pending {
		// A heredoc of a group's own is read in the state from before the
		// group (#198). One of a command is read in the folder where the command
		// began, not where the line ends: bash expands it when the command runs
		// (D116, #204). The variables are those of the end of the line, so when
		// one changed since, its targets are not known and it asks.
		p.dir, p.dirOK, p.alts, p.since = h.dir, h.dirOK, h.alts, h.since
		var snap dropSnap
		// A group's own is read where the group began: a variable that changed
		// since is not what it was, as for a command's (D122).
		drop := h.expand && h.gen != gen
		if drop {
			snap = p.dropStart()
		}
		var body strings.Builder // the text a shell it feeds reads (D122)
		undoAt := len(p.res.undo)
		p.hdExt = h.ext
		for p.i < len(p.src) && !p.err {
			end := bodyLineEnd(p.src, p.i, h.expand)
			line := p.src[p.i:end]
			if h.expand {
				line = joinLines(line)
			}
			line = strings.TrimSuffix(line, "\r")
			if h.strip {
				line = strings.TrimLeft(line, "\t")
			}
			if line == h.delim {
				p.i = min(end+1, len(p.src))
				break
			}
			if h.cand {
				body.WriteString(line)
				body.WriteByte('\n')
			}
			if h.expand {
				p.substitutions(end)
				// A substitution may have run past this line: go on from
				// the end of the line it stopped in.
				end = bodyLineEnd(p.src, max(p.i, end), true)
			}
			p.i = min(end+1, len(p.src))
		}
		if drop {
			p.dropEnd(snap)
		}
		if h.ext {
			p.res.rollback(undoAt) // a program's own process made them
			p.hdExt = false
		}
		if h.cand {
			h.got = true
			if !p.err {
				h.script, h.scriptOK = body.String(), true
				if drop {
					// the variables are not what they were: but a body with
					// nothing to expand is the same in any state
					h.scriptOK = false
					if !strings.ContainsAny(h.script, "$`") {
						h.script, h.scriptOK = p.bodyScript(h.script)
					}
				} else if h.expand {
					h.script, h.scriptOK = p.bodyScript(h.script)
				}
			}
			for _, r := range h.runs {
				p.runBody(h, r)
			}
			h.runs = nil
		}
	}
}

// lineEnd is the index of the newline ending the line at i, or len(s).
func lineEnd(s string, i int) int {
	if i >= len(s) {
		return len(s)
	}
	if n := strings.IndexByte(s[i:], '\n'); n >= 0 {
		return i + n
	}
	return len(s)
}

// bodyLineEnd is lineEnd for a heredoc's body. When joined, a
// backslash-newline continues the line, though not the newline after an
// escaped backslash.
func bodyLineEnd(s string, i int, joined bool) int {
	if !joined {
		return lineEnd(s, i)
	}
	for ; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '\n':
			return i
		}
	}
	return len(s)
}

// joinLines leaves out the line continuations in s, as bash does: each
// backslash-newline, but not the newline after an escaped backslash.
func joinLines(s string) string {
	if !strings.Contains(s, "\\\n") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			if s[i+1] != '\n' {
				b.WriteString(s[i : i+2])
			}
			i++
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// substitutions reads the $(…) and backticks of a heredoc line, up to end.
func (p *parser) substitutions(end int) {
	for p.i < end && !p.err {
		switch {
		case p.src[p.i] == '\\':
			p.i += 2
		case p.src[p.i] == '$':
			switch a := p.ahead(3); {
			case a.has("$(("):
				p.i = a.end[2]
				g := p.res.gen
				p.skipArith(true)
				if p.res.gen != g {
					p.bodySet() // $((X=2)): run when the command runs (D122)
				}
			case a.has("$["):
				p.i = a.end[1]
				g := p.res.gen
				start, depth := p.i, 1
				for ; p.i < end && depth > 0; p.i++ {
					switch p.src[p.i] {
					case '[':
						depth++
					case ']':
						depth--
					}
				}
				p.arith(joinLines(p.src[start:p.i]))
				if p.res.gen != g || depth > 0 {
					p.bodySet()
				}
			case a.has("$("):
				p.i = a.end[1]
				p.sub()
			case a.has("${"):
				p.i = a.end[1]
				p.bodyParam(end)
			default:
				p.i++
			}
		case p.src[p.i] == '`':
			var w word
			p.backtick(&w)
		default:
			p.i++
		}
	}
}

// readWord reads one word, removing quotes and expanding what it can.
func (p *parser) readWord() word {
	var w word
	var b strings.Builder
	start := p.i
	// raw is the word as written, but for the line continuations it drops:
	// bash never sees them, so X\<newline>=1 is an assignment and f\<newline>i
	// a keyword. from is where the bytes not yet copied to it start.
	var raw strings.Builder
	from, dropped := start, false
	drop := func() {
		raw.WriteString(p.src[from:p.i])
		p.i += 2
		from, dropped = p.i, true
	}
	for p.i < len(p.src) && !p.err {
		c := p.src[p.i]
		if (c == '<' || c == '>') && p.has(string(c)+"(") && openBrace(w.lit) {
			// <( ) and >( ) inside a brace group: bash runs the substitution and the
			// word is /dev/fd/N, which is no file (D125).
			p.i += 2
			p.sub()
			b.WriteString("/dev/fd/63")
			continue
		}
		if strings.IndexByte(" \t\r\n;&|()<>", c) >= 0 {
			break
		}
		switch c {
		case '\\':
			switch {
			case p.i+1 >= len(p.src):
				p.i++
			case p.src[p.i+1] == '\n':
				drop()
			default:
				b.WriteByte(p.src[p.i+1])
				w.quote(&b, b.Len()-1, false)
				p.i += 2
			}
		case '\'':
			end := strings.IndexByte(p.src[p.i+1:], '\'')
			if end < 0 {
				p.err = true
				break
			}
			n := b.Len()
			b.WriteString(p.src[p.i+1 : p.i+1+end])
			w.quote(&b, n, false)
			p.i += end + 2
		case '"':
			r0, was := p.i-start, w.dynamic
			w.dynamic = false
			p.i++
			p.doubleQuoted(&b, &w, drop)
			if w.dynamic {
				w.dyn = append(w.dyn, [2]int{r0, p.i - start})
			}
			w.dynamic = w.dynamic || was
		case '$':
			unbraced := p.i+1 < len(p.src) && nameStart(p.src[p.i+1])
			r0, was := p.i-start, w.dynamic
			w.dynamic = false
			p.dollar(&b, &w, false, drop)
			if w.dynamic {
				w.dyn = append(w.dyn, [2]int{r0, p.i - start})
			}
			w.dynamic = w.dynamic || was
			if unbraced && p.i < len(p.src) && p.src[p.i] == '{' {
				// $x{a,b} is $xa and $xb: noted for brace expansion (D117).
				w.nameAt = append(w.nameAt, b.Len())
			}
		case '`':
			r0, was := p.i-start, w.dynamic
			w.dynamic = false
			p.backtick(&w)
			if w.dynamic {
				w.dyn = append(w.dyn, [2]int{r0, p.i - start})
			}
			w.dynamic = w.dynamic || was
		case '*', '?', '[':
			w.glob = true
			b.WriteByte(c)
			p.i++
		default:
			if strings.IndexByte(litChars, c) >= 0 {
				w.lit = append(w.lit, lit{b.Len(), p.i - start, c})
			}
			b.WriteByte(c)
			p.i++
		}
	}
	w.raw, w.text = p.src[start:p.i], b.String()
	if dropped {
		raw.WriteString(p.src[from:p.i])
		w.raw = raw.String()
	}
	// Brace expansion comes first, as in bash: the words the braces stand for are
	// finished each as a word of its own (D117).
	if len(w.lit) > 0 {
		if dropped && slices.ContainsFunc(w.lit, func(l lit) bool { return l.c == '{' || l.c == '}' }) {
			p.braceOver(&w) // a line continuation moved the characters: not read
		} else {
			p.expandBraces(&w)
		}
	}
	p.tail(&w)
	return w
}

// openBrace reports whether the unquoted braces a word has written leave a { open.
func openBrace(ls []lit) bool {
	n := 0
	for _, l := range ls {
		switch l.c {
		case '{':
			n++
		case '}':
			n--
		}
	}
	return n > 0
}

// crlfContinued reports whether script holds a backslash before CR LF. Linux's
// bash reads it as an escaped CR; Git Bash's drops a CR before LF, so there
// it continues the line, and may change any word after it: the script is
// not read, and counts as unknown.
func crlfContinued(script string) bool { return strings.Contains(script, "\\\r\n") }

// doubleQuoted reads the inside of "…", after the opening quote. drop drops
// the line continuation at p.i.
func (p *parser) doubleQuoted(b *strings.Builder, w *word, drop func()) {
	n := b.Len() // where the characters not yet recorded as quoted start
	defer func() { w.quote(b, n, false) }()
	for p.i < len(p.src) && !p.err {
		c := p.src[p.i]
		switch c {
		case '"':
			p.i++
			return
		case '\\':
			if p.i+1 < len(p.src) && p.src[p.i+1] == '\n' {
				drop()
				continue
			}
			if p.i+1 < len(p.src) && strings.IndexByte("$`\"\\", p.src[p.i+1]) >= 0 {
				b.WriteByte(p.src[p.i+1])
				p.i += 2
				continue
			}
			b.WriteByte(c)
			p.i++
		case '$':
			w.quote(b, n, false)
			p.dollar(b, w, true, drop) // records what it writes itself
			n = b.Len()
		case '`':
			p.backtick(w)
		default:
			b.WriteByte(c)
			p.i++
		}
	}
	p.err = true // no closing quote
}

// dollar reads an expansion at $. drop drops the line continuation at p.i.
func (p *parser) dollar(b *strings.Builder, w *word, quoted bool, drop func()) {
	p.i++
	for p.has("\\\n") { // $\<newline>X is $X
		drop()
	}
	if p.i >= len(p.src) {
		b.WriteByte('$')
		return
	}
	c := p.src[p.i]
	switch {
	case c == '(':
		if a := p.ahead(2); a.has("((") {
			p.i = a.end[1]
			p.skipArith(true)
		} else {
			p.i++
			start := p.i
			p.sub()
			inner := p.src[start:max(start, p.i-1)]
			if v, ok := p.dirBase(w, inner); ok {
				w.expanded(b, v, quoted, false, p.splitsFor(w, v, quoted)) // dirname or basename of a known word (D127)
				break
			}
			if p.pwdSub(b, w, inner, quoted) {
				break // $(pwd) is $PWD (D127)
			}
			w.sub = w.sub || !benignSub(inner)
			w.dynamic = true
			break
		}
		w.dynamic = true
	case c == '[': // $[ … ], old arithmetic
		depth, start := 0, p.i
		for p.i < len(p.src) {
			switch p.src[p.i] {
			case '[':
				depth++
			case ']':
				depth--
			}
			p.i++
			if depth == 0 {
				break
			}
		}
		if depth != 0 {
			p.err = true
		}
		p.arith(joinLines(p.src[start:p.i]))
		w.dynamic = true
	case c == '{':
		end := strings.IndexByte(p.src[p.i:], '}')
		if end < 0 {
			p.err = true
			return
		}
		if t := p.src[p.i+1 : p.i+end]; patternOp(t) && strings.ContainsAny(t, "'\"\\$`{") {
			if e := p.patternEnd(p.src[p.i+1:]); e >= 0 {
				end = e + 1 // the } of a pattern may be quoted or escaped (D127)
			}
		}
		keep := ""
		if paramCommands(p.src[p.i+1 : p.i+end]) {
			if e, k := p.paramRun(quoted); e >= 0 { // the commands in it run (D128)
				end, keep = e, k
			}
		}
		name := p.src[p.i+1 : p.i+end]
		p.i += end + 1
		// bash leaves out the line continuations here, but in single
		// quotes: with both, which name it assigns is not known.
		unsure := strings.Contains(name, "\\\n") && strings.IndexByte(name, '\'') >= 0
		name = joinLines(name)
		if keep != "" {
			p.expand(b, w, keep, quoted) // ${X:-$(cmd)} with X set is X
		} else if p.arrayRef(b, w, name, quoted) {
			// ${A[@]}, ${A[i]}, ${#A[@]}: read on an array (D128)
		} else if p.paramOp(b, w, name, quoted) {
			// ${v%pat}, ${v/a/b}, ${v:1:2}, ${v^^}, ${#v}: read on a known value (D127)
		} else if p.braced(b, w, name, quoted) {
			// a positional parameter: read as such (D120)
		} else if n := nameLen(name); n == len(name) && name != "" {
			p.expand(b, w, name, quoted)
		} else {
			// ${X=v} and ${X:=v} assign X; ${a[i++]} and ${s:i=1} are
			// arithmetic.
			if n > 0 && (unsure || strings.HasPrefix(name[n:], "=") || strings.HasPrefix(name[n:], ":=")) {
				p.forget(name[:n])
			}
			p.arith(name[n:])
			w.dynamic = true
			if n > 0 {
				p.inputOperator(w, name[:n], name[n:])
			}
			if base := strings.TrimLeft(name, "#!"); p.dyn[base[:nameLen(base)]] && p.asks(base[:nameLen(base)]) {
				w.param = true // an array or a variable stele lost (D128)
			}
		}
	case c == '\'' && !quoted:
		n := b.Len()
		p.ansiC(b, w)
		w.quote(b, n, false)
	case c == '"' && !quoted:
		// $"…" is a string translated by the locale: read as "…", which is what
		// the C locale makes of it (D117).
		p.i++
		p.doubleQuoted(b, w, drop)
	case nameStart(c):
		p.expand(b, w, p.readName(), quoted)
	case c >= '1' && c <= '9':
		p.i++
		p.positional(b, w, int(c-'0'), quoted)
	case c == '@' || c == '*':
		p.i++
		w.dynamic, w.param = true, true // "$@" and $@ as a word of its own are read by expandArgs
	case c == '#':
		p.i++
		p.argCount(b, w)
	case c == '0':
		p.i++
		p.zeroWord(b, w, quoted)
	case strings.IndexByte("?$!-", c) >= 0:
		p.i++
		w.dynamic = true
	default:
		b.WriteByte('$')
	}
}

// readName reads the variable name at p.i, which line continuations may
// split: $X\<newline>Y is $XY.
func (p *parser) readName() string {
	n := nameLen(p.src[p.i:])
	name := p.src[p.i : p.i+n]
	p.i += n
	var b strings.Builder
	for {
		j := p.i
		for strings.HasPrefix(p.src[j:], "\\\n") {
			j += 2
		}
		k := j
		for k < len(p.src) && (nameStart(p.src[k]) || '0' <= p.src[k] && p.src[k] <= '9') {
			k++
		}
		if j == p.i || k == j {
			break // the continuations, if any, are the word's to drop
		}
		p.res.conts += j - p.i
		if b.Len() == 0 {
			b.WriteString(name)
		}
		b.WriteString(p.src[j:k])
		p.i = k
	}
	if b.Len() > 0 {
		return b.String()
	}
	return name
}

// expand writes the value of variable name, from an assignment earlier in
// the command or the environment. quoted is set inside "…".
func (p *parser) expand(b *strings.Builder, w *word, name string, quoted bool) {
	if p.since > 0 && p.res.setAt[name] >= p.since {
		w.dynamic = true // set in the group whose redirection this is
		return
	}
	switch name {
	case "PWD": // where the command has moved to, not where stele runs
		if !p.dirOK || p.dyn[name] {
			if p.missing() {
				p.res.over = true // the folder after a cd that failed (D109)
			}
			w.dynamic = true
			return
		}
		if len(p.alts) > 0 {
			p.res.over = true // one of several folders (D110)
			w.dynamic = true
			return
		}
		v, ok := p.vars[name]
		if !ok {
			if p.dyn[allVars] || p.dyn[sourced] {
				w.dynamic = true
				return
			}
			v = p.dir
		}
		if !p.res.expand(len(v)) {
			w.dynamic = true
			return
		}
		w.expanded(b, v, quoted, windows && !ok, p.splitsFor(w, v, quoted))
		return
	case "OLDPWD":
		w.dynamic = true
		return
	}
	// A variable stele does not know is read all the same: a loop's next pass reads
	// what is set to it later, as one it knows (D116, D120).
	if p.dyn[name] {
		p.dep(w, name)
		w.dynamic = true
		w.param = w.param || p.asks(name)   // a loop variable made of words that ask (D125), or one lost (D128)
		w.sub = w.sub || p.dyn[subVar+name] // set by $(…) or read (D127)
		return
	}
	v, ok := p.vars[name]
	stand := false
	if !ok {
		if p.dyn[allVars] || p.dyn[sourced] && name != "HOME" || p.folded(name) { // set by a source, or by the PowerShell command around this script
			if p.res.sess && p.fold["\x00"] {
				p.res.sessOver |= sessSet // an earlier call may have set it (D104)
			}
			p.dep(w, name)
			w.dynamic = true
			return
		}
		if p.res.grown > maxExpand { // spent: not even looked up
			p.res.over = true
			w.dynamic = true
			return
		}
		if name == "HOME" {
			v = p.homeEnv() // on Windows, where it is not there, what Git Bash makes of it (D124)
		} else {
			v = p.res.bashEnvVar(name)
		}
		ok = v != ""
		// Git Bash writes the home it gets with slashes.
		stand = windows && name == "HOME"
	}
	if !ok {
		p.dep(w, name) // not set, or empty, in the environment
	}
	if !ok || !p.res.expand(len(v)) {
		w.dynamic = true
		return
	}
	p.dep(w, name)
	w.expanded(b, v, quoted, stand, p.splitsFor(w, v, quoted))
}

// splits reports whether bash may split the value v of an unquoted expansion
// into fields: v holds a character of IFS, or IFS is not known. IFS is followed
// as a variable is: an assignment sets it, a subshell, a function's local and a
// prefix assignment put it back, and what stele cannot follow makes it unknown
// (D120). A loop that sets it after an expansion read it asks (D116); where the
// environment may set it, it is not known.
func (p *parser) splitsFor(w *word, v string, quoted bool) bool {
	if p.res.ifs && !quoted {
		p.dep(w, "IFS") // a loop that sets IFS after reading it here is read again (D116)
	}
	return p.splits(v)
}

// splits is splitsFor with no word to note the read in.
func (p *parser) splits(v string) bool {
	r := p.res
	if r.ifsEnv || p.dyn["IFS"] {
		return true
	}
	ifs, ok := p.vars["IFS"]
	if !ok {
		if p.dyn[allVars] || p.dyn[sourced] {
			return true
		}
		ifs = " \t\n"
	}
	return strings.ContainsAny(v, ifs)
}

// ansiC reads $'…', after the $, decoding its escapes as bash 5.2 does
// (#202). An escape whose result is not certain makes w unknown: a NUL, which
// ends the string; a byte past ASCII, which Git Bash may write in another
// character set; \u past ASCII, which depends on the locale; \x, \u or \U
// with no digit, and \c but before a letter.
func (p *parser) ansiC(b *strings.Builder, w *word) {
	p.i++
	for p.i < len(p.src) {
		c := p.src[p.i]
		if c == '\'' {
			p.i++
			return
		}
		if c != '\\' || p.i+1 >= len(p.src) {
			b.WriteByte(c)
			p.i++
			continue
		}
		e := p.src[p.i+1]
		p.i += 2
		if d := strings.IndexByte(`abeEfnrtv\'"?`, e); d >= 0 {
			b.WriteByte("\a\b\x1b\x1b\f\n\r\t\v\\'\"?"[d])
			continue
		}
		v, ok := -1, true
		switch e {
		case '0', '1', '2', '3', '4', '5', '6', '7':
			v = int(e - '0')
			for n := 1; n < 3 && p.i < len(p.src) && '0' <= p.src[p.i] && p.src[p.i] <= '7'; n++ {
				v = v*8 + int(p.src[p.i]-'0')
				p.i++
			}
			v &= 0xff // bash keeps the low byte: \777 is \377
		case 'x':
			v = p.hex(2)
			ok = v >= 0
		case 'u':
			v = p.hex(4)
			ok = v >= 0
		case 'U':
			v = p.hex(8)
			ok = v >= 0
		case 'c':
			if ok = p.i < len(p.src) && letter(p.src[p.i]); ok {
				v = int(p.src[p.i] & 0x1f)
				p.i++
			}
		default: // not an escape: bash keeps the backslash
			b.WriteByte('\\')
			b.WriteByte(e)
			continue
		}
		if !ok || v <= 0 || v >= 0x80 {
			w.dynamic = true
			continue
		}
		b.WriteByte(byte(v))
	}
	p.err = true
}

// hex reads up to n hex digits at p.i, as a number; -1 if there are none.
func (p *parser) hex(n int) int {
	v := -1
	for k := 0; k < n && p.i < len(p.src); k++ {
		c, d := p.src[p.i], 0
		switch {
		case '0' <= c && c <= '9':
			d = int(c - '0')
		case 'a' <= c && c <= 'f':
			d = int(c-'a') + 10
		case 'A' <= c && c <= 'F':
			d = int(c-'A') + 10
		default:
			return v
		}
		v = max(v, 0)*16 + d
		p.i++
	}
	return v
}

// sub reads the commands of $(…), <(…) or >(…), after the opening paren.
// They run in a subshell, so their cd does not change this directory.
func (p *parser) sub() {
	dir, ok, alts, flow, stk, args := p.dir, p.dirOK, p.alts, p.flow, p.stk, p.args
	p.flow = cdFlow{}
	undoAt := len(p.res.undo)
	p.push(kSub)
	p.list(")")
	p.subTraps(undoAt)
	p.pop()
	p.res.rollback(undoAt)                                                         // a subshell's variables and functions are its own (D115)
	p.dir, p.dirOK, p.alts, p.flow, p.stk, p.args = dir, ok, alts, flow, stk, args // and its arguments (D120)
}

// backtick reads `…`: its inside is a command of its own. bash leaves its
// line continuations out before it reads that command, so they are gone even
// from its quotes, comments and heredocs (#197).
func (p *parser) backtick(w *word) {
	var inner strings.Builder
	for j := p.i + 1; j < len(p.src); j++ {
		switch c := p.src[j]; {
		case c == '\\' && j+1 < len(p.src):
			if n := p.src[j+1]; n == '`' || n == '\\' || n == '$' {
				inner.WriteByte(n)
			} else if n != '\n' {
				inner.WriteByte(c)
				inner.WriteByte(n)
			}
			j++
		case c == '`':
			p.i = j + 1
			w.dynamic = true
			w.sub = w.sub || !benignSub(inner.String())
			q := &parser{src: inner.String(), res: p.res, vars: p.vars, dyn: p.dyn, fold: p.fold, dir: p.dir, dirOK: p.dirOK, alts: p.alts, depth: p.depth, since: p.since, args: p.args, zero: p.zero, fed: p.fed || p.prevPipe}
			undoAt := len(p.res.undo)
			q.push(kSub)
			q.list("")
			q.subTraps(undoAt)
			q.pop()
			p.res.rollback(undoAt)
			if q.err {
				p.err = true
			}
			return
		default:
			inner.WriteByte(c)
		}
	}
	p.err = true // no closing backtick
}

// finish acts on a simple command: its redirections, a cd, the files of
// tee, sed -i, perl -i and the like. inPipe is set for a command in a
// pipeline or in the background, whose cd changes nothing here.
func (p *parser) finish(c *command, inPipe bool) {
	defer c.reset()
	if !p.dirOK && len(p.alts) > 0 {
		p.lost() // the folders were lost since the list ended
	}
	if len(p.alts) == 0 {
		p.finishIn(c, inPipe)
		return
	}
	p.finishEach(c, inPipe)
}

// finishIn is finish in the folder p.dir.
func (p *parser) finishIn(c *command, inPipe bool) {
	in := p.in // a function or a trap read here sets it for its own commands (#290)
	defer func() { p.in = in }()
	p.piped = inPipe
	defer func() { p.piped = false }()
	for _, r := range c.redirs {
		p.redirTarget(r)
	}
	pbase := len(p.res.pending)
	if !inPipe {
		p.execTrap(c.words)
	}
	words, wr := p.unwrap(p.expandArrays(c.words)) // "${A[@]}" is the array's words, a wrapper among them (D128)
	defer func() {
		p.putPrefix(wr.saved)
		for _, n := range p.res.pending[pbase:] {
			if p.res.pendingN[n]--; p.res.pendingN[n] <= 0 {
				delete(p.res.pendingN, n)
				delete(p.res.touched, n)
			}
		}
		p.res.pending = p.res.pending[:pbase]
	}()
	wrapped, chdirs := wr.wrapped, wr.chdirs
	words = p.expandArgs(words)
	for len(words) > 0 && words[0].text == "" && !words[0].dynamic && emptyExpansion(words[0].raw) {
		words = words[1:] // an unquoted $X that is empty is no word: the next is the command (D120)
	}
	if len(words) == 0 {
		return
	}
	switch name(words[0]) {
	case "export", "readonly", "declare", "typeset", "local":
		wr.saved = keepNamed(name(words[0]), wr.saved, words[1:]) // it names the variable: what it keeps or sets is not put back (D120)
	}
	if hidesWriter(words[0], words[1:]) {
		p.askHere() // $CMD x.go, "$@", $1: it may be cp, tee or touch (D120)
	}
	if len(wr.chroots) > 0 {
		old := p.res.chroot
		defer func() { p.res.chroot = old }()
		p.res.chroot = p.jail(wr.chroots)
	}
	if wr.external {
		// env, sudo, nohup and the like run the command as a program: a cd, set
		// or export in it is not a builtin of this shell, and moves nothing
		// here, as in a pipeline (D119).
		inPipe = true
	}
	if len(chdirs) > 0 {
		// env -C and sudo -D run the command in another folder (#259). Its
		// redirections, read above, were opened here. What it does is its own
		// process's: a cd in it moves nothing.
		dir, ok, alts := p.dir, p.dirOK, p.alts
		defer func() { p.dir, p.dirOK, p.alts = dir, ok, alts }()
		p.chdirInner(chdirs)
		inPipe = true
	}
	for _, o := range wr.outs {
		p.add(o, Redirect)
	}
	p.useDepsAs(words[0], true) // a command named by a variable, and the options that decide what a command writes (D116)
	for _, a := range words[1:] {
		if strings.HasPrefix(a.text, "-") {
			p.useDeps(a)
		}
	}
	// A command named by a variable, and the options that decide what a command
	// writes, are read (D116).
	p.useDepsAs(words[0], true)
	if !readOnly[name(words[0])] {
		for _, a := range words[1:] {
			if strings.HasPrefix(a.text, "-") || a.text == "" && len(a.deps) > 0 {
				if name(words[0]) == "sort" && len(a.deps) == 0 && !strings.HasPrefix(a.text, "-o") && !strings.HasPrefix(a.text, "--output") {
					continue
				}
				p.useDepsAs(a, true)
			}
		}
	}
	args := words[1:]
	if p.res.fns[name(words[0])] || p.res.fns[words[0].text] {
		p.stk, p.old = nil, oldDir{} // a function may pop, push or cd: the stack and OLDPWD are not known (D113)
		// A call reads the body again here (D115). command and builtin skip
		// functions, as do the others that run a program.
		if fd, ok := p.callable(words[0]); ok && !wrapped {
			if fd != nil && fd.loopID != 0 && fd.ask && slices.ContainsFunc(args, func(a word) bool { return a.dynamic }) {
				fd = &fnDef{lost: true} // a loop's variable passed to a function defined in the loop: what it writes is not read (D120)
			}
			p.callFn(fd, inPipe, args, in.kind != inNone)
			if fd != nil && !fd.positional {
				return
			}
			// The body hands its arguments on ("$@", $1): what it runs on them is
			// the command written, read as well, as a function that shadows cp,
			// sed or tee would hide it.
		}
	}
	if wr.external && shellBuiltins[name(words[0])] {
		return // a program of that name, run by a wrapper: nothing of this shell changes (D119)
	}
	cmd := name(words[0])
	if words[0].dynamic && in.kind != inNone {
		if sh := p.dynShell(words[0], args, in); sh != "" {
			cmd = sh
		}
	}
	switch cmd {
	case "eval", "source", ".":
		// What it runs here reads this command's input (#290).
		fed := p.fed
		p.fed = in.kind != inNone
		defer func() { p.fed = fed }()
	}
	switch cmd {
	case "cd", "pushd":
		if !inPipe {
			p.res.moves++
			p.cd(name(words[0]) == "pushd", args)
			p.moved()
		}
	case "popd":
		if !inPipe {
			p.res.moves++
			p.popd(args)
			p.moved()
		}
	case "dirs":
		if !inPipe && len(args) > 0 {
			p.lost() // dirs -c clears the stack, and the others rotate or print it
		}
	case "exit", "return":
		// A failed cd ends here: what follows runs only if it succeeded (D109).
		// A return outside a function is an error that goes on.
		if name(words[0]) == "return" {
			p.noteReturn() // the body being read again ends there (D115)
		}
		if !inPipe && name(words[0]) == "exit" {
			p.exitHere() // its EXIT trap runs here, in this state (D121)
		}
		if !inPipe && (name(words[0]) == "exit" || len(p.bodies) > 0) {
			p.exits()
			p.leaves(name(words[0]))
		}
	case "break", "continue":
		if !inPipe {
			p.leaves(name(words[0]))
		}
	case "export", "local", "declare", "readonly", "typeset":
		if !wr.external {
			p.declare(name(words[0]), args, wrapped)
		}
	case "unset":
		p.unset(args)
		funcs := slices.ContainsFunc(args, func(a word) bool { return strings.HasPrefix(a.text, "-") && strings.Contains(a.text, "f") })
		for _, a := range args {
			if n := nameLen(a.text); !a.dynamic && n == len(a.text) && n > 0 {
				p.settled(a.text)
				if !funcs && p.certain() && p.dyn[goneArr+a.text] {
					p.setDyn(goneArr+a.text, false) // no array is left of it (D128)
				}
			}
		}
	case "read":
		p.markSub = true // what it reads is not known: a write to it asks (D127)
		p.forget("REPLY")
		p.setVars(args, "adinNptu", "a", true)
		p.markSub = false
		for i, a := range args {
			// -a NAME, -ra NAME or -aNAME fills an array (D128).
			if j := strings.IndexByte(a.text, 'a'); j > 0 && a.text[0] == '-' {
				if name := a.text[j+1:]; name != "" {
					p.goneArray(name)
				} else if i+1 < len(args) {
					p.goneArray(args[i+1].text)
				}
			}
		}
	case "mapfile", "readarray":
		p.markSub = true // as read: the lines of its input
		p.forget("MAPFILE")
		p.setVars(args, "dnOsuCc", "", true)
		p.markSub = false
		p.goneArray("MAPFILE")
		for _, a := range args {
			p.goneArray(a.text) // the operand: an option's number is no name
		}
	case "printf":
		input := false
		for _, a := range args {
			input = input || a.sub
		}
		p.markSub = input // printf -v f '%s' "$(cat n)" (D127)
		p.setVars(args, "v", "v", false)
		p.markSub = false
		if !input && len(args) > 1 && args[0].text == "-v" && !args[1].dynamic {
			// The value is in what it held before, so only the mark of input goes:
			// an array stele lost stays lost (D128).
			if n := args[1].text[:nameLen(args[1].text)]; p.certain() && p.dyn[subVar+n] {
				p.setDyn(subVar+n, false)
			}
		}
	case "wait":
		p.setVars(args, "p", "p", false)
	case "getopts":
		p.markSub = true // OPTARG is the input's: a write to it asks (D128)
		p.forget("OPTARG")
		p.markSub = false
		p.forget("OPTIND")
		if len(args) > 1 {
			p.forgetWord(args[1])
		}
	case "for", "select":
		p.forNext = true // for X in …; { …; } may run its body no time
		// for X in …: X is each word in turn, and the last one after (D125).
		p.forStart(name(words[0]) == "for", args)
	case "let":
		for _, a := range args {
			p.arith(a.raw)
		}
	case "source", ".":
		if !inPipe && p.sourceStdin(c, args) {
			break // . /dev/stdin <<E: the body is read here (D123)
		}
		if len(args) > 0 && args[0].procsub {
			p.sourceProc(args, inPipe) // source <(echo …) (D128)
			break
		}
		p.sourceUnknown(words[0])
		if len(args) > 0 && !args[0].dynamic && stdinFiles[args[0].text] {
			if in.kind == inNone || in.kind == inFed {
				p.res.stdinShells++ // { . /dev/stdin; } <<E
			}
			if in.kind != inNone {
				p.askHere() // curl … | source /dev/stdin: the script is the input (#290)
			}
		}
	case "shift":
		p.shiftArgs(args, inPipe)
	case "set":
		p.errexitArgs(args, inPipe)
		p.setArgs(args, inPipe)
	case "trap":
		// The action runs later, as eval does: one built by an expansion may set
		// IFS (#224). A string stele reads (trapString) is read as it is.
		for _, a := range args {
			p.useDeps(a)
			if _, ok := p.dynTrapText(a); a.dynamic && !ok {
				p.res.ifs, p.res.globDyn = true, true
				p.forget("IFS") // a DEBUG or ERR trap runs between the commands after it (D120)
			} else if strings.Contains(a.text, "IFS") {
				p.forget("IFS")
			}
		}
		p.trapFns(args, inPipe)
	case "alias":
		p.aliasCmd(args, inPipe)
	case "unalias":
		p.unalias(args, inPipe)
	case "shopt":
		p.shoptAliases(args, inPipe)
	case editWord:
		for _, a := range args {
			p.add(a, Tee)
		}
	case "tee":
		for _, a := range operands(args, nil) {
			p.add(a, Tee)
		}
	case "sed":
		p.sed(args)
	case "perl":
		p.perl(args)
	case "rm":
		for _, a := range operands(args, nil) {
			p.add(a, Remove)
		}
	case "mv", "cp", "ln":
		p.copyTo(name(words[0]), args)
	case "truncate":
		for _, a := range operands(args, []string{"-s", "-r"}) {
			p.add(a, Copy)
		}
	case "touch":
		p.touch(args)
	case "mkdir":
		for _, a := range operands(args, []string{"-m", "--mode"}) {
			p.add(a, Create)
		}
	case "git":
		p.gitAdd(args)
	case "bash", "sh", "zsh", "dash", "ksh":
		p.shellOptions(args)
		if i, ok := shellScript(args); ok {
			var rest []word // $0, then the arguments, after the script
			if i+1 < len(args) {
				rest = args[i+1:]
			}
			p.res.childFed = in.kind != inNone // bash -c 'sh' (#290)
			p.nestedShell(args[i], rest)
			p.res.childFed = false
		} else {
			p.shellStdin(args, in)
		}
	case "install":
		p.install(args)
	case "dd":
		p.dd(args)
	case "eval":
		p.eval(args, inPipe)
	default:
		p.formatter(fmtName(words[0]), args) // gofmt -w, prettier --write, black, cargo fmt (D127)
	}
}

// redirTarget adds the file redirection r writes, if any.
func (p *parser) redirTarget(r token) {
	if !r.hasWord {
		return
	}
	if ws, ok := p.listWords(r.w); ok && len(ws) == 1 {
		r.w = ws[0] // > "${A[@]}" of one element (D128)
	}
	switch r.op {
	case ">", ">>", ">|", "<>", "&>", "&>>":
		p.add(r.w, Redirect)
	case ">&":
		if !digits(r.w.text) && r.w.text != "-" {
			p.add(r.w, Redirect)
		}
	}
}

// shellScript finds the command string of bash -c '…' and the like, after
// the shell's options: -c alone or in a cluster such as -lc, and the options
// before or after it, -o and -O taking a word. It returns the string's index
// in args. found is false with no -c, or no string after it: then the shell
// runs a script file, or nothing.
func shellScript(args []word) (i int, found bool) {
	c := false
	for ; i < len(args); i++ {
		a := args[i]
		t := a.text
		switch {
		case a.dynamic || len(t) < 2 || (t[0] != '-' && t[0] != '+'):
			return i, c
		case t == "--":
			return i + 1, c && i+1 < len(args)
		case strings.HasPrefix(t, "--"):
			if t == "--rcfile" || t == "--init-file" {
				i++
			}
		default:
			for j := 1; j < len(t); j++ {
				switch t[j] {
				case 'c':
					c = c || t[0] == '-'
				case 'o', 'O':
					i++
				}
			}
		}
	}
	return 0, false
}

// nestedShell reads the string of bash -c '…' as a command of its own, in a
// new shell: it starts in this directory, and a variable this command set is
// unknown there, since stele does not know whether it was exported. A string
// it cannot read whole counts as unknown. Its depth adds to this one's, so
// shells in shells stop at maxDepth.
func (p *parser) nestedShell(s word, rest []word) {
	p.useDeps(s)
	if s.dynamic || s.glob {
		if text, ok := catHeredoc(s); ok {
			p.nestedScript(text, argsAfter(rest), zeroOf(rest)) // bash -c "$(cat <<'E' … E)" (#290)
			return
		}
		p.res.unknown++
		p.unread(s)
		if wholeSub(s) {
			p.askHere() // bash -c "$(curl …)": the script is a command's output
		}
		return
	}
	p.nestedScript(s.text, argsAfter(rest), zeroOf(rest))
}

// nestedScript reads the script text as a shell of its own: the string of bash
// -c, or what a shell reads from a heredoc (D122).
func (p *parser) nestedScript(text string, args []word, zero *word) {
	dyn := map[string]bool{}
	for k := range p.vars {
		dyn[k] = true
	}
	for k := range p.dyn {
		dyn[k] = true
	}
	if !readBash(p.res, text, p.dir, p.dirOK, p.depth, dyn, p.fold, args, zero) {
		p.res.unknown++
	}
}

// readBash reads script as bash, from dir, adding what it writes to res. It
// reports whether it read the script whole, within the nesting budget. dyn
// are the variables unknown in it; fold, the environment variables a
// PowerShell command set, in lower case, unknown in any case.
func readBash(res *results, script, dir string, dirOK bool, depth int, dyn, fold map[string]bool, args []word, zero *word) bool {
	if !res.reread(len(script)) {
		return false
	}
	if crlfContinued(script) {
		res.over = true // not read
		return false
	}
	res.bashEnv()
	pending, pendingN := res.pending, res.pendingN
	res.pending, res.pendingN = nil, nil // a shell of its own: the prefix assignments are not its variables
	defer func() { res.pending, res.pendingN = pending, pendingN }()
	// A PowerShell command around it that set BASH_ENV, or an environment
	// variable it could not name, as Set-Item "env:$n", or named as no
	// variable is, has set res.ifs (#224): results.fold notes it as the
	// command sets it, not at each read, which costs the variables set times
	// the scripts read.
	res.readIFS(script)
	q := &parser{src: script, res: res, vars: map[string]string{}, dyn: dyn, fold: fold, dir: dir, dirOK: dirOK, depth: depth, args: args, zero: zero, fed: res.childFed}
	res.childFed = false
	q.loopArgs, q.relaxed = loopShifts(script)
	q.top = true
	if q.loopArgs {
		q.args = nil // a loop that shifts reads another argument at each lap (D120)
	}
	// A shell of its own has the functions the command defines in it only if
	// they were exported, which stele does not follow: a call in it is not one
	// of them, and those not called keep the targets they had (D115).
	defs, undoAt := len(res.defs), len(res.undo)
	fns, bodies, fnsAny := res.fns, res.bodies, res.fnsAny
	res.fns, res.bodies, res.fnsAny = nil, nil, false
	// A shell of its own: what it assigns is not this one's (#198).
	setAt := res.setAt
	res.setAt = nil
	st := res.freshAliases() // it has no aliases of this shell, and its own traps
	q.list("")
	q.endTraps(st.sigTraps)
	res.restoreAliases(st)
	res.setAt = setAt
	res.finishFns(defs)
	res.fns, res.bodies, res.fnsAny = fns, bodies, fnsAny
	res.undo = res.undo[:min(undoAt, len(res.undo))]
	return !q.err
}

// eval reads its arguments, joined by spaces, as commands run here: their cd
// and assignments carry on, unless eval is in a pipeline. An argument stele
// cannot know is unknown, as is a string it cannot read whole.
func (p *parser) eval(args []word, inPipe bool) {
	for _, a := range args {
		p.useDeps(a)
	}
	if p.res.nested > maxNested {
		p.res.unknown++ // past the budget of nested scripts: not read
		p.res.over = true
		return
	}
	// The string's length first: it is counted against the budget before
	// it is built, so many copies of a long variable are not joined (#169).
	n := len(args) - 1
	for _, a := range args {
		if a.dynamic || a.glob {
			p.res.unknown++
			p.res.setFnsAny() // it may define or remove a function (D115)
			if !inPipe {
				p.forgetAll() // it may set any variable
				p.args = nil  // and shift or set the arguments (D120)
			}
			for _, x := range args {
				p.unread(x)
			}
			return
		}
		if n <= maxNested {
			n += len(a.text)
		}
	}
	if n <= 0 {
		return
	}
	if !p.res.reread(n) {
		p.res.unknown++
		return
	}
	var b strings.Builder
	b.Grow(n)
	for i, a := range args {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(a.text)
	}
	p.evalBuilt(b.String(), inPipe)
}

// evalText reads the script s as eval does, once its length is charged to the
// budget of nested scripts: the string of a trap or of an alias (D121). It
// reports the parser that read it, nil when it was not read.
func (p *parser) evalText(s string, inPipe bool) *parser {
	if s == "" {
		return nil
	}
	if !p.res.reread(len(s)) {
		p.res.unknown++
		return nil
	}
	return p.evalBuilt(s, inPipe)
}

// evalBuilt reads the script s, already charged, as commands run here: eval's
// own words, joined, and what evalText is given. It returns the parser that
// read it, nil when s was not read.
func (p *parser) evalBuilt(s string, inPipe bool) *parser {
	if crlfContinued(s) {
		p.res.unknown++
		p.res.over = true // not read
		if !inPipe {
			p.forgetAll() // it may set any variable
		}
		return nil
	}
	p.res.readIFS(s)
	q := &parser{src: s, res: p.res, vars: p.vars, dyn: p.dyn, fold: p.fold, dir: p.dir, dirOK: p.dirOK, alts: p.alts, depth: p.depth, since: p.since, args: p.args, zero: p.zero, loopArgs: p.loopArgs, relaxed: p.relaxed, inEval: true, retAbove: p.sawReturn || p.retAbove, fed: p.fed}
	if !inPipe {
		// What it assigns in a body here is unknown at the body's end. Its
		// list closes every frame it opens, so q.last ends as p.last began
		// and is not copied back; frames and log are, as appending may have
		// moved them.
		q.frames, q.last, q.log = p.frames, p.last, p.log
		defer func() {
			p.dir, p.dirOK, p.alts, p.frames, p.log = q.dir, q.dirOK, q.alts, q.frames, q.log
			if q.flow.failed && !p.flow.failed {
				p.flow = cdFlow{failed: true, at: len(p.frames)} // a cd that failed in it
			}
		}()
	} else {
		// A pipeline's commands run in subshells: what eval sets stays there.
		q.vars, q.dyn = maps.Clone(p.vars), maps.Clone(p.dyn)
	}
	q.list("")
	if !inPipe {
		p.args = q.args // eval shift, eval 'set -- x': the arguments of this shell (D120)
	}
	if q.sawReturn {
		if p.srcRet != nil {
			*p.srcRet = true // a sourced script's return ends the source only (D123)
		} else {
			p.noteReturn() // eval return ends the function (D115)
		}
	}
	if q.err {
		p.res.unknown++
	}
	return q
}

// unwrap drops what stands before the command's name: assignments, which it
// records, and wrappers such as sudo or env with their options. wrapped
// reports a wrapper.
func (p *parser) unwrap(words []word) (_ []word, wr wrapping) {
	var saved []prefixVar // the variables before the NAME=value words that stand before the command
	alone := lone(words)  // all of them are assignments: no command follows
	split := 0            // env -S strings read, which put words in front of the rest
	fresh := true         // nothing stands before the word: where time is the keyword
	end := func(ws []word) ([]word, wrapping) {
		// X=v cmd: X is v for cmd only, and is as it was after it (D120).
		wr.saved = saved
		return ws, wr
	}
	for len(words) > 0 {
		w := words[0]
		switch {
		case w.synth && strings.Contains(w.text, "="):
			words = words[1:] // NAME=value from an env -S string: env's own, not the shell's
		case w.assign != "":
			if alone {
				p.assign(w) // no command follows: the shell's own variable
			} else {
				saved = append(saved, p.prefixAssign(w))
			}
			words = words[1:]
			fresh = false
		case name(w) == "xargs":
			words = words[1:]
			for len(words) > 0 && strings.HasPrefix(words[0].text, "-") && words[0].text != "-" {
				opt := words[0].text
				words = words[1:]
				if opt == "--" {
					break
				}
				n, ok := skipOpt("xargs", opt, words)
				if !ok {
					p.res.over = true
					return end(nil)
				}
				words = words[n:]
			}
			// What it runs gets its words from the input: a command that writes,
			// or that stele cannot tell, is not read (D119).
			p.xargsRuns(words)
			return end(nil)
		case wrappers[name(w)] != nil:
			takes := wrappers[name(w)]
			wn := name(w)
			words, wr.wrapped = words[1:], true
			ext := externalWrapper(w, fresh)
			edit := wn == "sudoedit"
			if ext {
				wr.external = true
			}
			fresh = false
			at := -1 // this wrapper's folder, in chdirs: the last of its options counts
			cpu, noRun := false, false
			for len(words) > 0 && strings.HasPrefix(words[0].text, "-") && words[0].text != "-" {
				o := words[0]
				opt := o.text
				words = words[1:]
				if opt == "--" {
					break
				}
				if wn == "command" && !strings.HasPrefix(opt, "--") && strings.ContainsAny(opt[1:], "vV") {
					noRun = true // command -v NAME prints, and runs nothing
				}
				if wn == "taskset" && (strings.HasPrefix(opt, "--cpu") || !strings.HasPrefix(opt, "--") && strings.Contains(opt[1:], "c")) {
					cpu = true // taskset -c LIST cmd: no mask
				}
				if wn == "env" {
					if s, n, ok := splitOpt(o, words, takes); ok {
						split++
						if split > maxSplit || s.dynamic || s.glob || s.split || len(s.deps) > 0 {
							p.res.over = true
							p.res.unknown++
							return end(nil)
						}
						parts, ok := splitString(s.text)
						if !ok {
							p.res.over = true // a string env reads in ways stele does not follow
							p.res.unknown++
							return end(nil)
						}
						words = append(parts, words[n:]...)
						continue
					}
				}
				if wn == "sudo" {
					if d, n, ok := chrootOpt(o, words, takes); ok {
						wr.chroots = append(wr.chroots, d)
						words = words[n:]
						continue
					}
				}
				if d, n, ok := chdirOpt(wn, o, words, takes); ok {
					if at < 0 {
						at = len(wr.chdirs)
						wr.chdirs = append(wr.chdirs, d)
					} else {
						wr.chdirs[at] = d
					}
					words = words[n:]
					continue
				}
				if wn == "time" && ext {
					// /usr/bin/time -o FILE writes FILE; the keyword has no -o.
					if d, n, ok := valueOpt(o, words, takes, "-o", "output", 1); ok {
						wr.outs = append(wr.outs, d)
						words = words[n:]
						continue
					}
				}
				if (wn == "sudo" || wn == "sudoedit") && (wn == "sudoedit" || editOpt(opt, takes)) {
					edit = true
				}
				n, ok := skipOpt(wn, opt, words)
				if !ok {
					// An option stele does not know: where the command starts is not known.
					p.res.over = true
					p.res.unknown++
					return end(nil)
				}
				words = words[n:]
			}
			if edit {
				// sudo -e FILE and sudoedit FILE write the files: read as such (D119).
				return end(append([]word{{raw: editWord, text: editWord}}, words...))
			}
			if noRun {
				return end(nil)
			}
			if wn == "env" {
				// env takes every word with an = as a variable, whatever its name.
				for len(words) > 0 && !words[0].dynamic && strings.Contains(words[0].text, "=") {
					if a := words[0]; a.assign != "" {
						saved = append(saved, p.prefixAssign(a))
					}
					words = words[1:]
				}
			}
			// timeout DURATION cmd: the duration is not the command.
			n := positional[wn]
			if wn == "chrt" && !(len(words) > 0 && isInt(words[0].text)) {
				n = 0 // chrt -o touch a: no priority, and touch is the command
			}
			if cpu {
				n = 0
			}
			if len(words) >= n {
				words = words[n:]
			}
		default:
			return end(words)
		}
	}
	return words, wr
}

// lone reports whether the words are all assignments: no command follows them.
func lone(words []word) bool {
	for _, w := range words {
		if w.assign == "" && !w.synth {
			return false
		}
	}
	return true
}

// wrapping is what unwrap read before a command's name.
type wrapping struct {
	wrapped bool // a wrapper stood before it
	// external is set when a wrapper runs the command as a program of its own,
	// as env, sudo or nohup do: a cd, set or export in it is no builtin of this
	// shell and moves nothing here (D119). command, builtin and time keep it.
	external bool
	chdirs   []word      // env -C and sudo -D (D114)
	chroots  []word      // sudo -R and --chroot (D119)
	outs     []word      // the file external time -o writes (D119)
	saved    []prefixVar // the variables before the prefix assignments, put back after the command (D120)
}

// maxSplit caps the env -S strings read in one command.
const maxSplit = 32

// splitOpt reads env's -S or --split-string option: its string, as a word of
// its own or attached, and how many words of rest it took.
func splitOpt(opt word, rest []word, takes map[string]bool) (s word, used int, ok bool) {
	t := opt.text
	value := func(attached string, has bool) (word, int, bool) {
		switch {
		case has:
			if opt.dynamic || opt.glob || opt.split {
				return word{dynamic: true}, 0, true
			}
			return word{raw: attached, text: attached}, 0, true
		case len(rest) > 0:
			return rest[0], 1, true
		}
		return word{}, 0, false
	}
	switch {
	case strings.HasPrefix(t, "--"):
		n, v, has := strings.Cut(t[2:], "=")
		if n != "" && strings.HasPrefix("split-string", n) {
			return value(v, has)
		}
	case len(t) > 1:
		for j := 1; j < len(t); j++ {
			key := "-" + t[j:j+1]
			if !takes[key] {
				continue
			}
			if key == "-S" {
				return value(t[j+1:], j+1 < len(t))
			}
			return word{}, 0, false
		}
	}
	return word{}, 0, false
}

// splitString splits the string of env -S into words, at blanks and outside
// single and double quotes. Anything else env reads there, a backslash, $, or a
// # that starts a comment, is not followed: not ok.
func splitString(s string) ([]word, bool) {
	if strings.ContainsAny(s, "\n\v\f\r") {
		return nil, false // env 8.32 splits at a space or tab only; what it does with these is not followed
	}
	var out []word
	var b strings.Builder
	in, quote := false, byte(0)
	flush := func() {
		if !in {
			return
		}
		t := b.String()
		out = append(out, word{raw: t, text: t, synth: true})
		b.Reset()
		in = false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' || c == '$' || c == 0:
			return nil, false
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				b.WriteByte(c)
			}
		case c == '\'' || c == '"':
			quote, in = c, true
		case c == ' ' || c == '\t':
			flush()
		case c == '#' && !in:
			return nil, false
		default:
			in = true
			b.WriteByte(c)
		}
	}
	if quote != 0 {
		return nil, false
	}
	flush()
	return out, true
}

// name is a command word's name: its base name, without .exe.
func name(w word) string {
	n := filepath.Base(filepath.ToSlash(w.text))
	if i := strings.LastIndexByte(n, '/'); i >= 0 {
		n = n[i+1:]
	}
	if len(n) > 4 && strings.EqualFold(n[len(n)-4:], ".exe") {
		n = n[:len(n)-4]
	}
	return n
}

// assign records NAME=value for the expansions after it. In a pipeline or
// the background it is made in a subshell: unknown here.
func (p *parser) assign(w word) {
	switch {
	case p.prefixing:
	case w.isArray:
		p.assignArray(w)
		return
	case w.partial && len(w.raw) > len(w.assign) && w.raw[len(w.assign)] == '[':
		p.assignElem(w)
		return
	}
	p.useDeps(w)
	if w.assign == "IFS" {
		p.res.ifs = true
	}
	if p.prefixing {
		// for the command only: not logged for a group or a branch to forget at its end
		if w.dynamic || w.partial || p.piped || p.dyn[sticky+w.assign] || p.dyn[nameref+w.assign] {
			p.forget(w.assign)
			return
		}
		p.setVar(w.assign, w.value)
		p.setDyn(w.assign, false)
		p.res.seq++
		if p.res.setAt == nil {
			p.res.setAt = map[string]int{}
		}
		p.res.setAt[w.assign] = p.res.seq
		return
	}
	if w.dynamic || w.partial || p.piped || p.dyn[sticky+w.assign] || p.dyn[nameref+w.assign] {
		p.forget(w.assign)
		if w.dynamic && w.param {
			p.setDyn(askVar+w.assign, true) // made of a word that asks: so does a write through it (D125)
		}
		if w.sub {
			p.setDyn(subVar+w.assign, true) // made of a command's output: so does a write through it (D127)
		} else if !w.partial { // X+=y keeps what X held
			p.settled(w.assign)
		}
		if !w.partial && !p.piped && !p.dyn[sticky+w.assign] && !p.dyn[nameref+w.assign] && !p.maybeSkipped() && !p.sawReturn && !p.retAbove && p.res.muted == 0 && numberValue(w) {
			p.setDyn(numeric+w.assign, true) // PID=$!: unknown, but a number
		}
		return
	}
	p.setVar(w.assign, w.value)
	p.setDyn(w.assign, false)
	p.settled(w.assign)
	if enc, isArr := p.vars[arrKey+w.assign]; isArr {
		// NAME=v on an array sets its first element (D128).
		if es, ok := p.elems(enc); ok {
			p.setVar(arrKey+w.assign, encodeElems(append([]string{w.value}, es[min(1, len(es)):]...)))
		} else {
			p.loseArray(w.assign, false, false)
		}
	}
	p.assigned(w.assign)
}

// assigned records that name was given a value here: numbered, and noted in
// the group and the frame that may undo it.
func (p *parser) assigned(name string) {
	p.res.seq++
	if p.res.setAt == nil {
		p.res.setAt = map[string]int{}
	}
	p.res.setAt[name] = p.res.seq
	if p.last[kGroup] > 0 {
		p.log = append(p.log, name)
	}
	if l := len(p.frames); l > 0 && p.frames[l-1].cond > 0 {
		f := &p.frames[p.frames[l-1].cond-1]
		f.names = append(f.names, name)
	}
}

// numberValue reports whether the assignment w sets a variable to $!, $, $? or
// $# alone, which are numbers.
func numberValue(w word) bool {
	i := strings.IndexByte(w.raw, '=')
	if i < 0 {
		return false
	}
	v := strings.Trim(w.raw[i+1:], "\"")
	return v == "$!" || v == "$$" || v == "$?" || v == "$#"
}

// push opens a frame of kind k.
func (p *parser) push(k int) {
	p.res.frames++
	l := len(p.frames)
	p.res.frameIDs++
	f := frame{id: p.res.frameIDs, gen: p.res.gen, undoAt: len(p.res.undo), aq: len(p.res.aliasQ), kind: k, cond: l + 1, prev: p.last[k], dir: p.dir, dirOK: p.dirOK, alts: p.alts, begin: dstate{p.dir, p.dirOK, p.alts},
		outer: p.mk, hasOuter: k != kAndOr, pipedIn: p.prevPipe, args: p.args, stk: p.stk, old: p.old,
		wrote0: p.res.wrote, unknown0: p.res.unknown, defs0: len(p.res.defs), fed: p.fed, shells: p.res.stdinShells}
	if p.prevPipe && k != kAndOr {
		p.fed = true // a compound after |: what it holds reads the pipe (#290)
	}
	if k == kGroup {
		f.cond = 0
		if l > 0 {
			f.cond = p.frames[l-1].cond
		}
	}
	p.frames = append(p.frames, f)
	p.last[k] = l + 1
	if k == kLoop {
		p.openLoop()
	}
}

// pop closes the innermost frame: what it assigned is unknown from here on.
func (p *parser) pop() {
	p.res.frames++
	l := len(p.frames) - 1
	f := p.frames[l]
	p.frames = p.frames[:l]
	p.last[f.kind] = f.prev
	p.fed = f.fed
	if f.kind != kAndOr && p.res.stdinShells > f.shells {
		p.closedShell = true // a redirection after it gives the shell its input (#290)
	}
	if f.hasOuter {
		p.mk = f.outer
	}
	if f.loop {
		p.closeLoop()
	}
	p.res.frames += len(f.names)
	p.res.quiet++ // the changes were noted as they were made
	for _, n := range f.names {
		p.forget(n)
	}
	if f.forVar != "" {
		// The loop's variable is its last word after it, unless a break, a pipeline or
		// the background changed that: a write through it asks (D125).
		p.setDyn(lostVar+f.forVar, true) // and stays so when set again where that may not happen (D128)
	}
	p.res.quiet--
	if f.cd && f.kind == kAndOr {
		p.maybeMoved(&f)
		p.moved()
	} else if f.cd {
		p.joined(&f)
	}
	if f.kind == kGroup && f.piped {
		p.subshell(&f)
	}
}

// groupEnd acts on what follows a { … } group just closed: after | or &, or
// in a pipeline from its start, it ran in a subshell, so its assignments and
// cd are undone.
func (p *parser) groupEnd(t token) {
	g := p.ended
	if g == nil {
		return
	}
	p.ended = nil
	piped := t.kind == tOp && (t.op == "|" || t.op == "|&")
	switch {
	case g.kind != kGroup && piped:
		p.asSubshell(g) // a compound before a pipe (D128); a & puts its whole list back
	case g.kind == kGroup && (piped || t.kind == tOp && t.op == "&"):
		p.subshell(g)
	case p.last[kGroup] == 0:
		p.log = p.log[:0] // no group left to undo
	}
}

// subshell undoes what group g did: its assignments are unknown and the
// directory is the one it started in. Each assignment logged is undone once:
// the log is cut back to where g started.
func (p *parser) subshell(g *frame) {
	p.subTraps(g.undoAt)
	p.res.aliasQ = p.res.aliasQ[:min(g.aq, len(p.res.aliasQ))] // the aliases it defined are its own
	start := min(g.start, len(p.log))
	p.res.frames += len(p.log) - start
	p.log = p.log[:start]
	// The variables are what they were: the changes are undone, and a function
	// trap set in a subshell asks (D115, D128).
	p.res.rollback(g.undoAt)
	p.dropDefs(g.defs0)
	p.dir, p.dirOK, p.alts = g.dir, g.dirOK, g.alts
}

// moved records a cd in the innermost frame that may not run, but for a
// function's body, whose end puts the directory back.
func (p *parser) moved() {
	if l := len(p.frames); l > 0 {
		if c := p.frames[l-1].cond; c > 0 && !p.frames[c-1].fn {
			p.frames[c-1].cd = true
		}
	}
}

// forHead reports whether words are the head of a for or select: for NAME,
// or for alone before ((…)).
func forHead(words []word) bool {
	return (len(words) == 1 || len(words) == 2 && words[1].plain()) && words[0].plain() &&
		(words[0].text == "for" || words[0].text == "select" && len(words) == 2)
}

// closeTo closes frame at, an index plus one, and those inside it, when it
// is one this list opened, above base. Each frame closes once, so the work
// is linear.
func (p *parser) closeTo(at, base int) {
	if at <= base {
		return // fi with no if, or the like: nothing to close
	}
	for len(p.frames) >= at {
		p.pop()
	}
}

// branch starts another branch of frame at, at else, elif or ;;: what the
// branch before assigned is unknown in it.
func (p *parser) branch(at, base int, last bool) {
	if at <= base {
		return
	}
	for len(p.frames) > at {
		p.pop()
	}
	f := &p.frames[at-1]
	p.res.quiet++
	for _, n := range f.names {
		p.res.frames++
		p.forget(n)
	}
	p.res.quiet--
	f.names = f.names[:0]
	p.endBranch(f, last)
}

// Keys of parser.dyn that are not variable names (#189).
const (
	allVars = "\x00" // every variable not in vars is unknown
	sticky  = "\x01" // + NAME: declare -i, -l or -u changes what NAME is set to
	nameref = "\x02" // + NAME: declare -n: setting NAME sets another variable
	sourced = "\x03" // every variable not in vars but HOME is unknown
	numeric = "\x04" // + NAME: NAME is unknown, but only ever a number ($!, $$, $?, $#)
	subVar  = "\x06" // + NAME: NAME is unknown, from a command's output or read: a write through it asks (D127)
)

// forget makes variable name unknown from here on: a command such as unset,
// read or for set it to something stele doesn't know. Through a nameref any
// variable may change.
func (p *parser) forget(name string) {
	if name == "IFS" {
		p.res.ifs = true
	}
	if p.dyn[askVar+name] {
		p.setDyn(askVar+name, false)
	}
	if p.markSub && !p.dyn[subVar+name] {
		// read sets it from input stele cannot see (D127). Forgetting never drops
		// the mark: only an assignment that surely replaces the value does.
		p.setDyn(subVar+name, true)
	}
	if _, isArr := p.vars[arrKey+name]; isArr {
		if !p.markSub {
			p.setDyn(lostVar+name, true) // an array stele loses: a write through it asks (D128)
		}
		p.setDyn(goneArr+name, true)
		p.delVar(arrKey + name)
	}
	p.delVar(name)
	p.setDyn(name, true)
	if p.dyn[nameref+name] {
		p.forgetAll()
	}
}

// forgetAll makes every variable unknown, as unset $n may unset any.
func (p *parser) forgetAll() {
	p.res.ifs, p.res.globDyn = true, true // IFS among them: bash may split differently (#224)
	p.clearVars("")  // clear walks the map's whole capacity
	p.setDyn(allVars, true)
}

// forgetWord forgets the variable w names: NAME or NAME[i]. A name stele
// can't read may be any variable's.
func (p *parser) forgetWord(w word) {
	if w.dynamic {
		p.forgetAll()
		return
	}
	if n := nameLen(w.text); n > 0 {
		p.forget(w.text[:n])
	}
}

// setVars forgets the variables a builtin such as read sets: its operands,
// when operands is set, and the arguments of the options in names. takes are
// the options that take an argument. Options end at -- or the first operand.
func (p *parser) setVars(args []word, takes, names string, operands bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		t := a.text
		switch {
		case t == "--" && !a.dynamic:
			if operands {
				for _, o := range args[i+1:] {
					p.forgetWord(o)
				}
			}
			return
		case a.dynamic || len(t) < 2 || t[0] != '-':
			if operands {
				for _, o := range args[i:] {
					p.forgetWord(o)
				}
			}
			return
		}
		for j := 1; j < len(t); j++ {
			c := t[j]
			if strings.IndexByte(takes, c) < 0 {
				continue
			}
			arg := word{raw: t[j+1:], text: t[j+1:]}
			if arg.text == "" {
				if i+1 >= len(args) {
					return
				}
				i++
				arg = args[i]
			}
			if strings.IndexByte(names, c) >= 0 {
				p.forgetWord(arg)
			}
			break
		}
	}
}

// unset forgets the variables it names. unset is empty, not the
// environment's value, and a target such as $X/a.go would be /a.go: unknown
// rather than a guess. unset -f removes functions.
func (p *parser) unset(args []word) {
	funcs, plain := false, true // plain: no option, so a name is a variable or else a function
	for i, a := range args {
		t := a.text
		switch {
		case t == "--" && !a.dynamic:
			for _, o := range args[i+1:] {
				if funcs {
					p.unsetFn(o)
				} else {
					if plain {
						p.unsetPlain(o)
					}
					p.forgetWord(o)
				}
			}
			return
		case !a.dynamic && len(t) > 1 && t[0] == '-':
			funcs = strings.Contains(t, "f") && !strings.Contains(t, "v")
			plain = false
		case !funcs:
			if plain {
				p.unsetPlain(a)
			}
			p.forgetWord(a)
		default:
			p.unsetFn(a)
		}
	}
}

// declare reads export, local, declare, readonly and typeset: NAME=literal
// is known, as an assignment; a value with -i, -l or -u is changed, as is
// any later one, and a nameref (-n) stands for another variable. A bare NAME
// for local, declare or typeset is a new variable, empty in a function.
// A name stele can't read literally may be any variable's, IFS too. Run
// through a wrapper, as command export, bash 5.2 splits an unquoted
// expansion in NAME=$X: wrapped makes such a value unknown.
func (p *parser) declare(cmd string, args []word, wrapped bool) {
	attr, ref, opts := false, false, true
	indexed, assoc := false, false // -a, -A (D128)
	// In a function local and declare make a variable of its own, unless -g.
	local := cmd == "local" || cmd == "declare" || cmd == "typeset"
	for _, a := range args {
		t := a.text
		if opts && !a.dynamic && a.assign == "" {
			if t == "--" {
				opts = false
				continue
			}
			if len(t) > 1 && (t[0] == '-' || t[0] == '+') {
				if t[0] == '-' && strings.Contains(t, "g") && cmd != "local" {
					local = false
				}
				attr = attr || strings.ContainsAny(t[1:], "ilu")
				ref = ref || cmd != "export" && t[0] == '-' && strings.Contains(t, "n")
				indexed = indexed || t[0] == '-' && strings.Contains(t, "a")
				assoc = assoc || t[0] == '-' && strings.Contains(t, "A")
				continue
			}
		}
		opts = false
		n := a.assign
		if n == "" && !a.dynamic {
			if l := nameLen(t); l > 0 && l == len(t) {
				n = t
			}
		}
		if n != "" && local {
			p.noteLocal(n) // a function's own variable: put back when it ends (D115)
		}
		if n != "" && !local && p.res.muted == 0 && p.res.pendingN[n] > 0 && (len(p.fnScopes) > 0 || p.inEval) {
			p.res.noteTouched(n, p.inEval) // a prefix assignment's variable, made global or exported by a body or an eval (D120)
		}
		switch {
		case a.assign == "" && (a.dynamic || !a.plain()):
			p.forgetAll() // declare $spec or IF$X: any variable
			continue
		case n == "":
			continue
		}
		switch {
		case attr || ref:
			// Not forget: declaring a nameref sets no other variable.
			p.delVar(n)
			p.setDyn(n, true)
			if attr {
				p.setDyn(sticky+n, true)
			}
			if ref {
				p.setDyn(nameref+n, true)
			}
		case assoc:
			// An associative array: its keys are not followed (D128).
			p.loseArray(n, a.sub || slices.ContainsFunc(a.elems, func(e word) bool { return e.sub }), false)
			p.setDyn(assocVar+n, true)
		case a.assign != "" && wrapped && a.split:
			p.forget(a.assign)
		case a.assign != "":
			p.assign(a)
		case indexed && cmd != "export" && cmd != "readonly":
			// declare -a A: an array, empty where A is a function's own or new.
			es, ok := p.arrayBase(n)
			if local && len(p.fnScopes) > 0 {
				es, ok = nil, true
			}
			if ok {
				p.setArray(n, es)
			} else {
				p.forget(n)
				p.setDyn(lostVar+n, true)
			}
		case cmd == "local" || cmd == "declare" || cmd == "typeset":
			if _, known := p.vars[n]; known && cmd != "local" && len(p.fnScopes) == 0 {
				continue // declare -x X on a variable the shell has: its value stays (D120)
			}
			p.forget(n)
		}
	}
}

// arith forgets the variables an arithmetic expression assigns: NAME = …,
// NAME op= …, NAME++, ++NAME and the like, NAME[i] too. One assigned through
// an expansion, as in $n = 1, may be any variable.
func (p *parser) arith(s string) {
	// ${X:=v} and ${X=v} inside assign X, whatever is around them (D122).
	for i := 0; ; {
		k := strings.Index(s[i:], "${")
		if k < 0 {
			break
		}
		i += k + 2
		if n := nameLen(s[i:]); n > 0 && (strings.HasPrefix(s[i+n:], ":=") || strings.HasPrefix(s[i+n:], "=")) {
			p.forget(s[i : i+n])
		}
	}
	// Each byte is looked at a bounded number of times: a run of name
	// bytes is skipped whole, and the ] a subscript ends at is found once
	// for every name before it (#191).
	close := -1 // the first ] at or after the last subscript looked for, or len(s)
	for i := 0; i < len(s); {
		if c := s[i]; '0' <= c && c <= '9' {
			// A number, or 1a…: not a name, nor any name inside it.
			j := i + 1
			for j < len(s) && (nameStart(s[j]) || '0' <= s[j] && s[j] <= '9') {
				j++
			}
			p.res.arith += j - i
			i = j
			continue
		}
		n := nameLen(s[i:])
		if n == 0 {
			p.res.arith++
			i++
			continue
		}
		p.res.arith += n
		name, end := s[i:i+n], i+n
		if end < len(s) && s[end] == '[' {
			if close < end {
				close = len(s)
				if c := strings.IndexByte(s[end:], ']'); c >= 0 {
					close = end + c
				}
				p.res.arith += close - end
			}
			if close < len(s) {
				end = close + 1
			}
		}
		before := strings.TrimRight(s[:i], " \t\n")
		after := strings.TrimLeft(s[end:], " \t\n")
		p.res.arith += i - len(before) + len(s) - end - len(after)
		if strings.HasSuffix(before, "++") || strings.HasSuffix(before, "--") || assignOp(after) {
			// $n = 1, or ${X}S = 1: a name an expansion builds.
			if strings.HasSuffix(before, "$") || strings.HasSuffix(before, "${") || strings.HasSuffix(s[:i], "}") {
				p.forgetAll()
			} else {
				p.forget(name)
			}
		}
		i += n
	}
}

// assignOp reports whether s starts with an arithmetic assignment, ++ or --.
func assignOp(s string) bool {
	for _, op := range []string{"++", "--", "<<=", ">>=", "+=", "-=", "*=", "/=", "%=", "&=", "^=", "|="} {
		if strings.HasPrefix(s, op) {
			return true
		}
	}
	return strings.HasPrefix(s, "=") && !strings.HasPrefix(s, "==")
}

// cd moves the directory relative paths resolve against. A glob is the one
// folder it matches, as bash changes into it; no match, several, a file, a
// name bash would read as an option, a .. after the glob, or a shell whose
// matching stele does not follow (see globOpts) leave the directory unknown:
// bash's cd then fails or is given more than a folder, and the commands after
// it run elsewhere (#225). So does a cd given more than one word. A cd that
// leaves the directory unknown makes a relative path after it ask (D113): the
// root of the repository, "$(git rev-parse --show-toplevel)", and cd - after a
// cd of the same list, are the exceptions stele can name.
func (p *parser) cd(pushd bool, args []word) {
	if pushd {
		for _, a := range args {
			if a.text == "--" {
				break
			}
			if a.text == "-n" && !a.dynamic {
				// pushd -n adds to the stack and does not change the folder.
				p.stk = nil
				return
			}
		}
	}
	args = operands(args, nil)
	if len(args) == 0 && !pushd {
		// A cd with no word is cd ~ (D113).
		if h := p.home(); h != "" {
			args = []word{{raw: h, text: h}}
		}
	}
	if len(args) != 1 || pushd && rotates(args[0].text) {
		p.lost()
		return
	}
	w := args[0]
	from, fromOK := p.dir, p.dirOK && !p.missing() && len(p.alts) == 0
	var to string
	var ok, repo bool
	switch {
	case w.dynamic:
		// The one form of an unknown word that is a folder stele can name: the
		// root of the repository the command is in (D113).
		if to, ok = p.repoTarget(w); !ok {
			p.lost()
			return
		}
		repo = true
	case w.text == "-" && !pushd:
		// Back to where the last cd in this command came from, if it is known.
		if to, ok = p.back(); !ok {
			p.lost()
			return
		}
	case w.text == "-":
		p.lost()
		return
	case w.glob:
		if p.globOpts() || dotdotAfterGlob(w.text) {
			p.lost()
			return
		}
		ms, gok := p.glob(w)
		if !gok || len(ms) != 1 || p.optionLike(w, ms[0], pushd) {
			p.lost()
			return
		}
		if dir, known := p.res.isDir(ms[0]); !dir || !known {
			p.lost()
			return
		}
		p.dir = ms[0]
		p.setOld(from, fromOK, p.dir)
		if pushd {
			p.pushed(from, fromOK)
		}
		return
	default:
		p.quiet = true
		to, ok = p.resolve(w)
		p.quiet = false
	}
	if ok {
		if p.missing() {
			p.dirOK = true // a folder named in full: where it is, as it is
		}
		p.dir = to
		p.setOld(from, fromOK, to)
		if !p.flow.failed && p.cdFails(to) {
			p.flow = cdFlow{failed: true, at: len(p.frames), pre: from, preOK: fromOK && len(p.alts) == 0}
			p.old = oldDir{}
		}
		if pushd {
			p.pushed(from, fromOK)
		}
		if repo && to != from && !p.flow.failed {
			// git may fail (a repository it does not trust, a config stele does not
			// read), and then cd "" stays: the commands are in either (D113).
			p.setCands([]string{to, from})
		}
	} else {
		if dropsDir(from, w.text) {
			p.dirOK = false
			p.res.over = true // a directory too long to follow
		} else {
			p.lost()
		}
	}
}

// rotates reports whether pushd reads s as +N or -N, a rotation of its stack.
func rotates(s string) bool {
	return len(s) > 1 && (s[0] == '+' || s[0] == '-') && strings.Trim(s[1:], "0123456789") == ""
}

// dotdotAfterGlob reports whether the path text has a .. part after a part
// with a wildcard: bash needs the glob's match to be a folder before it goes
// back up, and the cleaned path stele matches has dropped both.
func dotdotAfterGlob(text string) bool {
	seen := false
	for _, seg := range strings.FieldsFunc(text, func(r rune) bool { return r == '/' || windows && r == '\\' }) {
		if seg == ".." && seen {
			return true
		}
		seen = seen || strings.ContainsAny(seg, "*?[")
	}
	return false
}

// shellOptions notes the options of a bash, sh or such command, those before
// its script or file, that change what a glob matches: -O or +O, as shopt, and
// a single-dash cluster with f, as -f, -fc or -ef, which is set -f. -o noglob
// is found by the text scan, as the whole command names it.
func (p *parser) shellOptions(args []word) {
	for i := 0; i < len(args); i++ {
		t := args[i].text
		switch {
		case args[i].dynamic || len(t) < 2 || t[0] != '-' && t[0] != '+' || t == "--":
			return
		case strings.HasPrefix(t, "--"):
			if t == "--rcfile" || t == "--init-file" {
				i++
			}
		case strings.ContainsAny(t, "O") || t[0] == '-' && strings.Contains(t, "f"):
			p.res.globOpt = true
		case strings.ContainsAny(t, "o"):
			i++
		}
	}
}

// optionLike reports whether the command would read the match m of the glob w
// as an option: a name starting with -, or + for pushd. A pattern that does
// not start with a wildcard only matches names starting as it does.
func (p *parser) optionLike(w word, m string, pushd bool) bool {
	if !strings.ContainsRune("*?[", rune(w.text[0])) {
		return false
	}
	here, ok := p.abs(word{text: "."})
	if !ok {
		return true
	}
	rel, found := strings.CutPrefix(m, here)
	rel = strings.TrimLeft(rel, `/\`)
	return found && (strings.HasPrefix(rel, "-") || pushd && strings.HasPrefix(rel, "+"))
}

// operands returns the words after the options: those not starting with -,
// and every word after --. takes lists the options whose argument follows.
func operands(args []word, takes []string) []word {
	var out []word
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a.text == "--":
			return append(out, args[i+1:]...)
		case strings.HasPrefix(a.text, "-") && a.text != "-" && !a.dynamic:
			for _, t := range takes {
				if a.text == t {
					i++
				}
			}
		default:
			out = append(out, a)
		}
	}
	return out
}

// sed adds the files of sed -i, and the backup each one leaves when the last -i
// or --in-place gives a suffix (D125).
func (p *parser) sed(args []word) {
	inPlace, script, unsure := false, false, false // unsure: the suffix is not known (D128)
	suffix := ""
	var ops []word
	for i := 0; i < len(args); i++ {
		a := args[i].text
		switch {
		case a == "--":
			ops = append(ops, args[i+1:]...)
			i = len(args)
		case args[i].dynamic && optionWord(args[i]):
			// -i$S, -i.$(date +%s): still -i, whatever it expands to. The value
			// of -e or -f is in the word, not the next one.
			switch {
			case strings.HasPrefix(a, "--in-place"):
				inPlace, unsure = true, true
			case strings.HasPrefix(a, "--expression"), strings.HasPrefix(a, "--file"):
				script = true
			case !strings.HasPrefix(a, "--"):
				if j := strings.IndexAny(a[1:], "ief"); j >= 0 {
					if a[1+j] == 'i' {
						inPlace, unsure = true, true
					} else {
						script = true
					}
				}
			}
		case !strings.HasPrefix(a, "-") || a == "-" || args[i].dynamic:
			ops = append(ops, args[i])
		case strings.HasPrefix(a, "--"):
			opt, _, hasValue := strings.Cut(a, "=")
			switch opt {
			case "--in-place":
				inPlace, suffix, unsure = true, "", false
				if hasValue {
					suffix = a[len(opt)+1:]
					if suffix == "*" {
						suffix = ""
					}
				}
			case "--expression", "--file":
				script = true
				if !hasValue {
					i++
				}
			case "--line-length":
				if !hasValue {
					i++
				}
			}
		default:
			c := a[1:]
		cluster:
			for j := 0; j < len(c); j++ {
				switch c[j] {
				case 'i': // the rest is the backup suffix
					inPlace, suffix, unsure = true, c[j+1:], false
					if suffix == "*" {
						suffix = "" // GNU sed: the file's own name, no backup
					}
					// BSD sed takes the suffix as its own word: sed -i '' …
					if c == "i" && i+1 < len(args) && args[i+1].text == "" && !args[i+1].dynamic {
						i++
					}
					break cluster
				case 'e', 'f':
					script = true
					if j == len(c)-1 {
						i++
					}
					break cluster
				case 'l':
					if j == len(c)-1 {
						i++
					}
					break cluster
				}
			}
		}
	}
	if !inPlace {
		return
	}
	if !script && len(ops) > 0 {
		ops = ops[1:] // the script
	}
	if unsure {
		suffix = ""
		p.unsureBackup(ops)
	}
	p.bak = suffix
	for _, a := range ops {
		p.add(a, SedInPlace)
	}
	p.bak = ""
}

// optionWord reports whether w, with an expansion in it, is written as an
// option: its - is in the text of the command.
func optionWord(w word) bool {
	return len(w.text) > 1 && w.text[0] == '-' && strings.HasPrefix(strings.TrimLeft(w.raw, `"'`), "-")
}

// unsureBackup asks for the backup of an in-place edit whose suffix stele cannot
// write: a file is written that it cannot name (D128).
func (p *parser) unsureBackup(ops []word) {
	if len(ops) > 0 {
		p.res.unknown++
		p.askHere()
	}
}

// perl adds the files of perl -i.
func (p *parser) perl(args []word) {
	inPlace, script, unsure := false, false, false
	suffix := ""
	var ops []word
loop:
	for i := 0; i < len(args); i++ {
		a := args[i].text
		dynamic := args[i].dynamic
		switch {
		case a == "--":
			ops = args[i+1:]
			break loop
		case !strings.HasPrefix(a, "-") || a == "-" || dynamic && !optionWord(args[i]):
			ops = args[i:]
			break loop
		}
		c := a[1:]
	cluster:
		for j := 0; j < len(c); j++ {
			switch c[j] {
			case 'e', 'E': // the script follows
				script = true
				if j == len(c)-1 && !dynamic {
					i++
				}
				break cluster
			case 'i': // the rest is the backup extension
				inPlace, suffix, unsure = true, c[j+1:], dynamic
				break cluster
			case 'M', 'm', 'I', 'x', 'C', 'd', 'D', 'F':
				break cluster // the rest is the option's argument
			case 'l', '0':
				for j+1 < len(c) && '0' <= c[j+1] && c[j+1] <= '9' {
					j++
				}
			}
		}
	}
	if !inPlace {
		return
	}
	if !script && len(ops) > 0 {
		ops = ops[1:] // the script file
	}
	if unsure {
		suffix = ""
		p.unsureBackup(ops)
	}
	p.bak, p.bakPerl = suffix, true
	for _, a := range ops {
		p.add(a, PerlInPlace)
	}
	p.bak, p.bakPerl = "", false
}

// copyTo adds what mv, cp or ln leave behind: the last operand, or each
// source's name in it when it is a directory or given with -t. mv also
// removes its sources.
func (p *parser) copyTo(cmd string, args []word) {
	for _, a := range args {
		p.useDeps(a)
	}
	r := copyArgs(args, cpOpts, false)
	if r.opaque {
		p.res.unknown++
		p.askHere() // where the operands start is not known
		return
	}
	if r.dir == nil && len(r.ops) == 2 && (strings.Contains(r.short, "T") || slicesHas(r.long, "no-target-directory")) {
		// -T: the last operand is the file, whatever it is
		if cmd == "mv" {
			p.add(r.ops[0], Remove)
		}
		p.add(r.ops[1], Copy)
		return
	}
	p.copyDest(cmd, r.ops, r.dir, r.optForm)
}

// copyDest is copyTo for the operands ops and the folder dirWord given by -t,
// attached to its option when optForm is set, as --target-directory=DIR.
func (p *parser) copyDest(cmd string, ops []word, dirWord *word, optForm bool) {
	// A glob destination is what bash expands it to: with several matches,
	// each may be the destination, the others being sources, as bash's order
	// is the locale's, not stele's. A glob inside --target-directory=… is no
	// glob but part of that word (#225).
	if dirWord == nil && len(ops) > 0 {
		last := ops[len(ops)-1]
		if last.glob && !last.dynamic {
			ms, unsure, done := p.destGlob(cmd, last, ops[:len(ops)-1])
			if done {
				return
			}
			base := ops[: len(ops)-1 : len(ops)-1]
			if unsure {
				p.res.unknown++
			}
			switch {
			case len(ms) == 0:
				if p.globOpts() {
					p.copyOps(cmd, base, nil) // nullglob: the word is gone
				}
				p.res.over = p.res.over || windows // Git Bash names the pattern another way
				p.copyOps(cmd, append(base, asWritten(last)), nil)
			case len(ms) == 1:
				p.copyOps(cmd, append(base, word{text: ms[0]}), nil)
			default:
				p.eachRole(cmd, base, ms, false)
			}
			return
		}
	} else if dirWord != nil && dirWord.glob && !dirWord.dynamic {
		d := *dirWord
		if optForm {
			p.res.unknown++
			d = asWritten(d)
			p.copyOps(cmd, ops, &d)
			return
		}
		ms, unsure, done := p.destGlob(cmd, d, ops)
		if done {
			return
		}
		if unsure {
			p.res.unknown++
		}
		switch len(ms) {
		case 0:
			p.res.over = p.res.over || windows
			d = asWritten(d)
			p.copyOps(cmd, ops, &d)
		case 1:
			d = word{text: ms[0]}
			p.copyOps(cmd, ops, &d)
		default:
			p.eachRole(cmd, ops, ms, true)
		}
		return
	}
	p.copyOps(cmd, ops, dirWord)
}

// maxRoles is the most matches of a destination glob stele tries as each
// destination, and eachRole tries them only when the targets they add fit a
// quarter of the room left. Past either the matches themselves are reported.
const maxRoles = 8

// eachRole reports cmd for every way bash may read the several matches ms of a
// destination glob: it orders them by the locale, which stele does not know,
// so each may be the destination, the others sources. base are the other
// operands, the sources when dir is set, by -t.
func (p *parser) eachRole(cmd string, base []word, ms []string, dir bool) {
	// Each role adds the match into every other, a pair for each ordered two
	// of the matches, and the sources into each: only while all that fits a
	// quarter of the targets left, or later writes would not be seen.
	// A source that is a glob is expanded again in each role: matches only.
	n, b := len(ms), len(base)
	if n > maxRoles || n*(n-1+b)+n+b > (maxTargets-len(p.res.out))/4 || slices.ContainsFunc(base, func(w word) bool { return w.glob }) {
		for _, s := range base {
			if cmd == "mv" {
				p.add(s, Remove)
			}
		}
		for _, m := range ms {
			if cmd == "mv" {
				p.add(word{text: m}, Remove)
			}
			p.add(word{text: m}, Copy)
		}
		return
	}
	for i, d := range ms {
		ops := slices.Clone(base)
		for j, m := range ms {
			if j != i {
				ops = append(ops, word{text: m})
			}
		}
		if dir {
			dw := word{text: d}
			p.copyOps(cmd, ops, &dw)
		} else {
			p.copyOps(cmd, append(ops, word{text: d}), nil)
		}
	}
}

// copyOps adds what cmd leaves behind given its operands, the last the
// destination unless dirWord is, from -t.
func (p *parser) copyOps(cmd string, ops []word, dirWord *word) {
	srcs := ops
	if dirWord == nil && len(ops) > 0 {
		if len(ops) == 1 && cmd == "ln" {
			// ln x makes x's name here
			t := ops[0]
			t.text = baseName(t.text)
			p.add(t, Copy)
			return
		}
		last := ops[len(ops)-1]
		srcs = ops[:len(ops)-1]
		dir, known := false, true
		if to, ok := p.resolve(last); ok {
			dir, known = p.res.isDir(to)
		}
		if !dir {
			if cmd == "mv" {
				for _, s := range srcs {
					p.add(s, Remove)
				}
			}
			p.add(last, Copy)
			if known {
				return
			}
			// Past the budget it may be a directory or not: both are
			// targets, each source's name in it too. A copy only asks for
			// stele's own files, so one too many is harmless (#209).
			p.res.unknown++
		}
		dirWord = &last
	}
	if dirWord == nil {
		return
	}
	for _, s := range srcs {
		if s.dynamic || dirWord.dynamic {
			if cmd == "mv" {
				p.add(s, Remove)
			}
			p.res.unknown++
			continue
		}
		names := []string{s.text}
		if s.glob {
			matches, ok := p.glob(s)
			if !ok {
				p.res.unknown++ // past a budget or not resolved: what it matches is not known
				continue
			}
			if len(matches) > 0 {
				names = matches
			}
		}
		for _, n := range names {
			if cmd == "mv" {
				p.add(word{text: n}, Remove)
			}
			t := *dirWord
			t.text = inDir(t.text, baseName(n))
			t.glob, t.pat = false, ""
			p.add(t, Copy)
		}
	}
}

// literal is the glob word w written as it is, no glob.
func asWritten(w word) word {
	w.glob, w.pat = false, ""
	return w
}

// destGlob expands the glob word d, the destination of cmd, and reports what
// bash makes of it: its matches. unsure is set when stele cannot say which is
// the destination or what bash does: several matches, a name that is an
// option, or a shell whose matching is not followed (see globOpts), when the
// word as written is reported too. done is set when it has reported d itself,
// as add reads it, and the sources which mv removes: past a budget, or a
// .. after the glob, which the cleaned path loses.
func (p *parser) destGlob(cmd string, d word, srcs []word) (ms []string, unsure, done bool) {
	dotdot := dotdotAfterGlob(d.text)
	if !dotdot {
		var ok bool
		if ms, ok = p.glob(d); ok {
			unsure = len(ms) > 1 || p.globOpts()
			for _, m := range ms {
				unsure = unsure || p.optionLike(d, m, false)
			}
			if p.globOpts() {
				p.add(asWritten(d), Copy) // nullglob, or other names than stele matched
			}
			return ms, unsure, false
		}
	}
	if cmd == "mv" {
		for _, s := range srcs {
			p.add(s, Remove)
		}
	}
	p.add(d, Copy) // past a budget it counts an unknown
	if dotdot {
		p.res.unknown++
	}
	return nil, true, true
}

// inDir is name in dir, with dir left as written for Abs to resolve:
// filepath.Join would make Git Bash's /c/… into \c\… on Windows, and path.Join
// would clean a .. after a backslash, which separates there. A doubled
// separator is Abs's to clean. C: is the drive's current directory, not its root.
func inDir(dir, name string) string {
	if dir == "" || windows && strings.HasSuffix(dir, ":") {
		return dir + name
	}
	return dir + "/" + name
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// add adds w as a target, unless it is a device or a process substitution;
// unresolved, it is counted as unknown.
func (p *parser) add(w word, k Kind) {
	p.useDeps(w)
	if w.procsub || device(w.text) {
		return
	}
	if !w.dynamic && strings.HasPrefix(w.text, "/") && pseudo(path.Clean(w.text)) == pseudoDeep {
		p.res.over = true // /dev/fd/3/x, /proc/self/cwd/x: not a path stele places
	}
	if w.glob && !w.dynamic {
		if p.res.chroot != "" {
			// The calling shell expands a glob before sudo starts, outside the jail,
			// so a source is read as it is; as a name written, the match is in the
			// jail, which stele does not follow (D119).
			p.res.over = true
			p.res.unknown++
			return
		}
		matches, ok := p.glob(w)
		if !ok {
			p.res.unknown++ // past a budget or not resolved: what it matches is not known
			p.res.over = true
			return
		}
		// A shell whose matching stele does not follow (nullglob, failglob, dotglob,
		// noglob…) may match other names, or none and write nothing (D117).
		if p.globOpts() {
			p.res.over = true
		}
		if len(matches) > 0 {
			for _, m := range matches {
				p.put(m, k, w, true)
			}
			return
		}
	}
	path, ok := p.resolve(w)
	if !ok {
		p.res.unknown++
		p.unread(w)
		if w.sub {
			p.askInput() // a command's output, or what read gave, names a file: not knowable, and written to (D127)
		}
		// A glob that matched nothing is written as it is, which Git Bash names
		// another way (#207), and a path starting with / that is no drive is in a
		// mount stele does not know, /tmp or /usr: where it is, is not known (D117).
		// A removal or an in-place edit acts only on files that exist: a pattern
		// that matched none is no write.
		creates := k == Redirect || k == Tee || k == Create || k == Copy
		if !w.dynamic && (w.glob && creates || unplacedAbs(w.text)) {
			p.res.over = true
		}
		return
	}
	p.put(path, k, w, !w.glob) // a pattern that matched nothing opens no file: no backup
}

// put adds the target path of the word w, and the backup an in-place edit
// leaves beside it when -i, or --in-place, gave a suffix (D125).
func (p *parser) put(path string, k Kind, w word, exists bool) {
	p.res.add(path, k)
	if !exists || p.bak == "" || k != SedInPlace && k != PerlInPlace {
		return
	}
	if !strings.ContainsAny(p.bak, `*/\`) {
		p.res.add(path+p.bak, Create) // FILE+SUFFIX
		return
	}
	// A suffix with a * or a / is a template: each * is the name of the file as it
	// was given and a / puts the backup in another folder, which must exist (GNU
	// sed 4.9: -i'bk/*' on sub/g makes bk/sub/g). perl does the same with its own
	// rule for the name. Where the name is not one stele can place, or the file
	// is given with a folder, the rule is not certain: the backup is asked about.
	if p.bakPerl || w.glob || w.dynamic || strings.ContainsAny(w.text, `/\`) {
		p.res.over = true
		p.res.unknown++
		if p.bakPerl || w.glob || w.dynamic {
			return
		}
	}
	tpl := p.bak
	if !strings.Contains(tpl, "*") {
		tpl = "*" + tpl
	}
	if b, ok := p.resolve(word{text: strings.ReplaceAll(tpl, "*", w.text)}); ok {
		p.res.add(b, Create)
		return
	}
	p.res.over = true
	p.res.unknown++
}

// unread asks, as Result.Over, when the word w, a write target or the command
// that writes, is not read because of something stele knows bash resolves: a
// positional parameter whose value it does not know, or an unquoted expansion
// bash splits into fields, which stele does not follow (D120). A word that holds
// a variable nothing sets, or a substitution, stays unknown as before (D101).
func (p *parser) unread(w word) {
	if w.param || w.split {
		p.askHere()
	}
}

// askHere sets Over, but for a function body being read where it is defined: it
// is read again at each call, where it asks if it still must, and one never
// called keeps the question (fnDef.ask, finishFns).
func (p *parser) askHere() {
	if p.res.muted > 0 {
		p.res.mutedAsk = true
		return
	}
	p.res.over = true
}

// askInput is askHere for a file named by a command's output or by input, which
// has its own reason (D127).
func (p *parser) askInput() {
	if p.res.muted > 0 {
		p.res.mutedAsk = true
		return
	}
	p.res.input = true
}

// certain reports whether an assignment made here surely runs, in this shell,
// so that it replaces what the variable held.
func (p *parser) certain() bool {
	return !p.piped && !p.maybeSkipped() && !p.sawReturn && !p.retAbove
}

// settled drops the mark that name came from input: an assignment that surely
// runs has replaced it (D127).
func (p *parser) settled(name string) {
	if !p.certain() {
		return
	}
	if p.dyn[subVar+name] {
		p.setDyn(subVar+name, false)
	}
	if p.dyn[lostVar+name] {
		p.setDyn(lostVar+name, false)
	}
}

// asks reports whether a write through the unknown variable name asks: made of
// words that ask (D125), or lost (D128).
func (p *parser) asks(name string) bool {
	return p.dyn[askVar+name] || p.dyn[lostVar+name]
}

// inputOperator marks w, ${name OP …} stele did not work out, as made of input
// when the value it may give is (D127).
func (p *parser) inputOperator(w *word, name, rest string) {
	op := strings.TrimPrefix(rest, ":")
	alt := strings.HasPrefix(op, "+") // ${f+x} is x, not f
	if !alt && p.dyn[subVar+name] {
		w.sub = true
	}
	if op == "" || !strings.ContainsRune("-=+", rune(op[0])) {
		return
	}
	if v, ok := p.vars[name]; ok && v != "" && !p.dyn[name] && !alt {
		return // X=a; ${X:-$(cmd)} is a
	}
	if p.inputText(op[1:]) {
		w.sub = true
		if op[0] == '=' {
			p.setDyn(subVar+name, true) // ${X:=$(cmd)} sets X to it
		}
	}
}

// inputText reports whether s, the word of ${X:-s} and the like, is made of a
// command's output or of a variable set from input (D127).
func (p *parser) inputText(s string) bool {
	if p.res.patWork += len(s); p.res.patWork > maxPatWork {
		p.res.over = true
		return false
	}
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '`':
			j := strings.IndexByte(s[i+1:], '`')
			if j < 0 {
				return false
			}
			if !benignSub(s[i+1 : i+1+j]) {
				return true
			}
			i += j + 1
		case s[i] != '$' || i+1 >= len(s):
		case s[i+1] == '(' && !strings.HasPrefix(s[i+2:], "("):
			depth, j := 0, i+1
			for ; j < len(s); j++ {
				if s[j] == '(' {
					depth++
				} else if s[j] == ')' {
					if depth--; depth == 0 {
						break
					}
				}
			}
			if !benignSub(s[i+2 : min(j, len(s))]) {
				return true
			}
			i = j
		default:
			k := i + 1
			if s[k] == '{' {
				k++
			}
			if n := nameLen(s[k:]); n > 0 && p.dyn[subVar+s[k:k+n]] {
				return true
			}
		}
	}
	return false
}

// unplacedAbs reports whether path is one Git Bash resolves in its mount table, or
// a form of Windows stele does not place: a path starting with a slash that is no
// drive (/tmp, /usr, //server), or with a backslash, or C:x.
func unplacedAbs(path string) bool {
	if !windows || path == "" {
		return false
	}
	return path[0] == '/' || path[0] == '\\' || len(path) >= 2 && path[1] == ':'
}

// resolve returns w's absolute path. A path Git Bash would write under
// another name is unknown (#202, #207).
// Only the word is checked: the directory was checked when cd resolved it,
// and the one the command starts in comes from the system.
func (p *parser) resolve(w word) (string, bool) {
	rooted := p.res.chroot != "" && !p.quiet
	if rooted {
		// sudo -R: an absolute path is in the jail. A relative one is in the
		// folder sudo leaves the command in, which stele does not know (D119).
		if p.res.chroot == chrootUnnamed {
			return "", false
		}
		if !w.dynamic && relative(w.text) {
			p.res.over = true
			return "", false
		}
	}
	// On Windows Git Bash writes " * : < > ? | in the last part of a name as
	// U+F000 plus the character, as it does a control character: a relative name
	// that is no glob is placed so (#207, #279). A glob that matched nothing keeps
	// its own rule: unknown, and Over for a write that creates.
	if windows && !w.dynamic && !w.glob && !w.split && relative(w.text) && p.remapped(w.text, false) {
		t, ok := cygwinName(w.text)
		if !ok {
			if !p.quiet {
				p.res.over = true // a folder of the path is named so: not placed
			}
			return "", false
		}
		w.text = t
	}
	path, ok := p.abs(w)
	if !ok || w.split || p.remapped(w.text, false) {
		return "", false
	}
	if rooted {
		return rebase(p.res.chroot, path)
	}
	return path, true
}

// abs is w's absolute path as written, which may be a glob's pattern.
func (p *parser) abs(w word) (string, bool) {
	p.useDeps(w)
	if w.dynamic {
		if !p.quiet && (w.tilde || stackTilde(w.raw)) {
			p.res.over = true // ~+, ~-, ~N: $PWD, $OLDPWD, the stack, not placed (D113)
		}
		return "", false
	}
	dir := ""
	if p.dirOK {
		dir = p.dir
	}
	path, ok := abs(dir, w.text, p.res)
	if !ok && !p.quiet && p.missing() && relative(w.text) {
		p.res.over = true // a relative path after a cd that failed (D109)
	}
	return path, ok
}

// remapped reports whether Git Bash would write the path word names under
// another name: on Windows it writes a control character or one of
// " * : < > ? | in a name as U+F000 plus that character, as Windows forbids
// them. A leading drive, C:, is not a name. pattern skips a glob's *, ? and
// […], which match names rather than being written, and reads a mark as the
// character it marks.
func (p *parser) remapped(word string, pattern bool) bool {
	if !windows {
		return false
	}
	p.res.named += len(word)
	if len(word) >= 2 && letter(word[0]) && word[1] == ':' {
		word = word[2:]
	}
	for i := 0; i < len(word); i++ {
		c := word[i]
		if pattern {
			if c == '*' || c == '?' {
				continue
			}
			if c == '[' {
				if j := strings.IndexByte(word[i+1:], ']'); j >= 0 {
					i += j + 1
					continue
				}
			}
			if m := unmark(c); m != 0 {
				c = m
			}
		}
		if c < 0x20 || strings.IndexByte(`"*:<>?|`, c) >= 0 {
			return true
		}
	}
	return false
}

// maxGlobEntries caps the directory entries a command's globs read, in all, and
// maxGlobSteps the directories they open and the fixed path segments they walk:
// a glob over a whole drive, thousands of globs over an empty directory or a
// path as long as a command must not cost seconds on every Bash call. The steps
// allow a directory opened and a fixed segment for each of the 2,000 entries,
// as in */src/*.go, and 1,000 for the paths of the words. Tests lower both.
var (
	maxGlobEntries = 2000
	maxGlobSteps   = 5000
)

// glob expands the glob w, segment by segment, within the budgets of
// directory entries and steps. ok is false past either, and for every glob
// after it; once maxGlob files have matched; when the pattern cannot be
// resolved, as after a cd stele cannot follow: what it matches is not known,
// and the word as written is not what bash uses (#208); and when stele cannot
// match it as bash does. No match returns none, and the caller takes the word
// as written, as bash does.
// As in bash, a name starting with a dot needs a pattern starting with one, a
// pattern ending in / matches directories only, and a quoted character
// matches itself (#211).
func (p *parser) glob(w word) (matches []string, ok bool) {
	if p.res.entries > maxGlobEntries || p.res.steps > maxGlobSteps {
		p.res.over = true
		return nil, false
	}
	pattern, ok := w.pattern()
	if !ok {
		return nil, false
	}
	full, ok := p.abs(word{text: pattern})
	if !ok {
		return nil, false
	}
	if p.res.globbed >= maxGlob {
		p.res.over = true
		return nil, false
	}
	// The * ? and [ of the directory the command runs in are characters,
	// not the word's: resolved again against it with them marked. Only a
	// relative pattern, whose path just copied the directory, scans it.
	// A directory holding a byte that is a mark is unknown.
	if p.dirOK && relative(pattern) {
		if hasMarks(p.dir) {
			return nil, false
		}
		if strings.ContainsAny(p.dir, "*?[") {
			if full, ok = abs(marked(p.dir, "*?["), pattern, p.res); !ok {
				return nil, false
			}
		}
	}
	// Fixed text Git Bash looks up under another name matches nothing: the
	// word stays as written, and is unknown (#207).
	if p.remapped(pattern, true) {
		return nil, true
	}
	vol := filepath.VolumeName(full)
	sep := string(filepath.Separator)
	rest := strings.TrimPrefix(full[len(vol):], sep)
	segs := strings.Split(rest, sep)
	// The fixed segments before the first glob are a prefix of a clean path:
	// taking it whole keeps a long path linear.
	first, end := 0, 0
	for first < len(segs)-1 && !strings.ContainsAny(segs[first], "*?[") {
		end += len(segs[first]) + 1
		first++
	}
	base := vol + sep
	if first > 0 {
		base += literal(rest[:end-1])
	}
	if p.res.steps += first; p.res.steps > maxGlobSteps {
		p.res.over = true
		return nil, false
	}
	bases := []string{base}
	for i := first; i < len(segs); i++ {
		seg := segs[i]
		var next []string
		if !strings.ContainsAny(seg, "*?[") {
			// A run of fixed segments is joined once and added to each base
			// whole, still a step per segment: a copy of the path at each
			// one made a long path quadratic (#141). Only the last part of
			// the pattern is checked, so the run is one child.
			j := i + 1
			for j < len(segs) && !strings.ContainsAny(segs[j], "*?[") {
				j++
			}
			if slices.ContainsFunc(segs[i:j], tooLong) {
				// No such path exists: the last part's Lstat or the next
				// glob's Open fails on each base, a step each for the
				// Open. Count those steps, as the walk would, without a
				// path per base: a long segment joined to each of 2,000
				// matches took 1.5 GB (#143).
				n := j - i
				if j < len(segs) {
					n++
				}
				if p.res.steps += n * len(bases); p.res.steps > maxGlobSteps {
					p.res.steps = maxGlobSteps + 1 // where a step at a time stops
					p.res.over = true
					return nil, false
				}
				return nil, true
			}
			run := literal(strings.Join(segs[i:j], sep))
			for _, b := range bases {
				if p.res.steps += j - i; p.res.steps > maxGlobSteps {
					p.res.steps = maxGlobSteps + 1 // where a step at a time stops
					p.res.over = true
					return nil, false
				}
				c := child(b, run)
				// A fixed last part must exist, as filepath.Glob has it.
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
		match, ok := matchPattern(seg)
		if !ok {
			return nil, false
		}
		// A pattern filepath.Match cannot read, which it would only say on
		// the name its error is reached at: unknown, never no match.
		if _, err := filepath.Match(match, ""); err != nil {
			return nil, false
		}
		for _, b := range bases {
			if p.res.steps++; p.res.steps > maxGlobSteps {
				p.res.over = true
				return nil, false
			}
			f, err := os.Open(b)
			if err != nil {
				continue
			}
			es, _ := f.ReadDir(maxGlobEntries - p.res.entries + 1)
			f.Close()
			if p.res.entries += len(es); p.res.entries > maxGlobEntries {
				p.res.over = true
				return nil, false
			}
			for _, e := range es {
				if m, _ := filepath.Match(match, e.Name()); m && (seg[0] == '.' || e.Name()[0] != '.') {
					next = append(next, child(b, e.Name()))
				}
			}
		}
		if bases = next; len(bases) == 0 {
			return nil, true
		}
	}
	if strings.HasSuffix(pattern, "/") {
		bases = slices.DeleteFunc(bases, func(b string) bool { return !isDir(b) })
	}
	sort.Strings(bases)
	if room := maxGlob - p.res.globbed; len(bases) > room {
		bases = bases[:room] // more than maxTargets: the rest are not seen anyway
		p.res.over = true    // but they are dropped: globbed counts duplicates
	}
	p.res.globbed += len(bases)
	return bases, true
}

// maxName is the longest a file name can be anywhere stele runs: FUSE's
// FUSE_NAME_MAX, the largest limit on Linux, where most file systems allow 255
// bytes. macOS allows 255 UTF-16 units and Windows 255 per name or stream,
// which are up to 765 bytes of UTF-8 each.
const maxName = 1024

// tooLong reports whether seg, a segment of a clean path, is longer than any
// name can be. On Windows a segment can be file:stream[:$DATA], each part a
// name of its own, and a last segment's trailing dots and spaces are dropped,
// so they don't count: such a segment, with a long tail of them, still takes
// the whole walk.
func tooLong(seg string) bool {
	if len(seg) <= maxName {
		return false
	}
	if !windows {
		return true
	}
	return slices.ContainsFunc(strings.Split(strings.TrimRight(seg, ". "), ":"), func(s string) bool { return len(s) > maxName })
}

// child is name in dir, a clean path: unlike filepath.Join it does not clean
// dir again.
func child(dir, name string) string {
	if os.IsPathSeparator(dir[len(dir)-1]) {
		return dir + name
	}
	return dir + string(filepath.Separator) + name
}

// matchPattern writes one segment of a bash glob as filepath.Match reads it:
// [!x] is its [^x], and a ] first in a set is a member, which it must be told
// by an escape. A [ with no closing ] is a character, and a marked one the
// character it marks (#211). Windows has no escape: there a * ? or [ is
// written as a set of itself, and ok is false for a ] or - in a set, or a ^
// first in one, which it cannot write.
func matchPattern(seg string) (match string, ok bool) {
	if !strings.Contains(seg, "[") && !hasMarks(seg) {
		return seg, true
	}
	var b strings.Builder
	for i := 0; i < len(seg); {
		c := seg[i]
		switch {
		case unmark(c) != 0:
			char(&b, unmark(c))
			i++
			continue
		case c == '\\' && !windows && i+1 < len(seg):
			b.WriteString(seg[i : i+2])
			i += 2
			continue
		case c != '[':
			b.WriteByte(c)
			i++
			continue
		}
		set := i + 1
		negate := set < len(seg) && (seg[set] == '!' || seg[set] == '^')
		if negate {
			set++
		}
		member := set < len(seg) && seg[set] == ']' // a ] first in the set
		end := set
		if member {
			end++
		}
		for end < len(seg) && seg[end] != ']' {
			if seg[end] == '\\' && !windows {
				end++
			}
			end++
		}
		if end >= len(seg) {
			char(&b, '[')
			i++
			continue
		}
		b.WriteByte('[')
		if negate {
			b.WriteByte('^')
		}
		if member {
			if windows {
				return "", false
			}
			b.WriteString(`\]`)
			set++
		}
		// [:alpha:], [.a.] and [=a=] in a set are bash's classes, which
		// filepath.Match does not know.
		if members := seg[set:end]; strings.Contains(members, "[:") || strings.Contains(members, "[.") || strings.Contains(members, "[=") {
			return "", false
		}
		for k := set; k < end; k++ {
			m := unmark(seg[k])
			switch {
			case m == 0:
				b.WriteByte(seg[k])
			case !windows:
				b.WriteByte('\\')
				b.WriteByte(m)
			case m == ']' || m == '-' || m == '^' && k == set && !negate:
				return "", false
			default:
				b.WriteByte(m)
			}
		}
		b.WriteByte(']')
		i = end + 1
	}
	return b.String(), true
}

// char writes c, outside a set, as filepath.Match reads it as itself.
func char(b *strings.Builder, c byte) {
	switch {
	case !windows && strings.IndexByte(quotable, c) >= 0:
		b.WriteByte('\\')
		b.WriteByte(c)
	case windows && (c == '*' || c == '?' || c == '['):
		b.WriteByte('[')
		b.WriteByte(c)
		b.WriteByte(']')
	default:
		b.WriteByte(c)
	}
}

// relative reports whether abs resolves pattern against the directory: on
// Windows, a word starting with a slash, a backslash or a drive is not.
func relative(pattern string) bool {
	if pattern == "" || pattern[0] == '/' {
		return false
	}
	return !windows || pattern[0] != '\\' && (len(pattern) < 2 || pattern[1] != ':')
}

// home is the home directory ~ stands for, or "" when the command set it or it
// is not known: HOME, or on Windows where HOME is unset what Git Bash makes of
// the profile variables (#181, D124).
func (p *parser) home() string {
	if p.res.fixedHome != "" {
		return p.res.fixedHome
	}
	if p.setHere("HOME") {
		return ""
	}
	return p.homeEnv()
}

// setHere reports whether the command, or a PowerShell command around it,
// set the variable name.
func (p *parser) setHere(name string) bool {
	_, ok := p.vars[name]
	return ok || p.dyn[name] || p.dyn[allVars] || p.folded(name)
}

// folded reports whether a PowerShell command around this script set the
// environment variable name.
func (p *parser) folded(name string) bool {
	return len(p.fold) > 0 && (p.fold["\x00"] || p.fold[strings.ToLower(name)])
}

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func nameStart(c byte) bool { return c == '_' || letter(c) }

// assignEnd returns the index of the = when s starts with NAME=, NAME+=,
// NAME[…]= or NAME[…]+=, or 0. partial is set for all but the first.
func assignEnd(s string) (end int, partial bool) {
	n := nameLen(s)
	if n == 0 {
		return 0, false
	}
	if n < len(s) && s[n] == '[' {
		depth := 0
		for ; n < len(s); n++ {
			if s[n] == '[' {
				depth++
			} else if s[n] == ']' {
				depth--
			}
			if depth == 0 {
				break
			}
		}
		if depth != 0 {
			return 0, false
		}
		n++
		partial = true
	}
	if n < len(s) && s[n] == '+' {
		n++
		partial = true
	}
	if n < len(s) && s[n] == '=' {
		return n, partial
	}
	return 0, false
}

// nameLen is the length of the variable name s starts with.
func nameLen(s string) int {
	if s == "" || !nameStart(s[0]) {
		return 0
	}
	n := 1
	for n < len(s) && (nameStart(s[n]) || '0' <= s[n] && s[n] <= '9') {
		n++
	}
	return n
}
