package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lictor-ai/stele/internal/adapter"
	"github.com/lictor-ai/stele/internal/install"
)

// A write to a name that comes from a command's output or from input asks with
// its own reason, not the one for a command too big to read (D127).
func TestHookInputNameReason(t *testing.T) {
	root := project(t, hookRules)
	ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: "p1", Cwd: root, Command: "touch $(git ls-files)"}
	a := beforeBash(ev, adapter.Switches{})
	for _, want := range []string{"command's output", "Write the name out"} {
		if !strings.Contains(strings.ToLower(a.Ask), strings.ToLower(want)) {
			t.Errorf("the ask lacks %q:\n%s", want, a.Ask)
		}
	}
	if strings.Contains(a.Ask, "read in full") || strings.Contains(a.Ask, "64 files") {
		t.Errorf("the reason for a command too big to read:\n%s", a.Ask)
	}

	// Both reasons, when both hold.
	var names []string
	for i := range 70 {
		names = append(names, fmt.Sprintf("a%02d", i))
	}
	ev.Command = "touch $(git ls-files); touch " + strings.Join(names, " ")
	a = beforeBash(ev, adapter.Switches{})
	if !strings.Contains(a.Ask, "read in full") || !strings.Contains(a.Ask, "command's output") {
		t.Errorf("want both reasons:\n%s", a.Ask)
	}
}

// For an agent that cannot ask (Codex, whose ask is a deny), the text says
// what to change.
func TestInputNameRefusal(t *testing.T) {
	msg := install.AskInputNameMessage(adapter.Words{Agent: "Codex", Shell: "shell", NoAsk: true})
	for _, want := range []string{"command's output", "does not let this command run", "Write the name out in the command"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, msg)
		}
	}
}

// The note for a folder a formatter rewrote names a command that runs:
// stele check of a folder fails (D127).
func TestHookFormatFolderNote(t *testing.T) {
	root := project(t, hookRules)
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"gofmt -w src", "gofmt -w ."} {
		o, out := hook(t, bash(command, root, "p-"+command, ""), "--remind=off")
		note := o.HookSpecificOutput.AdditionalContext
		if !strings.Contains(note, "Run stele check,") || strings.Contains(note, "stele check src") || strings.Contains(note, "stele check ./") {
			t.Errorf("%s: %s", command, out)
		}
	}
}
