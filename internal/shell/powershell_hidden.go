package shell

import (
	"path/filepath"
	"slices"
	"strings"
)

// Writes to variables and the environment that no assignment names (#228).
//
// stele follows a variable only while it sees every write to it, and a write
// it does not see leaves a known value that is stale: a later path is then
// the wrong file, which is worse than an unknown one. So what can write a
// variable or an environment variable in a way stele does not follow is read
// here, in the words of every statement before the statement itself, and
// made unknown: the variable it names, or, when it names none stele can
// read, everything (opaque).

// psHazards are the texts in a word, in lower case and without the marks of a
// variable, that call code stele cannot read in this process, or reach the
// session's state other than by name: a member of $ExecutionContext (its
// SessionState, InvokeProvider and InvokeCommand), a script block made from a
// string or run with .Invoke(), a runspace, assemblies and types loaded from
// code. They are calls and members, not names: $ExecutionContext on its own,
// or [System.Management.Automation.PSCredential], is a value that runs
// nothing. Such code may move the folder too.
var psHazards = []string{
	"executioncontext.", "executioncontext[", "scriptblock]::", ".sessionstate", "runspace]::", ".runspace",
	"runspacefactory", ".pscmdlet", "pscmdlet.", ".psvariable", "invokecommand.", ".invokecommand",
	".invoke", "::invoke", ".dynamicinvoke", "[powershell]::", "powershell]::", "[reflection.",
	"system.reflection", "[activator]::", "activator]::", "appdomain]::", "appdomain.",
}

// psPrograms are the program names stele knows: a bare one runs a program,
// which cannot change the session's folder, variables or environment.
var psPrograms = map[string]bool{"go": true, "npm": true, "npx": true, "node": true, "python": true, "python3": true,
	"py": true, "pip": true, "pip3": true, "cargo": true, "rustc": true, "dotnet": true, "make": true, "cmake": true,
	"gcc": true, "g++": true, "clang": true, "java": true, "javac": true, "mvn": true, "gradle": true, "yarn": true,
	"pnpm": true, "bun": true, "deno": true, "docker": true, "kubectl": true, "terraform": true, "ssh": true, "scp": true,
	"rsync": true, "grep": true, "sed": true, "awk": true, "find": true, "tar": true, "zip": true, "unzip": true,
	"msbuild": true, "pytest": true, "ruff": true, "eslint": true, "tsc": true, "prettier": true, "gofmt": true,
	"gh": true, "stele": true, "ping": true, "ipconfig": true, "whoami": true, "hostname": true, "tasklist": true,
	"taskkill": true, "where": true, "nuget": true, "composer": true, "php": true, "ruby": true, "gem": true,
	"bundle": true, "rake": true}

// psBuiltins are the cmdlets and aliases of PowerShell itself that a PATH or
// PSModulePath cannot replace: a command is an alias, a function or a cmdlet
// before it is a file found on the path.
var psBuiltins = map[string]bool{"get-date": true, "select-string": true, "sls": true, "select-object": true, "select": true,
	"where-object": true, "where": true, "foreach-object": true, "sort-object": true, "sort": true, "measure-object": true,
	"measure": true, "group-object": true, "group": true, "format-table": true, "ft": true, "format-list": true, "fl": true,
	"out-null": true, "out-string": true, "out-host": true, "write-error": true, "write-warning": true, "write-verbose": true,
	"write-debug": true, "convertto-json": true, "convertfrom-json": true, "get-process": true, "get-command": true,
	"get-location": true, "pwd": true, "gl": true, "get-random": true, "start-sleep": true, "sleep": true, "join-path": true,
	"split-path": true, "get-host": true, "get-service": true, "get-member": true, "compare-object": true, "diff": true,
	"get-filehash": true, "get-help": true, "test-connection": true, "get-childitem": true, "get-alias": true,
	"set-strictmode": true, "get-unique": true, "get-module": true, "get-psdrive": true, "clear-host": true, "cls": true}

// psProgram reports whether a bare command name keeps the session as it is
// under a PATH that was changed: a program stele knows, or a name with the
// extension of one, which no PowerShell script has.
func psProgram(name string) bool {
	if psPrograms[name] || psBuiltins[name] {
		return true
	}
	switch filepath.Ext(name) {
	case ".exe", ".cmd", ".bat", ".com":
		return true
	}
	return false
}

// psBindParams are the parameters that bind a variable by name, in lower
// case: the common -OutVariable and its kin, Tee-Object's -Variable, and the
// ones web cmdlets and Import-LocalizedData take. PowerShell takes any unique
// prefix of a parameter and the aliases -ov, -ev, -wv, -iv, -pv and -sv.
var psBindParams = []string{"outvariable", "errorvariable", "warningvariable", "informationvariable",
	"pipelinevariable", "variable", "sessionvariable", "responseheadersvariable", "statuscodevariable", "bindingvariable"}

// bindParam reports whether a parameter, as written without its dash and
// value, may bind a variable.
func bindParam(name string) bool {
	if len(name) < 2 {
		return false
	}
	switch name {
	case "ov", "ev", "wv", "iv", "pv", "sv":
		return true
	}
	if strings.HasSuffix(name, "variable") {
		return true
	}
	for _, n := range psBindParams {
		if strings.HasPrefix(n, name) {
			return true
		}
	}
	return false
}

// psImplicit are the variables PowerShell sets or refuses to set without an
// assignment naming them: $_ in a pipeline, $Matches after -match, $args and
// the rest. One the command assigns is never a known string.
var psImplicit = map[string]bool{
	"_": true, "psitem": true, "args": true, "input": true, "matches": true, "error": true,
	"foreach": true, "switch": true, "this": true, "lastexitcode": true, "?": true, "$": true, "^": true,
	"psboundparameters": true, "myinvocation": true, "pscmdlet": true, "null": true, "true": true, "false": true,
	"pshome": true, "psscriptroot": true, "pscommandpath": true, "profile": true, "pid": true, "host": true,
	"shellid": true, "psversiontable": true, "psedition": true, "iswindows": true, "islinux": true,
	"ismacos": true, "iscoreclr": true, "executioncontext": true, "stacktrace": true, "event": true,
	"eventargs": true, "eventsubscriber": true, "sender": true, "nestedpromptlevel": true, "psculture": true,
	"psuiculture": true, "consolefilename": true, "psdebugcontext": true, "pssenderinfo": true,
}

// statement reads one statement: what its words do that no command in it
// names, then the statement.
func (p *psReader) statement(st psStmt) {
	if !st.inh {
		p.enterJob(st.job)
	} else if st.job != nil {
		// A job's block written in a word or a string, "$(Start-Job { … })": it
		// is read in the block the word is in, and ends with the statement.
		base := p.cur
		root := st.job
		for !root.sub {
			root = root.parent
		}
		root.parent = base
		p.enterJob(st.job)
		defer func() {
			for p.cur != base {
				p.leaveJob()
			}
		}()
	}
	if st.later {
		p.later++
		defer func() { p.later-- }()
	}
	if st.async {
		p.async++
		defer func() { p.async-- }()
	}
	// The blocks that may not run the statement is in (D111). A statement read out
	// of a word, a string or a group is read where the statement it is in is: its
	// own blocks are in the chains of that one, and end with it.
	keep := -1
	switch {
	case st.grp:
		p.sync(st, st.conds, p.pcont || continues(st.toks))
	case st.inh:
		p.sync(st, append(slices.Clone(p.pconds), st.conds...), p.pcont || continues(st.toks))
	default:
		p.pconds, p.pcont = st.conds, continues(st.toks)
		p.sync(st, st.conds, p.pcont)
		keep = len(p.chains)
	}
	p.prologue(st)
	if keep >= 0 {
		p.joinTo(keep)
	}
	p.read(st)
}

// forget notes code stele cannot read that cannot move the folder: it may set
// any variable or environment variable, or give one a type or make it
// read-only so a later assignment fails. No variable or environment variable
// is known from then on (#228).
func (p *psReader) forget() {
	if p.later > 0 {
		p.writes = true // when the body is called
		return
	}
	p.leavable()
	p.unknownItem()
	p.blind = true
}

// lose notes code that may change the folder: Set-Location in a script, a
// module or code run from text. A path the command writes by a relative path
// from then on is not placed, and the command is not read in full (D102). In a
// body that is not run here, the folder is lost when the body is called.
func (p *psReader) lose() {
	if p.later > 0 {
		p.moves = true
		return
	}
	p.leavable()
	p.moved()
	p.blind = true
	p.dirOK = false
	p.dirLost = true
	p.netOK = false // it may set the .NET folder too (#234)
	p.netTouched = true
	if p.netDeferred {
		p.res.over = true
	}
	p.stk = newStacks(p.persist)
	p.stk.unk = true // it may have pushed or popped (D108)
}

// opaque notes code stele cannot read, run in this process: it may do what
// forget says, and change the folder.
func (p *psReader) opaque() {
	p.forget()
	p.constrained()
	p.lose()
}

// constrained notes code stele cannot read that ran: it may have made a
// variable read-only or typed, so a later assignment fails or changes what is
// assigned. No variable is a known string from then on (#226, D102). In a body
// not run here, when it is called.
func (p *psReader) constrained() {
	if p.later > 0 {
		p.hidden = true
		return
	}
	p.typedAll = true
}

// call notes the call of a function or a script block the command defined,
// whose body stele read: it does what its statements did, and moves the
// folder only if one of them did, or ran code stele cannot read.
func (p *psReader) call() {
	p.leavable() // the body may break or continue the loop it is called in
	if p.hidden {
		p.constrained()
	}
	if p.writes {
		p.forget()
	}
	if p.moves {
		p.lose()
	}
}

// forgetVar makes the variable a name writes unknown: the name as written,
// lower case, with its scope, $script:n, or its drive, ${variable:n}, which
// the variable it names does not know.
func (p *psReader) forgetVar(name string) {
	p.bodyWrites()
	delete(p.vars, name)
	base := unscoped(name)
	if p.touched == nil {
		p.touched = map[string]bool{}
	}
	p.touched[name], p.touched[base] = true, true
	delete(p.vars, base)
	switch {
	case automatic(base):
		p.unset(base)
	case strings.Contains(base, ":"):
		if _, drive, item, ok := psProvider(base); ok {
			p.setItem(drive, item)
		}
	}
}

// headIndex is the index of the first word of a statement that is no
// redirection, its target, or cast: the one a group runs first, as the
// command.
func headIndex(toks []psTok) int {
	for i := 0; i < len(toks); i++ {
		switch t := toks[i]; {
		case t.kind == psMergeK:
		case t.kind == psRedirK:
			i++
		case isCast(t):
		default:
			return i
		}
	}
	return -1
}

// prologue reads what a statement's words run or write besides the command:
// groups and $(...) in them, in the order they are evaluated and before the
// command, the parameters that bind a variable, and the forms that reach
// variables and the environment other than by name.
func (p *psReader) prologue(st psStmt) {
	head := headIndex(st.toks)
	for i := range st.toks {
		t := st.toks[i]
		switch t.kind {
		case psGroupK:
			// The command's own group runs first and always, as the statement
			// it is; one anywhere else may not run, or run more than once:
			// it forgets what it assigns, and records nothing.
			depth := st.depth + 1
			if i == head {
				depth = st.depth
			}
			p.groups(t, depth)
		case psWordK:
			p.word(st, i)
		}
	}
}

// word reads one word of a statement for what it does besides being a value.
func (p *psReader) word(st psStmt, i int) {
	t := st.toks[i]
	if t.deep {
		p.res.over = true // nested deeper than stele reads: not read in full (D101)
		p.opaque()
	}
	if len(t.subs) > 0 {
		p.groups(psTok{group: t.subs}, st.depth+1)
	}
	if t.param {
		p.param(st.toks, i)
		return
	}
	if t.dynamic && len(t.text) > 1 && t.text[0] == '@' && !t.quoted {
		p.forgetAll() // a splat: -OutVariable may be in what it passes
		return
	}
	if strings.IndexByte(t.text, 0) >= 0 {
		parts := strings.Split(t.text, "\x00")
		for j := 1; j < len(parts); j += 2 {
			name := strings.ToLower(parts[j])
			if p.blocks[name] && !p.assigned(st.toks, i) {
				p.call() // a script block kept in a variable: it may be run from here
			}
		}
	}
	if strings.Contains(strings.ToLower(t.text), "currentdirectory") {
		// [IO.Directory]::SetCurrentDirectory, [Environment]::CurrentDirectory:
		// the .NET folder. The statement sets it itself when it starts with
		// the call, which stele reads whole; anywhere else, a string a
		// script runs or a form stele does not read, it may be set to what
		// stele does not know (#234).
		l := strings.ToLower(strings.ReplaceAll(t.text, "\x00", ""))
		if t.quoted || i != headIndex(st.toks) || !(strings.HasSuffix(l, "]::currentdirectory") || strings.HasSuffix(l, "]::setcurrentdirectory")) {
			p.netLost()
		}
	}
	if t.quoted {
		return // a string is only text
	}
	lower := strings.ReplaceAll(strings.ToLower(t.text), "\x00", "")
	for _, h := range psHazards {
		if strings.Contains(lower, h) {
			p.opaque()
			break
		}
	}
	if strings.Contains(lower, "psdefaultparametervalues") {
		p.forget() // a default for a parameter may be -OutVariable
		p.constrained()
	}
	if strings.Contains(t.text, ".$") || strings.Contains(t.text, ".'") || strings.Contains(t.text, `."`) ||
		(strings.HasSuffix(t.text, ".") && len(t.text) > 1 && !strings.HasSuffix(t.text, "..") && i+1 < len(st.toks) && st.toks[i+1].kind == psGroupK) {
		// a member named by a variable or a string, $sb.$m(), $sb.'Invoke'(),
		// $sb.('Inv'+'oke')(): it may be Invoke.
		p.opaque()
	}
	if strings.Contains(lower, "[ref]") {
		// [ref]$n gives what it is set through: $r.Value = 'b', or a call that
		// sets it. The variable is no known string from then on.
		p.constrain([]psTok{t})
		if lower == "[ref]" && i+1 < len(st.toks) {
			p.constrain(st.toks[i+1 : i+2])
		}
	}
}

// param reads a parameter for the variable it binds: Get-Date -OutVariable n,
// -ov n, -OutVar:n, Tee-Object -Variable n, -pv n. The cmdlet sets it, or for
// a pipeline variable, sets it in the block that follows.
func (p *psReader) param(toks []psTok, i int) {
	t := toks[i]
	name, val, has := strings.Cut(strings.ToLower(t.text[1:]), ":")
	if !bindParam(name) {
		return
	}
	var v psTok
	switch {
	case has && val != "":
		v = psTok{kind: psWordK, text: t.text[strings.Index(t.text, ":")+1:], quoted: t.quoted, dynamic: t.dynamic}
	case i+1 < len(toks) && !toks[i+1].param && toks[i+1].kind != psRedirK && toks[i+1].kind != psMergeK:
		v = toks[i+1]
	default:
		return
	}
	p.bindVar(v)
}

// bindVar makes the variable a parameter names unknown: a name stele cannot
// read, or no word, may be any.
func (p *psReader) bindVar(v psTok) {
	if v.kind != psWordK || v.dynamic {
		p.forgetAll()
		return
	}
	s, ok := p.value(v)
	if !ok {
		p.forgetAll()
		return
	}
	p.forgetVar(strings.ToLower(strings.TrimPrefix(s, "+")))
}

// psScript reports whether a command written as name runs a PowerShell
// script in this process: a path to a .ps1 or .psm1, or one with no
// extension, which PowerShell finds a .ps1 for; or a .ps1 or .psm1 found on
// the path. A module-qualified cmdlet, Microsoft.PowerShell.Utility\Get-Date,
// is not.
func psScript(name string) bool {
	i := strings.LastIndexAny(name, `\/`)
	base := name[i+1:]
	switch strings.ToLower(filepath.Ext(base)) {
	case ".ps1", ".psm1":
		return true
	case "":
	default:
		return false
	}
	if i < 0 {
		return false
	}
	if mod := name[:i]; strings.Contains(base, "-") && strings.Contains(mod, ".") && !strings.ContainsAny(mod, `\/:`) && mod != "." && mod != ".." {
		return false
	}
	return true
}

// psLoads are the commands that load and run code in this process: Import-Module
// runs the module's script, Add-Type compiles code that may set any variable
// of the environment, and using module does both.
var psLoads = map[string]bool{"import-module": true, "ipmo": true, "import-pssession": true,
	"add-type": true, "add-pssnapin": true, "asnp": true, "using": true}

// psAliases are the commands that make a name for a command, which then runs
// as it, a function or a script stele does not know.
var psAliases = map[string]bool{"set-alias": true, "sal": true, "new-alias": true, "nal": true, "import-alias": true, "ipal": true}

// psDrives are the commands that make a drive, which may be on the
// environment or variables.
var psDrives = map[string]bool{"new-psdrive": true, "ndr": true, "mount": true}

// callee reads the command of a statement, for what running it does to the
// variables and the environment. head is its word, viaOp whether & or . ran it.
func (p *psReader) callee(head psTok, words []psTok, viaOp bool) {
	lower := strings.ToLower(head.text)
	if head.kind != psWordK || head.dynamic || strings.IndexByte(head.text, 0) >= 0 {
		if name, ok := strings.CutPrefix(lower, "\x00"); viaOp && ok && strings.HasSuffix(name, "\x00") && p.blocks[strings.TrimSuffix(name, "\x00")] && !head.dynamic {
			return // a script block the command defined: word has read what it does
		}
		if viaOp {
			p.opaque() // & $q, . $q, & (expr): code stele cannot name
		}
		return
	}
	if viaOp || !head.quoted {
		if psScript(head.text) {
			p.opaque()
			return
		}
	}
	if head.quoted && !viaOp {
		return
	}
	switch {
	case lower == "add-type":
		if !addsAssembly(words[1:]) {
			p.forget()
			p.constrained() // it compiles code: a call of it may set a variable, but not move the folder
		}
	case psLoads[lower]:
		p.opaque()
	case p.fns[unscoped(lower)]:
		p.call() // a function the command defined: it runs again
	case psAliases[lower]:
		p.alias = true
	case psDrives[lower]:
		p.drives = true
	case lower == "function" || lower == "filter" || lower == "workflow":
		if len(words) > 1 && words[1].kind == psWordK && !words[1].dynamic {
			if p.fns == nil {
				p.fns = map[string]bool{}
			}
			p.fns[unscoped(strings.ToLower(words[1].text))] = true
		}
	case lower == "get-variable" || lower == "gv":
		p.getVariable(words[1:])
	case lower == "get-item" || lower == "gi" || lower == "get-childitem" || lower == "gci" || lower == "dir" || lower == "ls":
		p.getItems(words[1:])
	case lower == "invoke-command" || lower == "icm":
		p.invokeCommand(words[1:])
	default:
		if _, known := psCommands[lower]; !known && (p.alias || p.pathSet) && !psReadOnly[lower] && !psItemCmds[lower] && !psKeywords[lower] &&
			lower != "" && (letter(lower[0]) || lower[0] == '_') && !strings.ContainsAny(lower, `\/`) {
			switch {
			case p.alias:
				p.opaque() // an alias may have named it
			case psProgram(lower):
				// a program: the folder is kept, and a .ps1 of its name the changed
				// PATH finds first is a limit (D102)
			default:
				p.opaque() // a script, or a module the changed path loads, may move the folder
			}
		}
	}
}

// getVariable reads Get-Variable, which gives the variable itself: set
// through (Get-Variable n).Value, .Options or .Attributes, it keeps its value
// when a later assignment fails, or is another. The variables it names are no
// known string; all are, for none stele can read. -ValueOnly gives the value.
func (p *psReader) getVariable(args []psTok) {
	for _, a := range args {
		if a.kind == psWordK && a.param {
			if name, _, _ := strings.Cut(strings.ToLower(a.text[1:]), ":"); len(name) >= 2 && strings.HasPrefix("valueonly", name) {
				return
			}
		}
	}
	named := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.kind == psWordK && a.param {
			name, _, has := strings.Cut(strings.ToLower(a.text[1:]), ":")
			switch {
			case name != "" && strings.HasPrefix("scope", name):
				if !has && i+1 < len(args) {
					i++
				}
			case name != "" && (strings.HasPrefix("name", name) || strings.HasPrefix("include", name) || strings.HasPrefix("exclude", name)):
				if has {
					p.typeName(psTok{kind: psWordK, text: a.text[strings.Index(a.text, ":")+1:], quoted: a.quoted, dynamic: a.dynamic})
					named = true
				}
			}
			continue
		}
		p.typeName(a)
		named = true
	}
	if !named {
		p.typedAll = true
		p.forgetAll()
	}
}

// typeName makes the variable a word names no known string: a name that is
// not one stele can read, or has a wildcard, is every variable.
func (p *psReader) typeName(t psTok) {
	if t.kind != psWordK || t.dynamic {
		p.typedAll = true
		p.forgetAll()
		return
	}
	v, ok := p.value(t)
	if !ok || strings.ContainsAny(v, "*?[") || v == "" {
		p.typedAll = true
		p.forgetAll()
		return
	}
	if p.typed == nil {
		p.typed = map[string]bool{}
	}
	name := unscoped(strings.ToLower(v))
	p.typed[name] = true
	delete(p.vars, name)
}

// getItems reads the commands that give an item of a drive: on variable:
// it is the variable itself, as Get-Variable gives it. An argument stele
// cannot read is a path far more often than variable:n, and is not followed.
func (p *psReader) getItems(args []psTok) {
	for _, a := range args {
		if a.kind == psWordK && a.param {
			if _, rest, has := strings.Cut(a.text, ":"); !has || rest == "" {
				continue
			}
			a.text, a.param = a.text[strings.Index(a.text, ":")+1:], false
		}
		if a.kind != psWordK || a.dynamic {
			continue // a name stele cannot read: a path, mostly
		}
		v, ok := p.value(a)
		if !ok {
			continue
		}
		if _, drive, item, prov := psProvider(v); prov && drive == "variable" {
			p.typeName(psTok{kind: psWordK, text: strings.TrimLeft(item, `/\`)})
		} else if !prov && p.loc == "variable" {
			p.typeName(psTok{kind: psWordK, text: v})
		}
	}
	if len(args) == 0 && p.loc == "variable" {
		p.typedAll = true
		p.forgetAll()
	}
}

// invokeCommand reads Invoke-Command: a script block written after it is read
// where it is; anything else, a block in a variable, a file or a session, runs
// code stele cannot see.
func (p *psReader) invokeCommand(args []psTok) {
	// A command that runs on another machine, or as a job, runs code that cannot
	// move this session's folder or set its variables (D107).
	// A word that is no parameter's may be the script block ($sb) as well as a
	// computer name: only a parameter says it is remote.
	for _, a := range args {
		if a.kind == psWordK && a.param {
			if name, _, _, ok := psParam(a.text, psJobParams[jobInvoke]); ok && psRemote[name] {
				// A block kept in a variable was read where it was written, which is
				// not where it runs, as for Start-Job $sb (D107).
				if p.deferred || p.netDeferred {
					for _, w := range args {
						if p.holdsBlock(w) {
							p.res.over = true
						}
					}
				}
				return
			}
		}
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.kind == psWordK && a.param {
			name, _, has, ok := psParam(a.text, psJobParams[jobInvoke])
			code := name == "scriptblock" || name == "filepath"
			if ok && !has && !code && !psJobSwitches[name] && i+1 < len(args) && !args[i+1].param {
				i++ // its value is an argument, not code
				for args[i].comma && i+1 < len(args) {
					i++
				}
			} else if !ok && !has && i+1 < len(args) && !args[i+1].param && (strings.EqualFold(a.text, "-args") || strings.HasPrefix("argumentlist", strings.ToLower(a.text[1:]))) {
				i++
				for args[i].comma && i+1 < len(args) {
					i++
				}
			}
			continue
		}
		p.opaque()
		return
	}
}

// assigned reports whether the word at i is the variable a statement
// assigns: $s = …
func (p *psReader) assigned(toks []psTok, i int) bool {
	if _, ok := varName(toks[i]); !ok {
		return false
	}
	return i+1 < len(toks) && toks[i+1].kind == psWordK && !toks[i+1].quoted && psAssign[toks[i+1].text]
}

// fileVar reads ${C:\x.txt} = 'a', which writes the file, and ${function:f} =
// and ${alias:q} =, which make a command.
func (p *psReader) fileVar(w psTok) {
	raw := strings.Trim(w.text, "\x00")
	if _, drive, _, ok := psProvider(raw); ok {
		if drive == "function" || drive == "alias" {
			p.alias = true
		}
		return
	}
	if (len(raw) >= 3 && raw[1] == ':' && letter(raw[0])) || (!windows && strings.HasPrefix(raw, "/")) {
		p.addTok(psTok{text: raw, quoted: true}, Redirect, true)
	}
}

// psKeywords are the words that start a statement and are no command.
var psKeywords = map[string]bool{"if": true, "else": true, "elseif": true, "foreach": true, "for": true, "while": true,
	"do": true, "until": true, "switch": true, "try": true, "catch": true, "finally": true, "return": true,
	"break": true, "continue": true, "throw": true, "param": true, "begin": true, "process": true, "end": true,
	"default": true, "in": true, "exit": true, "trap": true, "data": true, "class": true, "enum": true}

// addsAssembly reports whether an Add-Type only loads an assembly by name,
// -AssemblyName System.Web, with no code to compile.
func addsAssembly(args []psTok) bool {
	named := false
	for i, a := range args {
		if a.kind != psWordK {
			return false
		}
		if a.param {
			name, _, _ := strings.Cut(strings.ToLower(a.text[1:]), ":")
			if len(name) < 2 || !strings.HasPrefix("assemblyname", name) {
				return false
			}
			named = true
			continue
		}
		if i == 0 || !args[i-1].param || strings.Contains(args[i-1].text, ":") {
			return false
		}
	}
	return named
}
