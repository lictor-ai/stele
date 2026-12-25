<!--
stele.md for stele itself: the rules a coding agent follows in this
repository. Format: README.md, "Writing stele.md". stele never edits this file.
-->

When documents disagree, follow them in this order: the v1 spec
(docs/superpowers/specs/2026-08-29-stele-v1-design.md), then ADR-0004 for
anything about v1's scope (it wins over the spec there), then ADR-0002 and
ADR-0003, then docs/architecture.md. stele-design-doc.md is discussion, not
decisions. ADR-0001 is superseded: never implement its format (owner,
version, severity, SEC-001 ids).

---

scope: ["**/*.go"]

stele never writes stele.md or stele.json (D38): no code path may create,
edit or rewrite them, not even to fix or migrate them. Only source plugins
(internal/source/...) open rule files (D40); every other package reads the
rules from the compiled index (index.Load, compile.EnsureFresh). The one
exception: internal/publish reads stele.md from git (git cat-file, the
committed blob) to copy it to the publish repository, and never parses it
(D64). The git source (internal/source/gitrepo) reads a shared rule file
through internal/gitexec, at the commit stele.lock pins (D71, D72).

---

scope: ["**/*.go"]

Write the files stele generates through internal/safefile (atomic, locked,
size capped), never with os.WriteFile or os.Create. Everything stele reads
back from .stele/ is signed with this machine's key (internal/sign) and
verified before use; an unsigned or badly signed file is an error, never
trusted (D57). The key lives in the user's config directory, never in a
repository.

---

scope: ["cmd/stele/hook.go", "internal/adapter/", "internal/backstop/"]

The hook must never stop the agent by accident. stele hook always exits 0
and answers in JSON on stdout; exit 2 would block whatever the JSON says. It
denies a PreToolUse only to show rules not yet shown this turn, and never
sets permissionDecision "allow", which would skip the user's own permission
prompts. When stele itself fails, follow block_on_error (default: let the
write through with a warning). No external plugin and no network on this
path (D45).

---

scope: ["**/*_test.go"]

Tests are hermetic and pass on Linux and Windows (CI runs both). Use
t.TempDir for files, point keyDir at a temp directory instead of the user's
real key, and record Claude Code payloads under cmd/stele/testdata/hook
rather than inventing their shape. Build paths with filepath and compare
them after filepath.ToSlash, never with a hard-coded / or \.

---

scope: docs/adr/

An accepted ADR is not rewritten: a new ADR amends or supersedes it and says
which sections. Use docs/adr/adr-template.md and the next free number. When
an ADR changes v1, add it to the list in CLAUDE.md and give it a D-number in
the spec.

---

scope: /README.md

The README describes only what is built, in plain words. Every example
output must be real output of the current stele. When a behaviour changes,
update "Limits" in the same change; never remove a limit that still holds.

---

scope: ["**/*.go", "!internal/publish/**", "!internal/gitexec/**"]
check: regex
pattern: (?m)^\s*(import\s+)?([\w.]+\s+)?"(golang\.org/x/)?net(/[^"]*)?"\s*$
message: network calls live in internal/publish only (D66); do not import net or net/... elsewhere

Nothing leaves the machine except through a sink listed in stele.json, from
stele push or stele check --push (D53), or from stele publish to the repo in
stele.json (D66, ADR-0007). A sink gets the log's signed lines, which hold
ids, paths and counts only, and stele check --push in CI one record of
counts, each with the project's local folder as project_dir (ADR-0016);
nothing else ever goes to one (ADR-0014). Network code lives in
internal/publish, the only package that imports net/http. internal/gitexec
imports net/url only to check a remote's URL: git does the network
(ADR-0011). Every other package imports no net package. A plugin is the
user's own program: stele hands a sink its records and opens no connection
itself (ADR-0013, ADR-0014).

---

scope: ["cmd/stele/{hook,hook_bash,hook_log,hook_rules,hook_session,agents,guard,rulesfile,compile,root,main,version}.go", "internal/{adapter,backstop,check,compile,enforce,index,journal,jsonedit,lock,plugin,printable,rulesblock,safefile,scope,session,sign,source}/**/*.go", "internal/install/{assets,install,doc}.go"]
check: regex
pattern: (?m)^\s*(import\s+)?([\w.]+\s+)?"os/exec"\s*$
message: no subprocess on the hook's path (D45)

stele hook runs on every write, so nothing it reaches may start a process:
external plugins never run on the hot path (D45), and only plugins listed in
stele.json and found on PATH ever run, never one inside the repository
(D43). os/exec belongs to stele check (cmd/stele/check.go), stele init's
agent version probe (cmd/stele/agentversion.go), stele publish
(internal/publish), internal/gitexec, which runs git for stele publish
and the git source (ADR-0011), internal/pluginexec, which runs
external plugins (ADR-0013), and internal/extcheck, which runs opengrep
and trivy for the checker plugins cmd/stele-checker-* and is imported by
nothing else (ADR-0019). Only cmd/stele/sources.go hands gitexec to the
git source and pluginexec to internal/plugin, and only runCompile,
runCheck, init, runStatus and runPush call it: a file the hook reaches,
compile.go included, may hold such a caller but imports neither os/exec,
gitexec nor pluginexec. stele hook and stele stats never call it, nor reach
internal/status or internal/push; cmd/stele/hookreach_test.go follows
their calls to check it.

---

scope: ["cmd/stele/{hook,hook_bash,hook_log,hook_rules,hook_session,agents,guard,rulesfile,compile,root,main,version}.go", "internal/{adapter,backstop,check,compile,enforce,index,journal,jsonedit,lock,plugin,printable,rulesblock,safefile,scope,session,sign,source}/**/*.go", "internal/install/{assets,install,doc}.go"]
check: regex
pattern: "github\.com/lictor-ai/stele/internal/(publish|gitexec|pluginexec)"
message: stele hook never reaches stele publish, git or a plugin (D45, D66, D79)

stele publish and internal/gitexec talk to the network and start processes,
and internal/pluginexec starts plugins (D79), so nothing on the hook's path
imports them. cmd/stele/hookreach_test.go checks the whole import graph of
stele hook, and what runHook calls.

---

scope: ["internal/**/*.go", "!**/*_test.go"]
check: regex
pattern: \bos\.Exit\(|\bfmt\.Print
message: packages under internal/ return errors and values; only cmd/stele exits or prints

Packages under internal/ never exit the process or print. They return errors
and values; cmd/stele decides exit codes (0, 1, 2, spec §8) and what goes to
stdout and stderr, and each checker plugin's main (cmd/stele-checker-*)
decides its own, writing its one answer through the writer it hands
internal/extcheck. In the hook, an exit or a stray line on stdout would break
the JSON answer to Claude Code.

---

A session works on one repository only: lictor-ai/stele, stele-cloud and
stele-website each have their own session. Never edit, commit to or open
issues and pull requests in another repository; when a change here needs
work in another one, hand it to that repository's session (SendMessage)
instead of doing it yourself.

---

The session orchestrates and validates; subagents write the code. For each
change, brief an implementer subagent (goal, files, the rules in CLAUDE.md
and stele.md); it codes, commits and opens the pull request. A separate
review subagent reviews the pull request; send its findings to a fix
subagent and review again. Only after a clean review and green CI does the
session merge and check the result. The session never writes the code
itself.
