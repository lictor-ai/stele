package shell

import (
	"maps"
	"path/filepath"
	"strings"
)

// Script blocks a job runs (D107).
//
// A block given to Start-Job runs in a new process, whose location is not the
// caller's (in Windows PowerShell 5.1 it is the user's Documents folder, in
// PowerShell 7 the caller's, and -WorkingDirectory sets it, there only);
// Start-ThreadJob's in a runspace of this process whose folder stele does not
// read; Invoke-Command with -AsJob, -ComputerName, -Session or another remote
// parameter, on another machine. None is run where it is written, at the time
// it is written, or in the state the caller has. So the block is read in a
// state of its own: no variable of the caller, no folder, no parameter, the
// stack of locations empty. A relative path in it is not placed and asks, until
// the block sets its own folder to one stele can read, as the caller does.

// psJob is a script block a job runs.
type psJob struct {
	parent *psJob
	cmd    jobCmd
	// init is set for an -InitializationScript block: code that runs before the
	// job's own, in the same process, which is not read in full.
	init bool
	// sub is set for the outermost job a lexer of a word's own reads, whose
	// parent is the job the word is in.
	sub bool
	// head are the words of the statement before the block, and for another
	// block of the same command (-ScriptBlock { … } after -InitializationScript
	// { … }) those before it; tail the words after it, -ArgumentList x.
	head, tail []psTok
}

// jobCmd is the command that starts a job.
type jobCmd int8

const (
	jobStart  jobCmd = iota + 1 // Start-Job, sajb
	jobThread                   // Start-ThreadJob
	jobInvoke                   // Invoke-Command, icm: a job or remote only when its parameters say so
)

// psJobParams are the parameters, by every name, of the commands that start a
// job: PowerShell takes any unique prefix of one.
var psJobParams = map[jobCmd][]string{
	jobStart: {"name", "scriptblock", "credential", "filepath", "authentication", "initializationscript", "runas32",
		"argumentlist", "inputobject", "psversion", "definitionname", "definitionpath", "type", "workingdirectory",
		"verbose", "debug", "erroraction", "warningaction", "informationaction", "errorvariable", "warningvariable",
		"informationvariable", "outvariable", "outbuffer", "pipelinevariable"},
	jobThread: {"scriptblock", "filepath", "name", "initializationscript", "inputobject", "argumentlist", "throttlelimit",
		"streaminghost", "verbose", "debug", "erroraction", "warningaction", "informationaction", "errorvariable",
		"warningvariable", "informationvariable", "outvariable", "outbuffer", "pipelinevariable"},
	jobInvoke: {"scriptblock", "filepath", "computername", "cn", "session", "jobname", "asjob", "hidecomputername",
		"throttlelimit", "credential", "configurationname", "port", "usessl", "applicationname", "connectionuri",
		"allowredirection", "sessionoption", "authentication", "certificatethumbprint", "inputobject", "argumentlist",
		"nonewsession", "hostname", "username", "keyfilepath", "subsystem", "sshconnection", "vmid", "vmname",
		"containerid", "runasadministrator", "enablenetworkaccess", "verbose", "debug", "erroraction", "warningaction",
		"informationaction", "errorvariable", "warningvariable", "informationvariable", "outvariable", "outbuffer",
		"pipelinevariable", "eventstream"},
}

// psJobSwitches are the parameters of those commands that take no value.
var psJobSwitches = map[string]bool{"runas32": true, "asjob": true, "hidecomputername": true, "usessl": true,
	"allowredirection": true, "nonewsession": true, "runasadministrator": true, "enablenetworkaccess": true,
	"verbose": true, "debug": true}

// psJobUnreadable are the parameters that give a job code stele does not read:
// a script, an initialization script (a block is read, but runs first, in the
// process the job's own does), a job definition.
var psJobUnreadable = map[string]bool{"filepath": true, "initializationscript": true, "definitionname": true, "definitionpath": true}

// psRemote are the parameters of Invoke-Command that name another machine, or
// a job: a script block it is given runs there, or later, and not here.
var psRemote = map[string]bool{"asjob": true, "computername": true, "cn": true, "session": true, "hostname": true,
	"connectionuri": true, "vmname": true, "vmid": true, "containerid": true, "sshconnection": true}

// jobIndex is the index of the word of a statement that names its command,
// past an assignment ($j = …), the call operators and casts, and the command
// it is, lower case and with no module: Start-Job, Microsoft.PowerShell.Core\Start-Job.
func jobIndex(toks []psTok) (int, jobCmd) {
	i := 0
	if len(toks) > 2 && toks[1].kind == psWordK && !toks[1].quoted && psAssign[toks[1].text] {
		i = 2
	}
	for i < len(toks) && (isCast(toks[i]) || (toks[i].kind == psWordK && !toks[i].quoted && (toks[i].text == "&" || toks[i].text == "."))) {
		i++
	}
	if i >= len(toks) || toks[i].kind != psWordK || toks[i].quoted || toks[i].dynamic || toks[i].param || strings.IndexByte(toks[i].text, 0) >= 0 {
		return -1, 0
	}
	name := strings.ToLower(stripCasts(toks[i].text))
	if j := strings.LastIndexAny(name, `\/`); j >= 0 && strings.Contains(name[:j], ".") && !strings.ContainsAny(name[:j], ":") {
		name = name[j+1:]
	}
	switch name {
	case "start-job", "sajb":
		return i, jobStart
	case "start-threadjob":
		return i, jobThread
	case "invoke-command", "icm":
		return i, jobInvoke
	}
	return -1, 0
}

// jobBlock is the job a block opened after the words of a statement runs, nil
// for a block that is no job's: it follows Start-Job, Start-ThreadJob or
// Invoke-Command, or one of their parameters, written on after another block
// of the same command, or is an -InitializationScript.
func (l *psLexer) jobBlock(toks []psTok, parent *psJob) *psJob {
	if len(toks) == 0 {
		return nil
	}
	var head []psTok
	var cmd jobCmd
	if l.contOpen && l.cont != nil && toks[0].kind == psWordK && toks[0].param {
		head = append(append([]psTok{}, l.cont.head...), toks...)
		cmd = l.cont.cmd
	} else {
		head = toks
		if i, c := jobIndex(toks); i >= 0 {
			cmd = c
		}
	}
	last := toks[len(toks)-1]
	init := false
	if last.kind == psWordK && last.param && !last.quoted && cmd != jobInvoke {
		name, _, _ := strings.Cut(last.text, ":")
		if n, _, has, ok := psParam(name, psJobParams[jobStart]); ok && !has && n == "initializationscript" {
			init = true
			if cmd == 0 {
				cmd = jobStart // its owner is not known: a new process, as Start-Job's
			}
		}
	}
	if cmd == 0 {
		return nil
	}
	return &psJob{parent: parent, cmd: cmd, init: init, head: head, sub: parent == nil && l.inherit}
}

// args are the words the command that started the job is given, before the
// block and after it.
func (j *psJob) args() []psTok {
	var a []psTok
	if i, _ := jobIndex(j.head); i >= 0 {
		a = append(a, j.head[i+1:]...)
	} else {
		a = append(a, j.head...)
	}
	return append(a, j.tail...)
}

// remote reports whether an Invoke-Command's block runs elsewhere: it is a job
// (-AsJob), or has a computer name, a session or a connection of any kind,
// written as a parameter or as a word that is none: Invoke-Command srv { … }.
func (j *psJob) remote() bool {
	args := j.args()
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.kind == psWordK && a.param {
			name, _, _, ok := psParam(a.text, psJobParams[jobInvoke])
			if ok && psRemote[name] {
				return true
			}
			if ok && !psJobSwitches[name] && !strings.Contains(a.text, ":") && i+1 < len(args) && !args[i+1].param {
				i++ // its value
				for args[i].comma && i+1 < len(args) {
					i++
				}
			}
			continue
		}
		if a.kind == psRedirK || a.kind == psMergeK {
			continue
		}
		return true // a word of no parameter: the computer name
	}
	return false
}

// effective is the job whose state the block is read in, nil for none: an
// Invoke-Command that runs here is read in place.
func (j *psJob) effective() *psJob {
	for j != nil && j.cmd == jobInvoke && !j.remote() {
		j = j.parent
	}
	return j
}

// outer is the job the block of j is written in.
func (j *psJob) outer() *psJob { return j.parent.effective() }

// within reports whether j is c, or written in it.
func (j *psJob) within(c *psJob) bool {
	for ; j != nil; j = j.outer() {
		if j == c {
			return true
		}
	}
	return false
}

// jobFrame is the state of the reader before a job's block, kept to be put back
// after it.
type jobFrame struct {
	dir, loc, net                 string
	dirOK, dirLost, dirMissing    bool
	dirSess, dirParam             bool
	netOK, netMissing, netTouched bool
	moves, deferred, netDeferred  bool
	stk                           psStacks
	vars                          map[string]string
	params                        []psFrame
	ptaint                        map[string]bool
	// What code stele cannot read in a job of its own process, or machine, did to
	// the session's variables and environment stays in the job (D102, D107).
	blind, typedAll, hidden, pathSet, alias, drives bool
	set, typed                                      map[string]bool
}

// enterJob moves the reader to the state of the block the next statement is in:
// out of the blocks it left, and into the ones it entered.
func (p *psReader) enterJob(j *psJob) {
	j = j.effective()
	if j == p.cur {
		return
	}
	for p.cur != nil && !j.within(p.cur) {
		p.leaveJob()
	}
	var chain []*psJob
	for x := j; x != p.cur; x = x.outer() {
		chain = append(chain, x)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		p.pushJob(chain[i])
	}
}

// pushJob reads a job's block in a state of its own: nothing the caller set,
// no folder and no .NET folder, until the block sets one, or the job starts in
// -WorkingDirectory.
func (p *psReader) pushJob(j *psJob) {
	wd, wdOK := "", false
	if j.cmd == jobStart {
		wd, wdOK = p.jobDir(j)
	}
	p.jobArgs(j)
	p.frames = append(p.frames, jobFrame{p.dir, p.loc, p.net, p.dirOK, p.dirLost, p.dirMissing, p.dirSess, p.dirParam,
		p.netOK, p.netMissing, p.netTouched, p.moves, p.deferred, p.netDeferred, p.stk, p.vars, p.params, p.ptaint,
		p.blind, p.typedAll, p.hidden, p.pathSet, p.alias, p.drives, maps.Clone(p.set), maps.Clone(p.typed)})
	p.cur = j
	p.vars, p.params, p.ptaint, p.stk = map[string]string{}, nil, nil, newStacks(false) // a new process, or runspace: no location pushed, and it is known (D108)
	p.loc, p.dirSess, p.dirParam = "", false, false
	p.moves, p.deferred, p.netDeferred, p.netTouched = false, false, false, false
	p.dir, p.dirOK, p.dirLost, p.dirMissing = "", false, false, true
	p.net, p.netOK, p.netMissing = "", false, true
	if wdOK {
		p.dir, p.dirOK, p.dirMissing = wd, true, false
		p.net, p.netOK, p.netMissing = wd, true, false
	}
	if j.cmd == jobInvoke {
		p.remote++
	}
	if j.init {
		p.res.over = true // it runs first, in the process, and stele does not follow what it leaves
	}
}

// leaveJob puts the state of the caller back.
func (p *psReader) leaveJob() {
	n := len(p.frames)
	f, j := p.frames[n-1], p.cur
	p.frames = p.frames[:n-1]
	touched := p.netTouched
	p.dir, p.loc, p.net, p.dirOK, p.dirLost, p.dirMissing, p.dirSess, p.dirParam = f.dir, f.loc, f.net, f.dirOK, f.dirLost, f.dirMissing, f.dirSess, f.dirParam
	p.netOK, p.netMissing, p.netTouched, p.moves, p.deferred, p.netDeferred = f.netOK, f.netMissing, f.netTouched, f.moves, f.deferred, f.netDeferred
	p.stk, p.vars, p.params, p.ptaint = f.stk, f.vars, f.params, f.ptaint
	p.cur = j.outer()
	if j.cmd != jobThread {
		// A new process, or another machine: what ran there is not what the
		// caller's variables, environment and folder hold.
		p.blind, p.typedAll, p.hidden, p.pathSet, p.alias, p.drives, p.set, p.typed = f.blind, f.typedAll, f.hidden, f.pathSet, f.alias, f.drives, f.set, f.typed
	}
	if j.cmd == jobInvoke {
		p.remote--
	}
	if j.cmd == jobThread && touched {
		// A thread job runs in this process: the folder it set is the one the
		// caller's .NET paths are placed in, at a time no one can tell.
		p.netUnknown()
	}
}

// jobDir is the folder a job starts in when -WorkingDirectory names it by an
// absolute path (PowerShell 7's; Windows PowerShell 5.1 has no such parameter and
// does not start the job): its location and its .NET folder.
func (p *psReader) jobDir(j *psJob) (string, bool) {
	args := j.args()
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.kind != psWordK || !a.param {
			continue
		}
		name, _, has, ok := psParam(a.text, psJobParams[jobStart])
		if !ok || name != "workingdirectory" {
			continue
		}
		v := psTok{kind: psWordK}
		switch {
		case has:
			v = psTok{kind: psWordK, text: a.text[strings.Index(a.text, ":")+1:], quoted: a.quoted, dynamic: a.dynamic}
		case i+1 < len(args) && args[i+1].kind == psWordK && !args[i+1].param:
			v = args[i+1]
		default:
			return "", false
		}
		s, ok := p.value(v)
		if !ok || s == "" || !filepath.IsAbs(psPath(s)) {
			return "", false
		}
		d, ok := p.abs(s)
		if !ok || p.gone(d) {
			return "", false
		}
		return d, true
	}
	return "", false
}

// jobArgs reads the parameters of a job that give it code stele does not read.
func (p *psReader) jobArgs(j *psJob) {
	if j.cmd == jobInvoke {
		return
	}
	for _, a := range j.args() {
		if a.kind != psWordK || !a.param {
			continue
		}
		if name, _, _, ok := psParam(a.text, psJobParams[j.cmd]); ok && psJobUnreadable[name] {
			p.unreadableJob(j.cmd)
		}
	}
}

// unreadableJob notes a job that runs code stele does not read. It writes what
// it writes where it does, not in the caller's folder, so the hook asks and the
// caller keeps its state. A thread job's code runs in this process: it may set
// the .NET folder and the environment too.
func (p *psReader) unreadableJob(cmd jobCmd) {
	p.res.over = true
	if cmd == jobThread {
		p.setItem("env", "")
		p.netUnknown()
	}
}

// netUnknown notes that the .NET folder is set, to one stele does not know, at
// a time it does not know: a relative .NET path from now on asks.
func (p *psReader) netUnknown() {
	p.netTouched = true
	if p.netDeferred {
		p.res.over = true // a body wrote a path placed in the folder it was written in
	}
	p.netOK, p.netMissing = false, true
}

// holdsBlock reports whether a word names a variable that holds a script block
// the command wrote.
func (p *psReader) holdsBlock(a psTok) bool {
	if a.kind != psWordK || a.param {
		return false
	}
	parts := strings.Split(a.text, "\x00")
	for k := 1; k < len(parts); k += 2 {
		if p.blocks[unscoped(strings.ToLower(parts[k]))] {
			return true
		}
	}
	return false
}

// startJob reads a statement that starts a job with no block written after
// it: -FilePath, -DefinitionName, -ScriptBlock $sb, or no script at all. A
// block kept in a variable was read where it was written, and what it wrote
// there is not where the job writes it.
func (p *psReader) startJob(st psStmt, words []psTok) {
	i, cmd := jobIndex(words)
	if i != 0 || (cmd != jobStart && cmd != jobThread) || st.blk {
		return
	}
	known := false
	for _, a := range words[1:] {
		if a.kind == psWordK && a.param {
			if name, _, _, ok := psParam(a.text, psJobParams[cmd]); ok && psJobUnreadable[name] {
				p.unreadableJob(cmd)
				return
			}
			continue
		}
		known = known || p.holdsBlock(a)
	}
	switch {
	case !known:
		p.unreadableJob(cmd) // a block stele cannot read, or none
	case p.deferred || p.netDeferred:
		p.res.over = true // a relative path in it was placed where it is written, not where the job runs it
	}
}
