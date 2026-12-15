package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lictor-ai/stele/internal/adapter"
	"github.com/lictor-ai/stele/internal/install"
)

// bash is a PreToolUse payload for a Bash command run in cwd.
func bash(command, cwd, prompt, agent string) map[string]any {
	return map[string]any{
		"hook_event_name": "PreToolUse", "session_id": "s1", "prompt_id": prompt, "agent_id": agent, "cwd": cwd,
		"tool_name": "Bash", "tool_use_id": "toolu_1",
		"tool_input": map[string]any{"command": command, "description": "write a file"},
	}
}

// writeGo writes a.go through Bash, the way agents do it.
const writeGo = "cat > a.go <<'EOF'\npackage a\n\nfunc f(x, y int) bool { return x > y }\nEOF"

func denied(o hookOutput) bool { return o.HookSpecificOutput.PermissionDecision == "deny" }

// A Bash command that writes a file a scoped rule covers is stopped once
// per file and turn, and the agent is sent to Write and Edit (#57).
func TestHookBash(t *testing.T) {
	root := project(t, hookRules)
	advance := clock(t, time.Date(2026, 10, 24, 9, 0, 0, 0, time.UTC))

	// 1. A command that writes nothing: no answer, and nothing written.
	if _, out := hook(t, bash("ls -la && go test ./... 2>&1", root, "p1", "")); out != "" {
		t.Errorf("a command that writes nothing: %q", out)
	}
	if _, err := os.Stat(filepath.Join(root, ".stele")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a command that writes nothing created .stele: %v", err)
	}
	// 3. A file only unscoped rules cover, such as a log, is let through.
	if o, out := hook(t, bash("go test ./... > out.txt", root, "p1", "")); denied(o) {
		t.Errorf("a write to out.txt was stopped: %s", out)
	}

	// 4. The first write of a.go is stopped, with the rules.
	o, _ := hook(t, bash(writeGo, root, "p1", ""))
	if !denied(o) {
		t.Fatalf("the heredoc write went through: %+v", o)
	}
	reason := o.HookSpecificOutput.PermissionDecisionReason
	for _, want := range []string{"a.go", "Write or Edit", "Never build SQL", "Log through the shared logger"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason lacks %q:\n%s", want, reason)
		}
	}
	if strings.Contains(reason, "x > y") {
		t.Errorf("reason quotes the heredoc body:\n%s", reason)
	}

	// 6. A parallel call, before the agent can have read it: stopped again.
	advance(100 * time.Millisecond)
	if o, _ := hook(t, bash(writeGo, root, "p1", "")); !denied(o) {
		t.Error("a parallel call went through")
	}
	// 5. The same command run again goes through, unchecked, and says so.
	advance(600 * time.Millisecond)
	o, _ = hook(t, bash(writeGo, root, "p1", ""))
	if denied(o) {
		t.Fatalf("the command run again was stopped: %s", o.HookSpecificOutput.PermissionDecisionReason)
	}
	if !strings.Contains(o.HookSpecificOutput.AdditionalContext, "stele check a.go") {
		t.Errorf("context %q should say to run stele check", o.HookSpecificOutput.AdditionalContext)
	}

	// 8. A subagent has its own record.
	if o, _ := hook(t, bash(writeGo, root, "p1", "sub1")); !denied(o) {
		t.Error("a subagent's first Bash write went through")
	}
	// 7. A new turn starts over.
	advance(time.Minute)
	if o, _ := hook(t, bash(writeGo, root, "p2", "")); !denied(o) {
		t.Error("a new turn's first Bash write went through")
	}
	// 9. The Write the agent makes instead goes through: it has the rules.
	advance(600 * time.Millisecond)
	if o, out := hook(t, write(filepath.Join(root, "a.go"), "p2", "")); denied(o) {
		t.Errorf("the Write after a Bash deny was stopped: %s", out)
	}
	// 14. cd moves where the command writes.
	if o, _ := hook(t, bash("cd internal && echo 'package x' > x.go", root, "p2", "")); !denied(o) || !strings.Contains(o.HookSpecificOutput.PermissionDecisionReason, "internal/x.go") {
		t.Errorf("a write after cd: %+v", o)
	}
}

// A heredoc given to a shell is its script: what it writes is stopped like a
// command's, and a heredoc given to a program that only reads it is not (#275).
func TestHookBashHeredocShell(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Date(2026, 10, 24, 9, 0, 0, 0, time.UTC))
	for i, c := range []struct {
		name, command string
		deny          bool
	}{
		{"bash", "bash <<'E'\necho 'package a' > a.go\nE", true},
		{"sudo sh -s", "sudo sh -s <<E\necho 'package a' > a.go\nE", true},
		{"a here-string", "bash <<< \"echo 'package a' > a.go\"", true},
		{"a script file", "bash run.sh <<E\necho 'package a' > a.go\nE", false},
		{"ssh", "ssh host bash <<E\necho 'package a' > a.go\nE", false},
		{"python", "python - <<E\nopen('a.go', 'w')\nE", false},
	} {
		prompt := "p" + strconv.Itoa(i)
		if o, out := hook(t, bash(c.command, root, prompt, "")); denied(o) != c.deny {
			t.Errorf("%s: denied = %v, want %v: %s", c.name, denied(o), c.deny, out)
		}
	}
}

// A whole payload, as Claude Code sends it, pointed at the project.
func TestHookBashPayload(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	data, err := os.ReadFile(filepath.Join(testdata, "hook", "pre-bash.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]any
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	p["cwd"] = root
	o, out := hook(t, p)
	if !denied(o) || !strings.Contains(o.HookSpecificOutput.PermissionDecisionReason, "internal/db/query.go") {
		t.Errorf("the recorded payload: %s", out)
	}
}

// bigRules is stele.md with one 3 KB rule per extension, so that four of
// them do not fit in one message.
func bigRules(exts ...string) string {
	var b strings.Builder
	for i, e := range exts {
		if i > 0 {
			b.WriteString("\n---\n\n")
		}
		fmt.Fprintf(&b, "scope: [\"**/*.%s\"]\n\nRule for %s files. %s\n", e, e, strings.Repeat("Keep it short. ", 200))
	}
	return b.String()
}

// A deny holds no more rules than fit in Claude Code's 10,000 characters;
// the rest are shown on the next write, not marked shown and lost.
func TestHookFitsTheRules(t *testing.T) {
	exts := []string{"go", "ts", "py", "rs"}
	t.Run("Bash", func(t *testing.T) {
		root := project(t, bigRules(exts...))
		advance := clock(t, time.Now())
		o, _ := hook(t, bash("sed -i s/a/b/ a.go b.ts c.py d.rs", root, "p1", ""))
		reason := o.HookSpecificOutput.PermissionDecisionReason
		if !denied(o) || len(reason) > install.MaxMessage || !strings.Contains(reason, "more rules") {
			t.Fatalf("deny of %d bytes:\n%.300s", len(reason), reason)
		}
		shown := countRules(reason, exts)
		// The Writes the agent makes instead show the rest, file by file.
		advance(time.Second)
		for i, e := range exts {
			o, _ := hook(t, write(filepath.Join(root, string(rune('a'+i))+"."+e), "p1", ""))
			if got := countRules(o.HookSpecificOutput.PermissionDecisionReason, exts); got > 0 {
				shown += got
			}
			advance(time.Second)
		}
		if shown != len(exts) {
			t.Errorf("%d of %d rules shown in all", shown, len(exts))
		}
	})
	t.Run("Write", func(t *testing.T) {
		root := project(t, strings.ReplaceAll(bigRules(exts...), "scope: [\"**/*.", "scope: [\"x.go\", \"**/*."))
		advance := clock(t, time.Now())
		shown := 0
		for range 5 {
			o, _ := hook(t, write(filepath.Join(root, "x.go"), "p1", ""))
			if !denied(o) {
				break
			}
			reason := o.HookSpecificOutput.PermissionDecisionReason
			if len(reason) > install.MaxMessage {
				t.Fatalf("deny of %d bytes", len(reason))
			}
			shown += countRules(reason, exts)
			advance(time.Second)
		}
		if shown != len(exts) {
			t.Errorf("%d of %d rules shown before the write went through", shown, len(exts))
		}
	})
	t.Run("two projects share one budget", func(t *testing.T) {
		root := project(t, bigRules("go", "ts"))
		clock(t, time.Now())
		if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "sub", "stele.md"), []byte(bigRules("py", "rs")), 0o644); err != nil {
			t.Fatal(err)
		}
		o, _ := hook(t, bash("sed -i s/a/b/ a.go b.ts sub/c.py sub/d.rs", root, "p1", ""))
		if reason := o.HookSpecificOutput.PermissionDecisionReason; !denied(o) || len(reason) > install.MaxMessage {
			t.Errorf("deny of %d bytes over two projects", len(reason))
		}
	})
}

// countRules counts the big rules a message holds.
func countRules(msg string, exts []string) int {
	n := 0
	for _, e := range exts {
		if strings.Contains(msg, "Rule for "+e+" files.") {
			n++
		}
	}
	return n
}

// 2. A command that writes outside every stele project is left alone.
func TestHookBashOutsideProjects(t *testing.T) {
	project(t, hookRules)
	clock(t, time.Now())
	elsewhere := t.TempDir()
	if _, out := hook(t, bash(writeGo, elsewhere, "p1", "")); out != "" {
		t.Errorf("a write outside every project: %q", out)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, ".stele")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".stele created outside a project: %v", err)
	}
}

// 10. A Bash command that changes one of stele's own files asks the user,
// as a Write does (#52).
func TestHookBashAsksForOwnFiles(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	// Never the real user's settings.
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t.Setenv("CFG", cfg)
	for command, rel := range map[string]string{
		"echo '{}' > .claude/settings.json":                     ".claude/settings.json",
		"sed -i s/a/b/ .claude/settings.local.json":             ".claude/settings.local.json",
		`echo '{"disableAllHooks": true}' > $CFG/settings.json`: "settings.json",
		"echo '# x' >> stele.md":                                "stele.md",
		"sed -i s/a/b/ stele.json":                              "stele.json",
		"rm .stele/index.json":                                  ".stele/index.json",
		"cp x sub/stele.md":                                     "sub/stele.md",
		"mv stele.lock old.lock":                                "stele.lock",
		"truncate -s 0 stele.lock":                              "stele.lock",
		"cd sub && touch x > stele.md":                          "sub/stele.md",
		"echo x > .claude/rules/stele-rules.md":                 ".claude/rules/stele-rules.md",
		"rm .claude/rules/stele-rules.md":                       ".claude/rules/stele-rules.md",
	} {
		o, out := hook(t, bash(command, root, "p1", ""))
		if !asks(t, o, rel) {
			t.Errorf("%q: want an ask naming %s, got %s", command, rel, out)
		}
	}
	// With a file the rules cover in the same command, the deny wins.
	if o, _ := hook(t, bash("echo x >> stele.md; "+writeGo, root, "p1", "")); !denied(o) {
		t.Errorf("an own file and a.go: %+v", o)
	}
	// A link from outside every project into stele.md (last: link skips the
	// test where links need a privilege).
	outside := t.TempDir()
	link(t, filepath.Join(root, "stele.md"), filepath.Join(outside, "rules.md"), false)
	if o, out := hook(t, bash("echo x > rules.md", outside, "p1", "")); !asks(t, o, "stele.md") {
		t.Errorf("a link to stele.md: %s", out)
	}
}

// The files and folders touch, mkdir and git make are seen: one that is
// stele's own, or a .git below the root, which ends the project there, asks
// as a Write of it does. One a scoped rule covers is no write of content,
// and is never stopped: only a write is shown the rules.
func TestHookBashCreates(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	for command, rel := range map[string]string{
		"git init src":                          "src/.git",
		"git -C src init":                       "src/.git",
		"git clone https://h.example/o/lib.git": "lib/.git",
		"git worktree add wt":                   "wt/.git",
		"git submodule add ../lib vendor/lib":   "vendor/lib/.git",
		"touch src/stele.json":                  "src/stele.json",
		"mkdir -p src/.git":                     "src/.git",
		"mkdir -p sub/.stele":                   "sub/.stele",
		"touch .claude/settings.local.json":     ".claude/settings.local.json",
	} {
		o, out := hook(t, bash(command, root, "p1", ""))
		if !asks(t, o, rel) {
			t.Errorf("%q: want an ask naming %s, got %s", command, rel, out)
		}
	}
	for _, command := range []string{
		"git status", "git log --oneline -5", "git -C src status", "git diff HEAD~1",
		"touch notes.txt", "mkdir build", "touch internal/new.go", "mkdir -p internal/db",
		"git init ../elsewhere",
	} {
		if o, out := hook(t, bash(command, root, "p1", "")); out != "" {
			t.Errorf("%q: want no answer, got %+v (%s)", command, o, out)
		}
	}
	// PowerShell's New-Item, mkdir and git, read the same way.
	ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: "p1", Cwd: root, Dialect: adapter.PowerShell}
	for _, command := range []string{"git init src", "New-Item -ItemType Directory -Path src/.git", "mkdir src/.git", "ni src/stele.json"} {
		ev.Command = command
		if a := beforeBash(ev, adapter.Switches{}); a.Ask == "" {
			t.Errorf("PowerShell %q: want an ask, got %+v", command, a)
		}
	}
	for _, command := range []string{"git status", "mkdir build", "New-Item -ItemType Directory internal/db"} {
		ev.Command = command
		if a := beforeBash(ev, adapter.Switches{}); a.Ask != "" || a.Deny {
			t.Errorf("PowerShell %q: want neither ask nor deny, got %+v", command, a)
		}
	}
}

// 11. With --remind=off the hook never stops a command: the agent is told
// the file is unchecked. An own file is still asked about.
func TestHookBashRemindOff(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	o, out := hook(t, bash(writeGo, root, "p1", ""), "--installed=v1", "--remind=off")
	if denied(o) || !strings.Contains(o.HookSpecificOutput.AdditionalContext, "stele check a.go") {
		t.Errorf("remind off: %s", out)
	}
	if o, out := hook(t, bash("echo x >> stele.md", root, "p1", ""), "--installed=v1", "--remind=off"); !asks(t, o, "stele.md") {
		t.Errorf("remind off, own file: %s", out)
	}
}

// 12. When stele itself fails it cannot tell a log from a source file, so a
// Bash command is let through with a warning, even with block_on_error.
func TestHookBashFailurePolicy(t *testing.T) {
	clock(t, time.Now())
	noKey := func(t *testing.T) {
		old := keyDir
		keyDir = func() (string, error) { return "", errors.New("no config directory") }
		t.Cleanup(func() { keyDir = old })
	}
	t.Run("default: allow and warn", func(t *testing.T) {
		root := project(t, hookRules)
		noKey(t)
		if o, out := hook(t, bash(writeGo, root, "p1", "")); denied(o) || !strings.Contains(o.SystemMessage, "no config directory") {
			t.Errorf("want a warning, got %s", out)
		}
	})
	t.Run("block_on_error: still only a warning", func(t *testing.T) {
		root := project(t, hookRules)
		noKey(t)
		if err := os.WriteFile(filepath.Join(root, "stele.json"), []byte(`{"block_on_error": true}`), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, command := range []string{writeGo, "go vet ./... > vet.txt"} {
			if o, out := hook(t, bash(command, root, "p1", "")); denied(o) || !strings.Contains(o.SystemMessage, "no config directory") {
				t.Errorf("%q: want a warning, got %s", command, out)
			}
		}
	})
	t.Run("a command that writes nothing never reads the key", func(t *testing.T) {
		root := project(t, hookRules)
		noKey(t)
		if _, out := hook(t, bash("ls", root, "p1", "")); out != "" {
			t.Errorf("ls: %q", out)
		}
	})
}

// 13. A command writing into two projects is stopped once, naming both, and
// each project keeps its own record.
func TestHookBashTwoRoots(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "stele.md"), []byte("scope: [\"**/*.go\"]\n\nSub rule.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	o, out := hook(t, bash(writeGo+"\necho 'package b' > sub/b.go", root, "p1", ""))
	reason := o.HookSpecificOutput.PermissionDecisionReason
	if !denied(o) || !strings.Contains(reason, "a.go") || !strings.Contains(reason, "b.go") || !strings.Contains(reason, "Sub rule.") {
		t.Fatalf("two roots: %s", out)
	}
	for _, dir := range []string{root, sub} {
		if _, err := os.Stat(filepath.Join(dir, ".stele", "state")); err != nil {
			t.Errorf("no session state in %s: %v", dir, err)
		}
	}
}

// 15. Git Bash's /c/... paths are Windows paths.
func TestHookBashMSYSPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Git Bash paths are a Windows matter")
	}
	root := project(t, hookRules)
	clock(t, time.Now())
	msys := "/" + strings.ToLower(root[:1]) + filepath.ToSlash(root[2:])
	if o, out := hook(t, bash("echo x > "+msys+"/a.go", t.TempDir(), "p1", "")); !denied(o) {
		t.Errorf("a /c/... target went through: %s", out)
	}
}

// 16. A bug in stele lets the command through with a warning.
func TestHookBashRecoversFromPanic(t *testing.T) {
	root := project(t, hookRules)
	old := now
	now = func() time.Time { panic("boom") }
	t.Cleanup(func() { now = old })
	if o, _ := hook(t, bash(writeGo, root, "p1", "")); denied(o) || !strings.Contains(o.SystemMessage, "boom") {
		t.Errorf("after a panic: %+v", o)
	}
}

// 17. Nothing runs after a Bash command.
func TestHookBashAfter(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	p := bash(writeGo, root, "p1", "")
	p["hook_event_name"] = "PostToolUse"
	p["tool_response"] = map[string]any{"stdout": "", "stderr": "", "interrupted": false}
	if _, out := hook(t, p); out != "" {
		t.Errorf("PostToolUse after Bash: %q", out)
	}
}

// iexOf nests script in one more level of PowerShell iex.
func iexOf(script string) string { return "iex '" + strings.ReplaceAll(script, "'", "''") + "'" }

// 13. A command stele did not read in full asks, as the rest may be one of
// stele's own files or one a rule covers (#229, D101): more targets than it
// keeps, a command too long, one with a CR LF line continuation, and one
// that runs past a budget of depth, nested scripts or expansion.
func TestHookBashOverTargets(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	var names []string
	for i := range 64 {
		names = append(names, fmt.Sprintf("a%02d", i))
	}
	bashTouch := "touch " + strings.Join(names, " ")
	psTouch := "ni " + strings.Join(names, ",") + " -Force"
	deep := "echo x"
	for range 20 {
		deep = iexOf(deep)
	}
	big := strings.Repeat("a", 100<<10)
	ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: "p1", Cwd: root}
	ps := ev
	ps.Dialect = adapter.PowerShell
	for _, c := range []struct {
		name    string
		ev      adapter.Event
		command string
		ask     bool
		deny    bool
	}{
		{"bash: 64 targets", ev, bashTouch, false, false},
		{"bash: past 64, a redirect a rule covers", ev, bashTouch + "; echo x > internal/secret.go", true, false},
		{"bash: past 64, a duplicate", ev, bashTouch + "; echo x > a00", false, false},
		{"bash: a deny among those read wins", ev, "echo x > a.go; " + bashTouch, false, true},
		{"bash: too long", ev, "echo " + strings.Repeat("x", 256<<10), true, false},
		{"bash: CR LF continuation", ev, "echo x \\\r\n > internal/secret.go", true, false},
		{"bash: too deep", ev, strings.Repeat("$(", 20) + "true" + strings.Repeat(")", 20) + "; echo x > out.txt", true, false},
		{"bash: too many nested scripts", ev, strings.Repeat("eval :;", 1100) + "eval 'echo x > internal/secret.go'", true, false},
		{"bash: too much expanded", ev, "X=" + big + "; echo " + strings.Repeat("$X", 12) + "; echo x > out.txt", true, false},
		{"PowerShell: 64 targets", ps, psTouch, false, false},
		{"PowerShell: past 64, a redirect a rule covers", ps, psTouch + "; 'x' > internal/secret.go", true, false},
		{"PowerShell: past 64, a duplicate", ps, psTouch + "; 'x' > a00", false, false},
		{"PowerShell: a deny among those read wins", ps, "'x' > a.go; " + psTouch, false, true},
		{"PowerShell: too long", ps, "echo " + strings.Repeat("x", 256<<10), true, false},
		{"PowerShell: too deep", ps, deep + "; 'x' > internal/secret.go", true, false},
		{"PowerShell: too many nested scripts", ps, strings.Repeat("iex ':';", 1100) + "iex 'x'; 'x' > out.txt", true, false},
		{"PowerShell: too much expanded", ps, "$x='" + big + "'; " + strings.Repeat(`$y = "$x"; `, 12) + "'x' > out.txt", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.ev.Command = c.command
			a := beforeBash(c.ev, adapter.Switches{})
			if a.Deny != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", a.Deny, c.deny, a)
			}
			if c.deny {
				if a.Ask != "" {
					t.Errorf("a deny also asks: %s", a.Ask)
				}
				return
			}
			if (a.Ask != "") != c.ask {
				t.Fatalf("ask = %q, want an ask: %v", a.Ask, c.ask)
			}
			if c.ask && (!strings.Contains(a.Ask, "more than stele can read in full") || len(a.Ask) > install.MaxMessage) {
				t.Errorf("the ask does not say the command is more than stele reads, or is too long (%d):\n%s", len(a.Ask), a.Ask)
			}
		})
	}
}

// 14. For an agent that cannot ask (Codex), the refusal tells it to split
// the command, not to give up (D101).
func TestHookBashOverNoAsk(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	var names []string
	for i := range 65 {
		names = append(names, fmt.Sprintf("a%02d", i))
	}
	ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: "p1", Cwd: root, Command: "touch " + strings.Join(names, " ")}
	msg := install.AskOverMessage(adapter.Words{Agent: "Codex", Shell: "shell", NoAsk: true})
	for _, want := range []string{"Split it into smaller commands", "64 files or fewer"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "Do not try another way") || !strings.Contains(msg, "shell command") {
		t.Errorf("the refusal:\n%s", msg)
	}
	if a := beforeBash(ev, adapter.Switches{}); !strings.Contains(a.Ask, "more than stele can read in full") {
		t.Errorf("no over ask: %+v", a)
	}
}

// 14a. Brace expansion is read, as bash does it, before the files a command
// writes are decided: a rule on **/*.go stops tee {a,b}.go. A form stele cannot
// read, or one bash refuses, asks; /dev/null never does (D117, #205, #268).
func TestHookBashWordExpansion(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: "p1", Cwd: root}
	for _, c := range []struct {
		command   string
		ask, deny bool
	}{
		{"echo x | tee {a,b}.go", false, true},
		{"echo x | tee {x,a}.go", false, true},
		{"echo x | tee {x,y}.txt", false, false},
		{"echo x | tee f{1..3}.go", false, true},
		{"echo x > $\"a\".go", false, true},
		{"x=~/a; echo x > $x", false, false},
		{"touch {1..100000}", true, false},
		{"echo x > {a,b}.go", true, false},
		{"true;; echo x > a.go", true, false},
		{"echo x > ~root/a", true, false},
		{"echo x > /dev/null", false, false},
		{"echo x > /dev/stderr", false, false},
	} {
		t.Run(c.command, func(t *testing.T) {
			e := ev
			e.Command = c.command
			a := beforeBash(e, adapter.Switches{})
			if a.Deny != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", a.Deny, c.deny, a)
			}
			if !c.deny && (a.Ask != "") != c.ask {
				t.Errorf("ask = %q, want an ask: %v", a.Ask, c.ask)
			}
		})
	}
}

// 15. PowerShell code stele cannot read (#228, D102): code that cannot move
// the folder keeps it, so a write after it is still denied; code that may
// move it makes a relative write after it ask, and a command that writes
// nothing relative after it does not.
func TestHookBashPowerShellOpaque(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	abs := filepath.Join(root, "out.txt")
	ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: "p1", Cwd: root, Dialect: adapter.PowerShell}
	write := "; Set-Content internal/secret.go x"
	for _, c := range []struct {
		name, command string
		deny, ask     bool
	}{
		// Code that cannot move the folder: the write is read, and denied.
		{"PATH idiom", `$env:PATH += ';x'; go build` + write, true, false},
		{"PATH rebuilt", `$env:Path = [System.Environment]::GetEnvironmentVariable('Path','Machine') + ';' + [System.Environment]::GetEnvironmentVariable('Path','User'); npm test` + write, true, false},
		{"$ExecutionContext named", `Write-Host $ExecutionContext` + write, true, false},
		{"Add-Type", `Add-Type -AssemblyName System.Web` + write, true, false},
		{"a function that moves nothing", `function f { 'x' }; f` + write, true, false},
		{"a block that moves nothing", `$sb = { go vet }; & $sb` + write, true, false},
		{"a type of Automation named", `$p = [System.Management.Automation.PSCredential]::Empty` + write, true, false},
		{"PATH, a program, then a variable", `$env:PATH += ';x'; go build; $f='internal/secret.go'; Set-Content $f x`, true, false},
		{"a variable, then PATH and a program", `$f='internal/secret.go'; $env:PATH += ';x'; go build; Set-Content $f x`, true, false},
		{"PATH, a program, then $PWD", `$env:PATH += ';x'; go build; Set-Content $PWD/internal/secret.go x`, true, false},
		{"Add-Type -AssemblyName, then a variable", `Add-Type -AssemblyName System.Web; $f='internal/secret.go'; Set-Content $f x`, true, false},
		{"a function, then a variable", `function f {'x'}; f; $f='internal/secret.go'; Set-Content $f x`, true, false},
		{"a body's write, called", `function f { Set-Content internal/secret.go x }; f`, true, false},
		// Hidden code ran, and a path stele cannot place: asks.
		{"a script, then a variable", `. ./env.ps1; $f='internal/secret.go'; Set-Content $f x`, false, true},
		{"a script, then $PWD", `. ./env.ps1; Set-Content $PWD/internal/secret.go x`, false, true},
		{"Add-Type code, then $PWD", `Add-Type -TypeDefinition $c; Set-Content $PWD/internal/secret.go x`, false, true},
		{"Add-Type code, then an unknown variable", `Add-Type -TypeDefinition $c; Set-Content $f x`, false, true},
		{"a script, then a variable of a full path", `. ./env.ps1; $f='` + abs + `'; Set-Content $f y`, false, true},
		{"Import-Module, then a variable of a full path", `Import-Module foo; $f='` + abs + `'; Set-Content $f y`, false, true},
		{"Add-Type code, then a variable of a full path", `Add-Type -TypeDefinition $c; $f='` + abs + `'; Set-Content $f y`, false, true},
		{"a function that sets a variable, then it", `$f='x.txt'; function g { $f = 'internal/secret.go' }; g; Set-Content $f x`, false, true},
		{"Pop-Location after a script", `. ./env.ps1; Push-Location C:\; Pop-Location` + write, false, true},
		{"a nested bash after a script", `. ./env.ps1; bash -c 'echo x > internal/secret.go'`, false, true},
		{"a nested cmd after a script", `. ./env.ps1; cmd /c "echo x > internal/secret.go"`, false, true},
		{"a nested powershell after a script", `. ./env.ps1; powershell -c "Set-Content internal/secret.go x"`, false, true},
		{"a body's write, then a cd", `function f { Set-Content notes.txt x }; cd internal; f`, false, true},
		{"an event's action", `Register-ObjectEvent $o e -Action { Set-Content internal/secret.go x }`, false, true},
		// Code that may move it: the relative write is not read, and asks.
		{"a script, dot-sourced", `. ./env.ps1` + write, false, true},
		{"a script", `./build.ps1` + write, false, true},
		{"Import-Module", `Import-Module foo` + write, false, true},
		{"iex of text", `iex $s` + write, false, true},
		{"a script block made from text", `[scriptblock]::Create($s).Invoke()` + write, false, true},
		{"a function that moves", `function f { cd sub }; f` + write, false, true},
		{"PATH, a name that may be a script", `$env:PATH += ';x'; build` + write, false, true},
		{"nested deeper than stele reads", `Write-Host ` + strings.Repeat("$(", 9) + `1` + strings.Repeat(")", 9) + write, false, true},
		// Nothing relative written after it: nothing to ask about.
		{"PATH, nothing written", `$env:PATH = 'x'; go build`, false, false},
		{"a script, nothing written", `./build.ps1`, false, false},
		{"a script, then an absolute path", `./build.ps1; Set-Content ` + abs + ` x`, false, false},
		{"a script, then a read", `./build.ps1; Get-Content internal/secret.go`, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := ev
			e.Command = c.command
			a := beforeBash(e, adapter.Switches{})
			if a.Deny != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", a.Deny, c.deny, a)
			}
			if c.deny {
				return
			}
			if (a.Ask != "") != c.ask {
				t.Fatalf("ask = %q, want an ask: %v", a.Ask, c.ask)
			}
			if c.ask && !strings.Contains(a.Ask, "more than stele can read in full") {
				t.Errorf("the ask does not say the command is more than stele reads:\n%s", a.Ask)
			}
		})
	}
}

// 16. A .NET call places a relative path in the process's folder, which
// Set-Location does not move: the file it writes is the one there, not the one
// in the location (#234). The project is the one folder; the other is outside
// every project, so a wrong target is a denial that should not come, or one
// that does not.
func TestHookBashPowerShellDotNetFolder(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	net := `[IO.File]::WriteAllText('a.go','x')`
	for i, c := range []struct {
		name, cwd, command string
		deny, ask          bool
	}{
		// The process starts in the project: a cd does not move .NET out of it.
		{"cd, then .NET: the start folder", root, `cd internal; ` + net, true, false},
		{"cd out, then .NET: still the project", root, `cd '` + outside + `'; ` + net, true, false},
		{"cd, then a cmdlet: the location", root, `cd internal; Set-Content a.go x`, true, false},
		{"cd out, then a cmdlet: outside", root, `cd '` + outside + `'; Set-Content a.go x`, false, false},
		// The process starts outside it.
		{"cd in, then .NET: the start folder", outside, `cd '` + root + `'; ` + net, false, false},
		{"cd in, then a cmdlet: the project", outside, `cd '` + root + `'; Set-Content a.go x`, true, false},
		// The .NET folder is set, the location is not.
		{"SetCurrentDirectory out, then .NET", root, `[IO.Directory]::SetCurrentDirectory('` + outside + `'); ` + net, false, false},
		{"CurrentDirectory = out, then .NET", root, `[Environment]::CurrentDirectory = '` + outside + `'; ` + net, false, false},
		{"SetCurrentDirectory out, then a cmdlet", root, `[IO.Directory]::SetCurrentDirectory('` + outside + `'); Set-Content a.go x`, true, false},
		{"SetCurrentDirectory in, then .NET", outside, `[IO.Directory]::SetCurrentDirectory('` + root + `'); ` + net, true, false},
		// A folder stele cannot read is unknown, not a guess.
		{"SetCurrentDirectory of a variable", root, `[IO.Directory]::SetCurrentDirectory($d); ` + net, false, false},
		// Code stele cannot read may set it: a relative .NET path asks.
		{"a script, then .NET", root, `./setup.ps1; ` + net, false, true},
		{"a script, then a full path", root, `./setup.ps1; [IO.File]::WriteAllText('` + filepath.Join(root, "a.go") + `','x')`, true, false},
		// A powershell it starts is a new process, in the location.
		{"a nested powershell, after a cd", root, `cd '` + outside + `'; powershell -c "` + net + `"`, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: fmt.Sprintf("p%d", i), Cwd: c.cwd, Dialect: adapter.PowerShell, Command: c.command}
			a := beforeBash(ev, adapter.Switches{})
			if a.Deny != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", a.Deny, c.deny, a)
			}
			if !c.deny && (a.Ask != "") != c.ask {
				t.Fatalf("ask = %q, want an ask: %v", a.Ask, c.ask)
			}
		})
	}
}

// A change of folder to a folder that is not there fails, and the folder stays:
// the path after it is not the one under the folder it named, so the hook asks
// rather than check that one (D106, #239). A folder that is there, or one the
// command makes, is followed as before.
func TestHookPowerShellMissingFolder(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	for _, d := range []string{"internal", "docs"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range []struct {
		name, command string
		deny, ask     bool
	}{
		{"cd, a missing folder", `cd nonexist; Set-Content internal\x.go y`, false, true},
		{"Set-Location, a missing folder", `Set-Location nonexist; Set-Content internal\x.go y`, false, true},
		{"SetCurrentDirectory, a missing folder", `[IO.Directory]::SetCurrentDirectory('nonexist'); [IO.File]::WriteAllText('internal/x.go','y')`, false, true},
		{"a missing folder, no write", `cd nonexist`, false, false},
		{"a missing folder, then a full path", `cd nonexist; Set-Content '` + strings.ReplaceAll(filepath.Join(root, "internal", "x.go"), `\`, `/`) + `' y`, true, false},
		{"cd, a folder that is there", `cd internal; Set-Content x.go y`, true, false},
		{"cd, a folder that is there, outside the rule", `cd docs; Set-Content x.txt y`, false, false},
		{"mkdir, then cd", `mkdir build; cd build; Set-Content a x`, false, false},
		{"New-Item, then Set-Location", `New-Item -ItemType Directory d; Set-Location d; Set-Content a x`, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: fmt.Sprintf("p%d", i), Cwd: root, Dialect: adapter.PowerShell, Command: c.command}
			a := beforeBash(ev, adapter.Switches{})
			if a.Deny != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", a.Deny, c.deny, a)
			}
			if !c.deny && (a.Ask != "") != c.ask {
				t.Fatalf("ask = %q, want an ask: %v", a.Ask, c.ask)
			}
		})
		// Claude Code's PowerShell tool, a session (D104), reads it the same.
		t.Run(c.name+", the PowerShell tool", func(t *testing.T) {
			o, _ := hook(t, psTool(c.command, root))
			if got := denied(o); got != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", got, c.deny, o)
			}
			if !c.deny && (o.HookSpecificOutput.PermissionDecision == "ask") != c.ask {
				t.Fatalf("ask = %v, want %v: %+v", o.HookSpecificOutput.PermissionDecision == "ask", c.ask, o)
			}
		})
	}
}

// psTool is a PreToolUse payload for Claude Code's PowerShell tool.
func psTool(command, cwd string) map[string]any {
	return map[string]any{
		"hook_event_name": "PreToolUse", "session_id": "s1", "prompt_id": "p1", "cwd": cwd,
		"tool_name": "PowerShell", "tool_use_id": "toolu_1",
		"tool_input": map[string]any{"command": command, "description": "write a file"},
	}
}

// Claude Code's PowerShell tool is read like Codex's shell (#237): a write a
// rule covers is denied, and stele's own files are asked about. Its process
// lives between calls, so its .NET folder is unknown (D104): a relative .NET
// path asks, an absolute one is placed.
func TestHookPowerShellTool(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Date(2026, 10, 24, 9, 0, 0, 0, time.UTC))

	o, _ := hook(t, psTool("Set-Content internal/secret.go x", root))
	if !denied(o) || !strings.Contains(o.HookSpecificOutput.PermissionDecisionReason, "internal/secret.go") {
		t.Errorf("a Set-Content under a rule: %+v", o)
	}
	o, _ = hook(t, psTool("Set-Content stele.json x", root))
	if o.HookSpecificOutput.PermissionDecision != "ask" {
		t.Errorf("an edit of stele's own file: %+v", o)
	}
	// A relative .NET path: the process folder is not known, so it asks.
	o, _ = hook(t, psTool("[IO.File]::WriteAllText('x.go','y')", root))
	if o.HookSpecificOutput.PermissionDecision != "ask" {
		t.Errorf("a relative .NET path: want an ask, got %+v", o)
	}
	if ask := o.HookSpecificOutput.PermissionDecisionReason; !strings.Contains(ask, "this PowerShell command") || !strings.Contains(ask, "absolute path") || strings.Contains(ask, "64 files") {
		t.Errorf("the ask should name the tool and the fix: %s", ask)
	}
	// Nothing an earlier call did is assumed: $env: values and drives.
	for _, command := range []string{`Set-Content $env:TEMP\secret.go x`, `Set-Content src:secret.go x`} {
		if o, _ = hook(t, psTool(command, root)); o.HookSpecificOutput.PermissionDecision != "ask" {
			t.Errorf("%s: want an ask, got %+v", command, o)
		}
	}
	if o, _ = hook(t, psTool(`Set-Content $out x`, root)); !strings.Contains(o.HookSpecificOutput.PermissionDecisionReason, "this PowerShell command writes a path that depends") {
		t.Errorf("a variable no command assigns: %+v", o)
	}
	// Both causes: the two messages are one.
	o, _ = hook(t, psTool(`[IO.File]::WriteAllText("$o\\a.go",'x')`, root))
	if ask := o.HookSpecificOutput.PermissionDecisionReason; !strings.Contains(ask, "through .NET") || !strings.Contains(ask, "an earlier call may have set") || !strings.Contains(ask, "depends on") {
		t.Errorf("both causes: %s", ask)
	}
	// What the session adds asks only for its own causes.
	for _, command := range []string{`npm install; Set-Content x.txt y`, `go test 2>&1 | Out-File log.txt`, `$f = 'out.txt'; Set-Content $f x`} {
		if o, out := hook(t, psTool(command, root)); out != "" {
			t.Errorf("%s: want no answer, got %+v", command, o)
		}
	}
	// stele's own files named in a message say PowerShell too.
	if o, _ = hook(t, psTool("Set-Content stele.json x", root)); !strings.Contains(o.HookSpecificOutput.PermissionDecisionReason, "stele") {
		t.Errorf("ask: %+v", o)
	}
	// An absolute one is placed, and denied by the rule that covers it.
	abs := strings.ReplaceAll(filepath.Join(root, "internal", "secret.go"), `\`, `/`)
	o, _ = hook(t, psTool("[IO.File]::WriteAllText('"+abs+"','y')", root))
	if !denied(o) {
		t.Errorf("an absolute .NET path under a rule: %+v", o)
	}
	// Once the command sets the folder, a relative path is placed again.
	o, _ = hook(t, psTool("[IO.Directory]::SetCurrentDirectory('"+strings.ReplaceAll(root, `\`, `/`)+"'); [IO.File]::WriteAllText('internal/b.go','y')", root))
	if !denied(o) {
		t.Errorf("a relative .NET path after SetCurrentDirectory: %+v", o)
	}
}

// A script block that starts with param(…) is read as a function's body is
// (D105): a literal path it writes is denied by the rule that covers it, and a
// path a parameter gives is not the one written, so the hook asks. Codex's
// shell and Claude Code's PowerShell tool alike.
func TestHookPowerShellParamBlock(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	for i, c := range []struct {
		name, command string
		deny, ask     bool
	}{
		{"a script block, a literal", `$sb = { param($o) Set-Content internal/secret.go x }; & $sb a.txt`, true, false},
		{"a script block, a parameter", `$sb = { param($o) Set-Content $o x }; & $sb a.go`, false, true},
		{"Invoke-Command, a literal", `Invoke-Command -ScriptBlock { param($p) Set-Content internal/secret.go x } -ArgumentList a.txt`, true, false},
		{"Invoke-Command, a parameter", `Invoke-Command -ScriptBlock { param($p) Set-Content $p x } -ArgumentList a.go`, false, true},
		{"a function, a literal", `function f($o) { Set-Content internal/secret.go x }; f a.txt`, true, false},
		{"a function, a parameter", `function f($o) { Set-Content $o x }; f a.go`, false, true},
		{"an attribute, a space, a literal", `[CmdletBinding()] param($o) Set-Content internal/secret.go x`, true, false},
		{"an attribute, a space, in a function", `function f { [CmdletBinding()] param($o) Set-Content internal/secret.go x }; f`, true, false},
		{"an attribute, a space, in a block", `& { [CmdletBinding()] param() Set-Content internal/secret.go x }`, true, false},
		{"an attribute, a space, a parameter", `function f { [OutputType([string])] param($o) Set-Content $o x }; f a.go`, false, true},
		{"param() first, a literal",`param($o) Set-Content internal/secret.go x`, true, false},
		{"param() first, a parameter", `param($o) Set-Content $o x`, false, true},
		{"a script block, nothing written by a parameter", `$sb = { param($o) Write-Host $o; Set-Content notes.txt x }; & $sb a.go`, false, false},
		{"a function, nothing written by a parameter", `function f($o) { Write-Host $o }; f a.go`, false, false},
	} {
		for _, persistent := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/persistent=%v", c.name, persistent), func(t *testing.T) {
				ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: fmt.Sprintf("p%d-%v", i, persistent), Cwd: root, Dialect: adapter.PowerShell, Persistent: persistent, Command: c.command}
				a := beforeBash(ev, adapter.Switches{})
				if a.Deny != c.deny {
					t.Fatalf("deny = %v, want %v: %+v", a.Deny, c.deny, a)
				}
				if !c.deny && (a.Ask != "") != c.ask {
					t.Fatalf("ask = %q, want an ask: %v", a.Ask, c.ask)
				}
			})
		}
	}
}

// A script block a job runs is not run where it is written (D107, #241): a
// relative path in it is placed in no folder stele knows, so the hook asks; a
// path written out in full is placed and denied by the rule that covers it; a
// job that writes nothing asks nothing. Codex's shell and Claude Code's
// PowerShell tool alike.
func TestHookPowerShellJob(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	for _, d := range []string{"internal", "docs"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	slash := func(parts ...string) string { return strings.ReplaceAll(filepath.Join(parts...), `\`, `/`) }
	for i, c := range []struct {
		name, command string
		deny, ask     bool
	}{
		{"a relative write", `Start-Job { Set-Content internal/secret.go x }`, false, true},
		{"a relative write, Start-ThreadJob", `Start-ThreadJob -ScriptBlock { 'x' > internal/secret.go }`, false, true},
		{"a relative write, after a cd", `cd internal; Start-Job { Set-Content secret.go x }`, false, true},
		{"a relative .NET write", `Start-Job { [IO.File]::WriteAllText('internal/secret.go','x') }`, false, true},
		{"an absolute write under a rule", `Start-Job { Set-Content ` + slash(root, "internal", "secret.go") + ` x }`, true, false},
		{"an absolute write outside the rules", `Start-Job { Set-Content ` + slash(root, "docs", "notes.txt") + ` x }`, false, false},
		{"its own folder, then a relative write", `Start-Job { Set-Location ` + slash(root, "internal") + `; Set-Content secret.go x }`, true, false},
		{"a job that writes nothing", `Start-Job { Get-Process }`, false, false},
		{"Receive-Job and Wait-Job", `$j = Start-Job { Get-Process }; Wait-Job $j; Receive-Job $j`, false, false},
		{"the caller's own write, after a job", `Start-Job { Get-Process }; Set-Content internal/secret.go x`, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: fmt.Sprintf("p%d", i), Cwd: root, Dialect: adapter.PowerShell, Command: c.command}
			a := beforeBash(ev, adapter.Switches{})
			if a.Deny != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", a.Deny, c.deny, a)
			}
			if !c.deny && (a.Ask != "") != c.ask {
				t.Fatalf("ask = %q, want an ask: %v", a.Ask, c.ask)
			}
		})
		t.Run(c.name+", the PowerShell tool", func(t *testing.T) {
			o, _ := hook(t, psTool(c.command, root))
			if got := denied(o); got != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", got, c.deny, o)
			}
			if !c.deny && (o.HookSpecificOutput.PermissionDecision == "ask") != c.ask {
				t.Fatalf("ask = %v, want %v: %+v", o.HookSpecificOutput.PermissionDecision == "ask", c.ask, o)
			}
		})
	}
}

// A named location stack is not the default one (D108): Pop-Location pops the
// default stack, which is empty, and the location stays in sub, so the write is
// sub/a.go, under the rule. Codex's shell reads it as that and denies; the
// PowerShell tool, a session where an earlier call may have pushed, does not
// know where the pop returns and asks.
func TestHookPowerShellNamedStack(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		name, command string
		deny, ask     bool // Codex: denied, or asked
		toolDeny      bool // the PowerShell tool: denied; else it must at least ask
	}{
		{"an unnamed pop of a named push", `Push-Location sub -StackName s; Pop-Location; Set-Content a.go x`, true, false, false},
		{"the same stack popped", `Push-Location sub -StackName s; Pop-Location -StackName s; Set-Content a.go x`, true, false, true},
		{"the stack of a name stele cannot read", `Push-Location sub -StackName $n; Pop-Location; Set-Content a.go x`, false, true, false},
		{"a pop of nothing", `Pop-Location; Set-Content a.go x`, true, false, false},
		{"outside the rule", `Push-Location sub -StackName s; Pop-Location; Set-Content a.txt x`, false, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: fmt.Sprintf("p%d", i), Cwd: root, Dialect: adapter.PowerShell, Command: c.command}
			a := beforeBash(ev, adapter.Switches{})
			if a.Deny != c.deny || (!c.deny && (a.Ask != "") != c.ask) {
				t.Fatalf("Codex: deny = %v ask = %q, want deny %v ask %v: %+v", a.Deny, a.Ask, c.deny, c.ask, a)
			}
			o, _ := hook(t, psTool(c.command, root))
			ask := o.HookSpecificOutput.PermissionDecision == "ask"
			switch {
			case c.toolDeny && !denied(o):
				t.Fatalf("the PowerShell tool: not denied: %+v", o)
			case strings.HasSuffix(c.command, ".go x") && !denied(o) && !ask:
				t.Fatalf("the PowerShell tool let a write it cannot place through: %+v", o)
			}
		})
	}
}

// A cd to a folder that is not there fails in bash, which goes on in the folder
// it was in after ; a newline or a failed || and skips what follows &&: the path
// after the first is not the one under the folder the cd named, so the hook asks
// rather than check that one, and what follows && is placed as it is, under the
// folder the cd named, where a rule that covers it denies it (D109, #246).
func TestHookBashFailedCd(t *testing.T) {
	root := project(t, hookRules)
	clock(t, time.Now())
	for _, d := range []string{"internal", "docs"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range []struct {
		name, command string
		deny, ask     bool
	}{
		{"cd, a missing folder", `cd nonexist; echo x > internal/x.go`, false, true},
		{"a newline", "cd nonexist\necho x > internal/x.go", false, true},
		{"or, that goes on", `cd nonexist || echo no; echo x > internal/x.go`, false, true},
		{"bash -c", `bash -c 'cd nonexist; echo x > internal/x.go'`, false, true},
		{"a subshell", `(cd nonexist; echo x > internal/x.go)`, false, true},
		{"and: skipped, outside the rule", `cd nonexist && echo x > a.txt`, false, false},
		{"and: skipped", `cd nonexist && echo x > internal/x.go`, true, false},
		{"or exit", `cd nonexist || exit; echo x > internal/x.go`, true, false},
		{"or a group that exits", `cd nonexist || { echo no; exit 1; }; echo x > internal/x.go`, true, false},
		{"a missing folder, no write", `cd nonexist`, false, false},
		{"a missing folder, then a full path", `cd nonexist; echo x > '` + filepath.ToSlash(filepath.Join(root, "internal", "x.go")) + `'`, true, false},
		{"cd, a folder that is there", `cd internal; echo x > x.go`, true, false},
		{"cd, a folder that is there, outside the rule", `cd docs; echo x > x.txt`, false, false},
		{"mkdir, then cd", `mkdir build; cd build; echo x > a`, false, false},
		{"mkdir -p and cd", `mkdir -p build && cd build && echo x > a`, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: fmt.Sprintf("p%d", i), Cwd: root, Command: c.command}
			a := beforeBash(ev, adapter.Switches{})
			if a.Deny != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", a.Deny, c.deny, a)
			}
			if !c.deny && (a.Ask != "") != c.ask {
				t.Fatalf("ask = %q, want an ask: %v", a.Ask, c.ask)
			}
		})
		// Claude Code's Bash tool, through the hook itself.
		t.Run(c.name+", the Bash tool", func(t *testing.T) {
			o, _ := hook(t, bash(c.command, root, fmt.Sprintf("q%d", i), ""))
			if got := denied(o); got != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", got, c.deny, o)
			}
			if !c.deny && c.ask && o.HookSpecificOutput.PermissionDecision != "ask" {
				t.Fatalf("no ask: %+v", o)
			}
			if !c.deny && !c.ask && o.HookSpecificOutput.PermissionDecision == "ask" {
				t.Fatalf("asked: %+v", o)
			}
		})
	}
}

// A cd after && or || may not have run when the list ends: a write after ; or a
// newline is placed under the old folder and the new one, and a rule on either
// denies it. A folder that is not known asks (D110, #256).
func TestHookBashAndOrCd(t *testing.T) {
	root := project(t, "scope: [\"internal/**\"]\n\nNever build SQL by string concatenation.\n")
	clock(t, time.Now())
	for _, d := range []string{"internal", "docs"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range []struct {
		name, command string
		deny, ask     bool
	}{
		{"mkdir and cd, a newline", "mkdir -p internal && cd internal\necho x > a.go", true, false},
		{"mkdir and cd, ;", "mkdir -p internal && cd internal; echo x > a.go", true, false},
		{"one line", "mkdir -p internal && cd internal && echo x > a.go", true, false},
		{"the old folder is the rule's", "cd internal && cd ../docs; echo x > a.go", true, false},
		{"outside the rule", "mkdir -p docs && cd docs\necho x > a.go", false, false},
		{"one line, outside the rule", "mkdir -p docs && cd docs && echo x > a.go", false, false},
		{"a folder not known", "true && cd \"$D\"\necho x > a.go", false, true},
		{"a folder not known, no write", "true && cd \"$D\"\nls", false, false},
		{"a folder that is missing", "true && cd nonexist\necho x > a.go", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: fmt.Sprintf("p%d", i), Cwd: root, Command: c.command}
			a := beforeBash(ev, adapter.Switches{})
			if a.Deny != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", a.Deny, c.deny, a)
			}
			if !c.deny && (a.Ask != "") != c.ask {
				t.Fatalf("ask = %q, want an ask: %v", a.Ask, c.ask)
			}
		})
		t.Run(c.name+", the Bash tool", func(t *testing.T) {
			o, _ := hook(t, bash(c.command, root, fmt.Sprintf("q%d", i), ""))
			if got := denied(o); got != c.deny {
				t.Fatalf("deny = %v, want %v: %+v", got, c.deny, o)
			}
			if !c.deny && c.ask && o.HookSpecificOutput.PermissionDecision != "ask" {
				t.Fatalf("no ask: %+v", o)
			}
			if !c.deny && !c.ask && o.HookSpecificOutput.PermissionDecision == "ask" {
				t.Fatalf("asked: %+v", o)
			}
		})
	}
}

// A change of folder in a branch that may not run is not applied as if it
// always ran (D111, #253): `cd internal; if (…) { cd .. }; … x.go` writes
// internal/x.go or x.go, and the rule scoped to internal must apply to the
// first, or the hook asks. Never allowed with only the wrong folder checked.
func TestHookBashBranchCd(t *testing.T) {
	root := project(t, "scope: [\"internal/**/*.go\"]\n\nNever build SQL by string concatenation.\n")
	clock(t, time.Now())
	if err := os.MkdirAll(filepath.Join(root, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		name    string
		dialect adapter.Dialect
		command string
		stops   bool // denied or asked; false: let through
	}{
		{"powershell, cd back in an if", adapter.PowerShell, `cd internal; if ($c) { cd .. }; Set-Content x.go y`, true},
		{"powershell, cd in an if", adapter.PowerShell, `if ($c) { cd internal }; Set-Content x.go y`, true},
		{"powershell, cd in a loop", adapter.PowerShell, `foreach ($i in 1..2) { cd internal }; Set-Content x.go y`, true},
		{"powershell, cd in a try", adapter.PowerShell, `try { cd internal } catch { }; Set-Content x.go y`, true},
		{"powershell, an if that moves nothing", adapter.PowerShell, `if ($c) { Write-Host hi }; Set-Content x.go y`, false},
		{"bash, cd back in an if", adapter.Bash, `cd internal; if [ -n "$c" ]; then cd ..; fi; echo > x.go`, true},
		{"bash, cd in an if", adapter.Bash, `if [ -n "$c" ]; then cd internal; fi; echo > x.go`, true},
		{"bash, cd in a loop", adapter.Bash, `for d in a b; do cd internal; done; echo > x.go`, true},
		{"bash, cd in a case", adapter.Bash, `case $x in a) cd internal;; esac; echo > x.go`, true},
		{"bash, an if that moves nothing", adapter.Bash, `if [ -n "$c" ]; then echo hi; fi; echo > x.go`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ev := adapter.Event{Kind: adapter.PreShell, SessionID: "s1", PromptID: fmt.Sprintf("p%d", i), Cwd: root, Dialect: c.dialect, Command: c.command}
			a := beforeBash(ev, adapter.Switches{})
			if got := a.Deny || a.Ask != ""; got != c.stops {
				t.Fatalf("deny %v ask %q, want stopped = %v: %+v", a.Deny, a.Ask, c.stops, a)
			}
		})
	}
}
