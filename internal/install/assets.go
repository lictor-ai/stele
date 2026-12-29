package install

import (
	_ "embed"
	"strings"
	"text/template"
	"unicode/utf8"

	"github.com/lictor-ai/stele/internal/adapter"
)

// blockMessage is what the agent reads when the hook pauses a write to show
// it the rules. It is a file, not a string in the code, because it is one of
// the two texts that decide whether stele works at all: tune it there.
//
//go:embed assets/block-message.tmpl
var blockMessage string

var blockTemplate = template.Must(template.New("block-message").Parse(blockMessage))

// BlockRule is one rule in a block message.
type BlockRule struct {
	ID, Text string
}

// BlockMessage renders the message for a write to path that needs rules, w
// naming the agent's tools. note, when set, says something the agent should
// know, such as stele.md failing to parse.
func BlockMessage(w adapter.Words, path string, rules []BlockRule, note string) string {
	return BlockMessageMore(w, path, rules, 0, note)
}

// BlockMessageMore is BlockMessage with more rules left out, counted.
func BlockMessageMore(w adapter.Words, path string, rules []BlockRule, more int, note string) string {
	var b strings.Builder
	err := blockTemplate.Execute(&b, struct {
		Words adapter.Words
		Path  string
		Rules []BlockRule
		More  int
		Note  string
	}{w, path, rules, more, note})
	if err != nil {
		panic(err) // the template is compiled in and tested
	}
	return strings.TrimSpace(b.String())
}

// bashMessage is what the agent reads when the hook stops a shell command
// that writes files with rules (#57): use the write tools, which stele sees.
//
//go:embed assets/bash-message.tmpl
var bashMessage string

var bashTemplate = template.Must(template.New("bash-message").Parse(bashMessage))

// BashMessage renders the message for a shell command that writes paths.
// rules are those the agent has not seen; w and note are as for
// BlockMessage.
func BashMessage(w adapter.Words, paths []string, rules []BlockRule, note string) string {
	return BashMessageMore(w, paths, rules, 0, note)
}

// BashMessageMore is BashMessage with more rules left out, counted.
func BashMessageMore(w adapter.Words, paths []string, rules []BlockRule, more int, note string) string {
	var b strings.Builder
	err := bashTemplate.Execute(&b, struct {
		Words adapter.Words
		Paths string
		Rules []BlockRule
		More  int
		Note  string
	}{w, strings.Join(paths, ", "), rules, more, note})
	if err != nil {
		panic(err) // the template is compiled in and tested
	}
	return strings.TrimSpace(b.String())
}

// askMessage is what the user reads in the agent's permission prompt when
// the agent writes one of stele's own files.
//
//go:embed assets/ask-message.tmpl
var askMessage string

var askTemplate = template.Must(template.New("ask-message").Parse(askMessage))

// refuseMessage is what the agent reads instead when it cannot ask the user
// from a hook (Words.NoAsk): the write is refused, and the agent told to
// leave the change to the user.
//
//go:embed assets/refuse-message.tmpl
var refuseMessage string

var refuseTemplate = template.Must(template.New("refuse-message").Parse(refuseMessage))

// overMessage is what the user (or, for an agent that cannot ask, the agent)
// reads when a shell command is more than stele reads in full (D101).
//
//go:embed assets/over-message.tmpl
var overMessage string

var overTemplate = template.Must(template.New("over-message").Parse(overMessage))

// AskOverMessage is the ask for a shell command stele did not read in full:
// too many files, too long or too complex (#229). For an agent that cannot
// ask, it is the refusal: split the command.
func AskOverMessage(w adapter.Words) string {
	var b strings.Builder
	if err := overTemplate.Execute(&b, struct{ Words adapter.Words }{w}); err != nil {
		panic(err) // the template is compiled in and tested
	}
	return strings.TrimSpace(b.String())
}

// AskMessage renders the prompt for a write to path, one of stele's own
// files, w naming the agent. For an agent that cannot ask, it is the
// refusal the agent reads.
func AskMessage(w adapter.Words, path string) string {
	return askMessageFor(w, path, false, false)
}

// AskKeyFolderMessage is AskMessage for path, a folder that holds stele's
// signing key, such as stele's config directory or one above it.
func AskKeyFolderMessage(w adapter.Words, path string) string {
	return askMessageFor(w, path, true, false)
}

// AskUncheckedMessage is AskMessage for path, which may be one of stele's own
// files: the hook could not tell within its checks on disk (#209).
func AskUncheckedMessage(w adapter.Words, path string) string {
	return askMessageFor(w, path, false, true)
}

// AskNetFolderMessage is AskOverMessage for a PowerShell command in a session
// that outlives its calls, which writes a relative path through .NET: the
// folder .NET places it in is the process's, which stele does not know, as an
// earlier call, or this command, may have set it (D104).
func AskNetFolderMessage(w adapter.Words) string {
	m := "stele: this " + w.Shell + " command writes a path through .NET (such as [IO.File]::WriteAllText) that is relative, and the folder .NET places it in is the process's, which stele does not know: an earlier call, or this command, may have set it, so stele cannot tell which file it is. A file a scoped rule covers, or one of stele's own files, may be the one. "
	return m + sessionFix(w, "use an absolute path, or set [IO.Directory]::SetCurrentDirectory with a full path first in the same command, which stele then reads")
}

// AskSessionMessage is AskOverMessage for a PowerShell command in a session
// that outlives its calls, which writes a path that depends on an environment
// variable, a variable or a drive that an earlier call may have set (D104).
func AskSessionMessage(w adapter.Words) string {
	m := "stele: this " + w.Shell + " command writes a path that depends on an environment variable, a variable or a drive that an earlier call may have set, so stele cannot tell which file it is. A file a scoped rule covers, or one of stele's own files, may be the one. "
	return m + sessionFix(w, "write the path out in full, or assign the variable in the same command")
}

// AskInputNameMessage is the ask for a shell command that writes a file named
// by a command's output or by input, which stele cannot tell (D127). For an
// agent that cannot ask, it is the refusal: write the name out.
func AskInputNameMessage(w adapter.Words) string {
	m := "stele: this " + w.Shell + " command writes a file whose name comes from a command's output or from input ($(…), read, mapfile or xargs), so stele cannot tell which file it is. A file a scoped rule covers, or one of stele's own files, may be the one. "
	if w.NoAsk {
		return m + "stele cannot ask the user from " + w.Agent + ", so it does not let this command run. Write the name out in the command."
	}
	return m + "Allow it only if you accept that; the agent can write the name out in the command."
}

func sessionFix(w adapter.Words, fix string) string {
	if w.NoAsk {
		return "stele cannot ask the user from " + w.Agent + ", so it does not let this command run. " + fix + "."
	}
	return "Allow it only if you accept that; the agent can " + fix + "."
}

func askMessageFor(w adapter.Words, path string, keyFolder, unchecked bool) string {
	t := askTemplate
	if w.NoAsk {
		t = refuseTemplate
	}
	var b strings.Builder
	if err := t.Execute(&b, struct {
		Words     adapter.Words
		Path      string
		KeyFolder bool
		Unchecked bool
	}{w, path, keyFolder, unchecked}); err != nil {
		panic(err) // the template is compiled in and tested
	}
	return strings.TrimSpace(b.String())
}

// violationMessage is what the agent reads when a write it just made breaks
// a rule stele can check. It is the other text that decides whether stele
// works: tune it there.
//
//go:embed assets/violation-message.tmpl
var violationMessage string

var violationTemplate = template.Must(template.New("violation-message").Parse(violationMessage))

// Violation is one place in a violation message.
type Violation struct {
	Line, Column             int
	RuleID, Excerpt, Message string
}

// MaxMessage bounds a violation message, in bytes, for every agent. The
// number is Claude Code's: it passes a hook text on in full only up to
// 10,000 characters; past that Claude sees a preview.
const MaxMessage = 9000

// maxRuleMessage bounds one rule's message, in characters.
const maxRuleMessage = 200

// ViolationMessage renders the message for violations found in a write to
// path, w naming the agent's tools. more counts those left out. blocking
// picks the wording: fix these now, or fix them if they are part of the
// change. A rule's message is cut to maxRuleMessage characters, and
// violations are left out, counted in more, until the whole fits in
// MaxMessage.
func ViolationMessage(w adapter.Words, path string, vs []Violation, more int, blocking bool) string {
	return ViolationMessageWithin(w, path, vs, more, blocking, MaxMessage)
}

// ViolationMessageWithin is ViolationMessage fitting in limit bytes, for a
// message that shares its text with others. With no violation left it may
// still be longer.
func ViolationMessageWithin(w adapter.Words, path string, vs []Violation, more int, blocking bool, limit int) string {
	cut := make([]Violation, len(vs))
	for i, v := range vs {
		v.Message = truncate(v.Message, maxRuleMessage)
		v.Excerpt = truncate(v.Excerpt, maxRuleMessage)
		cut[i] = v
	}
	for n := len(cut); ; n-- {
		s := renderViolations(w, path, cut[:n], more+len(cut)-n, blocking)
		if len(s) <= limit || n == 0 {
			return s
		}
	}
}

func renderViolations(w adapter.Words, path string, vs []Violation, more int, blocking bool) string {
	var b strings.Builder
	err := violationTemplate.Execute(&b, struct {
		Words      adapter.Words
		Path       string
		Violations []Violation
		More       int
		Blocking   bool
	}{w, path, vs, more, blocking})
	if err != nil {
		panic(err) // the template is compiled in and tested
	}
	return strings.TrimSpace(b.String())
}

// FitRules returns how many of n rules, kept whole and in order, fit in a
// message within limit bytes; render renders it with the first k. Rules are
// not cut: an agent may pass a hook text on in full only up to a size (Claude
// Code's is 10,000 characters), and a rule cut off in a preview would count
// as shown. It is 0
// when not even one fits.
func FitRules(n, limit int, render func(k int) string) int {
	lo, hi := 0, n // the answer is in [lo, hi]
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if len(render(mid)) <= limit {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// truncate cuts s to n characters, marking the cut with "…".
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}
