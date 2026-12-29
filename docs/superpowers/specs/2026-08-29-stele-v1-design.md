# stele v1 — Design

**Date:** 2026-08-29
**Status:** approved, ready for planning
**Depends on:** `stele-design-doc.md`
**Extended by:** `docs/adr/0002-engine-and-extension-points.md`,
`docs/adr/0003-ready-for-a-dashboard.md`

`stele-design-doc.md` is the discussion document. It carries the reasoning, the
vocabulary, and the arguments. This spec is narrower: it is the set of decisions
that define v1, and it is the authority where the two disagree.

ADR-0002 adds the engine's extension points: sources, agent adapters and
checkers. ADR-0003 fixes the formats and ids a later org-wide dashboard needs.
This spec carries both ADRs' decisions. ADR-0001 is superseded and is not a v1
format.

---

## 1. What v1 is

> **Amended by ADR-0004 (D58).** v1 is for one developer. Rules are chosen by
> their `scope`, not by a model: a `PreToolUse` hook shows the rules for a file
> before the agent writes it, and a `PostToolUse` hook checks the write. The MCP
> server and its tools (§4), the matcher subagent, and the model-driven parts of
> §2.1 and §5 move to the "team" milestone. Where this spec and ADR-0004 disagree
> about v1, ADR-0004 wins.

A tool that puts the right project rules in front of a coding agent at the moment
it is about to write code.

It is also an open engine. Where rules come from (sources), which coding agent
runs it (agent adapters), and how code is checked in CI (checkers) are slots
that plugins fill. v1 ships one of each. See §2.4.

**v1 does not infer anything.** The user writes rules in `stele.md`, in stele's
format. stele parses them, matches them to the task with a subagent, delivers the
matches, and logs what happened. Reading rules out of a `CLAUDE.md` and deriving
structure from prose is the roadmap, not the first release.

That single constraint closes five of the design doc's open questions on its own
(`O-ENTRY`, `O-GRAIN`, `O-METADATA`, `O-COMPILE-PKG`, and most of `O-RULE-LOC`),
and it removes the model from the cold path entirely.

---

## 2. Architecture

### 2.1 Hot path

> **Team milestone, not v1** (ADR-0004, D58). In v1 the hot path is the hook
> alone: it finds the rules for the file by `scope` and denies the write with them
> as the reason; a `PostToolUse` hook checks the write.

```
agent tries to write a file
   └─ hook armed → BLOCKED, "call stele first"

agent    → stele.request(brief, target_path?)
         ← call_id + "dispatch the stele-matcher subagent"

agent    → dispatches the subagent
subagent → stele.corpus(call_id)          ← the whole index
subagent → returns rule IDs only, to the parent

agent    → stele.fetch(call_id, ids)      ← canonical rule text
         · log written here
         · hook DISARMS

agent writes files freely
   └─ first write into an untouched directory → hook RE-ARMS
```

Three properties this shape buys, each of which was a problem before:

**The index never enters the parent's context.** `request` returns a short
instruction, not the corpus. The subagent fetches the corpus itself. This is what
keeps D6 true under a parent-dispatched matcher.

**Rule text cannot be reworded.** The subagent returns IDs. The canonical text
reaches the parent as tool output from `fetch`. A subagent summarising a
governance artifact on its way past would be a silent correctness failure.

**The log is exact, and it is a byproduct.** `fetch` is the only way to obtain the
text, so stele necessarily observes every selection. Nothing is self-reported.
This is the same move §6 makes on compile — take what you need from a call the
agent has to make anyway, rather than asking for a favour.

`call_id` is issued at `request` and presented again at `corpus` and `fetch`. It
is how a stateless binary knows three invocations are one exchange.

### 2.2 Cold path

```
stele.md ─┐
other     ├─ sources ── stele compile ──►  .stele/index.json
sources  ─┘ read only         │             stele.lock
                              └── never writes back to a rule file
```

A parse and a validate. The built-in `stele.md` source is plain Go: no model, no
splitting, no derivation. Other sources are plugins (§2.4).

**Only source plugins may open rule files** (D40). A source does two things, and
nothing else in stele may do either:

1. **Read and transform** — turn its files into rules, which compile then
   reconciles against the lock and writes into the index.
2. **Has it changed** — return a fingerprint, compared against the one the index
   recorded for that source.

Everything else — the matcher, the tools, the hook, the checkers — reads
`index.json` and never learns where a rule file is.

This is a boundary, not a convenience. It keeps the user's files out of the hot
path except for a fingerprint check, it means the index carries each source's
fingerprint without ever having to interpret it, and it makes "is the index
stale" a question with exactly one owner per source instead of a concern smeared
across whichever caller happened to need it.

### 2.3 Process model and shared state

> **Amended by ADR-0004 (D58).** v1 has no `stele mcp`. The hook runs as two
> events (`PreToolUse`, `PostToolUse`), still one process per call, sharing state
> on disk through `.stele/state/`.

Everything runs locally. One binary, two modes, both spawned by the host agent:

```
stele mcp    started at session start, lives for the session, answers
             request / corpus / fetch over stdio. "MCP server" means a
             process on a pipe, not a network service.

stele hook   started on every Write/Edit, decides, exits.
```

They are separate OS processes, so they share no memory. **All state is on disk**,
which also means `stele mcp` holds nothing between calls and is a thin dispatcher.

```
stele.md                  the rules. hand-written.        USER WRITES, stele reads
stele.json                policy and plugins, optional.   USER WRITES, stele reads
stele.lock                id ↔ rule, project id. committed. STELE WRITES, user reads

.stele/                   everything else generated. fully gitignored.
  index.json              compiled corpus
  log.jsonl               append-only, each line signed (D69)
  log.1.jsonl             the log before it passed 32 MiB (D69)
  state/<session>.json    current prompt_id, arm state, touched dirs
  state/current           pointer to the session that last blocked
  push/<sink>.json        how far stele push got, per sink
  .gitignore              contains "*"
```

**Three tiers, and the boundary between the first two is absolute.** stele reads
`stele.md` and `stele.json` and never writes to either. `stele.lock` is stele's,
committed because an identity that dies on a fresh clone is not an identity.
Everything under `.stele/` is regenerable and ignored.

The root files are at the root because that is where the team's files live —
beside `CLAUDE.md` and `AGENTS.md`, which is the company they keep. A user looking
at their repository sees their rules, not a tool's working directory.

Two things follow. Nothing in `.stele/` is ever committed, so a single
`.gitignore` containing `*` covers the whole directory and the repository's root
`.gitignore` is never touched. And `uninstall` can never delete something a human
wrote, because it only removes files stele created.

State is keyed per session (D37), so two Claude Code sessions open on the same
repository never disarm each other's hook.

**How `request` learns which session it serves.** The hook receives Claude Code's
`session_id` on stdin — verified against the hooks documentation. The MCP process
does not; MCP's own session concept is unrelated. So two mechanisms, together:

1. **The hook deposits.** On blocking it writes its `session_id` to
   `.stele/state/current`, and `request` reads it. No agent cooperation, and the
   order is always block-then-call, so the pointer is fresh.
2. **The block message carries it.** `request` takes an optional `session_id`
   argument that wins when supplied.

Correct by default, exact when the agent cooperates. Two sessions blocking in the
same millisecond can cross on (1); (2) removes even that.

**Cleanup.** Nothing tells stele that a session ended, so session files are
deleted once they are older than 24 hours. `stele uninstall` removes the directory
outright.

### 2.4 Extension points

ADR-0002 defines three slots, and v1 ships one plugin in each. ADR-0003 adds a
fourth, sinks, with no plugin in v1.

| Slot | Does | v1 ships | How it loads |
| :-- | :-- | :-- | :-- |
| **Source** | Turns rule files into rules. | `stele.md` | Built in, or an external `stele-source-<name>` |
| **Agent adapter** | Hook, MCP registration, subagent and skills for one agent. | Claude Code | Always built in, always free |
| **Checker** | Checks code against rules in CI (§8). | `regex` | Built in, or an external `stele-checker-<name>` |
| **Sink** | Sends log entries and check reports elsewhere (ADR-0003). | none | External only, `stele-sink-<name>` |

**External plugins are executables** that speak versioned JSON over stdin and
stdout: one request in, one response out. They can be closed source and written
in any language. The protocol is in `docs/architecture.md`, `internal/plugin`.

**Only plugins listed in `stele.json` and found on `PATH` ever run** (D43).
stele never runs an executable from inside the repository, even when `PATH`
points there. `stele.json` is committed, so this is what stops a cloned
repository from running code it brought with it.

```json
{
  "backstop": true,
  "block_on_error": false,
  "sources":  [{"name": "cursor-rules"}],
  "checkers": [{"name": "semgrep", "config": {}}]
}
```

**Nothing leaves the machine unless a sink is listed** (D53), except what `stele publish` sends (D66, ADR-0007). Sinks run only from
`stele push` and `stele check --push`. A sink receives briefs only with
`"share_briefs": true`; code never leaves.

> **Amended by D82.** `share_briefs` is accepted on a sink and has no effect:
> no record holds a brief. It is reserved so that a later field holding one
> reaches only a sink that opted in.

**`stele status --format json`** describes the install: binary and stamped
versions, adapters and what they installed, plugins with their versions and
whether they are on `PATH`, sources with fingerprints and rule counts, index
freshness, and the project id (D54). It is what a later dashboard reads.

> **Amended by D85.** It reports, with `"v": 1`: stele's version and the
> project id; per agent, whether stele's hooks are installed, the version
> they were stamped with, the two switches and whether its rules file holds
> stele's rules; each plugin, built in or listed, whether it was found and
> the version its `describe` reports; each source's rule count in the index
> and whether it is fresh; whether the index is present, signed by this
> machine's key and fresh; and each sink's pending lines and last push.
> Unless `--offline` it runs `describe` and external sources' `fingerprint`;
> with it, those show as unknown.

`sources` adds to the built-in `stele.md` source; it never replaces it. A
repository without a `stele.md` simply gets no rules from it. Built-in plugins
need no entry.

> **Amended by ADR-0011 (D71, D72).** A built-in `git` source reads rules from
> another git repository, pinned in `stele.lock`. It runs `git`, so like an
> external source it runs at `stele compile`, `stele check` and `stele init`
> only, and the hook keeps its rules from the index.
> **Amended by ADR-0023 (D126).** A git source's `exclude` switches off shared
> rules by id.

> **Amended by ADR-0013 (D78–D81).** Protocol 1, the program that
> finds and runs a plugin, external sources and external checkers are built;
> ADR-0013 records them, and the limits on where a plugin is found and how it
> runs. External sources run at `stele compile`, `stele check` and
> `stele init`, external checkers at `stele check` only; the hook and
> `stele stats` never start one.

> **Amended by ADR-0014 (D82–D85).** Sinks, `stele push`, `stele check --push`
> and `stele status` are built. A push sends the log's signed lines as
> written, from where the last one stopped, at least once; `check --push` in CI
> sends one record of the run's counts, never the report; `share_briefs` is
> reserved and has no effect, since no log line holds a brief.

> **Amended by ADR-0016 (D87).** Every plugin request but `describe` carries
> `project_dir`, the project's folder, absolute; `read`, `fingerprint` and
> `check` keep `root`, its old name, with the same value. A sink's `push`
> carries it too.

**External plugins never run on the hot path** (D45). `stele compile` and
`stele check` run them. `request` refreshes built-in sources only, and keeps the
rules each external source produced at the last compile. The hook never runs a
plugin of any kind.

---

## 3. The rule format

**`stele.md`, at the repository root, is the default source** (D18). `stele.json`
can list more (§2.4). This section describes the `stele.md` format. Every source,
whatever its own format, produces the same thing: rules with a body and metadata.

In `stele.md`, rules are separated by `---` on its own line. A `---` inside a
fenced code block (```` ``` ```` or `~~~`, as in CommonMark) is part of the rule,
so a rule can show YAML front matter. So is a `---` inside an HTML comment (D56).

It sits at the root, not inside `.stele/`, because the user writes it and owns it.
`.stele/` is the tool's working directory and holds nothing a human wrote.

Inside a rule block, leading `key: value` lines are metadata. Everything after the
first blank line is the rule body.

```markdown
tags: [db, security]
scope: ["**/*.go"]

Never build SQL by string concatenation. Use parameterised queries.

---

tags: [http]

Every HTTP handler must go through the standard middleware chain.

---

Rules with no metadata are just prose. This is a valid rule.
```

**Note a change from the design review.** The version presented used `---` both to
close the metadata block and to separate rules, which a parser cannot disambiguate
for a rule that has no metadata. A blank line closes the metadata; `---` separates
rules. Consequence: a rule body cannot begin with a line that looks like
`key: value`. Documented, not worked around.

A metadata key is lowercase letters, digits, `_` and `-`, starting with a letter,
followed by `:` and then a space or the end of the line. So a body that opens
with `Note: ...` is still body, because `Note` is not a key, and so is one that
opens with `https://...`, because no space follows the colon. A value is the rest
of the line, trimmed. For `description`, `check` and `blocking`, and for each item
of a `tags` or `scope` list, one pair of matching outer quotes is removed. Every
other key is a checker's, and keeps its value as written, quotes included:
`pattern: "net/http"` matches the text `"net/http"`, quotes included.

`[a, b]` is a list. Commas inside quotes or braces do not split an item, so
`["src/**/*.{go,ts}"]` is one glob. For `tags` and `scope`, a value without
brackets is a list of one item: `tags: db` is `tags: [db]`. Other keys keep their
value as written, brackets and quotes included.

HTML comments before a rule's metadata are skipped, and a block holding only
comments is not a rule. Text after a comment's `-->` on the same line belongs to
the rule. That is how the header comment `stele init` writes stays
out of the rules (§6) (D56).

Markdown headings (ATX: `#` to `######`, at most three spaces before them,
then a space, a tab or the end of the line) before a rule are skipped too, with
the blank lines and comments around them (D98):

* at the top of the file, in the block before the first `---`, `#` headings
  (one `#`) whatever follows them: metadata, a body or nothing. There a `#`
  heading titles the file, so `# Our rules` followed by `scope: ...` is a
  scoped rule, not a rule whose body holds the heading and the scope;
* any other heading, in any block, when metadata or nothing follows it: a
  heading never hides a rule's metadata, and a block holding only headings is
  not a rule. `stele compile` notes such a block on stderr
  (`stele.md:5: a heading alone is not a rule`) and exits 0, except the
  file's `#` title alone. A heading followed by prose stays the rule's text,
  as its title.

A heading inside a body is body. `#tag`, seven `#` and a heading in a code block
are not headings. Setext headings (a line underlined with `===` or `---`) are
not recognised: their `---` separates rules.

**Bad input is an error naming the file and line**, for example
`stele.md:12: rule has no body`. These are errors:

* metadata with no body after it
* metadata not followed by a blank line
* the same key twice in one rule
* a list with no closing `]`, an empty item in a list, or a quote in a list that
  never closes
* a code block or an HTML comment that never closes
* a `scope` item that is `!` with no pattern after it, has whitespace after the
  `!`, or starts with `!!` (D59)
* a `scope` without brackets with a comma outside quotes and braces, such as
  `scope: *.go, *.ts`: as a list of one item it would be one glob that
  matches nothing, so the error says to write `[*.go, *.ts]`

A missing `stele.md` is not an error. It gives no rules.

**Fields.** All optional.

| Field | Meaning |
| :-- | :-- |
| `description` | What the matcher keys on. Absent means the body is used. Useful only for long rules. |
| `tags` | Free vocabulary. stele ships none and imposes none. |
| `scope` | Path globs. In v1, the filter that decides which rules the hook shows for a file (D58); a rule with no `scope` is shown for every file. An item starting with `!` excludes (D59): `["internal/**/*.go", "!**/*_test.go"]`. For the team matcher, a hint, not a hard filter — see `O-CORPUS`. For a checker it is a filter (§8). |
| `check` | The checker that checks this rule in CI, for example `regex`. Absent means the rule is guidance only. |
| `blocking` | `true` or `false`: whether a violation fails `stele check`. Default `true` when `check` is set. |

**Unknown keys are kept, not rejected** (D46). They travel with the rule into the
index, and the rule's checker receives them. That is how checker settings work:

```markdown
tags: [security]
check: regex
pattern: (?i)(password|api_key|secret)\s*[:=]\s*"[^"]{8,}"

Never put credentials in source code. Read them from the environment.
```

`pattern` means nothing to stele. It means something to the `regex` checker. It
also means the format can grow: an `owner:` key added later breaks no file that
exists today.

One exception (D93): a rule with `pattern` or `message`, the `regex` checker's
keys, but no `check` is an invalid rule, because nothing would check it.
`blocking` without `check` gets a note from `stele compile`. Every other key is
kept without a word, except one that looks like a typo of a key stele defines
(D99): `stele compile` notes it, on stderr, and still exits 0 and keeps it, as
written, as any other key.

```
stele compile: rule 3f6c… "Never use eval." (stelemd rule 1): unknown key scopes, did you mean scope?
```

The keys stele defines are `scope`, `check`, `pattern`, `message`, `blocking`,
`tags` and `description`. A typo is one edit away from one of them (a letter
added, removed or changed, or two next to each other swapped), or two for one
of seven letters or more (`pattern`, `message`, `blocking`, `description`),
and is not one of them. The keys of the checker
plugins that ship with stele (`rules`, `ids`, `scanners`, `severity`, D90) are
never typos; an external checker cannot name its keys in protocol 1, so a key
of its that is that close to one of stele's gets the note too.

The matcher and the agent never see checker keys. `corpus` and `fetch` carry
description, tags, scope and body only. An agent needs the prose, not the check.

**Identity lives in a lockfile, `stele.lock`.** Every rule gets a UUID. The user
never writes one and never sees one in `stele.md`.

> **stele never writes to `stele.md`. It reads it. Everything stele produces goes
> in stele's own files.**

That is the governing rule, and it is D8 in its original strict form. An earlier
draft had compile stamp `id:` lines back into the source. Withdrawn: a governance
tool that edits the governance artifact is exactly the shape §6 of the design doc
warns about, even when the edit is deterministic and cosmetic.

```
stele.md      the rules. user writes, stele only reads.
stele.lock    id ↔ rule. stele writes, user never edits. committed.
.stele/       generated. gitignored.
```

`stele.lock` is the same idea as `go.sum` or `package-lock.json`: produced by the
tool, committed so the whole team and every fresh clone share it, never
hand-edited. It holds one entry per rule — id, the source the rule came from,
body hash, and position within that source — and a `project` id: a UUID minted
by the first compile that identifies this repository across an organization
(D51).

It must be committed. In `.stele/` it would be gitignored, and an id that dies on
a fresh clone or differs between developers is not an identity.

### Matching rules to ids across an edit

Compile reconciles the rules from every source against `stele.lock` in three
passes, after one step that is not a guess:

0. **The source supplied an id** → use it as-is (D52). A centrally managed rule
   must have the same id in every repository. `stele.md` never supplies one. A
   supplied id that clashes with another rule's is a loud error.
1. **Same hash** → same rule. Handles reordering, and a rule moving to another
   source.
2. **Leftovers, same source and same position** → same rule. Handles rewording, which is the case
   that matters: §7 tells you a rule's wording is bad, you fix it, and the id has
   to survive or the observations that prompted the fix are orphaned.
3. **Still unmatched** → a new rule. Mint an id.

Rewording *and* reordering the same rule in one edit can mismatch. It is rare, and
compile reports every id it assigned by position rather than hash, so a wrong
guess is visible in the diff rather than silent.

**Compile validates that ids are unique on every run.** UUIDs do not collide, but
a merge can duplicate an entry. That must be a loud error, not two rules quietly
sharing a history.

### The hash, doing what a content hash is actually good at

Compile stores a normalised hash of each rule body in the index. Normalisation is
lowercase, runs of whitespace collapsed, leading and trailing whitespace and
punctuation stripped per line, lines joined with a single space.

It is used for three things, none of them identity:

1. **Staleness** — skip compile entirely when the file has not changed (D23).
2. **Incremental compile** — skip rules that have not changed.
3. **Drift detection** — when a body changes substantially, say so.

```
7f3a2b1c…  body changed substantially
           "Never build SQL by string concat…"
           156 observations may not be comparable
```

Because identity no longer depends on it, the normalisation rules can change
between releases with no consequence beyond drift reporting. Under a hash id they
would have been frozen forever — any change would have silently reset every id in
every repo.

---

## 4. Tool surface

> **Not in v1** (ADR-0004, D58). The MCP server and its three tools are in the
> "team" milestone. v1 delivers rules through the hook's deny reason.

Three MCP tools.

### `stele.request(brief, target_path?) -> { call_id, instruction }`

`brief` is the agent's declaration of what it is about to do, in its own words.
`target_path` is the file it intends to write; the hook knows it exactly on the
backstop path, and the agent names it on the tool path. Both are the `O-INPUTS`
recommended v1 set, unchanged from §4.3.

Returns a `call_id` and a short instruction to dispatch the `stele-matcher`
subagent. Recompiles first if a built-in source has changed since the index was
built — this is the only place staleness is checked, and the only place a
recompile happens during a session. External sources are not run here (§2.4).

### `stele.corpus(call_id) -> { rules: [{ id, description, tags, scope, body }] }`

The whole index. Called by the subagent, so this lands in the subagent's context
and nowhere else. Full corpus, no pre-filter (`O-CORPUS`). Checker keys (§3) are
left out.

### `stele.fetch(call_id, ids) -> { rules: [...], truncated: bool }`

Canonical text for the selected ids. Writes the log entry. Disarms the hook.

**Capped at 10 rules.** Over the cap, return the first 10 **in the order the
matcher returned them** and set `truncated`. The matcher's ordering is therefore
meaningful and its prompt must say so: most relevant first. Uncapped, a bad match
dumps forty rules into the context — precisely what stele exists to prevent. Ten
is a guess to be replaced from log data (`O-BUDGET`).

**Empty selection is a first-class answer.** `ids: []` returns one line saying no
rules apply, logs it, and disarms the hook. It must stay cheap and unembarrassing
or the matcher will invent relevance to look useful (`O-EMPTY`).

---

## 5. The hook

> **Amended by ADR-0004 (D58).** In v1 the hook does not arm and wait for
> `fetch`. It denies a write that brings rules not yet shown this turn, with the
> rules as the reason, and a `PostToolUse` hook checks each write. It reads rule
> content and covers subagents. `backstop` keeps its meaning; `block_on_error`
> changes meaning (see Failure behaviour); the three-blocks circuit breaker goes.

> **Amended by ADR-0022 (D97).** The writes of one message form a batch, told
> by when each hook started, before any lock wait, and kept in the signed
> session state. **Amended by D96:** a write to stele's signing key, its folder
> or a folder above it asks, as one to stele's own files does.

A `PreToolUse` hook on `Write` and `Edit`.

### States

| State | Behaviour |
| :-- | :-- |
| **Armed** | Blocks the write. Tells the agent to call stele. |
| **Disarmed** | Stands aside. |

**Armed at the start of every turn**, unless `backstop = false`, in which case the
hook never arms and never blocks — it only warns. Claude Code delivers a
`prompt_id` on the hook payload, which is a turn identifier, so a turn boundary is
observable rather than inferred. A new `prompt_id` re-arms the hook and clears the
touched-directory set.

Per-turn is what §4.2 of the design doc has always specified — "a hook fires the
first time the agent writes to a file *in a turn*". An earlier draft of this spec
armed per session, which would have left every turn after the first one in a
session completely unprotected.

**Disarms on a successful `fetch`** — the only unambiguous evidence that rules
were actually delivered, and the only one an agent cannot fake by calling
`request` and wandering off.

**Re-arms within a turn on the first write into a directory not yet touched.** The
comparison is on the file's immediate parent directory, matched exactly: writing
`internal/api/v1/x.go` after `internal/api/y.go` re-arms, because `internal/api/v1`
has not been written to this turn. Ancestors do not count as touched. This is
deliberately the eager reading, and §13 lists it as the thing the logs should
confirm or narrow.

**The hook stands aside inside subagents.** The payload carries `agent_type` when
the hook fires within one, and stele's own matcher must never be blocked by
stele's own backstop.

This is `O-REARM`, and what it defends against is intent drift: a brief written
twenty edits ago covers the task as it was understood then, and a handler change
that grows into a migration needs rules the first call never asked for. A wide
refactor across ten directories will re-arm ten times; if the logs say that is
noise, the signal gets narrowed.

The wording of the block matters and is a deliverable in its own right. It must
read as *code cannot land before rules are delivered*, not as *declare your intent
this instant* — an agent that reaches a write before it understands the task
should explore further and call then. See §4.2 of the design doc.

### Failure behaviour

> **Amended by ADR-0004 (D58).** No matcher, no exchange, no three-blocks
> counter. `block_on_error` covers stele itself failing with no good index to fall
> back on; a broken `stele.md` keeps the last good rules.

> **Amended by ADR-0008 (D67).** `backstop` is gone: `stele init --remind` and
> `--check` (D63) switch the hooks. The only policy key left is `block_on_error`.

`stele.json`, at the repository root, optional. Absent means defaults.

```json
{"backstop": true, "block_on_error": false}
```

The same file lists plugins (§2.4). This section covers only the two policy keys.

`backstop` — block the first write of a turn until rules are delivered.
`block_on_error` — block when the matcher itself fails.

It is committed and reviewed, like `stele.md` — the enforcement policy is a team
decision, not a personal one. `init` does not write it; a user creates it only to
change a default.

| Situation | `block_on_error = false` | `= true` |
| :-- | :-- | :-- |
| No rules file yet | allow | allow |
| Rules file empty | allow | allow |
| A call returned an error | allow, warn | **block** |
| Exchange did not complete after 3 blocks | allow, warn | **block** |
| stele binary missing | allow | allow |

**A stale index is not on this list, and an earlier draft had it here with "allow,
recompile".** That gave the hook a job it should not have. The hook runs on every
single file write and then exits; making it parse rules and rebuild an index is
real work on the hottest path in the system. It also does not need to. The hook
never reads rule content — it decides on the turn id, the touched directories, the
recorded error and the block count. The one thing it needs from the corpus is
whether any rules exist at all, which is the first two rows above. Freshness
belongs to `request`, which is where a stale index actually matters.

**The last two rows are the same problem seen from two sides, and an earlier draft
had only the first.** The hook is a fresh process on every write and can see
nothing but the state file. So a failure it is meant to act on has to be written
down, and `stele mcp` records every error it produces.

But some failures produce no error at all. The agent reads the instruction and
never dispatches the subagent. The subagent returns nonsense and the agent never
calls `fetch`. Nothing failed, so nothing can be recorded — and all the hook sees
is an exchange that stopped partway, which is exactly what an agent ignoring the
redirect looks like. One of those must be let through and the other must be
blocked.

Hence the counter. After three blocks in a turn with no `fetch`, the failure
policy applies regardless of cause. It does not need to know *why* the exchange is
not completing, only that it is not. Without it, `block_on_error = false` is
unreachable in its most common failure mode: a broken matcher would block every
write forever, which is the exact outcome the default exists to prevent.

`backstop` defaults on because it is the point of the tool. `block_on_error`
defaults off because a governance tool that bricks an agent on a bad install is
uninstalled once and never reinstalled.

**The last row is not ours to decide, and the README must say so.** If the binary
is missing the hook command itself fails, and the host agent decides what happens.
Strict mode means "block when stele is running and the matcher failed." It is not
a guarantee that code never lands without rules, and it should not be sold as one.

---

## 6. Install

> **Amended by ADR-0004 (D58).** `init` registers two hooks, `PreToolUse` and
> `PostToolUse` on Write and Edit, and creates `stele.md` and `.stele/`. No MCP
> server registration and no subagent file. **Amended by D60:** it also
> registers `SessionStart` and `SubagentStart`, which tell the agent to write
> files with Write and Edit only.

`stele init` writes five things. Each carries a marker so `stele uninstall`
removes exactly those and nothing else. Items 1–3 are the Claude Code agent
adapter's work (§2.4); another adapter writes its own agent's equivalents.

1. The `PreToolUse` hook, in `.claude/settings.json`
2. The MCP server registration
3. `.claude/agents/stele-matcher.md` — the subagent definition, which is where the
   matcher prompt lives
4. `stele.md` at the repository root — **only if it does not already exist**, with
   a header comment explaining the format
5. `.stele/.gitignore`, containing `*`

The fourth is the single exception to D38, and it is a creation rather than a
write: `init` scaffolds an empty rule file for a repository that has none, and
nothing in stele ever touches it again. An existing `stele.md` is never opened for
writing by any command.

The fifth implements D24. Because nothing under `.stele/` is ever committed, one
wildcard covers the whole directory — including the `.gitignore` itself — and the
repository's root `.gitignore` is never edited. Everything stele writes is then
`stele.lock`, one directory, two registration entries, and a scaffolded
`stele.md`, which is what makes `uninstall` provably clean.

`init` stamps its own version. The hook checks it and warns on a mismatch rather
than failing in some confusing way.

**Target agents.** Claude Code for v1. The spawn decision requires a subagent
facility, and §4.2 requires hooks that can block — Claude Code has both. Cursor is
the likely second target. Codex and Gemini CLI have neither and are out until the
spawn story changes for them.

---

## 7. Logging

> **Team milestone, not v1** (ADR-0004, D58).

> **Amended by ADR-0010 (D69).** The log is back, with a different record: one
> line per thing stele did, of kind `loaded`, `denied`, `checked` or `check`,
> holding rule ids, paths and counts, signed per line, rotated at 32 MiB. The
> `fetch` record below stays with the team milestone's MCP server.

> **Amended by D70.** A fifth kind, `wrote`, records each write that went
> through with the ids of every rule that applies to the file, and
> `stele stats` reads the log to say how the rules are doing.

> **Amended by ADR-0014 (D83).** `stele push` sends the log's lines, signed
> and as written, to each sink `stele.json` lists; nothing else sends them.
> Amended by ADR-0016 (D87): the request also tells the sink where the
> project is on this machine, as `project_dir`.

> **Amended by D96.** A line that verifies was signed with this machine's key,
> which a program running as the user, the agent included, can read: the
> signature sets apart lines from other machines and other repositories, not
> lines another local program signed.

`.stele/log.jsonl`. Append-only, local, gitignored. It never leaves the machine
unless the user lists a sink and runs `stele push` (§2.4).

One entry per `fetch`. `v` is the record's format version and `project` the
repository's id (D50, D51):

```json
{"v":1,"project":"...","call_id":"...","ts":"...","brief":"...","target_path":"...",
 "index_hash":"...",
 "selected":[{"id":"7f3a2b1c-...","excerpt":"Never build SQL by string concat..."}],
 "tokens":412,"truncated":false}
```

Rule identifiers and short text only. No source code, no diffs.

Two consequences of decisions made elsewhere shape this record.

**There is no `offered` field.** D34 gives the matcher the full corpus, so
"offered" is the whole index on every call — logging it per entry would repeat two
hundred ids a turn to record nothing. `index_hash` pins which corpus was in play,
and *offered but never selected* is then derived: in the index, absent from every
`selected`.

**Selected entries carry a text excerpt.** Ids are UUIDs, so a log read six months
later is unreadable on its own, and a rule that has since been deleted resolves to
nothing at all. The excerpt makes each record self-describing. It is bounded to a
short prefix, which keeps it inside §7's "identifiers and short text only."

Three of §7's four signals are pure counting and work from day one:
*offered but never selected*, *never offered at all*, *always selected together*.
The fourth — the accumulated briefs as a corpus of how work is described in this
repo — needs volume before it says anything.

v1 records. It does not act on any of it. Acting is `O-LOGSIG`, and it stays shut
until there is data.

---

## 8. Checking code: `stele check`

> **Amended by ADR-0004 (D58).** In v1 the hooks, not MCP tools, put rules in
> front of the agent, and there is no log or sink: `--push` is in the "team"
> milestone. The rest of this section is v1.

> **Amended by ADR-0010 (D69).** Where stele already runs, a machine with its
> key and a project with `.stele/`, `stele check` appends one line to the log.
> In CI it still writes nothing.

> **Amended by ADR-0013 (D79).** `stele check` runs the external sources and
> checkers `stele.json` lists, and asks each external checker to `validate`
> its rules before it checks. `stele compile` and the hook know a listed
> checker by its name only: a rule naming one is valid there and is not run.

> **Amended by ADR-0014 (D84).** `--push` does not hand the report to a sink.
> Where the key and `.stele/` exist it pushes the log's pending lines, this run's included; in
> CI it sends one record of the run's counts. Its exit is the larger of the
> check's and the push's.

> **Amended by ADR-0015 (D86).** `stele rules` prints the compiled rules, as
> the hook reads them, with the same exit codes: 0 printed, 2 could not run.

The hook and the MCP tools put rules in front of the agent before it writes.
`stele check` is the other half: it checks code against those rules in CI, after
it is written. It is how rules that can be checked by a tool get checked (D47).

It does two jobs, in this order.

**1. Validate the rules.** It compiles every source, including external ones,
and writes nothing. It fails when:

- a rule file does not parse — the error names the file and the line;
- two lock entries share an id;
- `stele.lock` is out of date with the sources — the message says to run
  `stele compile` and commit the lock;
- a rule's `check` names a checker that is neither built in nor listed in
  `stele.json`;
- a checker rejects a rule's settings, such as a `regex` rule with no `pattern`
  or a pattern that does not compile;
- a rule has `pattern` or `message` but no `check` (D93).

A stale lock is an error and not a warning: CI would otherwise report violations
against ids that exist on nobody's machine.

A root with no `stele.md`, `stele.json` or `stele.lock` is not a stele project:
`stele check` says there is nothing to check and exits 0 (#49). It still selects
files, so a bad path or ref is exit 2, and it still reports subprojects and, with
`--base`, rule-file changes.

`stele compile` checks the rules the same way with the built-in checkers (#54):
it writes `stele.lock` and the index anyway, so an invalid rule keeps its id and
the valid ones are enforced, prints each problem, and exits 1. The post-write
hook skips an invalid rule and tells the user once a session for each set of
problems; when the agent's write was to `stele.md` itself, the agent is told
too.

**2. Run the checkers on the selected files.**

```
stele check                 files changed against HEAD: staged, unstaged, untracked
stele check --base <ref>    files changed between <ref> and HEAD. In CI: --base origin/main
stele check --all           every tracked file
stele check <path>...       exactly these files
```

Deleted files are skipped. A file is checked whole, not just its changed lines,
so a violation on an untouched line of a changed file is reported. That is
simpler and predictable; narrowing to changed lines can come later.

A checker receives only the rules that name it, and for each rule only the files
that match its `scope`. A rule with no `scope` gets every selected file.

**Output.** One line per violation: file, line and column, the rule id with an
excerpt (§12), the message, and whether it is blocking. `--format json` gives the
same as JSON for other tools, with `"v": 1` and the `project` id at the top
(D50). `--push` also hands that report to every listed sink.

**Exit codes.**

| Code | Meaning |
| :-- | :-- |
| 0 | Rules are valid, or there are none, and no blocking violation was found. Non-blocking ones are printed as warnings. |
| 1 | A rule is invalid, or a blocking violation was found. |
| 2 | stele or a plugin could not run: a missing executable, a protocol error, a crash. |

A plugin listed in `stele.json` but not installed is exit 2, never a pass. A CI
job that silently skips a check is worse than a red build. The message names the
executable it looked for.

**The `regex` checker.** Built in. It reads the rule's `pattern` as a Go regular
expression (RE2 syntax) and reports one violation per match, with the line and
column where the match starts. An optional `message` key replaces the default
message, which is the rule's excerpt. The column counts characters (Unicode
code points), so a tab is one; a leading UTF-8 byte order mark is not part of
the text: patterns do not see it and columns do not count it.

`stele check` reads rules from the index it just planned, never from rule files
(D40). It does not touch the hook, the session state or the log. The log records
selections at coding time; it is not a CI report.

---

## 9. Decisions

New decisions, continuing the design doc's D-series.

| # | Decision | Closes |
| :-- | :-- | :-- |
| D12 | **Team milestone, not v1 (D58).** The tool returns a matcher prompt; the parent dispatches the subagent. | `O-SPAWN` |
| D13 | **Team milestone, not v1 (D58).** Three calls: `request`, `corpus`, `fetch`. Rule text reaches the parent from `fetch`, as tool output. | M4 |
| D14 | **Team milestone, not v1 (D58).** A `call_id` issued at `request` ties the exchange together. | M1 |
| D15 | **Team milestone, not v1 (D58).** The hook disarms on a successful `fetch`. | M3 |
| D16 | **Amended by D58 and D67.** `backstop` removed by D67. Two flags: `backstop` (default on), `block_on_error` (default off). | M2 |
| D17 | v1: the user supplies the structure. stele infers nothing. Extracting rules from guideline prose comes after v1, as a paid source plugin (ADR-0002). | `O-ENTRY` |
| D18 | `stele.md`, rules separated by `---`, is the default source. `stele.json` can list more sources. *Amended by ADR-0002; was "one file".* | `O-RULE-LOC` |
| D19 | The delimiter defines the unit. No splitting. | `O-GRAIN` |
| D20 | Id is a UUID held in `stele.lock`, which stele writes and commits. Each entry records the source its rule came from. Rules are matched to ids by hash, then by position within the same source. The body hash is for matching, staleness and drift — never identity itself. | `O-RULE-ID` |
| D38 | stele never modifies `stele.md` or `stele.json`. It reads them. `init` may create `stele.md` when absent; nothing writes to it after that. Everything stele produces goes in its own files. | D8 |
| D21 | All metadata is authored. Nothing is derived, so nothing is reconciled. | `O-METADATA` |
| D22 | Compile is a Go parser. No model, no work order, no skill. Binds the built-in sources; an external source is a plugin (D42). | `O-COMPILE-PKG` |
| D23 | Compile runs automatically when the source hash changes. | `O-COMPILE-WHEN` |
| D24 | `stele.md`, `stele.json` and `stele.lock` live at the repository root and are committed. All of `.stele/` is generated and gitignored. | `O-INDEX-VCS` |
| D25 | No starter tag vocabulary. Whatever the user writes. | `O-TAGS` |
| D26 | An empty selection is a first-class, cheap answer. | `O-EMPTY` |
| D27 | Claude Code first. Cursor second. | `O-AGENTS` |
| D28 | `init` writes five marked artifacts; `uninstall` removes exactly those. | `O-INSTALL` |
| D29 | **Amended by D58.** Arm at the start of every turn, keyed on `prompt_id`. Re-arm within a turn on a write into an untouched directory. | `O-REARM` |
| D30 | **Team milestone, not v1 (D58).** `fetch` is capped at 10 rules and reports truncation. | `O-BUDGET` |
| D31 | Index is a single JSON file, regenerated freely. | M5 |
| D32 | `init` stamps a version; the hook warns on mismatch. | M6 |
| D37 | **Amended by D58.** Hook and MCP mode are separate processes sharing state on disk, keyed per session. | M8 |
| D39 | **Team milestone, not v1 (D58).** Failures are recorded in session state so the hook can see them, and a counter applies the failure policy after 3 blocks with no `fetch`. | G1, G2 |
| D40 | Only source plugins open rule files, and only to read-and-transform or to answer has-it-changed. Everything else reads `index.json`. *Amended by ADR-0002; was "only one package opens `stele.md`".* *Amended by D64: `stele publish` reads `stele.md` from git to copy it, without parsing it.* | G3 |

From ADR-0002, `docs/adr/0002-engine-and-extension-points.md`:

| # | Decision | Closes |
| :-- | :-- | :-- |
| D41 | Three extension slots: source, agent adapter, checker. v1 ships `stele.md`, Claude Code and `regex`. | — |
| D42 | Built-in plugins are compiled in. External plugins are executables, `stele-source-<name>` and `stele-checker-<name>`, speaking versioned JSON over stdin/stdout. | — |
| D43 | Only plugins listed in `stele.json` and found on `PATH` run. Never an executable inside the repository. | — |
| D44 | Agent adapters are compiled into the binary and are always free. | — |
| D45 | External plugins never run on the hot path. `request` refreshes built-in sources only. *Amended by D71: the built-in sources the hook refreshes are `plugin.Builtins()`; the `git` source, which starts git, is never one of them.* | — |
| D46 | Unknown metadata keys are kept and passed to checkers. `check` and `blocking` are the keys stele itself reads. The other keys' values are kept as written, without unquoting (#40). *Amended by D93: `pattern` or `message` without `check` makes the rule invalid. Amended by D99: a key that looks like a typo of one stele defines gets a note from `stele compile`.* | — |
| D47 | `stele check` validates the rules and runs checkers on changed files, failing CI on invalid rules and blocking violations. | design doc §8.2, rules checked by running a command |
| D48 | Free if a single developer would want it. Paid only for needs that only an organization has. | — |

From ADR-0003, `docs/adr/0003-ready-for-a-dashboard.md`:

| # | Decision | Closes |
| :-- | :-- | :-- |
| D49 | A future dashboard is an ordinary client of public formats. The engine has no private API for it. | — |
| D50 | Every public format carries a version: the log entry, the `stele check` JSON report and the `stele status` JSON gain `"v": 1`. | — |
| D51 | `stele.lock` holds a `project` UUID, minted once and committed. Log entries and check reports carry it. | — |
| D52 | A source may supply a rule's id; reconciliation uses it as-is. `stele.md` never does. | — |
| D53 | A fourth slot, sinks (`stele-sink-<name>`, external only). Data leaves only through a listed sink, only from `stele push` or `stele check --push`. Amended by D66: `stele publish` too. Amended by D71: the `git` source fetches rules in and sends nothing of the project. Briefs only with `share_briefs`. Amended by D82: `share_briefs` is reserved and has no effect, since no record holds a brief; a sink gets the log's signed lines (D83) or, from `stele check --push` in CI, one record of a run's counts (D84). Amended by D87: and the project's folder on this machine, as `project_dir`. | `O-LOG-LOC`, the mechanism only |
| D54 | `stele status --format json` describes the install. `describe` reports the plugin's version. Amended by D85: what it reports, `--offline`, its exit codes. | — |
| D55 | Org-wide rules reach a repository only through a source plugin. | — |
| D56 | `stele.md` follows Markdown where it can: a `---` inside a fenced code block or an HTML comment does not separate rules, and HTML comments before a rule's metadata are skipped. *Amended by D98: so are a `#` title at the top of the file, and Markdown headings before a rule's metadata or alone in a block.* | — |
| D57 | stele trusts only the generated files it wrote on this machine. `index.json` and session state carry an HMAC-SHA256 made with a per-user key kept outside every repository (the user config directory, owner-only); a file that does not verify is rebuilt or started afresh. `stele.lock` is shared on purpose and not signed. Malware running as the user is out of scope. *Amended by D96: the signature tells files made on another machine or in another repository, committed or copied, from stele's own; it does not stop a program running as the user, the agent included, which can read the key. A write to the key asks.* | follows from D24 and D45: `.stele/` is not covered by the repository's `.gitignore`, so a repository could otherwise commit an index the agent is served |
| D58 | v1 is for one developer. Rules are chosen by `scope`, not by a model: a `PreToolUse` hook denies a write that brings rules not yet shown this turn, with those rules as the reason; a `PostToolUse` hook runs built-in checks on the written file and reports violations. The MCP server, matcher subagent, logging, plugins and sinks move to the "team" milestone, with D12–D15, D30, D33–D35 and D39; D16, D29 and D37 are amended. *Amended by D69: a local log comes back. Amended by D78: external plugins come back. Amended by D97: a batch of parallel writes is told by when each hook started (ADR-0022).* | ADR-0004 |
| D59 | A `scope` item starting with `!` excludes: a rule applies to a file that matches no exclusion and at least one other item; a scope of only exclusions applies to every other file. Order does not matter. A broken exclusion excludes nothing. | e2e 2026-10-23, What to change 1 (#39) |
| D60 | `init` also registers `stele hook` on `SessionStart` and `SubagentStart`. In a stele project it answers with context telling the agent to create and change files with Write and Edit only, never through Bash, which skips both hooks; the deny and violation messages say it too. Bash writes are still not seen. | tests of v1.0.0-dev.0 (#50) |
| D61 | `init` also registers `stele hook` on `PreToolUse` for Bash. The hook lexes the command, never runs it, and finds the files it writes by redirection, `tee`, `sed -i` and `perl -i`. A write into a file a scoped rule covers is denied once per file, per agent, per turn, with the rules not yet shown and a pointer to Write and Edit; run again, it goes through unchecked. A write, removal or copy onto one of stele's own files asks. Nothing runs after a Bash command, and a failure of stele only warns. *Amended by D96: so does one onto stele's signing key, its folder or a folder above it. Amended by D97: the deny also lists the rules shown in the agent's current batch.* | tests of v1.0.0-dev.0 (#57) |
| D62 | `stele compile`, the hook's recompile and `init` also write `.claude/rules/stele-rules.md`: every rule of the root's `stele.md` with its scope, no `paths:` frontmatter, committed with `stele.lock`. Claude Code loads it at launch like `CLAUDE.md`, with no hook text cap, and in every subagent. `stele check` fails when it is out of date; an agent's write to it asks; `uninstall` removes it. A session records which rules it loaded, so the deny shows only rules it has not (ADR-0005). *Amended by D71: and every rule of each `git` source, after them.* *Amended by D75: Codex's rules go in a section of AGENTS.md.* | agent eval of 2026-10-24 (#67, #68) |
| D63 | `stele init --remind=on\|off --check=on\|off` switches the two write hooks: `--remind` the deny that shows the rules before a write, `--check` the check after it (ADR-0006 named them `--pre-write` and `--post-write`); both are on by default. A switch that is off is a flag on the `stele hook` command in `.claude/settings.json`; `init` without a flag keeps what is installed. `--remind=off` skips the rule deny; `--check=off` skips the check, not the recompile. The guard for stele's own files, the session hooks with priming, the invalid-rules notice and a fresh rules file stay. The version warning tells a binary older than the stamp to upgrade, not to run `init`, whose older `stamp()` would add a second set of hooks. `backstop` is removed (D67). | #71 |
| D64 | `stele publish` sends the committed `stele.md` to the `repo` and `path` under `publish` in `stele.json`, as a merge request from branch `stele/publish/<path>`. It reads `stele.md` from git to copy it, the one exception to D40 (ADR-0007). | — |
| D65 | `stele publish` reuses an existing login and never asks for a token. Tokens go only to `github.com` and `gitlab.com`. When no merge request opens there, stele prints a prefilled page; any other host is told the branch to open one from (ADR-0007). | — |
| D66 | D53 gains a second exit: `stele publish`, run by the developer, sends `stele.md`, its `path`, the project's commit hash and id, and the author's identity. Network calls are allowed in `internal/publish` only (ADR-0007). | — |
| D67 | **Amends D16 and D63.** `backstop` is removed from `stele.json`: `--remind` decides whether the hook may deny a write to show rules, `--check` whether a blocking violation after a write is sent back as a block. `block_on_error` stays and applies to whatever part runs. stele does not edit a `stele.json` that still sets `backstop`; `init` notes that it is no longer read (ADR-0008). | #71 |
| D68 | Everything specific to one coding agent is behind the `adapter.Adapter` interface, in `internal/adapter/<agent>`: the hook protocol, install, the rules file the agent loads, what it loaded at a session start, the files that configure it, and the words that name its tools. Only those packages, the registry `cmd/stele/agents.go` and the install tests' `internal/install/agent_test.go` import an adapter (ADR-0009). *Amended by D73 and D76: a second agent, Codex (ADR-0012).* | — |
| D69 | **Amends D58 and §7, §8.** stele keeps a local log, `.stele/log.jsonl`: one line per session start that recorded its loaded rules (`loaded`), write or Bash command denied to show rules (`denied`), check after a write (`checked`, clean ones too) and `stele check` run (`check`). Each line has `v`, `kind`, `project`, `ts`, `session` and `agent` (the adapter's `Name()`), and holds rule ids, paths and counts only. Each line carries an HMAC with this machine's key; lines that do not verify are skipped. Lines are appended under a lock, only where `.stele/` already exists; a line that cannot be written in 100 ms is dropped, and the hook's answer never depends on it. `stele check` logs only where the key and `.stele/` exist, so not in CI. The log rotates at 32 MiB to `log.1.jsonl`, a soft cap: where the rename fails, lines are still added up to 64 MiB. The reader holds the writers' lock. stele never sends the log (ADR-0010). *Amended by D96: a line that verifies was signed with this machine's key, not necessarily by stele: a program running as the user can read the key.* | #11 |
| D70 | **Amends D69's list of kinds.** The post-write hook logs every write that went through as a `wrote` line: `file` and the ids of every rule whose scope applies to it, loaded or not, checked or not, also with `--check=off`. `stele stats [--since 30d] [--format text|json]` reads only the log and the current rules (built-in sources, writing nothing) and reports: sessions and turns (a turn is a session and prompt pair with a write); rules broken after a write and whether the agent's next check of that file in the same turn was clean (fixed), broke it again, or never came (left); dead rules, which no logged write met by current scope or by id, judged only 30 turns after a session first loaded them, and never for a rule `stele.lock` does not have yet; writes denied per local day; the same per agent. Below 30 turns it says so and judges no rule; a fix rate needs 10 broken writes. `--format json` carries `v: 1` and `project`. It exits 0, or 2 when it could not run, and writes nothing. See `2026-11-03-stele-stats-design.md`. | #98 |
| D71 | **Amends D45, D53, D62 and D66; ADR-0004 and ADR-0007 on the network.** A built-in `git` source reads rules from another git repository: `{"name": "git", "config": {"repo": …, "ref": …, "path": …}}` under `sources` in `stele.json`. `repo` is checked as `stele publish` checks its own; `ref` is a branch or tag, by default the remote's default branch; `path` ends in `.md`, by default `stele.md`. Up to 16 sources; their rules add to the project's own, after them, with no precedence, and none can be switched off. git is found on `PATH` outside the project, runs on a bare clone in the user's cache directory with only https and ssh, no prompt, no submodules and nothing checked out, and uses the user's own git login. It runs at `stele compile`, `stele check` and `stele init` only: `Builtins()` are the hot-path sources, the hook keeps the git source's rules from the signed index, and `stele stats` keeps them too. A fetch sends nothing of the project. The generated rules file holds the shared rules after the project's. The hook's recompile keeps every pin and every unread source's lock entries, and never rewrites the rules file from an index without a pinned source's rules. The source is pure `internal/source/gitrepo`; git is injected from `cmd/stele/sources.go`, and only `internal/gitexec` starts it. The git source is free (D48) (ADR-0011). | #31 |
| D72 | `stele.lock` records each git source's commit under `sources`, and is `"version": 2` only when it has one. `stele compile` and `init` keep a pin while the source's `repo`, `ref` and `path` match it and resolve the ref again when they change; `stele compile --update` moves every pin to its ref's tip. `stele check` never moves a pin: it fails (exit 1) when a listed source has no matching pin, reads the pinned commit, offline when it is cached, and exits 2 when it cannot reach it. A pinned commit must be on its ref, the tip or a commit before it: stele never fetches a commit by its id, so a commit only on another branch or in a fork is refused. A branch that moves a pin is reported by `stele check --base`, as a change to `stele.md` is. A supplied id that the lock holds for a rule of another source still there is a duplicate id. The guidelines repository's own `stele.lock`, beside the shared file at that commit, supplies the shared rules' ids (D52) (ADR-0011). *Erratum (#149): ADR-0011's fresh-clone sentences that name `stele check` are in error: check writes nothing (§8, D69); a machine's rules index is built by `stele compile` or `stele init`.* | #31 |
| D73 | **Amends D68's registry.** `stele hook --agent=<name>` answers the agent it names, Claude Code with none, and says nothing for a name it doesn't know. `stele init --agent=…` and `stele uninstall --agent=…` (repeatable, or names separated by commas) set up or remove those agents; with none, the agents set up in the directory, else Claude Code. `cmd/stele/agents.go` lists the agents, the default first; the guard covers every agent's settings files whichever agent writes, and `compile` writes a rules file for each agent set up in the root (its hooks installed, or its rules file holding stele's rules), Claude Code's when none is (ADR-0012). | #99 |
| D74 | Codex's hooks are `stele hook --agent=codex` in `.codex/hooks.json`, on `PreToolUse` (`^(apply_patch|Bash)$`), `PostToolUse` (`^(apply_patch|Bash)$`: a shell command that runs `apply_patch`, which Codex applies itself, is read as the patch) and `SessionStart`, timeout 10 s. Their command carries no version stamp, so an upgrade needs no new approval in Codex. Codex keys a hook's approval by its group's place: a switch rewrites stele's handler in place, and uninstall leaves stele's emptied group, with its matcher and no hooks, while the user's groups follow it, so theirs keep their places; a new install fills it again. `init` says Codex runs the hooks only in a trusted project once approved with `/hooks`, and runs `codex --version` to say whether it is 0.141 or later (0.145 on Windows); the hook starts no process (ADR-0012). | #99 |
| D75 | **Amends D62.** Codex's rules go in a section of `AGENTS.md` fenced by `<!-- stele:begin … -->` and `<!-- stele:end -->`; stele writes only between them, in the line end of the begin line, appends them to a file with none, and leaves a file whose markers are out of order, or a UTF-16 one, alone. `uninstall` removes the section, and the file when nothing else is left. The blocks and their hash are Claude Code's (`internal/rulesblock`). Rules count as loaded only at a `startup` whose walk reaches root's file: no `.git` between root and the session's directory, no `AGENTS.override.md`, the section within 32 KiB and after no open HTML comment, and neither an AGENTS file of the walk nor a directory from the walk's top down to root, whose time a removal or rename changes, less than 2 s older than the session's start, the time in its UUIDv7 id (Codex reads them then, and runs `SessionStart` at the first turn). Any other start forgets what was loaded. `AGENTS.md` is checked like any file until it holds the section, and a write to it asks no one (ADR-0012). | #99 |
| D76 | **Amends D68's `Event`.** One tool call may touch several files: an `Event` carries `Edits`, one per file. Before a write, any of stele's own files among them asks; otherwise each project decides once over the rules of all its files, the same files again being the retry, and a removal shows no rules. After it, each file written is checked, the answers merged under the message cap. An agent that cannot ask (`Words.NoAsk`) is refused with a message telling it to leave the change to the user (ADR-0012). *Amended by D94: a write to a `.git` below the project's top, or into one, also asks. Amended by D96: so does a write to stele's signing key, its folder or a folder above it, wherever it is.* | #99 |
| D77 | A shell command a session's agent runs in PowerShell, Codex's shell on Windows (`Event.Dialect`, or an argv starting with `powershell` or `pwsh`; `bash`, `sh` or `wsl` reads as bash), is read as PowerShell, never run, best effort: redirections after any word, the file cmdlets (`Set-Content`, `Add-Content`, `Out-File`, `Tee-Object`, `New-Item` with links, `Clear-Content`, `Copy-Item` and `Move-Item` into a directory too, `Rename-Item`, `Remove-Item`, `Export-Csv`, `Export-Clixml`, `Start-Transcript`, `Invoke-WebRequest -OutFile`) by alias or module-qualified name, with abbreviated, colon-joined and common parameters, `[IO.File]`'s methods and their Async forms, `IO.StreamWriter`, here-strings, array literals, casts and parenthesised or assigned commands, `Set-Location`, `Push-Location` and `Pop-Location`, variables set to a literal at the top level, and nested `powershell`, `pwsh`, `bash` or `cmd /c` with a literal script. Its files are decided as a bash command's are (#57). What it cannot resolve is unknown: `$(...)`, `env:` and unknown variables, one set in a block or from a command, expressions as paths, splatting, paths from the pipeline, unknown parameters, `Invoke-Expression` and `Start-Process`. | #99 |
| D78 | **Amends D42, D58; ADR-0002 and ADR-0004 (ADR-0013).** External sources and checkers are listed in `stele.json` under `sources` and `checkers` (`name`, optional `config`, optional `timeout`). A name is lower-case letters, digits and dashes, starting with a letter, at most 64, not a built-in name (`stelemd`, `git`, `regex`), listed once. The executable is `stele-<kind>-<name>`. Protocol 1: one JSON request on stdin, one JSON object on stdout, `"protocol": 1` on both, unknown fields ignored, `{"error": …}` for a failure; `describe` (kind, protocols, version) once per process before the first other call; `read` and `fingerprint` for a source, `validate` and `check` for a checker, `push` for a sink (#17). A source's rule positions come from their order. Amended by D87: every request but `describe` carries `project_dir`. | #14 |
| D79 | **Amends D45.** External sources run at `stele compile`, `stele check` and `stele init`; external checkers at `stele check` only; never in `stele hook` or `stele stats`. Only `internal/pluginexec` starts a plugin, and only `cmd/stele/sources.go` hands it over. The hook and `stele compile` know a listed checker by name only: a rule naming one is valid and is not run there. The post-write hook runs built-in checkers only. | #14 |
| D80 | **Amends D43.** A plugin is found on `PATH`, never through a relative entry, never inside the project root or the repository that holds it (links followed), and on Windows only as an `.exe` or `.com`. It is looked up on `PATH` cut as below, so a copy in the project is passed over. It runs with no arguments and no shell, in a directory outside the project (`stele/plugins` under the user's cache directory, or the temp directory), never the project root, with the user's environment and `PATH`, `LD_LIBRARY_PATH`, the `DYLD_` paths, `PYTHONPATH`, `NODE_PATH`, `PERL5LIB`, `PERLLIB`, `RUBYLIB`, `GEM_PATH` and `GEM_HOME` cut to entries that are absolute and outside the project. What it starts stops with it: its process group on Unix, a job on Windows; a plugin that leaves a process holding its output fails. A cancelled run (Ctrl-C) stops it and says so. Answers are capped (1 MiB for `describe`, `fingerprint`, `validate`; 32 MiB for `read`, `check`); calls are timed (10 s for `describe`, `fingerprint`, `validate`; 1 min `read`; 5 min `check`; an entry's `timeout` from 1 s to 30 min sets `read`, `check` and `push`); stderr is passed through cleaned and prefixed with the executable's name. A missing, refused, failed or wrong plugin is exit 2, naming the executable. *Amended by D95: on Windows every program stele starts gets `NoDefaultCurrentDirectoryInExePath=1`; `stele init`'s agent version probe is found and run as a plugin is.* | #14 |
| D81 | **Amends D71.** The hook never rewrites a generated file from an index that lacks the rules of a source `stele.lock` holds rules for, or of a pinned source. | #14 |
| D82 | **Amends D53 (ADR-0014).** Sinks are listed in `stele.json` under `sinks` (`name`, optional `config`, `timeout`, `share_briefs`), named and refused as sources and checkers are (D78), at most 16, none built in. `push` sends `config`, `project` and `records`; the answer `{"accepted": n}` means the first `n` records, in order; another `n` is a protocol error. Batches of at most 500 records and 4 MiB; 1 minute per call unless the entry's `timeout` says otherwise. `share_briefs` is accepted and has no effect: no record holds a brief. Amended by D87: `push` also sends `project_dir`. | #17 |
| D83 | `stele push` sends, to each sink in order, the log's lines this machine signed and that carry this project's id, oldest first, exactly as written with their `mac`, from where it last stopped, and skips and counts the others; the first push to a sink sends the whole log. `.stele/push/<sink>.json`, sealed, holds the last line sent (its MAC, the byte after it, and the first MAC of its file), so it follows a rotation; past two rotations it sends all there is and says lines rotated out. The cursor moves after each accepted batch, by what was accepted: at least once, never exactly once. A cursor that does not verify is exit 2. A sink that fails stops for the run, the others go on; no retries. One push at a time per project. Exit 0 all sent (or nothing, or no sink), 1 a sink took fewer than sent, 2 could not run. *Amended by D96: lines signed with this machine's key, which a program running as the user can read.* | #17 |
| D84 | **Amends spec §8.** `stele check --push` pushes the log's pending lines where the key and `.stele/` exist, and in CI sends one record built as the log's `check` line, with no `mac`. It never sends the check report. Its exit is the larger of the check's and the push's. | #17 |
| D85 | `stele status [--format text\|json] [--offline]` describes the install with `"v": 1` (D54): versions, project id, each agent's hooks, switches and rules file, each listed plugin found or not and its `describe` version, each source's rule count and freshness, the index's freshness, each sink's pending lines and last push. It writes nothing, starts `describe` and external `fingerprint` calls unless `--offline`, and exits 0 when it could describe the install, 2 when not. Not on the hook's path. | #17 |
| D86 | `stele rules [--format text\|json]` prints the compiled rules (ADR-0015). The JSON has `"v": 1` (D50), `project`, `rules` (each with `id`, `source`, `scope`, `body`; `source` has `name`, `path` for `stele.md` and a shared file, and `repo`, `ref`, `commit` for a shared file) and `notes`: what the list lacks, also on stderr. It reads the rules as the hook does (`compile.EnsureFresh`): it starts no process, may write stele's own files, never `stele.md` or `stele.json`, and opens no rule file. A `stele.md` that no longer parses lists the last valid rules, with a note. Exit 0 printed, 2 could not run. Not on the hook's path. | #116 |
| D87 | **Amends D53, D78, D82; ADR-0013 and ADR-0014 (ADR-0016).** Every plugin request but `describe` carries `project_dir`: the project's root, absolute, as this machine writes paths. `read`, `fingerprint` and `check` keep `root`, its old name, with the same value; `validate` and `push` gain `project_dir` only. Protocol stays 1: plugins ignore fields they don't know. A sink thus also receives the project's local path, for its own use. | #118 |
| D88 | `schema/stele.v1.json` is the JSON Schema of `stele.json` (draft-07), for editors (ADR-0017). Its `$id` and address is `https://stele.lictorlabs.com/schema/stele.v1.json`; the website build fetches it from a pinned stele tag and fails rather than serve a stale copy. Versioned by file name (D50): a new key is additive and stays v1. stele ignores `"$schema"` and never writes `stele.json` (D38). The schema accepts the `stele.json` files stele accepts, `""` and `null` for an unset key included; on purpose it also refuses unknown keys at the top level and under `publish`, which stele ignores, keys in another case, which `encoding/json` matches, and odd URL forms `net/url` takes (empty port or user, `@` in the user, empty fragment). Tests hold its keys equal to the ones stele decodes, and validate every `stele.json` in the README and `docs/`. | #121 |
| D89 | **Amends D88 (ADR-0018).** `stele init` and `stele status` print a note for each top-level key of `stele.json` stele doesn't know: not in `enforce.Keys()`, not `"$schema"`, matched in any case as `encoding/json` matches. A note, never an error; `stele.json` is never changed (D38); every other command, the hook included, skips such a key without a word. `stele publish` refuses a key under `publish` other than `repo` and `path`. The schema's tests take the top-level keys from the same list. | #125 |
| D90 | **ADR-0019.** Two checker plugins ship with stele, `cmd/stele-checker-opengrep` and `cmd/stele-checker-trivy`, built and archived with each release; they are external checkers like any other (D78–D80) and run only in `stele check`. `check: opengrep` takes `rules` (required: a rules file in the project, relative, no `..`, inside the project once links are followed; no registry name or URL) and optional `ids` (the Opengrep rule ids that count, each one in the file). `check: trivy` takes `scanners` (required: `vuln`, `secret`, `misconfig`) and optional `severity` (`UNKNOWN` … `CRITICAL`). Both take an optional `message`; any other key is invalid. The scanner is found on `PATH` outside the project and run with no shell, outside the project; missing, failing or unreadable output is a plugin error. An Opengrep rule that counts and that Opengrep didn't run, or an error about the rules file, fails the check; Opengrep runs with `--disable-nosem` and `--disable-version-check`. A vulnerable package goes on the first line of its file that names it with its version, else the first that names it, else line 1. The plugins send nothing; Trivy runs with `--offline-scan` and downloads its own database, its misconfiguration checks and, for Java archives, its Java database. | #119 |
| D91 | **Amends D90 (ADR-0020).** The checker plugins also ship as a Homebrew cask and a Scoop manifest each, in stele's tap and bucket; a plugin's package installs neither stele nor its scanner. | #131 |
| D92 | **Amends D82–D85 (ADR-0021).** A sink may defer a push: `{"accepted": 0, "deferred": true, "reason": "…"}`, `reason` optional, made one printable line of at most 200 bytes. `"deferred": true` with any other `accepted`, or none, a `deferred` neither boolean nor `null`, a `reason` neither string nor `null`, or `"deferred"` in another case or given twice is a protocol error; `"deferred": false` or `null`, or a `reason` alone, is no deferral. A deferral leaves the cursor where it is, stops that sink for the run, and is kept with its reason in the sealed cursor until the sink's next answer that is neither an error nor a deferral. `stele push` prints `<sink>: nothing sent (deferred: <reason>), n lines waiting` and exits 0 for it; `stele check --push` likewise, and in CI says the run's record is not kept. `stele status` shows the reason beside the lines waiting (`deferred`, `deferred_reason` in JSON). | #145 |
| D93 | **Amends D46.** A rule with `pattern` or `message`, the built-in `regex` checker's keys, and no `check` is an invalid rule (`pattern without check`): `stele compile` and `stele check` report it and exit 1, and the post-write hook doesn't check it; it is still shown as guidance. `blocking` without `check` gets a note on stderr from `stele compile`, exit 0. Every other key a rule without `check` has is kept without a word: a source or a later version may add its own. *Amended by D99: a key that looks like a typo of one stele defines gets a note.* | #148 |
| D94 | **Amends D76.** A `.git` ends a project only when git would recognise it: a directory with a `HEAD` git accepts and `objects/` and `refs/` (in it, or in the directory its `commondir` names), or a file `gitdir: <path>` leading to such a directory. The test reads files only and starts no process, so the hook can make it. A write to a `.git` below the project's top, or into one, asks like a write to stele's own files; files inside the project's own `.git/` are left alone. | #170 |
| D95 | **Amends D80.** On Windows every program stele starts gets `NoDefaultCurrentDirectoryInExePath=1` unless already set; `stele init`'s agent version probe is found and run as a plugin is, from a new folder outside the project, removed afterwards. | #168 |
| D96 | **Amends D57, D61, D69, D76 and D83.** A write to, removal or move of stele's signing key (`stele/key` in the user's config directory, as `sign.KeyFile` names it), a path below it, its folder or any folder above it, asks the user in Claude Code and is refused in Codex, inside a project or outside every one, as a write to stele's own files does (`cmd/stele` `signingKey`). It is seen through Write, Edit and MultiEdit, `apply_patch`, and the Bash and PowerShell targets the hook reads (D61, D77). Names are compared in any case, after cleaning (trailing dots, alternate data streams), as written and after links; a hard link or an 8.3 short name is caught by a same-file test, and so is a new file of the key's name in the key's folder reached by another name. Reads are not seen: stele registers no read hook, and a shell read or a copy from the key is not a write to it. The ask and refuse messages name the key. What the signature protects against: files made on another machine or in another repository, committed or copied, do not verify. It does not stop a program running as the user, the agent included, which can read the key and sign lines and files of its own; so a log line, index or state file that verifies was signed with this machine's key, not necessarily written by stele. | #152 |
| D97 | **Amends D58 and D61 (ADR-0022), on ADR-0004's parallel writes.** A batch of parallel writes is told by when each hook started: `stele hook` takes the time after reading the event, before any lock wait (`backstop.Input.Start`); a deny is recorded at the time it is decided, holding the session lock (`Input.Now`). The signed session state keeps, per agent, the batch of its last deny (`State.Batch`: `Start`, the first deny; `End`, the last; `Chain`, the first deny of the current chain, a run of denies each less than `RetryAfter`, 0.5 s, after the one before); a new `prompt_id` empties it. A write is in the batch when it started before the last deny was answered or less than 0.5 s after it, and not more than `Lead` (10 s) before the first (chained), or less than `Window` (3 s) after the first deny; a rule shown in the batch is shown to it again. A retry is a write to a denied file started at least 0.5 s after that deny and not chained to that deny's chain. `DecideBash` shares the batch. The hook waits for the session lock at most 5 s per holder (`safefile.LockInTurn`) and at most what is left of 8.5 s from its start in all (`session.UpdateWithin`); past it `block_on_error` decides. Only a test build (`-tags steletest`) reads `STELE_TEST_BATCH_WINDOW` to change the window. | #151 |
| D98 | **Amends D56 and §3.** Markdown ATX headings (`#` to `######`, at most three spaces before, then a space, a tab or the end of the line), with the blank lines and HTML comments among them, are not part of a rule: a `#` heading (one `#`) in `stele.md`'s first block, before the first `---`, whatever follows it, as the file's title; any other heading, in any block, only when metadata or nothing follows it. So no heading hides a rule's metadata, and a block of headings alone is not a rule: `stele compile` notes it on stderr, `stele.md:N: a heading alone is not a rule`, exit 0, unless it is the file's `#` title alone (`source.Noter`). A heading followed by prose stays the rule's text, its title, and a heading inside a body is body. A file with no such heading parses as before. For a file with a heading at the top, rule 1's text changes once: `stele compile` keeps its id by position and names it, and a heading that was a rule of its own is dropped. | #157 |
| D99 | **Amends D46 and D93.** `stele compile` prints a note on stderr, `rule <id> "<excerpt>" (<source> rule N): unknown key <key>, did you mean <own>?`, for a rule key that is one edit (a letter added, removed or changed, or two adjacent letters swapped) from a key stele defines, `scope`, `check`, `pattern`, `message`, `blocking`, `tags` and `description`, or two edits from one of seven letters or more (`pattern`, `message`, `blocking`, `description`), and is not one of them. The keys of the checker plugins that ship with stele (`rules`, `ids`, `scanners`, `severity`) never get it. The note never fails anything and never changes the rule: the key is kept as written, as before. Every other unknown key is still kept without a word. | #157 |
| D100 | **Amends D61, D76, D94 and D96.** The hook's looks on disk are bounded per call: each path is looked at once, a folder that is not there is found by halves and nothing below it looked at (when its names are ones Windows reads as written), the folders a walk up found nothing in are remembered so files in one deep folder walk it once, and one call makes at most 2,048 calls to the file system and 65,536 looks in all, remembered ones too: about four calls a level, so a file some 500 levels deep, or 64 files in as many folders about 420 deep, are past them. Past them a target's project and whether it is one of stele's own files are unknown: before a write or a shell command the hook asks for it, as for stele's own files (refused for an agent that cannot ask); after a write it tells the agent the file was not checked. It never treats such a target as outside every project. A command's `cp`, `mv` and `Copy-Item` look at most 256 destinations to tell whether they copy into a folder; past that a destination is taken both ways, as written and with each source's name in it, and the copy counts as unknown. | #209 |
| D101 | **Amends D61 and D77.** The hook does not let a shell command through on what it read when it did not read all of it. The reader reports this apart from its count of unknown targets, in both dialects, when it drops a target it read or stops reading part of the command because a budget ran out: more than 64 targets (new paths only; a duplicate is not a drop); more than 1,000 files matched by a command's globs, or the glob budgets of directory entries and steps spent; a command over 256 KiB, or with a backslash before CR LF, which is not read at all, nor is such a nested script; more than 16 levels of nesting; the budget of nested scripts (`eval`, `bash -c`, `Invoke-Expression`) spent; a `cd`, `pushd`, `Set-Location` or `Push-Location` to a directory over 4 KiB, which is known but dropped, so the relative paths after it are not read; the budget of bytes variables expand to, or of directories copied into paths, spent. A word whose value is unknown (`$RANDOM`, a path over 4 KiB as a target, a variable stele cannot know) and a syntax error stay as before: unknown, or read up to the error. When a command is not read in full the hook asks before it, as for a target it could not check on disk (D100), unless a deny for a file among those read applies, which wins: the ask follows when the command is run again. The message says the command is more than stele can read in full (too many files, too long or too complex), so a file a scoped rule covers or one of stele's own may be among those not read; it names no files. For an agent that cannot ask (Codex) the ask is a refusal that tells the agent to split the command into smaller ones, 64 files or fewer each, shorter and simpler: each is then read in full, so none is let through unchecked. | #229 |
| D102 | **Amends D101.** Code stele cannot read, run in the same PowerShell session (a script, `Import-Module`, `Invoke-Expression` of text it cannot read, `& $q`, a script block made from a string, `.Invoke()`, a member of `$ExecutionContext`, a function or block whose body moves the folder or runs such code), may write any variable or environment variable and change the folder. The reader forgets every variable and environment variable at once (#228). A variable assigned a known value after that is known again only when everything that ran before was code stele read: code it cannot read may have made a variable read-only or typed, so the later assignment fails and the old value stays, a wrong target. After a script, `Import-Module`, `Invoke-Expression` of text it cannot read, `& $q`, a script block made from a string, `.Invoke()`, a member of `$ExecutionContext`, `Add-Type` with code, an unknown name after a PATH or alias change, or reflection, no variable is a known string for the rest of the command (#226). It does nothing when the code cannot change them: `Add-Type -AssemblyName` alone, a function or block whose body it read and that sets no variable or environment variable and runs nothing it cannot read, a word that names `$ExecutionContext` or an Automation type without calling a member, a program after a changed PATH. It keeps the folder when the code cannot move it, and loses it when the code can: then a relative path written after it is not placed. Once code stele cannot read has run in either way, any write or remove target it then cannot place (an unknown path, a relative one with the folder lost, a variable it no longer knows, in this shell or a nested one) is reported as not read in full, as D101, so the hook asks and a deny for a file already read still wins. A path written out in full is read as usual, and a command that writes nothing it cannot place does not ask. The folder lost is kept through `Push-Location` and `Pop-Location`. A relative path in a function body is placed where the body is written while the folder is known and no body moves it; moving the folder after it (a `cd`, `Push-Location`, `Pop-Location`, code that may move it, a call of a body that moves it) is then not read in full, and a relative path in an event's action (`Register-*`, `-Action`), which runs at no known time, is not placed and asks. A `cd` to a variable stele cannot read stays plain unknown, as before. A `$()` nested past 8 levels is also not read in full. After `$env:PATH` or `$env:PSModulePath` is changed, a bare command can be a script the new path finds (and a script can `Set-Location`), so one stele does not know loses the folder; one it knows (`go`, `git`, `npm`, a PowerShell cmdlet) or that ends in `.exe`, `.cmd`, `.bat` or `.com` is a program and keeps it, though a `.ps1` of that name found first on the changed path is not seen. The reader does not look on disk for the script. | #228 |
| D103 | **Amends D77 and D102.** A .NET call in a PowerShell command (`[IO.File]`'s writes, copies, moves and deletes, `[IO.StreamWriter]::new`, `[IO.FileStream]::new`, `New-Object IO.StreamWriter`) places a relative path against the process's folder, which `cd`, `Set-Location`, `Push-Location` and `Pop-Location` do not move (checked in Windows PowerShell 5.1; `pwsh` is read the same and was not run to check), not against the location that cmdlets and redirections use. stele follows the two folders apart. The process's folder starts as the folder the command starts in and changes on `[IO.Directory]::SetCurrentDirectory(path)` and `[Environment]::CurrentDirectory = path`: a known path, or a relative one taken from that folder, is the new folder, any other value, or `CurrentDirectory` named any other way, leaves it unknown. A `~` is no home there, a folder with that name. A `powershell` or `pwsh` the command starts begins in the location where it is started, with a process folder of its own, and what it sets does not change the outer one, which stele then takes as unknown. Code stele cannot read (D102), and a body that sets it once it is called, make it unknown: a relative .NET path is then not placed, and, as for the location, asks (D101) once code it cannot read ran. A relative .NET path written in a function body is placed where the body is written, and setting the .NET folder after it asks. An unknown folder is not a guess: a .NET path in it is counted as unknown. | #234 |
| D104 | **Amends D77 and D103.** Claude Code's `PowerShell` tool is hooked as Bash is: the `PreToolUse` matcher is `Write|Edit|MultiEdit|Bash|PowerShell` (an install with the old matcher is out of date, and `stele init` rewrites it), and a `PowerShell` call is a `PreShell` event read as PowerShell (`Event.Dialect`), its `tool_input.command` the command and the payload's `cwd` the location it starts in (checked: it follows `Set-Location` in this tool). Unlike Codex's, which starts a new `powershell.exe` for each command, this tool keeps one session between calls (`Event.Persistent`), so what an earlier call did is not known, and the command is read as one that asks for four causes, none for the rest: (1) a relative .NET path while the process's folder is unknown, as it starts and after a `SetCurrentDirectory` stele cannot read; an absolute one is placed, and so is one after a `SetCurrentDirectory` it reads; (2) an `$env:NAME` value, a path made of one is not placed; (3) a variable the command never assigns, or assigns from one that is not (`$x = $o`, `$o += 'x'`), which an earlier call may have set: PowerShell's own variables are known (`$PWD`, `$HOME`, `$_`, `$args`, `$null`, `$true`, `$false`, `$IsWindows`, `$IsLinux`, `$IsMacOS`, `$IsCoreCLR`, `$PSEdition`, `$PSCulture`, `$PSUICulture`, `$PSStyle`, `$PS…` automatics, `$Event`, `$Sender`, `$EventArgs`, `$NestedPromptLevel`, `$StackTrace`, `$^`, `$$`, the `…Preference` variables), as is a parameter of a function or `param(…)`, inside its body; the variable is read in a string, a member, an index, a cast, a splat, a group, a function body or script block; a `cd` to one makes a later relative path ask; a `cmd /c` script with `%VAR%` or an interpolated variable (`cmd /c "echo x > $o"`) asks too; (4) a path on a named drive other than the known non-folder ones (`src:a.go`: `New-PSDrive` may have mapped it to a folder). Each asks only when it is in a path the command writes: reading one that writes nothing (`if ($env:CI) {…}`, `git commit -m $msg`, `cd $dir; git status`) does not. The path is then not read in full, so the hook asks (D101), and a `bash -c` or `wsl bash -c` the command runs reads no environment variable of the hook's, one it expands asks the same. Code stele cannot read asks as D102 says. A command that does none of these (`npm install; Set-Content x.txt y`, `go test 2>&1 \| Out-File log.txt`, a variable assigned from a command, a `foreach` over a glob) is read as it is for Codex. The hook does no I/O to tell drives apart: a drive letter is placed as written. A gap, not an ask: a loop that runs no time and leaves its variable as it was (`foreach ($o in @()) {}; Set-Content $o x`), a value read through `Get-Variable` or `[Environment]::GetEnvironmentVariable`, an earlier call that redefined something on purpose, a function or alias shadowing a cmdlet, a typed or read-only variable (`$f='out.txt'` is placed at out.txt), a drive letter remapped (`Remove-PSDrive C; New-PSDrive C …`), `subst` and `net use`. A per-session record of earlier calls could close it later. | #237 |
| D105 | **Amends D102 and D104.** A `param(…)` block in a PowerShell command is read, and what follows it is a statement: `param($o) Set-Content $o x`, `param($o); …` and `param($o)` then a line are the same, as is `[CmdletBinding()]param($o) …` or `[CmdletBinding()] param($o) …`. Before, everything after the group on the same statement was dropped, a silent miss: no target, no unknown. A script block that starts with `param(…)` is read as a function's body is, and as a block without `param` is: one kept in a variable (`$sb = { param($o) … }`) where it is written, deferred and flagged (D102: a relative path in it is placed where it is written, moving the folder after it asks, `.Invoke()` is code stele cannot read), one run in place (`& { param($o) … }`, `Invoke-Command { param($p) … } -ArgumentList x`, `ForEach-Object { param($p) … }`) where it is, with the parameter in place of any variable of its name. stele does not bind the arguments of a call to parameters: `f a.go` does not place `a.go`. A write target that is, or is made of, a parameter of a function, script block or `param(…)` (`$o`, `$o.FullName`, `"$o.go"`, `($o + '.go')`, `@o`, `$args` in a body, a variable assigned from one, `$d = $o` or `$o += 'x'`, a `cd` to one before a relative path) is not the one written and is not placed: the command is not read in full (as D101, `Result.Over`), so the hook asks, in a new process (Codex) and in a session (D104) alike. It covers a redirection, every cmdlet that writes or removes a path, the second path of a copy, move or rename, `New-Item -Name`, a .NET path, and a nested `bash`, `cmd /c` or `powershell` script made of one. Writing is the only cause: a parameter only read or used as a value (`Set-Content out.txt $o`, `Write-Host $o`, `Get-Content $o \| Set-Content out.txt`) and a body that writes only literal paths (`function Write-Log($m) { Add-Content log.txt $m }`) do not ask, and a literal path is placed and denied as usual (`param($o) Set-Content secret.go x`). A parameter is not the outer variable of its name, inside its body, so `$o = 'b.go'; function f($o) { Set-Content $o x }` is not `b.go`; D104's session cause no longer needs to name it, as the write asks in a new process too. As the first statement of a command, `param(…)` is the command's own parameter block, run with nothing passed (checked in Windows PowerShell 5.1 with `-EncodedCommand`: `param($o = 'd.go') Set-Content $o x` writes `d.go`; with no default `$o` is `$null`, which `Set-Content` refuses): a parameter whose default is a string written whole is that string and is placed, so a deny rule on it applies; any other (no default, an expression, a type or attribute in the group, an array) is not placed and asks when it is written, rather than taken as `$null`, as the persistent tool's wrapper is not known. Attributes before `param(…)` (`[CmdletBinding()]`, `[Alias('x')]`, `[OutputType([string])]`), glued to it, after a space, or on lines of their own, do not make it any less the first statement. A `param(…)` that follows any other statement is no parameter block: PowerShell fails the command `param` (checked in 5.1) and the variable keeps its value, which stele does not follow, so a target made of it asks. A gap, not an ask: a target made of `$_` or `$PSItem` in `ForEach-Object` or `Where-Object` without `param`, which is still an unknown that does not ask in a new process; the arguments a call passes are not read, so `f a.go` is not denied by a rule on `a.go`. | #243 |
| D106 | **Amends D102, D103 and D105.** Three holes in PowerShell's reading, each a wrong target or a miss, not a case of an unknown one. (1) *A nested shell in a body.* A `cmd /c`, `powershell -c`, `pwsh`, `bash -c`, `wsl bash -c` or `iex` of a literal in a function body or a script block kept in a variable ran where it is called, but `nestedText` read it with none of the state a body's own statements have: `function f { cmd /c "echo x > a.go" }; cd sub; f` was `./a.go` with no over, and PowerShell writes `sub\a.go`. A nested read in a body now places a relative target as the body's own is, where it is written, and flags it as D102 does (`deferred`): a later `cd`, `Push-Location`, `Pop-Location` asks. It is flagged when the nested read added any write target (`results.wrote`), whether it is written relative or as `$PWD/a.go`, which expands to the folder it is written in; a nested script that writes nothing (`bash -c 'cd sub2 && make'`) does not ask, and one that writes only an absolute path does, as stele cannot tell it from `$PWD`. A nested read in a body that moves the folder (`moves`), or where the folder is not known, places nothing and asks. The new process begins in the location, as D103 says of a `powershell` the command starts, so the flag is the location's (`deferred`), not the .NET folder's. (2) *A cast in front of a .NET call.* `[void][IO.File]::Create('a.go')`, `[void][int][IO.File]::…`, `[void]New-Object IO.StreamWriter 'a.go'`, `[void][IO.StreamWriter]::new('a.go')` were one word with the cast glued to the command and read as none: no target, no unknown. Casts glued to a command's name are dropped, one that is a type called (`[IO.File]::`) is not. `$null = [IO.File]::Create(…)` and `… \| Out-Null` were already read. (3) *A change of folder that fails.* `cd nonexist`, `Set-Location`, `Push-Location` and `[IO.Directory]::SetCurrentDirectory`, `[Environment]::CurrentDirectory =` to a folder that is not there fail and leave the folder where it was, but were taken to succeed, so `cd nonexist; Set-Content internal\x.go y` was `./nonexist/internal/x.go` or, with a rule on `internal/**`, a check of the wrong file. A change to a path stele can place is looked at on the disk (`os.Stat` through `results.exists`, the reader's own looks, counted in `maxDirLooks` with a copy's, 256, kept for the command, by name without regard to case on Windows, and each limited to 150 ms, all of a command's to 1 s: a look that gives up, by a stall as on a network or mapped drive, by the total time or by the budget, is not known, so the folder is taken as missing and asks, even after a copy whose own look gave up the same way, and no look after it is made; the hook does not wait for a look that is stuck); one that is not there, and that nothing earlier in the command could have made, leaves the folder unknown from then on (`dirMissing`, `netMissing`): a relative path is placed in neither, counts as unknown and sets over, as a folder lost to code stele cannot read does (D102), so the hook asks. Past the budget a folder is taken as missing, which asks. The command could have made it when an earlier target that is no removal is the folder, in it or above it (`mkdir build; cd build`, `New-Item -ItemType Directory d; Set-Location d`, `[IO.Directory]::CreateDirectory('d')`, `Expand-Archive a.zip -DestinationPath d` (with none, the archive's name without its extension), `git clone u r; cd r`, a copy into it), the last target on it deciding: a folder it removed, or one above it, since, in a removal stele reads (`Remove-Item build -Recurse; cd build`), is taken as missing and asks, unless it made it again after. The command could have made it when code stele cannot read ran (`blind`, `dirLost`), or when an earlier target was not placed (`unknown`): the change is taken to succeed, as before. A `pushd` thought to fail keeps its entry, marked unsure, as the look is made before the command runs and may be wrong (`pushd A; cargo new r; pushd r; popd`): a `popd` of it, and of every entry below it, leaves the folder unknown and asks; a `cd` to a folder that is there by its full path names the folder again, as after code that moved it (D102). The location and the .NET folder are separate: a failed `SetCurrentDirectory` leaves the location placed and asks for a relative .NET path only. A gap, not an ask: a UNC path (`\\server\share`) is not looked at and is taken to exist (`\\?\` and `//server` forms are not told from a folder); a command that makes the folder in a way stele does not read (`cargo new r; cd r`, `dotnet new -o`, `npx create-…`, `tar -x`, `unzip`, an unknown program) before the `cd` and writes after it asks, as the folder is not there when the hook looks: it is safe, and assuming success after any unknown program would place a wrong target; one that fails the `cd` on purpose (`cd nonexist 2>$null; …`) and an `&&` after it in PowerShell 7 ask where no write follows. The Bash `cd` is not changed: it continues after a failed `cd` only where nothing follows `&&` or `||`, and the reader does not tell. | #239 |
| D107 | **Amends D102, D103, D105 and D106.** A script block a job runs is not run where it is written, so a relative path in it was placed in the caller's folder, or in none, wrongly: `Start-Job { Set-Content a.go x }` was `./a.go`, `Start-Job { [IO.File]::WriteAllText('a.go','x') }` was placed at the .NET folder of the command (D103), and a caller's later `cd` changed nothing about either. Checked in Windows PowerShell 5.1: `Start-Job` starts a new process, whose location is the user's Documents folder, not the caller's, and whose .NET folder (`[Environment]::CurrentDirectory`) is the one the caller's process has, not its location; a `Set-Location` or `SetCurrentDirectory` in the job changes neither of the caller's, nor does the caller's, later, change the job's; `-WorkingDirectory` is not a parameter of 5.1 (the command fails and no job is made); `-ArgumentList` binds to the block's `param($p)` and leaves `$args` empty; `-FilePath` runs a script whose `Set-Location` is the job's own; `Invoke-Command -AsJob` with no computer name or session fails (the parameter set cannot be resolved), and `Get-WmiObject -AsJob` makes a job that writes nothing. Not run, from PowerShell 7's documentation: `Start-Job -WorkingDirectory` sets the folder the job starts in, and without it the job starts in the caller's location (7.0 and later), where 5.1 starts in Documents, so which one a job runs under is not known to the hook; and `Start-ThreadJob`, whose module is not installed here, runs in a runspace of the same process, whose location and .NET folder stele does not read either. Now each of them is read in a state of its own, as a function's body is not: `Start-Job` and its alias `sajb`, `Start-ThreadJob`, and the block of an `Invoke-Command` that is a job (`-AsJob`) or runs on another machine (`-ComputerName`, `-Session`, `-HostName`, `-ConnectionUri`, `-VMName`, `-VMId`, `-ContainerId`, `-SSHConnection`, or a word that is none of its parameters, `Invoke-Command srv { … }`), written after the command, after `-ScriptBlock`, or after another block of it (`-ScriptBlock { … }` after `-InitializationScript { … }`), in the command's words or its parameters after the block, in a group, in `$(…)` or in text run with `Invoke-Expression`. The block starts with no location and no .NET folder, none of the caller's variables, parameters or locations pushed: a relative path in it, a cmdlet's, a redirection's, a .NET path, one a nested `cmd`, `powershell`, `bash` or `iex` gets, a path from a variable stele cannot read or from `$PWD` (`Result.Over`, as D106 sets it for a folder that is not there), is not placed and the hook asks, in a new process (Codex) and in a session (D104) alike. The block places relative paths again after it sets its own folder to one stele can read: `Set-Location`, `cd`, `Push-Location` to a full path (or a relative one after it, following D106's look at the disk; a relative path to start with, a variable, or a folder that is not there leaves it unknown), `[IO.Directory]::SetCurrentDirectory` or `[Environment]::CurrentDirectory =` for a .NET path, each its own folder, as D103 says, and `-WorkingDirectory <full path>` written before the block or after it, in `Start-Job` only, which starts both. `-WorkingDirectory` is PowerShell 7's: a command that uses it fails in 5.1 and writes nothing, so placing its paths is no wrong target there. A path written out in full is placed and checked against the rules, in any job. What the caller does does not move a job's folder, and the reverse: its `cd` before or after the job, the .NET folder it set, its variables; the job's `cd`, `Push-Location`, `SetCurrentDirectory` or assignments leave the caller's state as it was, so a relative path the caller writes after `Start-Job { cd C:\x }` is still placed in its own folder; and an absolute write in a job does not make a later `cd` of the caller ask, as a relative path in a function body does (D102). A job in a job is read in its own state, and a job after another in a state of its own. The block's `param(…)` and `$args` are parameters whatever `-ArgumentList` passes, as D105 says of a function's, so a path made of one asks; stele still binds no argument. `-FilePath`, `-InitializationScript` (a block, a variable or a script), `-DefinitionName` and `-DefinitionPath` are code stele cannot read and the command asks, whatever else it writes: a job is a process of its own, so the caller's folder and variables stay known (`Start-Job -FilePath s.ps1; Set-Content a.go x` is `./a.go`, with an ask); a job with no block written (`Start-Job -ScriptBlock $sb`, `Start-Job $sb`) asks, and one that is a block kept in a variable (`$sb = { Set-Content a.go x }; Start-Job $sb`) asks when a relative path in it was placed where it was written, which is not where it runs: the path stays placed there, and a rule on that file may deny it, a gap. A script a block runs (`.\s.ps1`) is D102's: it asks only when a path after it is not placed. A thread job shares the process: what it sets of the .NET folder, a script, or `Import-Module` it runs may be set in the caller's, at a time no one can tell, so a relative .NET path the caller writes after it asks, as does its environment; its own location is its own. An `Invoke-Command` that runs on another machine reads a relative path, `~` and a folder it moves to as not this machine's, and asks, after a `cd` too; a path written out in full is placed as this machine's, as the computer may be `localhost`, so a write there that no rule covers on the other machine may be denied; Code on another machine cannot move this session's folder or set its variables, so `Invoke-Command -ComputerName srv { Get-Process }; Set-Content b.go x` and `-Session $s` place `b.go` and do not ask (before, the computer name or session was a word stele could not read, taken as code run here); the values of its named parameters (`-Credential $c`, `-ThrottleLimit 5`, `-ArgumentList`) are no code, a local `-ScriptBlock $sb` or `-FilePath` is, as before (D102). A block kept in a variable and given to a remote `Invoke-Command` (`-ScriptBlock $sb`, or `$sb` as a word) asks like `Start-Job $sb` does, when a relative path in it was placed where it was written; a variable stele does not know as a block is left as it is, and asks nothing. Code stele cannot read that a job of its own process or machine runs (a script, `Import-Module`, `iex` of text, an alias, `$env:PATH`) leaves the caller's state as it was: its folder, variables, environment, aliases and types stay known (`Start-Job { Import-Module X }; $o = 'a.go'; Set-Content $o x` is `./a.go`). A thread job is the caller's process: what it runs that stele cannot read blinds the caller's variables and .NET folder, not its location. A local `Invoke-Command { … }`, with no job or machine, is run in place, as before (D105). What asks: a path made of a `$using:` variable or of any variable the block does not assign (stele does not take the caller's value into the job), a `-WorkingDirectory` that is a relative path, a variable or a folder that is not there,. A gap, not an ask: a function the caller defined and a job calls (a job has none of the caller's; the body was read where it was written), a module a job imports, and what a job does through code stele cannot read are not followed, as for a script (D102); `Start-Job @args` is read as a job with no block, which asks. `ForEach-Object -Parallel` (PowerShell 7, runspaces of this process) is not a job here: its block is read in place, at the caller's location, which is not checked for 7 and not a parameter of 5.1. Codex's shell and Claude Code's PowerShell tool read a job alike, but for what D104 adds: a relative .NET path in the caller after a job that set the .NET folder asks only in the session, where the process folder is not known. | #241 |
| D108 | **Amends D106 and D107.** The location stacks of `Push-Location`, `Pop-Location` and `Set-Location` (`pushd`, `popd`) were one list, read as if `-StackName` was not there, which was a wrong target and a silent miss, both already shipped. `Push-Location sub -StackName s; Pop-Location; Set-Content a x` was placed at `./a`, where PowerShell pops the default stack, which is empty, and the location stays in `sub`; and `popd; Set-Content a.go x` with nothing pushed was placed nowhere and did not ask. Checked in Windows PowerShell 5.1: there is a stack for each name, made by a push and gone once empty, and names are not case-sensitive; `-StackName` takes any unique prefix (`-S`, `-St`, `-Stack`) and `-StackName:s`; `Pop-Location` of the default stack when it is empty does nothing and prints nothing, and of a named stack that is not there is a non-terminating error (`Cannot find location stack`), so the next statement runs; either way the location stays; `Push-Location -StackName s` with no path pushes the location and does not move; `Set-Location -StackName s` makes `s` the stack that an unnamed `Push-Location` and `Pop-Location` use, and moves nowhere, but only when `s` has a location in it: for a name that is not there it is an error (`StackNotFound`) and the current stack stays, and the default stack, once it was pushed to, stays when it is emptied (a named stack is gone), so `Set-Location -StackName default` switches to it, while a default stack nothing was pushed to is not switched to, with no error; the current stack stays current when it is emptied, so a pop of it then fails; `Set-Location sub -StackName s` and `Set-Location -Path sub -StackName s` fail (no such parameter set) and do not move; `Get-Location -Stack` reads the current stack and `-StackName` another, and changes nothing; `-StackName ''` and `$null` are the default stack (stele reads an empty name as one it cannot read, and asks, on purpose); `Pop-Location -StackName` takes its name as a wildcard, `'a?'` and `'a*'` pop `ab`, `'def*'` pops the default stack when it has been pushed to, two matches fail (`resolved to more than one location stack`), while `Push-Location -StackName` and `Set-Location -StackName` take it as it is (`Set-Location -StackName 'a*'` is an error). Not run, taken from the same behaviour: PowerShell 7, whose `Set-Location -StackName` is documented the same. Now stele keeps the stacks by name, up to eight at once (past it the stacks are not known), follows `Set-Location -StackName`, and reads `-StackName` in any form above. A pop whose name has a `*`, `?` or `[` is not followed either. A stack it cannot read, because the name is a variable or a list or empty, or the code that ran is one it cannot read, is not known: a pop after it returns to a folder that is not known, `Result.Over` as D106 sets it, and a relative path after it asks. A pop of a stack the command never pushed to, which fails and leaves the folder, is read so in a new process, where Codex starts every command with empty stacks: `popd; Set-Content a.go x` is `./a.go` and is placed with no ask. In a session (D104) an earlier call may have pushed, or made another stack current, so the same pop, `Set-Location -StackName` of a stack the command did not push to, and any `-StackName default` make the folder unknown, and a relative path after them asks; a stack the command pushed to is its own, and its pops are read as in a new process, except that the unnamed stack may be a named one an earlier call made current: until the command makes a stack current itself with a `Set-Location -StackName` it can read, a pop of a named stack after an unnamed push, and an unnamed pop after a named push, are not known either. An absolute `cd` after a pop that is not known names the folder again. A job's stacks are its own (D107) and are named ones too: the block starts with none, in a new process, a runspace or another machine, so a pop in it of what the caller pushed fails and stays, and what it pushed is not the caller's, in a session as in a new process. The unsure entries of D106, a push thought to fail, are kept for each stack: a pop of one returns to no known folder, and so do the entries that remain. |
| D109 | **Amends D106.** The Bash `cd` assumed to succeed, so `cd nonexist; echo x > internal/x.go` was placed at `nonexist/internal/x.go` where bash writes `./internal/x.go`, a wrong target: with a rule on `internal/**` it went past it. D106 left it, as the bash reader did not follow what comes after a `cd`. Now `cd` and `pushd` to a folder stele can place are looked at on the disk by the same look as PowerShell's (`results.exists`: 150 ms each, 1 s in all, `maxDirLooks`, `gaveUp`), and the folder is taken as missing, which asks, past any of them, when nothing earlier in the command could have made it (`results.madeOrRemoved`: an earlier target that is no removal is the folder, in it or above it, the last deciding), and an unplaced target before it (`echo x > $LOG; cd nonexist`, `npm test > /tmp/out 2>&1; …` where `/tmp` is not placed), a sourced script (`source`, `.`) and `CDPATH` do not stop the look: none of them is known to have made the folder, so a folder that is not there is taken as missing and asks (a wrong target is never fine). A UNC path is not looked at and is taken to exist. This amends D106 in the same way: PowerShell's `gone` no longer takes the change to succeed after a target not placed or code it cannot read (`blind`, `dirLost`). What a failed `cd` leaves is read from how the command that follows is joined to it, as bash runs it. After `&&` the next command is skipped, so it is read in the folder the `cd` named, where nothing runs (`cd nonexist && echo x > a.go` is `nonexist/a.go`, with no ask). After `;`, a newline, `&` or `;;` the next runs in the folder the `cd` was in, which stele does not know once the `cd` is read as one that went (`missingDir`: `dirOK` is false), so a relative path counts as unknown and sets `Result.Over`, as D106 does, and a path after it written in full is placed. After `||` the next runs in that folder too, but for an exit: `cd x || exit` and `|| { …; exit 1; }` (the `exit` last in the group, not inside an `if` or after `&&` or `||`), and `return` in a function, end the command or the function, and what follows is placed in the folder the `cd` named; `cd x || true`, `|| echo no`, `|| a || exit` and a `return` outside a function, which is an error that goes on in bash, leave the folder not known. A command after `cd x && a ||` runs in the old folder when the `cd` failed, so it is not known there. The `cd` is also read as failed in an `if` condition (`if cd x; then …`), whose `then` runs only after one that went: the folder is not known there and a relative path asks, a gap in the safe direction. `set -e` is not followed: with it a failed `cd` ends the command, but a relative path after it asks as after `;`, which is safe; modelling it exactly means following `set +e`, `-e` of a nested `bash`, conditions and `&&` lists, and was not worth that. A `cd` after `&&` or `||` still leaves the folder unknown once the list ends (D101), without asking when the folder is there; when it is not (`true && cd nonexist; echo > f`) it asks, as after `;`. What a failed `cd` does not make known: `cd` with no word, `cd -`, `cd $VAR`, `pushd +N` and a `cd` given a glob are as before, and a `popd` leaves the folder unknown as before, as the directory stack is not followed. A folder named in full after a failed `cd` names the folder again. A nested `bash -c`, `sh -c`, `eval` and a subshell or `$(…)` follow the same rule from the folder they start in, and a subshell's or a nested shell's failed `cd` does not leave it: what follows it runs in the folder it started in. As in D106, a program stele does not read that makes the folder (`cargo new r; cd r`, `tar -x -C`, `unzip -d`) before the `cd`, and a write after, asks, as the folder is not there when the hook looks; `tar -C` and `unzip -d` are not read in Bash as they are not in PowerShell. | #246 |
| D110 | **Amends D101 and D109.** A `cd` or `pushd` in a Bash `&&` or `||` list that is not the first command left the folder unknown once the list ended (D101), and a relative path after `;` or a newline was then counted as unknown, which the hook ignores: `mkdir -p build && cd build`, a newline and `cmake .. > log` was neither checked nor asked about, a silent miss on the commonest shape of a multi-line Bash call (#256). The `cd` may or may not have run, so the commands after the list run in the folder before it or the one it named, and stele cannot tell which. Now each is a candidate: the parser keeps the folders besides `dir` (`alts`), the folder where the list started (`frame.dir` of the `&&`/`||` frame) and where it ended, and every later simple command is read once in each, so a relative target is placed under each and a rule on either path applies, as a copy's destination is taken both ways (D104). A `cd`, `pushd` or `eval` of one after it moves every candidate, and a folder in full collapses them. Candidates are capped at four (`maxCands`) as each conditional `cd` in a row can double them and each costs a run of every later command; past that, and when the folder before or after the `cd` is not known (`cd $D`, `cd -`, a glob that is not one folder, a `popd`), the folder is lost as after a failed `cd` (D109, `missingDir`): a relative path, a glob or `$PWD` after it sets `Result.Over`, which asks. While the folders are known `$PWD` is not taken both ways and sets `Result.Over` too, and a glob is matched in each folder: one that matches nothing in a folder is taken as written there, as without a `cd`. Each relative write after the list is a target for each folder, so a command with about 33 or more of them after one conditional `cd` reaches `maxTargets` (64) and asks (`Result.Over`). A `{ … }` group's own redirection, read when the group ends, is placed in each folder the group began in. A list ending in no relative path asks for nothing. A folder that is not there when the disk is looked at (D109) is read as D109 reads it: `true && cd nonexist; echo > f` asks, and what follows `&&` or `|| exit` is the folder named, so `cd a && cd nonexist || exit; echo > f` is `a/nonexist/f` only, since what follows ran only after every `cd` went. When a later `cd` is missing in some of the candidate folders and not in others (`[ -d x ] && cd x`, a newline, `cd docs || exit`), the disk is looked at in each: after `|| exit` only the folders it went in go on (`docs/` when `x/docs` is not there), after `&&` the named folders are placed, and after `;` it asks. Unchanged: a `cd` first in the list (`cd sub && echo > f`) and one-line chains (`mkdir -p build && cd build && cmake .. > log`) are placed as before; a `cd` in a subshell, a function body, a pipeline or the background is not moved; a `cd` in an `if`, `case` or loop is as D101 (not followed, which is left as it was). | #256 |
| D111 | **Amends D101, D102 and D110.** A `cd` in a branch that may not run was applied as if it always ran, for PowerShell, and left the folder unknown without asking, for Bash (#253). PowerShell read `if ($c) { cd .. }; Set-Content x.go y` in the parent folder, a wrong target; Bash left `dirOK` false after `if [ -d sub ]; then cd sub; fi`, so `echo > f` after it was counted as unknown, which the hook ignores, a silent miss. **Bash.** A frame that is an `if`, a `case` or a loop (`kIf`, `kCase`, `kLoop`, a non-function `kBody`) keeps the folders it started in (as `frame.dir`, `dirOK`, `alts`), and at `else`, `elif`, `;;` and at its end the folders each branch ended in (`outs`, `bad`). A `cd` marks the frame (`moved`, now also noting a relative path); when it ends the folders after it are the ones its branches ended in, plus the folders where no branch ran when there may be none (an `if` with no `else`, a `case` with no `*)` arm, a loop), by D110's candidates (`setCands`): `if c; then cd b; fi` is `{old, b}`, with `else cd d` it is `{b, d}`, the same `cd` in every branch is one folder. A branch starts again at the folders the frame did, not unknown. `then` marks where an `if` condition ends: in `if cd x; then`, the branch runs in `x` and what follows may be in the old folder or in `x`. A branch that ends in `exit` or `return` is left out. **A loop**, and the rule is the same in both dialects: the folders after it are where it began and where its body ended (a `break` read inside adds the folders it leaves in), and `Result.Over` is set when the state at the end of the body differs from the one at its start, whether the `cd` was relative or in full, since a later lap reads what the body runs before the `cd` in another folder than it was read in, or when the body has a `break`, `continue` or `return` (`throw` in PowerShell) after the state changed. A body that ends where it began (`cd sub; …; cd ..`, a `Push-Location` with its `Pop-Location`) asks about nothing. In a `case`, after `;&` and `;;&` the next arm starts in the folder the arm ended in as well as the one the `case` began in (joined after the arm's own end, so the arm's own `exit` is not lost). Past `maxCands`, or a folder that is not known, the folder is lost (`lost`, D109) and a relative path asks. The result of a construct inside another, or inside an `&&` list, marks the one around it. The redirection of a whole `if`, loop or `case` (`fi > log`) is placed in the folders it began in, as a group's is, since bash opens it before the body runs; a compound in a pipeline or the background is still joined as if it ran in the foreground. **PowerShell.** The lexer marks each statement with the blocks that may not run, or run more than once, it is in (`psStmt.conds`): `if`, `elseif`, `else`, `try`, `catch`, `finally`, `switch`, `foreach`, `for`, `while`, `do`, `trap`, and the block of `ForEach-Object`, `Where-Object` and their aliases (`%`, `?`). The reader follows them (`sync`) and takes the part of its state that places a relative path (the location, its drive, the .NET folder, the location stacks) when a chain of blocks starts, at each of its blocks' ends, and at its end. An `if` chain's state is the join of its branches' ends and, with no `else`, of the start. A `try`'s, a loop's, a `switch`'s and a `trap`'s is the start and every state it passed through, since a block may stop anywhere or run again. Where the states agree the state is kept (`if ($c) { cd sub } else { cd sub }`, `cd sub; cd ..`, a push and its pop); where they differ it is not known, as after a `cd` to a folder that is not there (D106: `dirOK` false, `dirMissing`; the .NET folder `netOK` false, `netMissing`; the stacks `unk`), which asks, for Codex and for a session (D104). A `catch` and a `finally` start from that join. A loop, a `switch` or a `trap` follows the loop rule above: the state after it is the start or where a lap ended (not the states in between, which a `try` keeps), and `Result.Over` is set when they differ or a `break`, `continue`, `return`, `throw` or `exit` follows a change; a loop whose body ends where it began (`Push-Location $d; …; Pop-Location`) is known and asks nothing, unless the body may be left partway without an error, when the states it passed through go on after it (the state is not known, and a relative path asks: the join itself does not set `Result.Over`, a relative path read after it does, as after a `cd` that failed (D106: `dirMissing`, then `unplaced`), so `… | Select-Object -First 1; Set-Content x y` asks and `… | Select-Object -First 1; git status` does not; a `break`, `continue`, `return`, `throw` or `exit` read after a change sets it at once): the body calls a function or script block the command defined (a `break` or `continue` in it leaves the caller's loop), runs a script or code stele cannot read, or is a `ForEach-Object` or `Where-Object` block, or a block run by `&` or `.`, or by an `Invoke-Command` that runs here (no `-ComputerName`, `-Session`, `-AsJob` or other remote parameter, nor a computer name; a remote one is read as D107 says) (`& { cd a; 1; cd .. } | Select-Object -First 1`, #262), followed by `|`, whatever words follow the block in its pipeline element (a redirection, `-ArgumentList 1`, `-OutVariable o`, `@args`) read through: a `|` that ends the element pipes every block closed in it (`elem`, cleared at `;`, a newline, `&&`, `||` and the `|` itself) (`… | Select-Object -First 1` stops it), or a method's block. `Out-Null` and `Out-Default` as the very next element, and the last of the pipeline (`… | Out-Null; …`, also before `&&` or at the end), read all their input and never stop it, so they leave the block as it is (`neverStops`); one after another element (`… | Select-Object -First 1 | Out-Null`, `… | Out-Null | Select-Object -First 1`) or with an argument does not. `Out-Null` is also taken as the last element before a comment and when module-qualified (`Microsoft.PowerShell.Core\Out-Null`); with an argument or a redirection it asks, which over-asks and is left. A block of `&`, `.` or a local `Invoke-Command` that is not piped runs once, to its end, and gains no ask. Bash has no such case: a `break` in a function does not leave the caller's loop, and a loop in a pipeline runs in a subshell. A label before a loop (`:outer foreach`) is read through. `ForEach-Object -Begin` runs once, first, and is not a block that may not run; `-End` runs once, last, and is read as a block of `&` is: it may be left unrun when a command downstream stops the pipeline before it (`1..3 | % -Begin { cd a } -Process { $_ } -End { cd .. } | Select-Object -First 1` leaves the location in `a`), so it asks only when piped; a block written with no parameter after another block of the same `ForEach-Object` (`% { } { } { }`, `% -Begin { } { }`, `% -End { } { }`) is a positional one, which PowerShell 5.1 maps by what else is named (the first is begin and the last end, the others process; with a named `-Begin` or `-End` they move), so each is read as a loop that the pipeline may stop, whatever the mapping; `-Process` is a loop. A block in `$( … )`, in a group `( … )` or in the argument of a method (`.ForEach({ … })`, `.Where({ … })`, run for each element, so a loop) is read in the chains of the statement it is in, and they end with it. A block that changes nothing asks about nothing. Variables are not joined, deliberately: one assigned in a block is unknown after it already (D102, D105), so a later path built from it is unknown as before, never placed in a folder the join would name. A block that ends in `return`, `throw`, `break` or `continue` is not told from one that does not; it asks (Bash tells them). Unchanged: a `cd` in a function body, a script block kept in a variable or a job (D107), `Invoke-Command { … }`, and `& { … }` and `. { … }` when not piped, as before. | #253, #262 |
| D112 | **Amends D102, D104, D105, D106 and D111.** An absolute `cd` after a location that is not known left it not known, so `cd $v; cd C:\proj; Set-Content x y` was read with no target and no ask in Codex's shell (#254), the same silent miss D111 closed for a block. The `cd` of PowerShell (`cd`, `Set-Location`, `Push-Location`, `pushd`) to a path written in full that stele can read, to a folder that is there (D106's look, which fails the `cd` and keeps the location unknown when it is not, or when the look gives up), now makes the location known again, whatever made it unknown: a path stele cannot read (`cd $v`, `cd $(…)`, a path built from a variable it does not know), a drive that is no disk (`cd env:`), code it cannot read (`dirLost`, D102), a folder that is not there (`dirMissing`, D106), a variable an earlier call may have set (`dirSess`, D104) and one a parameter gives (`dirParam`, D105). Before only `dirLost` and `dirMissing` were cleared, and `dirOK` was left false by the other causes. A `Push-Location` or `pushd` keeps the cause the location was not known for (`dirSess`, `dirParam`, with `dirLost` and `dirMissing`) in its stack entry, and the pop restores it, so `param($d) cd $d; pushd C:\proj; popd; Set-Content x y` asks as it did before the `pushd`. A relative path, `~`, a path from the drive's root (`\x`) and a variable that stele cannot read do not make it known, and a `cd` that fails does not. A path written before the `cd` is read in the folder it ran in, so in a session it still asks for its own cause (D104). A `cd` in a body that is not run where it is written does nothing here (D107), and in a block that may not run it is read as D111 says. The .NET folder (`[IO.Directory]::SetCurrentDirectory`, `[Environment]::CurrentDirectory =`) was already set again by a path written in full, to one that is there (`setNet`, `netMissing`), and is unchanged; a `cd` does not set it, nor it the location. | #254 |
| D113 | **Amends D101, D104, D109 and D112.** A `cd` to a folder stele cannot name left the location unknown and nothing more, so a relative write after it was counted as unknown and the hook did not ask: `cd "$(dirname "$f")"; echo x > secret.go`, `cd $D; echo > f`, and in Codex's shell `$v = (Get-Item x).Parent; cd $v; Set-Content secret.go y` (#264). Only the conditional form (D110) and a folder that is not there (D106, D109) asked. An unknown target is fine only when the hook asks, so in both dialects a `cd`, `pushd`, `Set-Location` or `Push-Location` to a folder stele cannot name now leaves the location in the state of D109 and D106 (`missingDir` in bash, `dirMissing` in PowerShell): a relative path, `$PWD`, a glob or a `touch`, `rm` or `tee` target after it sets `Result.Over`, which asks, and an absolute `cd` makes it known again (D112). A read, a path written in full and a subshell's own `cd` (which does not leak) do not ask. What already asked for a cause of its own keeps it, and its message: a variable an earlier call may have set (D104, `SessionSet`), a parameter (D105), code stele cannot read (D102), a folder that is not there and a directory too long to follow (D101). Before that rule applies, the common forms are named, each exactly or not at all, never by a guess: `cd ~`, `cd ~/sub` and `cd $HOME` were already placed from the hook's environment, and so is any environment variable the command does not set (`cd "$TMPDIR"`, `cd $env:TEMP` in Codex's shell; in the PowerShell tool an earlier call may have set it, D104); `~` is not read when the command sets `HOME`, `USERPROFILE`, `HOMEDRIVE` or `HOMEPATH` (bash: `HOME`), where it was read from the hook's environment in PowerShell before. `cd "$(git rev-parse --show-toplevel)"` and `"$(git rev-parse --show-cdup)"`, quoted and written exactly so, and in PowerShell `(git rev-parse --show-toplevel)`, `$(…)` and `"$(…)"` of it and of `--show-cdup`, are the root of the repository: found without running git, by walking up from the known location for a `.git` that git takes as a repository (git's `is_git_directory` and `validate_headref`: a `HEAD` that is a file holding `ref: refs/…` or an object id, or a link into `refs/`, read up to 4 KiB, and `objects` and `refs`, in the folder or in the common folder a linked worktree names; a `.git` file is followed, bounded, to the `gitdir:` it names and checked the same way; the config, read up to 64 KiB, must not mention `worktree` or `include`, or set `bare`), each step a look at the disk within D106's budgets (256 looks, 150 ms each, 1 s in all), never at a network path. When the walk gives up, finds nothing, finds a `.git` that is not one git takes (which git would pass over for one above it, or fail on), starts in a folder named `.git` or below one, or the path has a link in it (git reads the folder the system names), the location is not known and asks; so it is when `GIT_DIR`, `GIT_WORK_TREE`, `GIT_CEILING_DIRECTORIES`, `GIT_DISCOVERY_ACROSS_FILESYSTEM`, `GIT_COMMON_DIR`, `GIT_NAMESPACE` or a `GIT_CONFIG*` variable is set in the hook environment or by the command, `PATH` is set by the command, a function or alias called `git` is defined (or `hash` or `enable` names `git`), or, in the PowerShell tool, a session, since an earlier call may have set any of these (D104), or the location was not known to start with. Another form of the command (`git -C`, a suffix, an unquoted word, a pipe, backticks) is not read. Git may fail where the walk finds a root (it does not trust the folder's owner, `safe.directory`, as on Windows), and then prints nothing and the `cd ""` stays: bash places what follows in the root and in the folder it started in (`p.alts`, as D110), and PowerShell, which follows one folder, places it only when they are the same, and asks otherwise. A bare `cd` is `cd ~`. `~+` and `~-`, which are `$PWD` and `$OLDPWD`, are placed from where the command is and from where its last `cd` came from when known, and ask when the folder is not known (the environment's `OLDPWD` is not trusted). In bash `pushd` and `popd` are followed within the command: a `popd` goes back to the folder of the `pushd` it pairs with, in the same frame or the `&&` or `||` list the `pushd` began, and one with no such `pushd`, after `source`, `eval` of an unknown or a `DIRSTACK` assignment, after a call of a function the command defines, after `pushd -n` (which adds to the stack and does not move), with an argument, after `dirs` with one, or after a folder was lost, loses the folder and asks. A path written with `$PWD` or `Get-Location` after a `cd` to a folder an earlier call set, or a parameter gives, asks too. A path that starts with a `/` does not depend on the folder: it is not Over. In bash `cd -` goes back to where the last `cd` of the same list left, which stele follows within the command: not as the first `cd`, after `OLDPWD` is set, after a subshell, group, branch, `&&` or `||` list, a `cd` in more than one folder, a `cd` that failed or the folder was lost; in PowerShell `cd -` and `cd +` are not followed and ask. `cd $(mktemp -d)`, `cd "$(dirname "$0")"` and `cd a b` are not knowable and ask. Gaps: a `core.worktree`, `safe.directory` or `include` set in the global or system config, which stele does not read, may name another root; and git stops at a filesystem boundary, which the walk does not see. | #264 |
| D114 | **Amends D101, D109, D110 and D113.** In Bash only the last command before `&` was read as running in a subshell, so in `cd exists || true & echo > a.go` and `cd exists && true & echo > a.go` the `cd`, an earlier command of the list, was applied to the foreground and the write was placed at `exists/a.go` where bash writes `./a.go` (a silent miss for a rule on the real path, #257), and in `X=a; X=b && cmd & echo > $X/f` the `X=b` of the background list stayed known (#199). A list that ends in `&` is now a subshell as a whole. The parser notes the state where each list starts (`listMark`, taken at the first word, redirection or `(` of a list that no `&&`, `||` or `|` continues, and kept per frame so a compound that is part of a list, `{ … } && b &`, `if … fi && b &`, gives back the mark of the list it is in when it closes): the folder, its candidates, the stack, `cd -`, a failed `cd` and the `dyn`, `vars` and `defined` state; at the `&` it puts all of that back. The writes of the list itself, read before the `&`, are placed in the folder the list is in (`cd docs && echo x > y & echo > z` is `docs/y` and `z`). Variables are put back to their value before the list, not made unknown (`X=a; X=b && cmd & echo > $X/f` is `a/f`, and what was unknown before stays unknown): each change to a variable, to `dyn` or to the functions defined is logged as it is made (`results.undo`) and undone back to the mark, so the cost is one entry for each change, except a clear of every variable (`source`, `unset $n`, `eval` of an unknown), which copies them: the copies are bounded in all (`maxUndoWork`, 131072 variables), and past it a clear is not logged, the & does not put the variables back and `Result.Over` is set, which asks; the log is cut as each top-level list starts, as no `&` can put back past it. `;`, `&` and a newline end a list and `&&` and `||` do not, so `a; b && c &` backgrounds `b && c` only and `cd a && b & cd c && echo > d` places `d` in `c`. A `{ … }` group or a pipeline before the `&` is part of its list (`{ cd a; } && b &`). A `cd` or assignment that a conditional frame had noted (`if`, `case`, loop) stays noted there: the names a background list assigned in a branch are unknown at its end, a gap in the safe direction. A `set` option or `IFS` set in the list stays (`res.ifs`, `globOpt`): sticky, as before. `env -C DIR`, `env --chdir=DIR` and `env --chdir DIR`, and `sudo -D DIR`, `sudo --chdir=DIR` and `sudo --chdir DIR`, run the command in `DIR` (#259): the value attached (`-CDIR`), in a cluster of short options (`-iC DIR`, `-nD DIR`) and by a prefix of `--chdir` that getopt takes (`--chd=DIR`) is read, the last of one wrapper's counts, and wrappers one inside another (`sudo -D a env -C b cmd`) go one folder after another. The command's arguments and the redirections of a nested shell are placed in `DIR`, a relative `DIR` being relative to the folder the line is in; the redirections of the outer line (`env -C d cmd > f`) are opened by the shell before `env` runs (checked in Git Bash) and stay in the folder the line is in. The folder after the command is the one before: a `cd` the wrapped command names is a program's and moves nothing. A `DIR` stele cannot name (a variable, a substitution, a glob, `~` in `--chdir=~/x`) leaves the command's folder as after a `cd` to one (D113): a relative path it writes asks (`Result.Over`), and a path written in full, or an inner `env -C` to one, does not. A wrapper whose folder option has no value fails and runs nothing: the option is skipped. Not followed: `sudo -R` (a chroot), `env -S` (a string split into words, whose first word is the command), a `chdir` in sudoers or `--login`/`-i` (which runs the command in the user's home). | #257, #199, #259 |
| D115 | **Amends D101, D109, D110, D113 and D114.** A bash function's body was read where the function is defined, and what its `cd`, `pushd`, `popd` or assignments did was undone at its `}`, so a call changed nothing (#258, #196). `f() { cd internal; }; f; echo > x.go` was placed at `./x.go` where bash writes `internal/x.go` (a silent miss for a rule on `internal/**`), `X=a; f() { echo > $X/f; }; X=b; f` at `a/f` where bash writes `b/f`, and `f() { echo x > ~+/a; }; cd sub; f` at `a`, where bash writes `sub/a`: a function runs in the shell that calls it, with its folder, variables and stack. **Chosen: the exact replay, within budgets.** The body is read once where it is defined, to find its end (`}`, or the `)` of `f() ( … )`), and what that read did is thrown away (`muteStart`, `muteEnd`: the targets, `unknown`, the touches, the log of changes to variables and functions by `rollback`, the folder, `cd -`, the stack and a failed `cd`); its text is kept (`fnDef`, `results.bodies`). A call, a command word that is the name of a function (a word, not a path, so `./f` is not one), reads the text again in place (`callFn`), in the state of the call: the parser's own state, with the source swapped, a function frame (`kBody`, whose assignments belong to the branch the call is in) and an entry in `bodies` no `}` closes for `return`. What it writes is placed from the folder and the variables of the call, and its `cd`, `pushd`, `popd`, `cd -`, assignments, `export` and definitions are the shell's after it, as if its commands stood there. A variable the body declares `local`, or `declare` without `-g`, is put back at its end (`fnScope`), and is unknown if the declaration may not have run (in a branch). A call in a pipeline or the background, a call inside `( … )` or `$( … )` (the frames of D114 and of the subshell), and one of a body written `f() ( … )` run in a subshell: the state is put back and the log rolled back to where the call began (as D114 does at `&`), so nothing leaks. A definition in a pipeline (`f() { … } | cat`) is dropped. **Not a call:** `command f`, `builtin f`, `env f` and the other wrappers run no function; `unset -f NAME` removes it (unknown, so a call asks, in a branch that may not run, in a pipeline or for a name stele cannot read); a shell the command starts (`bash -c`) has none of this one's functions, as bash exports none that were not `export -f`, which is not followed; `eval` and `source` are this shell. A function redefined is the one there is at the call, and one defined in a body is defined by the call. `break` and `continue` in a body do not reach the caller's loop, as the tests of D111 had it. **`return`** in a body read again: what the body did up to the end is not known (it may have left early), so the folder, the stack and `cd -` are lost (D113: a relative write after it asks) and each variable the body changed is unknown; its writes, read before, stay. `exit` is read as it is outside a function. **Bounds.** The bytes of bodies read again are capped in all (`maxReplay`, the cap of nested scripts, 256 KiB, each call counting `readCost` more), as are the calls inside one another (`maxFnDepth`, 8), and a function is not read inside itself (`busy`: recursion and mutual recursion). Past those, and for a body that was not kept (`f() if …`), the call is not read: `Result.Over` is set, as the writes of the body were not seen, the folder, the stack and `cd -` are lost and every variable is unknown. A body read where it is defined costs once; a body is read again at most 256 KiB in all, so a command of many calls of a big body costs that, not their product (`TestBashFunctionCallBounded`). **A function never called** where stele can see keeps what it did: the targets its body had where it was defined (and its unknown targets), put back where they were in the order, so a function called by `export -f` and a shell, or by a script is no silent miss, as before; they are placed in the state where it was defined, which is not that of a call, and its `cd` and assignments stay in it. **`trap NAME EXIT`** (also `0`, and after `--`), where the action is the literal name of a function the command has defined, is a call at the end of the command, in the state there (`results.exitTrap`): `f() { echo > g; }; cd exists; trap f EXIT` writes `exists/g`; `trap - EXIT` or another action cancels it. A trap for another signal (`ERR`, `DEBUG`, `INT`), one set in a subshell, `$( )` or a pipeline, or one whose signals stele cannot read, is not followed: the command asks and the function keeps the targets it had where it was defined. **Known limit:** a function that is never called where stele can see (run by `export -f` and a shell, or by a script) is placed in the state where it was defined, not where it runs, as before; a function it defines and calls is kept the same way (`fnDef.nested`). **The state of a call:** a call whose body reads its arguments (`$@`, `$*`, `$1`) is read as the command written too, so `cp() { command cp "$@"; }; cp a x.go` still has the target `x.go`. A word of a body that is `"$@"`, `$@`, `$*` or `$N`, in any position, is replaced by the arguments of the call when stele can read them (a value from a known variable included; `shift` and `set -- WORDS` are followed, an `o` in a `set` option cluster takes the next word, and the arguments are not known after one in a branch; a body with a loop and a `shift` or `set` reads them as unknown, and a call asks when it reads one), so `run() { "$@"; }; run cp a x.go` is read as `cp a x.go`. A subshell, `$( … )` and a backtick put back the variables and functions it changed (the log is rolled back, as at `&`, D114): `X=a; (X=b); echo > $X/f` is `a/f`. A function defined where it may not run (a subshell is undone; a branch, a loop, after `&&` or `||`) is not known to be there, so a call asks; `unset NAME` of a function, with no variable of that name known, does the same. A `return` in the body, also one an `eval` runs, loses the folder and what the body changed only if the body changed any of it before. `source`, and an `eval` stele cannot read, may define or remove functions: a call after them asks (`fnsAny`, which a subshell and a body put back). A `return` is compared where it is read as well as at the end, so a branch that changed the folder and returned is not dropped; only the folder decides whether it is lost, and a variable the body changed (not a `local` one) is unknown. The function a trap names is logged (`uTrap`), so a subshell, an isolated call, a background list or a group in a pipeline that set it puts it back and asks; `trap -p`, `-l` and `-P` are not actions. `IFS` set in a subshell still makes the command read again with `IFS` set from the start (a loss of precision, not of safety). **A redirection on a definition** (`f() { …; } > $X/log`) is opened by each call, in the folder and with the variables of the call, so a path after it that is not a full one asks (`Result.Over`); a duplication of a descriptor (`>&2`, `2>&1`) and `/dev/null` do not. **Not done:** the arguments of a call (`f x`, `$1`, `$@`) are not followed, so a path made of one is unknown as before; a function whose body is a compound command (`f() if …`) is read where it is defined, as before, and a call of it asks; an alias; `export -f`; a `trap` that is not a literal function name; `set -e`; a `return` read inside a nested function replay is the one of that body only. | #258, #196 |
| D116 | **Amends D101, D111 and D115.** Two reads of a variable in the state of another moment (#195, #204). **A loop's later assignment.** A loop body is read once, with the variables of its first pass, so `X=a; for i in 1 2; do echo > $X/f; X=b; done` was read as `a/f` where bash writes `a/f` and then `b/f`: a wrong target and a silent miss (a `cd` later in the body was already asked about, D111: the loop's folders at its end are not those it began in). **Chosen: find the read-then-change, as the body is read, not a scan of its text.** A pre-scan of each body for the names it assigns costs the length of the body for each loop around it, quadratic for loops nested a thousand deep, and must find the end of the body before it is read. Instead the parser notes a variable as read when a word that holds its value is used as a path, a folder, a script, an `eval` string or the value of an assignment, the name of the command or its options, or a `~` (a read of `HOME`) (`word.deps`, `useDeps`; a changed command or option name asks though the first lap wrote nothing, `must`; an option of `echo`, `printf`, `head`, `tail`, `cut`, `grep`, `uniq`, `wc`, `cat`, `ls`, `test`, `[`, `sleep`, `true` or `false`, which write nothing whatever it is, does not count, and `sort` only for `-o` or a variable; a word that expands to nothing where an option could stand counts), not when it is an argument of a command that writes nothing with it (an option, an operand of `echo`, `head`, `grep` and the like, or a test), so `i=0; while [ $i -lt 3 ]; do echo x >> log; i=$((i+1)); done` stays exact. A change to a name (`setVar`, `delVar`, `setDyn`, `clearVars`: `X=`, `read`, `declare`, `local`, `export`, `unset`, `let`, `((X++))`, `printf -v`, `mapfile`, `for X in`, `source`, an `eval` stele cannot read) marks stale the innermost loop that began before the last read of that name, found by a binary search of the open loops (`results.loops`, in the order they began); a loop closed stale marks the one around it. The loops are `while` and `until` from the keyword (the condition runs at each lap), `for` and `select` from `do` or `{`, `for ((…))` too. A stale loop that wrote something, or counted an unknown target, when it closes sets `Result.Over` and counts one unknown target (one it did not read) unless it counted one already: the targets read are the first pass's, which are written. A name read in the body is not stale when it is set before it is read, when nothing in the loop sets it, or, for a `local` of the function being read, when no loop inside the function is stale (a `local` is saved with its read and put back at the function's end, so a loop around the call is not marked by it, while a loop in the function that changes its own `local`, or one that a function it calls changes, asks); what a construct forgets when it ends (a branch, a group, a subshell, the `local`s put back) was a change when it was made, so it is not noted again (`results.quiet`). A function called in the body is read in place (D115), so its reads and changes are the loop's, and a body being defined, which is thrown away, notes nothing. The cost is a few steps for each read, change and loop (`results.loopWork`, bounded by the test), however they nest. **A heredoc's body.** `cat <<E; cd c; { cd b; }` with `$(echo > x)` in the body wrote `c/b/x`: the body was read at the end of the line, where bash expanded it when `cat` ran. The body is now read from the folder the command began in (kept with the heredoc, with `dirOK` and the alternatives, as the group's own was, #198), and a body of a group's own is read before the group as before. The variables are not copied, which a heredoc each of many variables would make quadratic: `results.gen` counts the changes to variables, functions (`defines`, `setFn`), arguments (`shift`, `set`) and the log's rollbacks, and when it is not what it was when the command's redirection was read, the body is read to find its end and what it did is thrown away (`dropStart`, `dropEnd`): a body that wrote or counted an unknown target sets `Result.Over` and counts one, as the state it ran in is not known. A body with nothing to write costs nothing more, and one with a quoted delimiter (`<<'E'`, `<<"E"`, `<<\E`) is not expanded, as before; `<<-`, several heredocs on a line, and a heredoc in a loop or a function body (read again at each call) are read the same way. **Not done:** a variable changed by `${X:=v}` or `$((X=1))` in a heredoc body, which runs in the shell; a heredoc's `cd -` and stack. | #195, #204 |
| D117 | **Amends D101, D113 and D116.** Word expansions of bash that were read as written, or not at all (#205, #268). **Brace expansion** is read before anything else, as bash's `brace_expand` does, within budgets: `touch {a,b}`, `{x,y}/f`, `f.{go,md}`, nested lists, `{1..3}`, `{a..c}`, `{01..10..2}` (a zero in either end pads to the longer, a step of 0 is 1 and its sign is dropped, letters need both ends to be letters) and a list or sequence next to another each give the words bash gives, then a glob reads each. Bash's rule is not a plain matching of braces: a `{` starts an expansion only when a `}` follows it at its own level after a top-level comma or a `..`, so `{a}b,c}` is `a}b` and `c`, and a `{` with no such `}` is a character, with the text after it read again (`{a{b,c}` is `{ab` and `{ac`); `{}` at the start of the text, and `{` before a `}`, is a pair of characters; a group with a `..` and no comma anywhere is a sequence or stays as written, while one with a comma inside (`{..{a,b}}`) is one alternative and loses its braces. A quoted or escaped brace or comma, `${…}` and `$(…)` are not read as braces; `{1..$n}` is no sequence, as bash reads the braces first. An empty word is dropped (`x{,}y` is `xy` twice; `{,}` nothing). An assignment before a command is not expanded (`x={a,b}`), one after it is a word (`touch x={a,b}`, `export y={a,b}`: the last wins), and a redirection to several words is an ambiguous redirect, which runs nothing: it asks. **Budgets** (`maxBraceWords` 1024 words for a word, `maxBraced` 16384 for a command, `maxBraceDepth` 64, `maxBraceBytes` 1 MiB, `maxBraceScan` 65536 steps to find where groups close, `results.braceWork` counting the work, bounded by `TestBraceWork`): a sequence's size is computed, not generated, so `{1..100000}` costs a few steps; past a budget, or for a form stele cannot read (a `..` that a quote or a substitution may hide, a line continuation in a word that holds braces, `$x{a,b}`, which bash reads as `$xa` and `$xb`, or an expansion stele cannot read inside a group that is expanded, `{$X,y.go}`, `{a,$(c)}`, `x{a,${H:-q}}`, whose words are then not known; one outside every group, `$D/{a,b}`, is as it was), the word is one unknown word and `Result.Over` is set. The budget of a command is spent for good: once `maxBraced` words are made, every later braced word is read the same way, and a sequence is sized against what is left before it is generated, its bytes counted in `braceWork`. **`set +B`**, `set +o braceexpand`, `bash +B` or `braceexpand` named anywhere in the command, or missing from a `SHELLOPTS` of the environment, switch brace expansion off or may: a braced word is then one unknown word and sets `Result.Over`. Each word the braces stand for is finished by itself (`tail`: assignment, tilde, glob pattern), so `{~,x}/a` is `$HOME/a` and `x/a`; its `deps` are the word's (D116). **`$"…"`** is read as `"…"`, as the C locale does; a locale that translates it is not followed. **A heredoc's delimiter** is taken as written with its quotes removed and nothing expanded: `<<$X` ends at a line `$X`, `<<"$X"`, `<<'$X'` and `<<\$X` too (`"$X"` was the value of `X` before), `<<$"EOF"` at `EOF`; the body of a quoted one is never read as commands. **`;;`, `;&` and `;;&` outside a `case` arm** are a syntax error: bash runs nothing of that line, and stele stops reading there and sets `Result.Over` (not two commands, and not guessed targets); lines before it ran and keep their targets. **A tilde in an assignment** (any word that is `NAME=value`, `NAME+=value` or `NAME[i]=value`, also after a command word as in `touch a=~/b`, as bash does) is expanded at the start of the value and after each unquoted `:`, with the rules of D113 for `~+` and `~-` (known folder and `OLDPWD`) and the home of the hook for `~` (`x=~/a:~/b`, `P=~/bin:~/x`), recording the dependency on `HOME` (D116); a `~user`, `~N` or `~+` and `~-` that cannot be placed make the word unknown and set `Result.Over` when it is an assignment, and when it is a path written to. A tilde-prefix with a quote, a backslash or an expansion in it is not expanded (`~+"/a b"` is the literal `{cwd}/~+/a b`, `~$X/a` the text), which was unknown before. **A glob that matches nothing** is written as it is, as bash does without `nullglob`: on Linux and macOS the pattern is the target, exact; on Windows Git Bash writes a `*` or `?` under another name (#207), so the target is not known and `Result.Over` is set. Whenever the command names `shopt`, `GLOBIGNORE`, `SHELLOPTS`, `BASHOPTS`, `set -f`, `bash -O` or sets `IFS` (`globOpts`), a glob that is a write target sets `Result.Over` too, matched or not: `nullglob` and `failglob` write nothing, `dotglob` and `nocaseglob` match other names; a glob past the glob budgets sets it as well, where it only counted an unknown target. **A path in Git Bash's mount table**: `/tmp` and `/tmp/…` (not `//tmp`) are the folder `TEMP` names (Git for Windows' `usertemp` mount; the hook reads `TEMP` as it reads `HOME`, and asks when it is unset or not an absolute drive path), so `echo y > /tmp/out.txt` is exact there. The others (`/usr`, `/etc`, `/bin`, `//server`, `/cygdrive`, a backslash path, `C:x`: any absolute path that is not `/c/…`, `C:\…`, `C:/…` or under `/tmp`, and `/tmp/../x`) cannot be placed on Windows, as stele does not know the mounts (`/etc/fstab` may say another): written to, it is unknown and sets `Result.Over`, where it counted one unknown target and did not ask (D113 said a path that starts with `/` is not Over; that holds where `/` is the root, Linux and macOS, where such a path stays exact). `cd /tmp; echo y > a` writes `TEMP`'s `a`. `/dev/…` (`/dev/null`, `/dev/stdout`, `/dev/stderr`, `/dev/fd/N`) and `/proc/self/fd/…` are devices and never ask, but only when the path cleaned of `.` and `..` is still under them: `/dev/../c/x` and `/dev/null/../../tmp/x` are the files they name (a Linux target, a Windows ask). A glob that matches nothing and is the operand of `rm`, `sed -i` or `perl -i` is no write (they act on files that exist), so it does not ask on Windows either; a redirection, `tee`, `touch`, `mkdir`, `cp` and `mv` to one do, and so does any glob under `globOpts`. On Windows a tilde in an assignment puts the home or folder in as Git Bash has it, `/c/Users/u` (lowercase drive, slashes), not `C:\Users\u`, so `PATH=$PATH:~/go/bin` and `CLASSPATH=.:~/lib/x.jar` do not ask and `touch a=~/b` is exact (`a=/c/Users/u/b` in the folder); the value asks only when it is used as a path written to (`unplacedAbs`). **A `..` does not climb out of `/tmp`**: Git Bash's `/tmp` is a mount, whose `..` is the MSYS root, not the parent of `TEMP`, so once a command has placed a path by `/tmp`, a path that starts in `TEMP` (a `cd /tmp` then `cd ../..`, `echo > ../x`, `~+/../x`, `pushd ..`) and ends outside it is not known and sets `Result.Over`. `//tmp/x` is the UNC path `\\tmp\x` and asks. A device is only `/dev/<name>`, `/dev/fd/N`, `/proc/self/fd/N` and `/dev/tcp/…` or `/dev/udp/…`; a path below one (`/dev/fd/3/x`, `/proc/self/fd/3/../x`) and `/proc/self/cwd/…`, `/proc/self/root/…`, `/proc/<pid>/cwd|root/…` are files or folders stele does not place and set `Result.Over`. A read (`cat /tmp/x`, the source of `cp`) never asks. **Not done:** `shopt` options are still not followed, they ask; `extglob` patterns, `globstar`, `~user` in a `cd` (as before: the folder is lost), a locale translation of `$"…"`, an alias. A brace expansion in a `case` pattern or a `[[` is not one, as in bash. | #205, #268 |
| D118 | **Amends D104, D113 and D117.** PowerShell writes to a path from a drive's root or a drive's last location (#278). On Windows `\x` and `/x` are the root of the drive of the *current location*, `C:x` is relative to the location when it is on drive C, and a `..` does not climb above the root. They were unknown with no ask: `Set-Content \proj\stele.md x` from `C:\proj` wrote `C:\proj\stele.md` unseen, as did `"x" > /tmp/x` and `Set-Content /dev/../x` (D117 cleans `/dev/../x` to `/x`, a file). They are now placed by `psReader.abs`, for every write path (redirects, `Set-Content`, `Add-Content`, `Out-File`, `New-Item`, the destinations of `Copy-Item` and `Move-Item`, `Remove-Item`, `Rename-Item`, `-Path`, `-LiteralPath`, `-Destination`, `Start-Process -RedirectStandardOutput` and `-RedirectStandardError`, a read such as `-RedirectStandardInput` not): `cd D:\a` then `\x` is `D:\x`; `popd` returns to the first drive. **A provider-qualified location** (a UNC folder, `\\?\C:\…`, or one a `cd` named with `FileSystem::`, also with its module prefix) is not a drive for `\x`: in PowerShell 5.1 `\x` there is the relative name `x` in the process's folder itself (`cd \\srv\sh\a; Set-Content \x y` from `C:\proj` writes `C:\proj\x`, not the root of the drive or of the share), a name that may not climb out of it, so it is placed as a .NET path is (D104): Codex knows the process's folder (the one the command started in, or `SetCurrentDirectory`'s), a session does not and asks as `NetFolder`. `C:x` there is relative to drive C's own last location, which stele does not track: it asks. That the location is `FileSystem::`-qualified is part of the location: a `cd` or `pushd` to a path with a drive clears it, and `pushd` and `popd` save and restore it, and branches join it. **Asks** (`Result.Over`; a folder an earlier call may have set is `SessionSet`, as for a relative path): the location is not known (an unnameable `cd $v`, a folder that is missing, a parameter, a lost or joined folder, no folder, or a body or event action that runs elsewhere); `C:x` on another drive than the location, or on a UNC location, which is that drive's last location, a folder stele does not know (a `cd D:\a` the command made, then `D:x`, is placed); a `\\host` with no share. `\x` under `cd env:` or another item drive (`HKLM:`) names an item and no file: it asks about nothing, and `C:x` there does. **A change of folder never asks by itself**: `cd D:`, `cd \`, `Set-Location D:`, `pushd D:` and `[IO.Directory]::SetCurrentDirectory('\a')` that cannot be placed only make the folder unknown, as before, and a write after it asks. **The .NET folder** (`[IO.File]::WriteAllText('\x', …)`) resolves `\x` against the process's drive, which D104 knows for Codex (the drive of the folder the command started in, and after `SetCurrentDirectory('D:\a')` the drive D) and not for a session, where it is `NetFolder` as a relative .NET path is. A session's own cause is kept: `cd $v` then `\x` is `SessionSet`. **`cmd /c`**: its script is read as bash's, with `\` as a separator, and a name that starts with one (`cmd /c "echo x > \x"`) is at the root of the drive of the folder, written out when it is a letter, and asks when the folder is a UNC one or the name is `D:x`. A single `&` runs the next command after the first, so it is read as `;` (`&&`, `||` and `2>&1` are as they are), `cd /d D:\x` as `cd D:/x`, and an apostrophe, `$` or backtick, which mean nothing to cmd, is escaped so that it stays text (`cmd /c "echo it's> stele.md"` is `stele.md`). A script bash's reader cannot read sets `Result.Over`, as it was in bash's own reading; copy, move and del of cmd are not read. **Devices**: on Windows only the reserved names (`NUL`, `CON`, `PRN`, `AUX`, `COM1`–`9`, `LPT1`–`9`, in any folder, with or without an extension, `\\.\NUL`) and `$null` are devices; `/dev/null`, `/dev/stdout` and `/dev/fd/3/x` are files of the current drive (`C:\dev\null`), placed. **pwsh on Linux and macOS:** `/x` is the root, absolute and exact, unchanged, and `C:x` is a name; but PowerShell's `device()` read now sets `Result.Over` when the path cleaned of `.` and `..` is `pseudoDeep` (D117), `/dev/fd/3/x`, `/dev/foo/x`, `/proc/self/cwd/x`, `/proc/<pid>/root/x`, `/proc/self/fd/3/x`, written with `/` or `\`, which were placed literally and dropped as no project's. A device (`/dev/null`, `/dev/fd/3`) and `$null` never ask there; an absolute `C:\x`, a UNC path and a relative one are as they were. **Not done:** the last location of another drive is not followed (`cd D:\a; cd C:\p; Set-Content D:x` asks). | #278 |
| D119 | **Amends D114 and D117.** Bash wrappers, `sudo -R`, `env -S`, `xargs` and Windows names with `"*:<>?\|` (#270, #279). **A wrapper that starts a program** (`env`, `sudo`, `nohup`, `nice`, `timeout`, `stdbuf`, `ionice`, `setsid`, `chrt`, `taskset`, `exec`, `command` or `builtin` written as a path, and `time` unless it is the keyword) runs what follows as a program of its own: no builtin of the calling shell has an effect there. A `cd`, `pushd`, `popd`, `export`, `declare`, `readonly`, `local`, `set`, `unset`, `read`, `mapfile`, `getopts`, `shift`, `source`, `trap`, `eval`, `alias`, `hash`, `wait`, `let`, `exit` and the rest (`shellBuiltins`) is skipped as a command: `env cd sub; echo x > a` writes `a` (stele placed it at `sub/a`, a wrong target), and `X=docs; env unset X; echo > $X/f` is `docs/f`. What it runs is read as a command in a pipeline is (`inPipe`). `command` and `builtin` are the shell's own, and move the folder (`command cd sub`), unless written as a path; under a wrapper that starts a program (`sudo command cd sub`) they are a program's. **`time` is the keyword only as the unquoted first word of a command, with nothing before it** (`time cd sub` and `time -p cd sub` move the folder); after an assignment (`X=1 time cd sub`), written `\time` or `"time"`, after `command`, `env` or another wrapper, it is the program `/usr/bin/time`, and a cd in it moves nothing. **`command -v` and `-V`** (also in a cluster, `-pv`) print what a name is and run nothing: `command -v cd exists; echo x > a` writes `a`. `exec cd sub; …` replaces the shell and nothing after it runs: stele reads on, as it does after `exit`, and reports what follows as written where the shell was, a target too many and no miss. `shopt` is still found by a text scan and asks about globs, as before. **The options of a wrapper** are read from tables (`wrapOpts`), short and long, with the value attached or in a word of its own: `sudo --user root touch a`, `sudo -T 10`, `timeout --signal KILL 5`, `timeout --kill-after 1 5`, `nice --adjustment 5` and `nice -5`, `env --unset X`, `stdbuf --output L`, `ionice --class 2`, `setsid -w`, `chrt -f 1` (the priority is skipped only when it is a number: `chrt -o touch a` runs `touch`) and `taskset 0x1` or `taskset -c 0,1`. A long option may be abbreviated to a prefix only one option has. **An option stele does not know, or a prefix of two, is `Result.Over`**: where the command starts is not known, and the command is not read (`sudo --bogus touch a`, `nice -x touch a`). **`sudo -e FILE`, `--edit` and `sudoedit FILE`** write the files after their options: each is a target (as `tee` writes), placed in the folder the command runs in. **`/usr/bin/time -o FILE`, `-oFILE`, `-ao FILE` and `--output=FILE`** write FILE, a target placed in the folder `time` runs in; the keyword `time` has no `-o`. **`sudo -R DIR`, `-RDIR`, `--chroot=DIR` and `--chroot DIR`** (a prefix of at least `chr`) take their folder, which is no longer read as the command. A path the command writes in full is in the jail: `sudo -R /jail touch /a` is `/jail/a` (the jail is placed as `env -C` does, a relative one against the folder the line is in; the command's own paths and those of a `bash -c` it runs are rebased in `resolve`); the redirections of the line are the caller's and stay outside. **A glob is expanded by the calling shell before sudo starts, outside the jail**: as a source it is read as it is (`sudo -R /jail cp /a* /b` is `/jail/b`); as a name written (`rm /a*`, `touch /a*`) its matches would be in the jail, which stele does not read, so it asks. **Asks** (`Result.Over`): a relative path (sudo's folder in the jail is not known: `/` or the caller's), a glob written to, a jail stele cannot name (a variable, a substitution, a glob, `~`, a brace, empty), two chroots at once, and any `sudo -R` on Windows, where sudo is not Git Bash's. **`env -S STRING`**, `-SSTRING`, `--split-string=STRING`, `--split-string STRING` (a prefix `--s…`) and `-iS STRING`: the string is split at a space or tab, and outside single and double quotes, as env 8.32 does; the words are put in front of the rest of env's arguments and read as env reads them: further options (`-u X`, `-i`, `-C d`), words with an `=` (any word that has one, `=x` and `a-b=1` too, here and written plainly, `env =x touch a`: env's variables, not the shell's), then the command. **Asks:** a string stele cannot read as env does: one with a backslash (`\_`, `\c`), `$` (`${VAR}`), a `#` starting a word, a NUL, a newline, `\v`, `\f` or `\r`, or a quote left open; one that is dynamic, a glob or split; and more than 32 `-S` in a command. **`xargs`** runs its command on words from its input, so what it writes is not known. It asks (`Result.Over`) only when the command it runs, looked for through the wrappers before it (`xargs sudo rm`, `xargs env FOO=1 rm`), is one stele reads as writing its arguments (`rm`, `cp`, `mv`, `ln`, `touch`, `mkdir`, `tee`, `truncate`, `install`, `chmod`, `chown`, `chgrp`, `sed -i`, `perl -i`, `gofmt -w` and `goimports -w`, a git subcommand that changes the working tree: `checkout`, `switch`, `restore`, `reset`, `clean`, `apply`, `pull`, `merge`, `rebase`, `rm`, `mv` and the like, not `add`), is a shell (`bash -c`, `sh -c`), `eval`, or a command stele cannot name (`xargs $CMD`); or when an option of xargs is not known. Any other command does not ask, as it does not without xargs (`xargs -P4 gofmt -l`, `xargs git add`, `xargs sed -n p`, `xargs sort`, `xargs go vet`, `xargs env echo`). `--replace`, `--eof` and `--max-lines` take a value attached with `=` only. A redirection on the line is read. **Names with `"*:<>?\|` and control characters on Windows** (#207, #279): Git Bash writes each as U+F000 plus the character. A relative name that is no glob and holds one is placed exactly by `cygwinName`: the characters of its last part are mapped, so `echo > ab:c.go` is `ab\uf03ac.go` and `touch 'a"b'` is `a\uf022b`, which `**/*.go` matches; `echo > 'a*b.go'` and `X='a*b.go'; echo > "$X"` are `a\uf02ab.go`, `$'a\nb'` is `a\uf00ab`. The same holds in a `cd` (`cd 'ab:c'` goes to the mapped folder). A folder part holding one (`ab:c/f`, `d/ab:c/f`, `cp x 'ab:c/'`) is not placed and is `Result.Over`: so is `cp a.go 'ab:c'` into an existing folder of that name, as the file's path is `ab:c/a.go`. The name of a source copied into a folder is its last part, as Git Bash's cp gives it (`baseName`, checked in Git Bash 5.2): a leading one-letter `X:` of the written word is dropped as a drive (`cp q:y.go d` is `d/y.go`, `cp C:k d` is `d/k`), and any other colon is a character that is mapped (`cp ab:c.go d` is `d/ab\uf03ac.go`, `cp sub/q:y.go d` is `d/q\uf03ay.go`). A glob that matched nothing keeps its rule from D117: unknown, and `Result.Over` for a write that creates; a word written after it (`cp x z*`) is the name with the star mapped, and `Result.Over`. A one-letter prefix (`a:b`), a drive path (`C:/x`, `/c/x`), `/tmp` and the other mounts are as in D117; NUL is unknown. On Linux and macOS these are ordinary names and exact. **Not done:** a folder part with such a character; `exec`'s end of the script; `sudo -R` when sudoers sets `runchroot`; the options of `xargs` that take an optional value are skipped whole (`-i`, `-e`, `-l`); what `xargs` runs is never read, only classified. | #270, #279 |
| D120 | **Amends D101, D113, D115 and D116.** Bash targets and commands that stele could not read, and bash can, were unknown and never asked, or lost a value it had (#273). An unknown target is fine only when the hook asks (D113): each of these now has its exact value or sets `Result.Over`. **IFS is followed as a variable is.** `IFS=/` sets it, a subshell, a `$(…)`, a `local IFS` and a prefix assignment (`IFS=/ read x`) put it back, and an unquoted expansion is split only when its value holds a character of IFS (the default, a space, tab or newline; none for `IFS=`): `X=exists; (IFS=/); echo > $X/a` writes `exists/a`, as do `(eval "IFS=/")`, `(declare -n r=IFS; r=/)`, `(source z)` and `(read IFS)`. Before, a command that named IFS anywhere made every unquoted expansion unknown, from its first word to its last, whatever came of it. Where stele does not follow IFS (it is unknown after a `source`, an `eval` or a name built by an expansion, set in a pipeline's group, a `trap` that names or builds it; `BASH_ENV` in the environment or the command) an unquoted expansion may be split. **A word that bash splits into fields is a target stele cannot read, and asks** (`X='a b'; touch $X`, `files="a.txt b.txt"; rm $files`, `X=a/b; IFS=/; echo > $X/f`); before, it was unknown with no ask. **Positional parameters** are read as the variables are. The arguments are known for a function being read at its call, a `bash -c` script (`bash -c 'echo > $1' _ out.go`: the words after the name) and the command itself (none); `set --` and `shift` change them, in a branch, a loop or a pipeline they do not (they are not known from then on), and a subshell or `$(…)` puts them back. `$1`…`$9`, `${10}`, `${1}`, `${1:-x}` and `${1-x}` (a default of plain characters), `$#` and the arguments of `"$@"` and `$@` as a word of its own are read: a redirection (`echo hi > "$1"`), a longer word (`"$1/x.go"`, `"out-$1.log"`), `local d=$1`, the string of an `eval` or `bash -c` (`f() { eval "echo > $1"; }; f b` writes `b`) and `set -- b; echo > $1` are exact, and `set -- b; env shift; echo > $1` is `b` (`env` runs a program). A word made of a parameter stele does not know (`shift` or `set --` in a branch, a loop that shifts, a glob or a split argument, `"$@"` where an argument is not literal, `${1:+x}`, a function never called) is `word.param`: **used as a write target, a command or an eval or `bash -c` string it asks**. A function defined and never called asks when its body writes to or runs its arguments (`fnDef.ask`); one called does not, its body is read with the arguments of each call. A loop that shifts or sets (`while c; do cp "$1" d; shift; done`) leaves the arguments of its command not known from the start. An argument that is unknown for another reason (`f $UNSET`, an unset variable) is as any unknown word, and does not ask (D101). **A command word stele cannot read** (`$CMD a internal/x.go`, `$(which python) script.py`, `"$@"` or `$1` with arguments it does not know) hides what it runs: it could be `cp`, `tee` or `touch`. It asks when the last part of its path is not written and there is an operand to write (a word that does not start with `-`, or one that is unknown), or when it is made of parameters, which bring the operands with them. `$CMD`, `$CMD -v`, `$PREFIX/bin/tool a` (read by its name, `tool`) and `"$@"` in the command itself (no arguments: the command runs nothing) do not ask. An unquoted `$X` that is empty is no word: `X=; $X touch a` runs `touch`. **A prefix assignment** (`X=$(…) cmd`, `X=b cmd`, `env X=b cmd`) is for the command only: the variable is as it was after it, known or not, and the command (a function, an `eval`) reads the new value. Before, `X=v cmd` made X unknown from then on, a silent miss for `X=a; X=$(echo b) true; echo > $X/f`, which writes `a/f`. bash does not keep it for a special builtin outside POSIX mode; stele reads bash. **A variable stele does not know, read in a loop and set to a value later in it** (`for i in 1 2; do echo > $Q/f; Q=b; done`, a `local X` with no value in a function) is a read the loop's next pass makes again (D116): the loop asks, as for one it knew. One no pass sets does not ask. **A function defined in a loop's body is defined at each pass**, before a call after it in the same pass (`X=a; for j in 1 2; do r() { echo > $X/f; }; r; done` writes `a/f`; before it asked, with no targets); one defined in a branch of the loop, after `&&`, or called outside the loop or in another one asks, as before (D115). **Measured** over 165 commands an agent runs (git, go, npm, make, sed, tee, cp, mv, loops, functions, `bash -c`, `eval`, variables): the number that ask goes from 4 to 8, and the four are the ones that hide a write: `$CC -o out main.c`, `$EDITOR file.txt`, `args="a b c"; touch $args` and `files="a.txt b.txt"; rm $files`. Every other command is as before or has its exact value (`f() { echo hi > "$1"; }; f a.txt` was unknown, and is `a.txt`). **A loop that sets IFS after an expansion read it asks** (D116: the read of IFS is noted with an unquoted word), so `OUT=log.txt; while IFS= read -r l; do echo "$l" >> $OUT; done < in.txt` does not. **The arguments are copied within a budget:** `"$@"` and `set --` copy the list, and a loop of `set -- "$@" x` or `touch "$@"` over a long one was quadratic; the words copied are counted in all (`maxArgWork`, 256 Ki), and past it the arguments are not known and the command asks. **`set -`** with words acts as `set --`; alone it changes nothing, and `set +` is an option. **An unquoted `$1`, `$@` or `$*` is split by IFS** as a variable is. **`$0`** of `bash -c SCRIPT NAME` is NAME, read exactly; where it is not given, and in the command itself, it is a parameter that asks. A bash read by PowerShell (`bash -c` in it) has no arguments stele reads: a write made of one asks. **A prefix assignment a command keeps is not put back:** `X=b export X`, `readonly X`, `declare -x X` and `command export X` keep `b`, `export X=c` sets `c`; `export -n X`, `declare X`, `typeset X`, `declare -g X`, `declare -p X` and `local X` put the old value back (checked with Git Bash). A function that runs `export` or `declare -g` on the name leaves the variable the value it has after the body (`X=b f` with `f() { export X=c; }` is `c`); an `eval` that does leaves it unknown and asks. `declare X` and `typeset X` with no value keep a variable the shell has. The bookkeeping of prefix assignments uses sets, not scans: it is linear. **A function defined in a loop and called with an argument stele does not know, where its body writes to or runs one of them, asks**, as it did before it was read at a call. **Not done:** `"${@:2}"` (asks), the arguments after an `if c; then shift; fi` as the two lists they may be (asks), splitting a known value into its fields (`rm $files` asks instead), `unset IFS` as the default (IFS is not known after it, and a split word asks), a nameref to a positional parameter. | #273 |
| D121 | **Amends D115 and D120.** Trap strings and aliases were never read, a silent miss (#272). `trap 'echo > t' EXIT; echo > a` wrote `t` and `a`, and stele saw `a`; `alias f='cd exists'` on one line and `f; echo > a` on the next wrote `exists/a`. **A trap string** is read as `eval` reads one, charged to the budget of nested scripts (`results.nested`). **EXIT** runs where the shell ends, and at each `exit` (not in a pipeline) in the state there: `trap 'echo > t' EXIT; cd exists; exit; cd ..` writes `exists/t`. In a subshell (`( … )`, `$( … )`, a backtick, a group in a pipeline or in the background, a function called in a pipeline, a `f() ( … )` body, a `bash -c`) it is the subshell's own trap, read where that subshell ends or exits; the shell's own is neither read nor changed there. An `exit` that may not run (in a branch, after `&&` or `||`) leaves the trap set, and asks when the folder or a variable changed after it, as a signal does; `cd D || exit 1` after a failed `cd` reads the trap in the folder before it. A `cd` that failed and was not followed by `exit` leaves the folder where it was: the trap is read there at the end (`trap 'echo > t' EXIT; cd nothere` writes `t`). `exec CMD` ends the shell without its EXIT trap; `exec` with only redirections does not. When `errexit` may be on (`set -e`, `-o errexit`, `bash -e`, `SHELLOPTS`; a `set +e` or `set +o errexit` that surely runs in the shell itself turns it off, the next `set -e` on again), the shell may end between any two commands, and EXIT is treated as the other signals are. The last trap set wins; `trap - EXIT`, `trap '' EXIT` and `trap EXIT` leave none (one in a branch that may not run does not cancel the one before it, and a second one there asks); one set in a function body stays after the call; `0`, `EXIT` and `exit` are EXIT, and `SIGEXIT` is not a signal (bash rejects it); a `--` after the action is not a signal either. A name that is a function the command defines is read as before (D115), and a name defined after the `trap` is a string that calls it. In a pipeline (`echo | trap '…' EXIT`) the string is read where it is set. **Another signal** (`INT`, `TERM`, `ERR`, `DEBUG`, `RETURN`…, any name, which may come at any time): the string is read where it is set. When the folder (`cd`, `pushd`, `popd`, a folder lost) or, for a string that names a variable, a `$` or a function, a variable or function changed after, stele asks unless what the string writes does not depend on them: it reads the string again with the folder and every variable not known (`~` is still the home folder, unless the command set `HOME`), and does not ask only if the same absolute files come out (`trap 'rm -f /tmp/x' ERR; cd d` does not ask, `trap 'rm -f x' ERR; cd d` and `trap 'echo > t' ERR; cd d; false; cd ..` do, whatever state it is in between). A trap set again or reset for the same signal after one that wrote asks (what it wrote may not run), as does a function trap for another signal (D115). A trap string that sets a trap does not set it. **A string in double quotes** that holds only plain `$NAME`, `${NAME}`, `$!`, `$$`, `$?` and `$#` has its variables put in where the trap is set, as bash does, and the result is read as the string: a known value is put in as it is (`X='x; echo > pwn'; trap "echo $X" EXIT` writes `pwn`), `$!`, `$$`, `$?` and `$#` stay (they are numbers), and so does a variable that was only ever set from one of them and since from nothing else (`./server & PID=$!; trap "kill $PID" EXIT` does not ask), read as `$!`. That holds only where the assignment surely ran (not in a branch, a loop, a `case` arm, after `&&` or `||`, or after a `return` of the same function, eval or script, or of a function that called this one before the call: `if c; then PID=$!; fi` leaves it unknown) and for a trap set outside a loop; a later assignment of anything else ends it. **Any other unknown variable asks**, whatever the string is for: bash puts its value in the string and reads it as commands, so it may be a command, a quote or another folder, and it is never left to be read at the end (`X=$(cat f); trap "echo $X" EXIT`, `read X; trap "echo $X" INT`, `TMP=$(mktemp -d); trap "rm -rf $TMP" EXIT`). So does a string that begins with `$`, or holds a backslash, a backtick, a `$(` or a quote inside, a positional parameter stele does not know, a value with a backslash (a Windows path), a glob or a string that does not parse whole, or is past the nested budget. The single-quoted form reads its variables at the end, where the string runs. **Aliases.** A non-interactive shell expands them only with `shopt -s expand_aliases`, which an agent's shell may set from a file stele does not read: the setting is *unknown* until a `shopt -s` or `-u expand_aliases` that surely runs. bash reads a command string a line at a time: an alias defined on a line is in effect from the next one, not later on the same line, and not in the compound command that defines it. So `alias`, `unalias` and `shopt … expand_aliases` read in the script's own list (not in a branch, a subshell, a pipeline, a function, an eval or the background) are queued until the line ends, and a word in command position (the first after assignments, also after `&&`, `|`, `;`, `{`, `if`, `then` and the like) that names an armed alias is replaced in the text by its value before it is read, so a value with `;`, `&&`, `|`, an open `(` or a redirection reads as in bash (`alias up='cd exists &&'`, `alias f='(cd exists;'`); its own name is not expanded again in its value, and the cap is 256 expansions and 1 MiB of text copied in all, past which the command asks, each value being charged to the nested budget. `\f`, `'f'` and a name not in command position are not aliases. **With expand_aliases on** the value is always written in and read as the text bash reads, with what stele reads of that text. Off, nothing is expanded. **Unknown** (the default): the use asks unless the alias is the same either way for this use. That is decided by reading the value followed by the words and redirections of this use (up to the `;`, newline, `|`, `&&`, `)` or comment that ends the command) with the effects thrown away: the alias is harmless only if that changes no folder, variable, function, trap or alias, does not ask, and writes and asks no more than the use read as written, without the alias (`NAME words…`): the words and redirections of the use are the use's own, not the alias's; and its name is not one stele reads itself (a builtin, a wrapper such as `env`, `sudo`, `time` or `nohup`, `xargs`, `rm`, `cp`, `mv`, `tee`, `sed`, `perl`, a shell, `eval`, a function). So `alias ll='ls -l'` then `ll`, `ll docs`, `alias k=kubectl`, `alias dc='docker compose'`, `alias py=python3` and `alias ls='ls --color=auto'` do not ask where used with no redirection, and `alias g=git` asks for `g init sub` and not for `g status`; `alias ll='ls -l'` does not ask for `ll > out`, which writes `out` as read, nor does `alias grep='grep --color=auto'` for `grep -rn TODO . > todo.txt`, `alias c=cat` for `c <<E > out`, but `alias w='ls >log'` asks for `w > out`; `alias f='cd d'`, `alias w='echo >'`, `alias rm='rm -i'`, `alias mkd='mkdir -p'`, `alias l='ls;'` (also `&&`, `|`, `||`, a newline), `alias e=eval`, `alias b=bash`, `alias x=xargs` and `alias s=sed` ask where used. The probe is kept (by value, the words that follow and the state) and charged by its length. A value that ends in a blank makes bash expand the next word too; stele does not follow that and asks when that word is an alias. **An alias with a value stele cannot read** (built by an expansion it does not know) and a name it cannot read (`alias $n=x`) ask: the first where its name is used in command position, the second at once (unless aliases are known off). **Where the line is not known** (a function body or an eval, which read a text bash read before; a branch, subshell, pipeline or function that defined it; one of them that unaliased it or set expand_aliases) the alias is not written in: the use asks unless the alias is harmless as above, and a setting changed there is unknown. A `bash -c` has its own aliases, none inherited, and its own lines. `source` of a file that defines aliases is not seen (as before). **Over-asks that remain:** `tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT; cd "$tmp"; echo > a` (the `cd` to a folder not known, as before), a signal trap of a relative write after a `cd` (`trap 'rm -rf build' ERR; cd src`), `trap cleanup EXIT INT TERM` (a function trap for other signals, D115), `trap 'rm -f "$TMP"' INT TERM; TMP=/tmp/q` (a variable set after), an `exit` in a branch followed by a `cd`, a trap under `set -e` whose write depends on a folder changed after it, and `alias mkd='mkdir -p'` where it is used. `TMP=$(mktemp -d); trap "rm -rf $TMP" EXIT; go build -o "$TMP/bin" .` asks too, as its variable is unknown when the trap is set (the single-quoted `trap 'rm -rf "$TMP"' EXIT` is read at the end, and `$TMP` is an unknown target, as `rm -rf "$TMP"` is elsewhere). **Not done:** `source`d aliases, `BASH_ALIASES`, an alias defined on a line read inside an eval, a trap that `kill $$` or another process sends to the shell. | #272 |
| D122 | **Amends D116 and D120.** Four bash cases were silent misses or wrong targets (#275). **A heredoc or here-string given to a shell** (`bash`, `sh`, `zsh`, `dash`, `ksh`) with no script to run is its script, as it is the shell's input: `bash <<E` with `echo > x` in the body writes `x`, and stele saw nothing. The body is read as the string of `bash -c` is, in a shell of its own, from the folder the command runs in, charged to the budget of nested scripts (`results.nested`, each read counted 256 bytes more). With an unquoted delimiter bash expands the body first, and so does stele, as far as it knows the value: `$NAME`, `${NAME}`, `$1` and `$0` from the variables and arguments of the command, `\$`, `` \` `` and `\\` as the characters they stand for, a backslash and newline joined; `X=docs; bash <<E` with `echo > $X/f` writes `docs/f`. A body with a quoted delimiter (`<<'E'`, `<<"E"`, `<<\E`) is the script as written, and the shell's own variables are unknown in it, as in `bash -c`. **Asks** (`Result.Over`): a body with an unquoted delimiter that holds anything else that expands (`$(…)`, backticks, `$((…))`, `${X:-y}`, `$?`, `$@`, a variable stele does not know), since what the shell runs is not known; a body whose variables changed between the command and the end of the line (`X=a; bash <<E; X=b; true`); and `bash $F <<E`, where `$F` may be a script file or `-s`. A **here-string** (`bash <<< 'echo > x'`) is read the same way. The shell is found through the wrappers that start a program (`sudo bash`, `env A=1 bash`, `nohup`, `timeout 5 bash`, `command bash`, `env -C d bash`, which runs it in `d`), and `<<E bash` too. **What is not a script:** `bash script.sh <<E` and `bash -e script.sh <<E` (the body is the script's input), `bash -c '…' <<E` (the string is the script), `bash -c <<E`, `bash -n` and `-o noexec` (nothing runs), `--version` and `--help`, a heredoc that a later `<` or `<<<` replaced (`bash <<E < f`) or that is on another descriptor (`bash 3<<E`), and a shell that is not this machine's: `ssh host bash <<E`, `docker exec -i c bash <<E`, `kubectl exec`. **Options read:** `-s` (the words after it are `$1…`, with `--` or alone), `-e`, `-eu`, `-x`, `+e`, `-l`, `--norc`, `-o NAME`, `-O NAME`, `--rcfile FILE`, `-` and `--`. **`<<-`** strips the tabs of each line before the delimiter is compared, and of the body. A heredoc in the script is read by the shell that runs it. Only a command that may be a shell keeps its heredoc's text: one with a shell or a wrapper among its words, or no name yet (`<<E bash`); `cat <<EOF > file`, `python - <<EOF` and `git commit -F - <<EOF` keep what they had, with no more asking. **`install`** is read: `install s dst`, `-m MODE`, `-o`, `-g`, `-C`, `-p`, `-s`, `-v`, `-D` (with `-t` the folder is a `Create`; the leading folders of a file are not added), `-T` (the last operand is the file whatever it is), `-t DIR`, `-tDIR`, `-Dt DIR`, `--target-directory DIR`, `--target-directory=DIR` (a prefix of at least `--t`), several sources into a folder (`install a b c dir`, and a last operand that is a folder), and `-d`, whose operands are folders made. A file or a folder is a `Copy` or a `Create`, as `cp` and `mkdir` leave. **Asks:** `-b`, `--backup` and `-S`, which leave a backup under a name stele does not follow, and an option stele does not know, since where the operands start is not known. **`dd of=FILE`** is a `Copy` target (`if=`, `bs=`, `conv=` and the like are not), `of=/dev/null` and the other devices none, a variable in it an unknown target as for `>`, and a word that may be `of=` (`dd $ARGS`) asks. `cp`, `mv` and `ln` read `-T` and `--no-target-directory` (the last operand is the file: `cp -rT src exists` writes `exists`), and ask for an operand whose known value is options or several words (`OPTS='-t d'; cp $OPTS s d`, `F='a b'; cp $F c`, as `install` does); an option written with a value stele does not know is read as far as it is written (`-t$D`, `--target-directory=$D`: the folder is unknown, as before; `-m$MODE`: a mode; `-$U`, and `$A$U` with `A=-t`: letters not known, which ask), a quoted option (`cp "-t" d a`) is an option, and a known value of one word (`OPTS=-texists`) is read as written; an unknown `$NAME`, `${NAME}`, `$(…)` or backtick word is one operand, an unknown target as for `touch`, `rm` and `tee`, and does not ask (`for f in *.go; do cp $f out/; done`, `mv $tmp $out`, `cp $(ls *.go) out/`); they read `-t` as install does: `-tDIR`, a cluster ending in `t` (`cp -rt DIR a`), `--target-directory DIR` and `-S` attached, where only `-t DIR` was, and `cp -rt dir a b` took `b` as the destination. **A body's expansions that assign** run when the command runs, before the commands after it on the line: `X=1; : <<E` with `$((X=2))` in the body, then `echo > f$X`, wrote `f2` where stele wrote `f1`; `X=; : <<E` with `${X:=b}` wrote `gb`. `$((X=…))`, `$((X++))`, `$((X+=…))`, `${X=v}`, `${X:=v}`, `${a[i=1]}`, `${s:i=1}`, the indirect `${!N:=v}`, `$[X=2]` and a `${X:=v}` inside `$((…))` (also outside a heredoc: `: $(( ${X:=2} ))` makes `X` unknown) make the variable unknown from there, and ask: stele does not evaluate them. **A program expands its heredoc in its own process**, so `X=1; cat <<E` with `$((X=2))` in the body changes nothing and does not ask (`cat > f <<EOF` with `: ${PORT:=8080}` writes `f` as before); a builtin (`:`, `echo`, `read`), a function, a group, a compound and a name stele cannot read are the shell's, and ask. The text a shell reads keeps `$HOME` and `$PWD` with slashes on Windows, and a body with nothing to expand in it (no `$`, no backtick) is read even when a variable changed on the line (`bash <<EOF; rc=$?; echo $rc`). A `$(…)` or backtick in a body assigns in a subshell and changes nothing (`X=1; : <<E` with `$(X=2)`, then `echo > f$X` writes `f1`). A quoted delimiter expands nothing and asks nothing. **A group's or compound's heredoc** (`{ cat; } <<E`, and `if`, `for`, `while` and `case` with a redirection after `fi`, `done` or `esac`) is expanded where it begins, as a command's is when it runs: `X=a; { cat; } <<E; X=b; true` with `$(echo > $X/f)` in the body writes `a/f`, which stele gave as an unknown target and did not ask for (the body was read with `X` unknown). A variable, function or argument that changed since the group began (in the group, or after it on the line) now asks, as for a command's (D116); with nothing changed the body is read exactly (`X=a; { cat; } <<E` writes `a/f`). **Not done:** a shell fed by a pipe (`cat <<E | bash`, `echo '…' | bash`), a heredoc given to a function or a group that runs a shell, `$SHELL <<E` and other names stele cannot read, `bash < file`, a body assignment evaluated exactly (it asks), a group's heredoc read in the state where the group began when something changed since (it asks), and the name a backup of `install -b` is given. | #275 |
| D123 | **Amends D113 and D122.** Two bash cases gave a wrong target or a silent miss (#291). **A variable of the environment is read by the name bash has for it.** On Windows the OS lookup ignores case, so `$tmp` was `%TMP%`: `mv "$tmp" "$out"` removed the user's Temp folder with no ask. Git Bash compares names exactly, and MSYS2 imports the Windows environment upper-casing only the names its Cygwin runtime owns (`COMMONPROGRAMFILES`, `COMSPEC`, `PATH`, `PROGRAMFILES`, `SYSTEMDRIVE`, `SYSTEMROOT`, `TEMP`, `TMP`, `WINDIR` and `MSYSTEM`, checked by launching Git Bash with an exact environment: Windows' `Path`, `ProgramFiles`, `SystemRoot`, `windir` and `ComSpec` are `$PATH`, `$PROGRAMFILES`, `$SYSTEMROOT`, `$WINDIR` and `$COMSPEC` there, and `$ProgramFiles` is empty), and every other name keeps the case Windows gives it, `UserProfile` and `HOMEPATH` too (`$ProgramData` is set, `$PROGRAMDATA` is not). The view is built once a command from `os.Environ()`, with those names upper-cased and no other (bounded by the OS's environment); a name it does not hold is unknown, so a write through it asks. Checked against Git Bash 5.2 with `bash.exe -c` and `cmd /c set`; a name not in the list is unknown rather than guessed. On Linux and macOS nothing changes, and PowerShell's `$env:tmp` still ignores case, as it does on Windows. An empty or unset variable was not a bug: an unquoted one disappears, a quoted `""` is not resolved, and both count as an unknown target; the `../..` seen came from `$tmp` being the Temp folder, a parent of the test's folder. **`.` and `source` of the shell's input** (`. /dev/stdin <<E`, `source /dev/stdin <<E`, `. /dev/fd/0`, `. /proc/self/fd/0`, and a here-string) run the body in this shell, so it is read as an `eval` string is (D122 reads the body, `eval` runs it): its assignments, `cd` and functions carry on, with the unquoted-delimiter expansion of D122. It is read when the body is already read, that is when the command ends the line; after a `;`, `&&` or `\|\|`, with arguments (`$1` of the script), in a pipeline, in a loop whose body changes what the body expands, with a body stele cannot expand, from the terminal, and from `. <(…)` (a process substitution is not read) a body with a `return` (it ends the sourced file only) is the script stele cannot read it was: every variable but `HOME` is unknown after it, and a write through one asks. | #291 |
| D124 | **Amends D113 and D123.** On Windows, where HOME is not in the environment of the hook, `~`, `$HOME` and `cd` with no word were the `USERPROFILE` folder, and `$HOME` was unknown in the same command (#293). Git Bash makes HOME at start-up, and two programs do it: `bin\bash.exe`, the launcher on `PATH`, uses `HOMEDRIVE`+`HOMEPATH` when that is a folder that exists, else `USERPROFILE`, else leaves it to the runtime; `usr\bin\bash.exe`, the MSYS2 runtime, uses `HOMEDRIVE`+`HOMEPATH` as it is (a missing folder or a file too, names of exactly that case) when both are set, else `USERPROFILE`, else the account's folder, which `db_home: env windows cygwin desc` in `/etc/nsswitch.conf` takes from Windows (or AD) and the environment does not tell. Checked by launching both with an exact environment from a Go program (HOME unset; the pair at a folder, a missing folder, a file; `HOMEPATH` alone; `HOMEDRIVE` alone; a `HOMESHARE`; other cases of the names; a relative or forward-slash `HOMEPATH`). stele now follows the two and answers only where they agree: a pair at a folder that exists (one `stat`, once a command) is the home; `USERPROFILE` alone is the home; a pair at no folder with a `USERPROFILE`, `HOMEPATH` without `HOMEDRIVE`, a pair that is not a drive and a path with backslashes, a stat that fails but for not existing, `HOMESHARE` with only `USERPROFILE` to go by, no variable at all, a name in another case that only the launcher sees, and a `HOME` that is there but empty are unknown, so a write through `~` or `$HOME` asks. `~`, `$HOME` and `cd` agree, and a command, or a PowerShell command around it, that sets `USERPROFILE`, `HOMEDRIVE`, `HOMEPATH` or `HOMESHARE` makes them unknown as it set `USERPROFILE` before. PowerShell's `$HOME` and `~` are `USERPROFILE` and nothing else on Windows PowerShell 5.1 (checked with `powershell.exe -NoProfile -NonInteractive`: `HOME` and `HOMEDRIVE`+`HOMEPATH` are ignored, and with no `USERPROFILE` both are empty), as the hook read them. On Linux and macOS nothing changes. | #293 |
| D125 | **Amends D113, D116, D117 and D120.** Four bash cases were a silent miss or an ask for no reason (#277). **A `for` loop's variable** was unknown in the body, so `for f in a b; do touch $f; done` wrote nothing stele saw, and `for x in a b; do echo > "$x"; done`, `for f in a b c; do touch $f.txt; done` and `set -- a b; for x; do touch "$x"; done` were the same. `for v in LIST; do BODY; done` now gives the targets and the asks of BODY run once for each word of LIST, with that word in `v`: the body is read as it is reached with the first word, and at its `done` the text of the body is read again for each of the others, in the state the pass before left, as a function's body is at each call (D115), so what a pass assigns, its `cd` and its writes follow one another (`for i in 1 2; do for f in a b; do touch $i$f; done; done` writes `1a`, `1b`, `2a`, `2b`). The loop variable is set between the passes without noting a change to it, so a body that reads a variable and then changes it is stale as before, and asks if it wrote anything (D116: `n=0; for f in a b; do echo > f$n; n=$((n+1)); done` asks, as does the `while` counter, `n=0; while c; do echo > f$n; n=$((n+1)); done`, which is not unrolled). The words are the list as bash makes it: braces, known variables, `~`, a known function's or a `set --`'s arguments (`for x; do` and `for x in "$@"`, D120), an unquoted empty expansion being no word. A glob is matched as a writer's glob operand is (`results.glob`, within the same budgets): the matches, relative to the folder the command is in and as bash writes them; a pattern that matches nothing is the word as written, which bash gives the variable and which is then read as the same word is as an operand (Git Bash writes a `*` or `?` of a name under another name, D117); a pattern with a `.` or `..` part, on Windows an absolute one, one where `shopt`, `GLOBIGNORE`, `noglob` or `IFS` in effect (below) change the matching, or one past a budget is not enumerated. **When the words are not all known, the variable is unknown and a write through it is read as the same word is as an operand, no stricter and no looser**: `$(…)`, a variable stele does not know and a process substitution stay unknown, with no ask, as `touch $(git ls-files)` is (an unknown target is fine only when the hook asks, D113: the direct form is a silent miss of its own, not fixed here, and so are `gofmt -w` and `prettier --write`, which stele does not read as writers); a positional parameter it does not know (`for f in "$@"` in a function never called, or after a `shift` in a loop), a word bash splits (`L='a b'; for f in $L`) and a glob it cannot match ask as `touch "$@"`, `touch $L` and `touch *.go` do (the variable is marked, `askVar`, and its words are `word.param`). `while read`, `select`, `for ((…))` and `for X in …; { …; }` are as they were. The variable is not known once the loop ends, as every variable a loop sets is (a `break`, or a loop in a pipeline or the background, leaves it at another word), and a write through it after the loop asks, as does an EXIT trap that uses it and a later `for g in $f`. The passes read again are charged to `results.unrolled` (the bytes of the body and 32 for each pass), capped at maxReplay (256 KiB) as function bodies are, so nested loops and a function called many times are bounded by one budget; past it the passes not read ask. The textual rule that makes a command's arguments unknown when it has a loop and a `shift` or `set` (`loopShifts`) is kept, because a shift can be spelled in ways stele does not read (`builtin "sh"ift`, `$S`, `eval "shi""ft"`, `trap shift DEBUG`); one case is let off: a script with a single `for` loop whose text reads no positional parameter and runs no `eval`, `trap`, `alias`, `declare`, `source`, `builtin` or `command`, since its list is read once at its head (`set -- a b; for x; do touch "$x"; done`), and only while that loop is read once for each word: a list stele cannot read, `for ((…))`, a brace body or a budget spent make the arguments unknown from there. A variable assigned from a word that asks (`X=$f` after a `for f`) asks when written through. What this changes in the older tests: a body is read once for each word, so a loop's targets are those of every pass (`X=a; for i in 1 2; do echo > $X/f; X=b; done` writes `a/f` and `b/f`, and asks as before), a function defined in the body and called there is read at each pass, and a relative `cd` repeated by a loop (`for d in a b; do cd exists; done`) goes where the second `cd` takes it, as `cd exists; cd exists` does. **A `<( )` or `>( )` inside a brace group** (`touch {a,<(echo b)}`) was read as a word of its own: the targets were `{a,` and `}`. The substitution runs, as it does anywhere in a word, and the word is `/dev/fd/N`, which is no file; what it writes is read, and the alternatives around it are the files bash makes (`a`). **`sed -i.bak`** and its forms (`-ni.bak`, `-i{,.bak}`, `--in-place=.bak`, the suffix of the last `-i` or `--in-place` wins, `-i` alone, `-i ''` and the suffix `*` alone, which is the file's own name, leave none; a glob that matches nothing makes no backup) write FILE plus the suffix, a Create target, for each file, a glob's matches too; `perl -i.bak` and `-pi.bak` the same. A suffix with a `*` or a `/` is a template, as GNU sed makes it (checked with sed 4.9 in Git Bash): a suffix with no `*` has one put before it, each `*` is the name of the file as it was given on the command line, and what that makes is relative to the folder sed runs in, which must hold the folders in it (`sed -i'bk/*' s/a/b/ f` makes `bk/f`, `-i'bk_*'` `bk_f`, `-i'*.o*'` `f.of`; `-i'bk/*'` on `sub/g` makes `bk/sub/g`, not `sub/bk/g` or `bk/g`, and `-i'bk_*'` there needs a folder `bk_sub`). A file named with a folder, or a glob, with a template is not placed with certainty and asks; so does a `*` in perl's extension (perl names the copy by its own rule). **`IFS` made every glob a write target asks about**, from the first word to the last, whenever the command named it anywhere (`while IFS= read -r l; do …; done < list; touch *.go`, `echo "IFS"; touch *.go`): the old test was a flag set by the mention of the name. The check (`parser.globOpts`) now looks at IFS where the glob is read, as D120 follows it: a glob asks when IFS is set to anything but the default, or is not known, there (`IFS=:; touch *.go`, `IFS=; …`, after `unset IFS`, `read IFS`, an `IFS=` in a function that ran, a trap that sets it, and in a loop whose later pass sets it, which is stale, D116). One put back (`IFS= read -r l`, `(IFS=:)`, `$(IFS=:; …)`, a `local IFS`, a prefix assignment), one not run yet (`touch *.go; IFS=:`), and the mention of the name do not. What stele cannot follow still asks, as it did: a sourced script, a name an expansion builds, a dynamic trap, `BASH_ENV`, `shopt`, `GLOBIGNORE`, `SHELLOPTS`, `BASHOPTS` and `noglob` (`results.globDyn`, `results.ifsEnv`, `results.globOpt`). Checked against Git Bash 5.2.37 (`for`, `<( )` in braces) and GNU sed 4.9. | #277 |
| D126 | **Amends D71 ("none can be switched off") and ADR-0011 (ADR-0023).** A git source takes an optional `exclude`: the ids of shared rules this project does not follow, lower-case canonical UUIDs, at most 1000. A duplicate or a non-UUID item is an error at `stele compile`, `stele check` and `stele init`, naming the item. Only an id the guidelines repository's own `stele.lock` supplies (D72) can be excluded; an item naming an id only this project's `stele.lock` holds for that source is an error that says why. The git source drops the excluded rules after supplying ids and before `compile` assigns ids and builds the index, so they are in no index, generated rules file, hook, check or `stele rules`, and their lock entries go. An id that matches no rule at the pinned commit is a warning (`stele compile`, `stele check`, `stele init`, `stele status`), never an error. `exclude` does not move the pin's commit or change the pin's match (`repo`, `ref`, `path`; D72), but the pin records a digest of the sorted `exclude`: changing it rewrites `stele.lock`, makes the index stale, and `stele check` reports `stele.lock` out of date until `stele compile` is run and committed. An id with no id from the guidelines' lock is refused as minted only when this project's lock holds it and a rule with no supplied id, with that entry's body or position, is still in the file. `stele status --format json` gives each git source's `excluded` count. In `schema/stele.v1.json` and the decoded config together (D88). A stele without it refuses the key as an unknown one. The source stays pure and off the hook's path (D45, D71). | #298 |
| D127 | **Amends D113, D120 and D125.** Three bash gaps (#296). **In-place formatters are writers.** A table, like sed and perl, in `bash_format.go`: `gofmt`, `goimports`, `gofumpt` (`-w`, even with `-d` or `-l`), `shfmt -w`, `prettier --write`/`-w`, `black`, `isort`, `ruff format`, `ruff check --fix`/`--fix-only`/`--add-noqa`, `eslint --fix`, `rustfmt`, `cargo fmt`, `clang-format -i`, `terraform fmt` and `tofu fmt`, `stylua`, `autopep8 -i`, `yapf -i`, `go fmt`, `go fix` and `npm pkg set`. Those that write by default stop at `--check`, `--diff`, `-check`, `-n` and the like; a `-` operand (stdin) and black's `-c CODE` write no file; a flag that takes a value (`--line-length 88`) is not taken for an operand. Runners are seen through (`npx`, `bunx`, `pnpm` and `bun` (`exec`, `dlx`, `pnpm pkg` or the tool's name, `bun run`), `yarn`, `npm exec`, `uvx`, `pipx run`, `uv run`, `poetry`/`pdm`/`hatch`/`rye`/`pipenv run`, `python -m`), their options with the values they take, and a version after the tool's name is dropped (`prettier@3`, `black==24.1.0`, `@scope/name@1`). A runner that moves to another folder places what is written there (`pnpm -C sub`, `uv run --directory sub`, `yarn --cwd sub`, `poetry -C sub`), or asks when stele cannot say which folder it is (`pnpm --filter`, `-r`, `-w`, `yarn workspace`, `npx --prefix`, `-w`, `npm -C`); `npx -c` and `npm exec -c` ask when the line may write with a formatter. `npm exec` and yarn (`exec`, `run`, the tool's name) drop the first `--` after the tool's name, so the flags after it are the tool's; `npx`, `pnpm`, `bunx` and `yarn dlx` hand it on, and what follows names files. yarn 2 and later hand it on too, which the command does not say, so yarn is read as the one that writes. A negated operand of prettier (`"!src/gen/**"`) writes nothing. Under `xargs` a formatter that writes asks, as its files come from the input. `go fmt -C` asks, as its packages are another folder's. On Windows a `\` in an operand separates folders. The kind is `ToolInPlace`; a **folder** operand, or none for a tool whose default is the current folder (`gofmt -w .`, `black .`, `cargo fmt`), is the target, and every rule whose scope can reach a file under it applies to it (`scope.AppliesUnder`, which errs towards the rule and drops a folder only when an exclusion takes all below it), so the hook shows them as for a file; with `--remind=off` the note says to run `stele check`, which takes no folder. `rustfmt FILE` is that file. Go package patterns (`./...`) become their folder, an import path asks. PowerShell native commands take the same table. **Parameter operators** on a known value with a literal or glob pattern (`*`, `?`, `[…]`) are evaluated, bounded: `${v%p}`, `${v%%p}`, `${v#p}`, `${v##p}`, `${v/p/r}`, `${v//p/r}`, `${v/#p/r}`, `${v/%p/r}`, `${v:o}`, `${v:o:l}`, `${v^}`, `${v^^}`, `${v,}`, `${v,,}`, `${v~}`, `${v~~}`, `${#v}` (on Windows not of an environment variable, whose value Git Bash may convert), so `for f in *.go; do mv "$f" "${f%.go}.txt"; done` is exact. A dynamic pattern, an extglob, a non-ASCII value, an octal, hex or expression offset, a negative offset past the start, a replacement with an unquoted `&` or `\&`, a negated set that begins with `]` and a quoted single quote inside a double-quoted pattern stay unknown. The work is bounded across a command, the search for the `}` that ends a `${` with quotes in it included, and a command that spends it asks. `$(pwd)` and `$(pwd -L)` are read as `$PWD` is, when the folder is known and nothing may have redefined `pwd` or set `PWD`. **A value from `$(…)`, `read` or `mapfile` that is a writer's operand asks** (`touch $(git ls-files)`, `read x; touch $x`, `for f in $(git ls-files); do gofmt -w "$f"; done`, `rm $(cat list)`), also through an operator stele cannot work out on it (`while read -r f; do mv "$f" "${f%.go}.txt"; done`, `${a[1]}` after `read -a a`), and through `printf -v`, `+=` and the word of `${X:-$(cmd)}` or `${X:=$(cmd)}`: the target cannot be named, and D113 says an unnamed target asks. Only an assignment that surely runs and replaces the value ends this: one in a branch, a loop, after `&&` or `||`, in a pipeline or a subshell, or with `+=`, does not. The ask has its own reason (write the name out), apart from that of a command too large to read. Only a known writer's operand and a redirection ask; `go test $(go list ./...)`, `echo $(date)`, `git commit -m "$(cat msg)"`, `cd $(git rev-parse --show-toplevel)` do not. These do not ask even as an operand: `date`, `nproc`, `whoami`, `hostname`, `uname`, `id`, `mktemp` in the temporary folder (no template, one under `/tmp`, or a name with `-t` or `--tmpdir`; `-d`, `-q`, `-u`, `--suffix`), not one with a template elsewhere, `seq` of numbers (`-w` too), `git describe`, `git rev-list --count`, `git rev-parse` of `HEAD` (with `--short`, `--abbrev-ref`, `--verify`, `-q`), and `$(dirname X)` and `$(basename X [suffix])` of a known value, which are computed. Measured on 66 everyday agent commands (`bash_over_corpus_test.go`): 1 ask before, 13 after; the 53 other commands do not ask, and the 13 write a file nobody can name. Gaps, as they ask nothing: `cargo fmt --all` reports the current folder (a workspace root above it is not seen); `prettier` on a folder may rewrite stele's own files; `npm run`, `make fmt` and a config with `fix = true` hide the formatter; a dynamic word in option position may hide `-w`; the modules `rustfmt` also rewrites (those a file declares with `mod`) are not seen: stele does not read the source, and taking the folder showed rules for every other file in it on each single-file run, while `cargo fmt` still is the folder; `$(git rev-parse --show-toplevel)`, `` `pwd` `` and `$(cd dir && pwd)` are not computed in a write path, so a write through them asks; arrays (`a=($(ls)); touch "${a[@]}"`) are not followed and do not ask; PowerShell command substitution is not changed. Checked against Git Bash 5.2.37 (the parameter forms) and each tool's help or documentation (gofmt and terraform run locally). | #296 |
| D128 | **Amends D113, D120, D125 and D127.** Bash writes stele missed without asking (#297). The target is named when the value is knowable, else it asks. **Dynamic words in option position:** `sed -i$S` or `-i.$(date +%s)`, and `perl` the same, are still `-i`: the file is written, and the unknown backup asks. **`for ((…))`** whose header is one variable set to a number, compared with a number, a variable or an array's size and stepped by a number, is unrolled as a list loop is (D125), up to 256 values; a body that changes the variable or the bound asks when it wrote something; with another header the variables it assigns are lost. **Commands inside `${…}`** (`$(…)`, backticks, `<(…)`, `>(…)`, in a default, a pattern, a replacement or a subscript) are read, unless the variable is known to take no word, which then gives its value. Once a `${…}` that holds a command does not close, later ones are not walked and ask. **Redirections of a compound** (`}`, `fi`, `done`, `esac`) are read with the variables and arguments it began with. **A compound in a pipeline** is a subshell: what it set is undone, unless the line or `BASHOPTS` names `lastpipe`. **Indexed arrays** are followed: `(…)`, `+=`, `A[i]=`, `declare -a`, `"${A[@]}"`, `"${A[*]}"`, `${A[N]}`, `${#A[@]}`, `${!A[@]}`, `local`, split and globbed as bash does, up to 256 elements and charged to the expansion budget. An array is **lost**, and a write through it asks, when it is filled by a command or input (D127), set where the assignment may not run, past a bound, or takes a form not modelled (associative arrays, namerefs, slices, operators, `${A[i]:=…}`, holes, spaces in an assigned subscript), or is lost to `source` or an unread `eval`. It stays lost when `A=x` replaces its first element, until `A=(…)` or `unset A`. A `for ((…))` number with a leading zero is octal and its header is not unrolled. A function a piped compound defines and does not call asks, and its targets are not taken as those of a function called elsewhere. **`source <(echo WORD…)`** of plain words is read as `eval` is; another `echo` or `printf` there asks; other commands stay an unread script. **`getopts`** marks `OPTARG` as input, so a write through it asks. The work is bounded, and a command that spends a budget asks. Measured on 97 everyday commands (`bash_over_corpus_test.go`, 31 added): 13 asked before and 16 after, the 3 being new commands that write a file nobody can name (an array from `$(git ls-files)`, a C-style loop up to an unknown `n`, `sed -i.$(date +%s)`), all silent before. Gaps, which ask nothing: substitutions inside `((…))`, `$((…))` and a `for ((…))` header are not read; a target built with `$((…))` is unknown; a variable set in a loop's body is unknown after it, as before; a dynamic word that may hide `-i` itself (`sed "$OPT"`); `bash <(…)`; a write through an array after `unset A`; a list loop with braces for its body (`for x in …; { …; }`) is read once. Checked against Git Bash 5.2.37. | #297 |
| D129 | **Amends D113, D122, D123 and D128.** A script a shell takes from a pipe or a file was never read: no target and no ask (#290, and point 6 of #305). **Read**, as D122 reads a heredoc, in a shell of its own, when stele knows the text: what `echo` writes (`-n`, `-e`, `-E`), what `printf` writes with `%s`, `%%` and the escapes `\n`, `\t`, `\r`, `\\`, `\"`, `\'` (`-e` without the last two), and a heredoc or here-string passed on by `cat`, `cat -` and `tee`, into a pipe (`\|`, `\|&`), a `<(…)` read by `<` or as the script (`bash <(echo …)`), or `bash /dev/stdin`; `bash -c "$(cat <<E … E)"` with a quoted delimiter or nothing to expand; and `$SHELL` and `$BASH` as a shell. **Asks** (`Result.Over`), a shell with no script to run whose input is anything else: a pipe after another command (`curl … \| bash`), a file or descriptor, an `echo` redirected, redefined, under `xpg_echo` or with an escape not rendered; a `-c` string that is only a command's output; a command named by a word stele cannot read, with no operand, fed by its own pipe, file or heredoc; and `source /dev/stdin` so fed. A compound after `\|`, a function called, `eval`, `bash -c` and `>(…)` pass their input to what they run, and which command reads it is not followed: a shell in them asks, as does one in a compound or function whose redirection, read after it, is a heredoc, here-string or file (`{ bash; } <<E`, `done < f`). **Not a script:** `bash script.sh`, a dynamic script path with a `/` or ending `.sh` (`"$DIR/run.sh"`), `bash -c`, `-n`, `-o noexec`, `--version`, `--help`, `< /dev/null`, `<&-`, `ssh host bash`, `docker exec … sh`, and other interpreters (`\| python`). The work is bounded by D122's budget of nested scripts and by `maxCommand` for what `printf` renders. Measured on 132 everyday commands (`bash_over_corpus_test.go`, 35 added): 16 asked before and 22 after, the 6 being new commands that run a script nobody can read (`curl … \| bash`, `bash <(curl …)`), all silent before. Gaps, which ask nothing: `su`, `sudo -s`, `sudo -i`, `busybox sh`, `ash`, shells run by `doas`, `flock` or `chroot`, `exec < f` before a shell, and `source <(…)` of another command. Checked against Git Bash 5.2.37. | #290 |

Already argued in the design doc's prose but never recorded in the design doc's §9.1. Recorded here:

| # | Decision | Where argued |
| :-- | :-- | :-- |
| D33 | **Team milestone, not v1 (D58).** The `O-INPUTS` v1 set is brief plus target path. | §4.3, closing paragraph |
| D34 | **Team milestone, not v1 (D58).** The matcher sees the full corpus, unfiltered. | §5, `O-CORPUS` |
| D35 | **Team milestone, not v1 (D58).** `O-COST` is not stele's cost in v1. The subagent runs on the parent's model and auth; stele's own work is a file read and a parse. | consequence of D12 |

**D8 stands unamended, and an earlier draft of this spec was wrong about it.** That
draft had compile stamp `id:` lines into `stele.md`, and narrowed D8 to permit it
on the grounds that a deterministic edit from the binary is not the hazard D8
describes. The narrowing has been withdrawn from `stele-design-doc.md`. Identity
lives in `stele.lock` instead — a file stele owns outright — which needs no
exception to D8 and keeps the source file untouched.

---

## 10. Corrections applied to `stele-design-doc.md`

The audit that produced this spec found three contradictions in the source
document. All three are now fixed there. Recorded here so the reasoning survives.

**`O-ENTRY` was listed as gating the architecture, but §6 had already resolved
half of it.** `O-METADATA` states outright that "the question is no longer whether
to allow authoring." The fix separates the halves: *both authored and derived
metadata can be present* is now D36, and what remains open — whether the derived
floor is good enough to be the default — is empirical, so it moved to the design
doc's §9.2 settle-with-data tier. It was never a gate, because the architecture carries both
regardless of the answer.

**D7 as written forbade an option the document itself listed.** "stele never calls
a model" was recorded as a global decision but argued only for compile, which made
the `O-SPAWN` shell-out candidate a violation on paper. D7 now reads *stele never
holds model credentials and never picks a provider; it borrows the agent the user
is already running* — which covers compile on the cold path and the matcher on the
hot path, and forbids neither candidate.

**§2 and `O-CTX-RES` disagreed.** "The hot path only ever selects — it never
processes, derives, or reorganizes" was contradicted by computing extracts at call
time, which §4.3 favours. §2 now states the invariant that was actually meant:
the hot path never touches the *corpus* except to select from it, small
deterministic work on the current task's own files is allowed, and model-assisted
or persistent work is not.

Two consequential passages were stale as a result and were also updated: §1's
claim that the entry question is unsettled, and `O-ENTRY`'s prediction that
"because we cannot require [a format], all six stay open" — v1 took exactly that
route, and the six duly collapsed. They are deferred behind an authoring
requirement, not answered in general.

---

## 11. Out of scope for v1

Extracting rules from guideline prose, or inferring structure from `CLAUDE.md`,
`AGENTS.md` or `.cursor/rules` — post-v1, paid (ADR-0002) ·
sources other than `stele.md`, the `git` source (D71) and external sources (D78), and checkers other
than `regex` and external checkers (D78) — the slots ship in v1, more plugins come after · paid plugins · LLM-judged checks ·
checking changed lines only · exit-time verification (design doc §8.1) · the
read ledger and situated context (`O-CTX-SOURCE`, `O-CTX-RES`) · acting on log
signals (`O-LOGSIG`) · ranking by past selection (`O-ENTRENCH`) · corpus-wide
reorganization (`O-REORG`) · team log aggregation (`O-LOG-LOC`) · agents beyond
Claude Code · blocking a turn on a compliance failure · the dashboard, and any
sink implementation — v1 ships the formats and the slot (ADR-0003), not a
destination.

**Now in scope, and an earlier draft had it here:** rules checked by running a
tool. That is what checkers are (§8). It is still not part of the hot path: a
checker runs in CI, never while the agent works.

---

## 12. Known weaknesses

**The matcher prompt sits in a file the agent can edit.**
`.claude/agents/stele-matcher.md` is written by `init` and is editable by the thing
it governs. This is the hazard §6 names about `O-COMPILE-PKG`, accepted here
because it buys a much shorter `request` response and a prompt that can be tuned
without a release. It should be stated in the README, not discovered.

**Portability was spent on `O-SPAWN`.** Parent-dispatch needs a subagent facility,
an agent that obeys an instruction returned from a tool, and subagent access to
stele. §4.4 calls tools "the portable half"; D12 spends some of that. The
compensation is D35 — the matcher costs stele nothing, because it runs on the
parent's model.

**Three cooperation points instead of one.** After the hook blocks, the agent must
call `request`, dispatch the subagent, and call `fetch`. §4.2 exists to make the
tool path trustworthy, and D12 gives the agent three places to wander off instead
of one. The hook staying armed until `fetch` is what contains this: wandering off
means the write stays blocked, so the failure is loud rather than silent.

**Position matching is a guess, and it can be wrong.** Reconciliation matches by
hash first, which is exact. The leftovers are matched by position, which is an
inference. Reword and reorder the same rule in one edit and it can pair the wrong
two. Compile reports every id assigned by position rather than hash, so the guess
is visible in the diff — but it is still a guess, and a bad one silently transfers
a rule's log history to a different rule.

**`stele.lock` conflicts on merge.** Two people adding rules on separate branches
produce conflicting entries. Same as any lockfile. Resolvable by hand or by
re-running compile, but it is friction the stamping design did not have.

**The id identifies the slot, not the meaning.** An id survives any edit to the
body, including one that replaces it with something unrelated. The log history
then attaches to a rule that no longer means what it meant. The drift report is
the mitigation, not a fix. This is the *opposite* failure to a content hash: that
was over-sensitive, treating every reword as a new rule; this is under-sensitive,
treating every rewrite as the same one. Under-sensitive is the better failure,
because it is visible in a report and the other was silent.

**Opaque ids need excerpts everywhere.** A UUID cannot be read. Every human-facing
output — the drift report, any log summary, any future `stele doctor` — must print
a text excerpt beside the id or it is unusable. This is a standing requirement on
every report stele ever writes, not a one-off, and it is the price paid for the
UUID over a readable slug.

**The `regex` checker is a blunt instrument.** It matches text, not code. It
fires inside comments and strings and misses anything split across names. It is
in v1 because it is free, has no dependencies, and covers the rules that really
are textual — secrets, banned imports, banned calls. Anything subtler belongs in
a checker plugin.

**Bash is read, not watched (D61).** The hook reads a Bash command for the files
it writes; it does not run it or look at the disk after. Scripts, generators,
`xargs`, `find -exec`, `$VAR` targets it cannot resolve, brace expansion and
background jobs that `cd` elsewhere are not seen, nor are writes into files only
unscoped rules cover, which a log usually is. A command it stops goes through
the second time, unchecked. NotebookEdit is not hooked.

**The key is a file the user's programs can read (D96).** The signature
protects against files made on another machine or in another repository,
committed or copied. A program running as the user, the agent included, can
read the key and sign log lines, an index or session state of its own. The hook
asks before a write to the key; it sees no read.

**A plugin is per machine, but `stele.json` is shared.** Listing a checker in
`stele.json` makes `stele check` fail for every teammate who has not installed
it. That is deliberate (§8), and the error says what to install, but it is still
friction a built-in does not have.

---

## 13. Open, to settle with data

Everything here is a placeholder until the logs say otherwise. Shipping §7 first
is the point.

| ID | Placeholder | What would change it |
| :-- | :-- | :-- |
| `O-BUDGET` | Cap of 10 rules | Selection sizes in the logs |
| `O-COST` | Assumed negligible | Measured turn latency |
| `O-REARM` | New-directory signal | Re-arm frequency vs. whether the second selection differed |
| D39 | **Team milestone, not v1 (D58).** Circuit breaker at 3 blocks | How often it trips, and whether real failures are caught sooner |
| `O-CORPUS` | Full corpus | The corpus size where match quality falls off |
| `O-LOG-VOLUME` | `stele stats` judges nothing below 30 turns, and gives no fix rate below 10 broken writes (D70). Nothing acts on the logs | Whether stats' verdicts at those counts match what a developer sees |
| `O-BASH-DIFF` | Bash writes found by reading the command (D61) | Claude Code's `bashEditDiff`, listing the files a Bash command changed, leaving beta and being recorded outside auto mode |

One cheap piece of evidence is unassigned and worth gathering before v2 reopens
`O-ENTRY`: **count how many real repositories already carry `.cursor/rules` or
`.mdc` files.** The design doc raises this as testing its own premise. A few hours
against the GitHub search API settles with evidence what §6 currently settles with
argument.
