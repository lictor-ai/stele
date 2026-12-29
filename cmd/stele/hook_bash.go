package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/lictor-ai/stele/internal/adapter"
	"github.com/lictor-ai/stele/internal/backstop"
	"github.com/lictor-ai/stele/internal/install"
	"github.com/lictor-ai/stele/internal/journal"
	"github.com/lictor-ai/stele/internal/scope"
	"github.com/lictor-ai/stele/internal/session"
	"github.com/lictor-ai/stele/internal/shell"
)

// beforeBash decides a PreShell call (#57). A file written through the
// shell is never shown its rules or checked, so a command that writes one a
// scoped rule covers is stopped, once per file and turn, and the agent sent
// to the write tools. One that changes stele's own files asks the user, as a
// write does (#52). stele reads the command; it never runs it, and a
// command that writes nothing costs a parse.
func beforeBash(ev adapter.Event, sw adapter.Switches) adapter.Answer {
	var res shell.Result
	if ev.Dialect == adapter.PowerShell {
		// Codex's shell on Windows (D77), and Claude Code's PowerShell tool,
		// whose process folder is unknown (D104).
		res = shell.ReadPowerShellIn(ev.Command, ev.Cwd, !ev.Persistent)
	} else {
		res = shell.Read(ev.Command, ev.Cwd)
	}
	targets := res.Targets
	var asks, unchecked, roots []string
	folders := 0 // asks for a folder that holds stele's signing key
	rels := map[string][]string{}
	for _, t := range targets {
		var o bashOutcome
		if !spent() {
			o = bashTarget(ev, t)
		}
		// Past the call's looks what was found may be wrong: the target may
		// be one of stele's own, so it is asked for (#209).
		if spent() {
			unchecked = append(unchecked, filepath.ToSlash(t.Path))
			continue
		}
		switch {
		case o.ask != "":
			asks = append(asks, o.ask)
			if o.folder {
				folders++
			}
		case o.root != "":
			if _, seen := rels[o.root]; !seen {
				roots = append(roots, o.root)
			}
			rels[o.root] = append(rels[o.root], o.rel)
		}
	}

	// One answer for the command: any deny wins, as it does in the agent. The
	// projects share one message, so they share its budget.
	var a adapter.Answer
	budget := install.MaxMessage
	for _, root := range roots {
		r := bashRoot(ev, sw, root, rels[root], budget)
		if r.Deny {
			a.Deny, a.Reason = true, joinNotes(a.Reason, r.Reason)
			budget -= len(r.Reason) + len("\n\n")
		}
		a.Context = joinNotes(a.Context, r.Context)
		a.Warning = joinLines(a.Warning, r.Warning)
	}
	if !a.Deny && len(asks) > 0 {
		ask := install.AskMessage
		if folders == len(asks) {
			ask = install.AskKeyFolderMessage
		}
		a.Ask = ask(wordsFor(ev), showPath(shownPaths(asks)))
	}
	if !a.Deny && len(unchecked) > 0 {
		a.Ask = joinNotes(a.Ask, install.AskUncheckedMessage(wordsFor(ev), showPath(shownPaths(unchecked))))
	}
	// A command stele did not read in full may hold a write it never saw: ask
	// (D101). A deny above wins, and this follows when it runs again.
	if !a.Deny && res.Over {
		over := install.AskOverMessage(wordsFor(ev))
		switch {
		case res.NetFolder && res.SessionSet:
			over = joinNotes(install.AskNetFolderMessage(wordsFor(ev)), install.AskSessionMessage(wordsFor(ev)))
		case res.NetFolder:
			over = install.AskNetFolderMessage(wordsFor(ev))
		case res.SessionSet:
			over = install.AskSessionMessage(wordsFor(ev))
		}
		if res.Input {
			// The file is named by a command's output or by input (D127): its
			// own reason, with the other when the command is also too much.
			named := install.AskInputNameMessage(wordsFor(ev))
			if res.InputOnly {
				over = named
			} else {
				over = joinNotes(named, over)
			}
		}
		a.Ask = joinNotes(a.Ask, over)
	}
	return a
}

// wordsFor is the agent's words for ev, naming its shell tool as the event
// does: Claude Code's PowerShell tool is not its Bash.
func wordsFor(ev adapter.Event) adapter.Words {
	w := agent.Words()
	if ev.ShellName != "" {
		w.Shell = ev.ShellName
	}
	return w
}

// bashOutcome is what one target of a shell command needs: an ask naming
// it, or the project it writes in and its path there, or neither.
type bashOutcome struct {
	ask       string
	folder    bool // the ask is for a folder that holds stele's signing key
	root, rel string
}

// formatFolder is the project and the folder (relative to its root) of a target
// that is a folder a formatter rewrites, gofmt -w . or black src (D127): every
// file in it may change. ok is false for any other target.
func formatFolder(t shell.Target) (root, rel string, ok bool) {
	if t.Kind != shell.ToolInPlace {
		return "", "", false
	}
	info, err := stat(t.Path)
	if err != nil || !info.IsDir() {
		return "", "", false
	}
	root, err = findRoot(t.Path)
	if err != nil || !usesStele(root) {
		return "", "", false
	}
	rel, err = filepath.Rel(root, t.Path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", false
	}
	return root, filepath.ToSlash(rel), true
}

// bashTarget decides one target of a shell command.
func bashTarget(ev adapter.Event, t shell.Target) bashOutcome {
	if root, rel, ok := formatFolder(t); ok {
		if guarded(root, rel, t.Path) {
			return bashOutcome{ask: rel}
		}
		// A folder is shown with a slash: "./" for the root.
		if rel == "." {
			return bashOutcome{root: root, rel: "./"}
		}
		return bashOutcome{root: root, rel: rel + "/"}
	}
	root, rel, ok := target(t.Path)
	// The agent's settings the session loads, wherever they are (#56).
	if !(ok && guarded(root, rel, t.Path)) && loadsSettings(ev, t.Path) {
		return bashOutcome{ask: filepath.ToSlash(t.Path)}
	}
	if !ok {
		// stele's signing key, outside every project (#152).
		r := resolved(t.Path)
		if hit := signingKey(t.Path, r); hit != keyMissed {
			return bashOutcome{ask: filepath.ToSlash(t.Path), folder: hit == keyAbove}
		}
		// Outside every project, but a link may lead into one.
		if r != "" {
			if rroot, rrel, ok := target(r); ok && guarded(rroot, rrel, r) {
				return bashOutcome{ask: rrel}
			}
		}
		return bashOutcome{}
	}
	// Before stele.json is read, as for a Write.
	if guarded(root, rel, t.Path) {
		return bashOutcome{ask: rel}
	}
	if !t.Kind.Writes() {
		return bashOutcome{} // a removal or a copy matters only for stele's own files
	}
	return bashOutcome{root: root, rel: rel}
}

// maxShownPaths is how many paths a message for paths stele could not check
// names; the rest are counted. Each can be 4 KiB.
const maxShownPaths = 3

// shownPaths is paths joined for a message, past maxShownPaths counted.
func shownPaths(paths []string) string {
	if len(paths) <= maxShownPaths {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:maxShownPaths], ", "), len(paths)-maxShownPaths)
}

// bashRoot decides the files, relative to root, that a shell command writes
// in one project. Its deny reason holds the rules that fit in budget bytes.
// With --remind=off it never denies: the agent is told the files go
// unchecked.
func bashRoot(ev adapter.Event, sw adapter.Switches, root string, rels []string, budget int) adapter.Answer {
	// Whether a file has rules is known only from the index, so a failure
	// here comes before stele can tell go test > out.txt from a source
	// file: it warns, never blocks, even with block_on_error.
	fail := func(err error) adapter.Answer {
		return adapter.Answer{Warning: "stele: rules not enforced for this " + wordsFor(ev).Shell + " command: " + err.Error()}
	}
	key, err := loadKey()
	if err != nil {
		return fail(err)
	}
	idx, note, err := freshIndex(root, key)
	if err != nil {
		return fail(err)
	}

	// Only a scoped rule stops a command: a rule with no scope covers every
	// file, and would stop go test > out.txt. It is still shown.
	var files []backstop.BashFile
	for _, rel := range rels {
		f := backstop.BashFile{File: rel}
		hit := false
		dir, isDir := strings.CutSuffix(rel, "/") // a folder a formatter rewrites (D127)
		for _, e := range idx.Rules {
			if isDir && scope.AppliesUnder(e.Scope, dir) || !isDir && scope.Applies(e.Scope, rel) {
				f.Rules = append(f.Rules, backstopRule(e))
				hit = hit || scoped(e.Scope)
			}
		}
		if hit {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return adapter.Answer{Context: note}
	}
	// With --remind=off the hook never stops a command: the agent is told.
	if sw.RemindOff {
		return adapter.Answer{Context: joinNotes(note, throughBash(ev, files))}
	}

	// Decide inside the update, so the deny is saved before it is answered.
	// The files denied are not known before the decision: the fit counts
	// them all, which only errs on the short side.
	all := make([]string, len(files))
	for i, f := range files {
		all[i] = showPath(f.File)
	}
	fit := func(rs []backstop.Rule) int {
		k := install.FitRules(len(rs), budget, func(k int) string {
			return install.BashMessageMore(wordsFor(ev), all, blockRules(rs[:k]), len(rs)-k, note)
		})
		// The first message shows at least one rule, or a rule too long
		// for any would never be shown; a later project's may show none,
		// and its Write shows them.
		if budget == install.MaxMessage {
			k = max(k, 1)
		}
		return k
	}
	var d backstop.BashDecision
	_, err = session.UpdateWithin(root, ev.SessionID, now(), key, sessionWait(), func(st *session.State) error {
		in := backstop.BashInput{PromptID: ev.PromptID, AgentID: ev.AgentID, Files: files,
			Start: hookStart(), Now: now(), Window: batchWindow(), Fit: fit}
		d, *st = backstop.DecideBash(in, *st)
		return nil
	})
	if err != nil {
		return fail(err)
	}
	if !d.Deny {
		return adapter.Answer{Context: joinNotes(note, throughBash(ev, files))}
	}
	record(root, key, &journal.DeniedRecord{Header: logHeader(idx.Project, ev, ev.AgentID), Prompt: ev.PromptID,
		Via: "shell", Files: d.Files, Rules: ruleIDs(d.Rules), More: d.More})
	paths := make([]string, len(d.Files))
	for i, f := range d.Files {
		paths[i] = showPath(f)
	}
	return adapter.Answer{Deny: true, Reason: install.BashMessageMore(wordsFor(ev), paths, blockRules(d.Rules), d.More, note)}
}

// scoped reports whether patterns name files: a scope with an include, not
// only exclusions.
func scoped(patterns []string) bool {
	for _, p := range patterns {
		if !strings.HasPrefix(p, "!") {
			return true
		}
	}
	return false
}

// throughBash is the note for files a shell command writes unchecked.
func throughBash(ev adapter.Event, files []backstop.BashFile) string {
	notes := make([]string, len(files))
	for i, f := range files {
		next := "Run stele check " + showPath(f.File)
		if strings.HasSuffix(f.File, "/") { // a folder: stele check takes files (D127)
			next = "Run stele check, which checks the changed files"
		}
		notes[i] = unchecked(showPath(f.File), "it was written through "+wordsFor(ev).Shell+". "+next)
	}
	return joinNotes(notes...)
}
