# Switching off a shared rule in one project

* Status: accepted
* Date: 2026-12-21
* Amends: ADR-0011 ("A shared rule cannot be switched off or overridden in
  this version"); spec D71 ("none can be switched off")

## Context and Problem Statement

A project that reads shared rules through the `git` source (ADR-0011) takes
every rule in the shared file. When one of them does not fit one project (a
legacy service, a generated folder, a rule the team has agreed to break for
now), the only ways out are to stop reading the shared file or to fork it.
Both lose every other shared rule's updates (#298).

## Considered Options

* **Fork or stop reading the shared file.** What there is today; loses the
  updates.
* **Override a shared rule's text or scope in the project.** A second
  mechanism with its own precedence, merge and drift problems. Out of scope.
* **Exclude by tag or by glob.** Needs tags the shared file may not have, and
  switches off rules nobody named. Out of scope.
* **`exclude`: the ids of the shared rules the project does not follow**,
  in the git source's `config` in `stele.json`.

## Decision Outcome

Chosen option: "`exclude`", because the choice belongs to the project and is
reviewed with its code: the diff that switches a rule off shows who did it
and when, in the project's own history, and the shared file stays one file
for every project.

```json
{"sources": [{"name": "git", "config": {
  "repo": "https://github.com/acme/guidelines.git",
  "path": "stele.md",
  "exclude": ["7f5c821c-68f4-405b-a61a-bc2adf417095"]
}}]}
```

**The list.** Each item is a rule id as stele writes it, a lower-case
canonical UUID. At most 1000 items. A duplicate, or an item that is not a
UUID, is an error at `stele compile`, `stele check` and `stele init`
(`stele status` reports it), and the message names the item.

**Only ids the guidelines supply.** An id can be excluded only when the
guidelines repository's own `stele.lock` supplies it (D72): it is then the
same in every project and stays with the rule when its text changes. A shared
rule without a supplied id gets its id in the project's `stele.lock`;
dropping it would drop that lock entry, and including it again would mint a
new id, which breaks the `exclude` item that named it and splits the rule's
history. So an item naming an id that only the project's `stele.lock` holds
for that source is an error, and the message says why and what to do (have
the guidelines' owner run `stele compile` there and commit its
`stele.lock`, then `stele compile --update`).

**Where the filter is.** The git source drops the excluded rules from the
rules it has read and given supplied ids to, before they leave `ReadPinned`.
`compile` therefore never sees them: they get no id, no lock entry (an
existing entry is dropped as any entry of a rule that is gone), no index
entry, no line in `.claude/rules/stele-rules.md` or the `AGENTS.md` section,
and the hook, `stele check` and `stele rules` read them from nowhere. The
other rules keep their `Position`, so their lock entries still match. When
the rule is included again the guidelines' lock gives it the same id.

**Unmatched ids are a warning.** An item that matches no rule of that source
at the pinned commit (the rule may have been removed upstream) is never an
error, so it cannot break CI. `stele compile`, `stele check` and `stele init`
print it; `stele status` lists it among its notes. To do so `stele status`
without `--offline` reads the pinned commit of a git source that has
`exclude`, and fetches it when this machine's cache lacks it; if it cannot,
it says so in a note. `--offline` reads no commit.

**What is minted.** An id is refused as minted here only when this project's
`stele.lock` holds it for that source and a rule with no supplied id and the
same body, or else the same position, is still in the shared file (as
`stele compile` matches an entry to a reworded rule). An id whose rule was removed upstream
(even if it was supplied once and still has a lock entry) is a warning.

**The pin's commit does not move.** The pin still matches on `repo`, `ref`
and `path` only (D72): changing `exclude` does not resolve the ref again, and
the commit stays. But the pin also records a short digest of the sorted
`exclude` (`"exclude"` in the pin, absent when the list is empty), and the
source's fingerprint is the commit and that digest. So after `exclude`
changes, this machine's index is stale (`stele status` says so, `stele check`
says `stele.lock` is out of date until `stele compile` is run and committed),
and a pull that changes `exclude` is handled as a pull that moved a pin: the
hook, which never reads the git source, leaves `stele.lock` and the generated
files as they are, and the new `exclude` applies at the next `stele compile`
or `stele init`. The same ids in another order are the same digest.

**Status.** `stele status --format json` gives each git source an `excluded`
count: the items in its `exclude`. Other sources have none.

**Schema.** `exclude` is in `schema/stele.v1.json` and in the decoded config
in the same change (D88).

**Still pure, still off the hook's path.** Exclusion is a filter on rules the
source already read, inside `internal/source/gitrepo`; it starts nothing and
reads nothing more (D45, D71).

**An older stele refuses the key.** A git source's `config` is decoded
strictly, so a stele without this feature stops at `compile`, `check` and
`init` with "unknown key". That is intended: an older stele that silently
ignored `exclude` would enforce a rule the project switched off. A project
that uses `exclude` needs every teammate and its CI on the first stele that
accepts it, or later; the release notes of that release say so.

### Positive Consequences

* One project can leave one shared rule without forking the shared file or
  losing its updates.
* The decision is in `stele.json`, committed and reviewed.
* A stale item cannot break CI; an older stele cannot enforce the rule by
  mistake.

### Negative Consequences

* A shared rule can be excluded only once the guidelines' `stele.lock`
  supplies its id.
* A project's rules file no longer shows the shared file whole: a reviewer
  has to read `exclude` to know what is off.
* Every teammate and CI must be on a stele that knows `exclude`.
