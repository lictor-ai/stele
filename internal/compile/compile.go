// Package compile is the one place that turns sources into an index.
//
// Compiling reads every source, reconciles the rules against stele.lock, and
// builds the index. Plan does all of that and writes nothing, which is what
// stele check needs. Apply writes the lock, the index, and the files
// generated from the index for an agent to load. EnsureFresh is the quick
// check a coding session makes: built-in sources only (D45), and only those
// whose fingerprint changed. A pinned source (D72) is read with the pins of
// stele.lock, and the pins it returns are saved there.
package compile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/lictor-ai/stele/internal/index"
	"github.com/lictor-ai/stele/internal/lock"
	"github.com/lictor-ai/stele/internal/safefile"
	"github.com/lictor-ai/stele/internal/sign"
	"github.com/lictor-ai/stele/internal/source"
)

// Result is a planned compile.
type Result struct {
	Index  index.Index
	Lock   lock.File
	Report lock.Report
	// LockChanged says the planned lock differs from stele.lock on disk. For
	// stele check that means the lock is out of date.
	LockChanged bool
	// IndexChanged says the planned index differs from the one on disk, or
	// there is no usable index.
	IndexChanged bool
	// Files are the generated files, in the order they were asked for.
	Files []File
}

// Generated is a file compile writes from the index for an agent to load,
// such as the rules file an agent loads (#68). compile knows its path and its
// bytes, never its format.
type Generated struct {
	Path   string // relative to the root, slash-separated
	Render func(index.Index) []byte
	// Owned reports whether a file found at Path is one compile wrote. One
	// that is not is never overwritten. nil: any file is.
	Owned func(disk []byte) bool
	// Same reports whether the file on disk is up to date with want. nil:
	// the same text, line ends and a byte order mark aside.
	Same func(disk, want []byte) bool
	// Splice, when set, puts what Render gave into the file on disk, nil
	// when there is none, for a file compile writes only a part of, and says
	// whether it may (ok); Owned is then not used. Same compares the file
	// spliced.
	Splice func(disk, rendered []byte) (out []byte, ok bool)
}

// File is a generated file as planned.
type File struct {
	Path string
	Data []byte
	// Changed says the file on disk is out of date, or missing.
	Changed bool
	// Foreign says something compile did not write is at Path: a file
	// Owned rejects, or anything it cannot read as one. It is left alone.
	Foreign bool
}

// GeneratedError is a generated file that could not be written. Apply
// returns it after the lock and the index are saved, so the rules still
// apply: only the file an agent loads is out of date.
type GeneratedError struct {
	Path string
	Err  error
}

func (e *GeneratedError) Error() string { return fmt.Sprintf("writing %s: %v", e.Path, e.Err) }
func (e *GeneratedError) Unwrap() error { return e.Err }

// maxGenerated caps a read of a generated file to compare it.
const maxGenerated = 16 << 20

const (
	// lockName serialises compiles: stele compile, and EnsureFresh in each
	// stele mcp. Without it two of them can each mint an id for the same new
	// rule and leave stele.lock and the index disagreeing.
	lockName = "compile.lock"
	// lockWait is how long a compile waits for another, for each one in
	// turn (safefile.LockInTurn). Only the lock and the index are written
	// under it, and only built-in sources read, so it is short.
	lockWait = 5 * time.Second
	// hookLockTotal caps EnsureFresh's wait for the lock over every holder
	// in turn: 5 s, the bound the hook always had. EnsureFresh runs in
	// stele hook, which the agent adapters install with a timeout of 10 s
	// (internal/adapter/claudecode, codex), and after the lock the hook
	// still rebuilds, updates its session and runs the check; past 10 s
	// the agent kills it and the write goes through unchecked. A lock
	// still busy after 5 s is an error, and block_on_error decides.
	hookLockTotal = lockWait
	// compileLockTotal caps stele compile's wait over every holder: as long
	// as a lock may be held before it counts as left by a crash.
	compileLockTotal = lockStale
	// lockStale is the age past which the lock was left by a crash.
	lockStale = 30 * time.Second
)

// Plan reads every source and writes nothing. It holds no key, so it trusts
// no index on disk and IndexChanged is always true: stele check, its caller,
// never serves the index and never writes, so it needs neither.
func Plan(ctx context.Context, root string, srcs []source.Source, gens []Generated, newID func() string) (Result, error) {
	rules, fps, pins, err := readAll(ctx, root, srcs)
	if err != nil {
		return Result{}, err
	}
	return plan(root, rules, fps, pins, gens, newID, nil, nil)
}

// PlanLocal is Plan for stele stats, which starts no process (D70): it reads
// the builtins and carries every other source's rules over from the index,
// as EnsureFresh does, and writes nothing. With no index it plans from the
// builtins alone, and keeps the lock entries and pins of the rest.
func PlanLocal(ctx context.Context, root string, builtins []source.Source, gens []Generated, newID func() string, key sign.Key) (Result, error) {
	cur, err := index.Load(root, key)
	ok := err == nil
	if err != nil && !errors.Is(err, index.ErrNoIndex) {
		return Result{}, err
	}
	stale := make(map[string]bool, len(builtins))
	for _, b := range builtins {
		stale[b.Name()] = true
	}
	return rebuild(ctx, root, cur, ok, stale, builtins, gens, newID, key)
}

// Compile is stele compile: it reads every source, then plans and applies
// under the compile lock, so a concurrent EnsureFresh never interleaves its
// writes with these.
func Compile(ctx context.Context, root string, srcs []source.Source, gens []Generated, newID func() string, key sign.Key) (Result, error) {
	rules, fps, pins, err := readAll(ctx, root, srcs)
	if err != nil {
		return Result{}, err
	}
	unlock, err := lockCompile(root, lockWait, compileLockTotal)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	r, err := plan(root, rules, fps, pins, gens, newID, nil, key)
	if err != nil {
		return Result{}, err
	}
	return r, Apply(root, r, key)
}

// Apply writes what changed: the lock, then the index, then the generated
// files. The index holds ids from the lock, so writing the lock first means a
// crash between the two leaves an index that the next compile rebuilds, never
// a lost id; the generated files come from the index. A caller that plans and
// applies should hold the compile lock across both, as Compile and
// EnsureFresh do.
func Apply(root string, r Result, key sign.Key) error {
	if r.LockChanged {
		if err := lock.Save(root, r.Lock); err != nil {
			return err
		}
	}
	if r.IndexChanged {
		if err := index.Save(root, r.Index, key); err != nil {
			return err
		}
	}
	return writeGenerated(root, r.Files, safefile.Replace)
}

// writeGenerated writes the files that changed, through replace. Every
// directory on the way must be a plain one: a clone can commit a link there,
// and stele would then write outside the repository.
func writeGenerated(root string, files []File, replace func(string, []byte) error) error {
	for _, f := range files {
		if !f.Changed || f.Foreign {
			continue
		}
		parts := strings.Split(f.Path, "/")
		dir := root
		for _, p := range parts[:len(parts)-1] {
			dir = filepath.Join(dir, p)
			if err := safefile.Dir(dir); err != nil {
				return &GeneratedError{f.Path, err}
			}
		}
		if err := replace(filepath.Join(root, filepath.FromSlash(f.Path)), f.Data); err != nil {
			return &GeneratedError{f.Path, err}
		}
	}
	return nil
}

// generate renders each generated file from idx and compares it with the
// one on disk. When l, the lock that goes with idx, pins a source idx was
// not built from at that commit, or holds rules of a source idx was not
// built from, idx lacks that source's rules, so no file is changed: the
// committed one holds them (D71, D81). That is the hook's index before the
// first stele compile on a machine, or after a pull that moved a pin.
func generate(root string, idx index.Index, l lock.File, gens []Generated) []File {
	partial := len(unreadPins(idx.Sources, l.Sources)) > 0 || lacks(idx, l.Rules)
	files := make([]File, len(gens))
	for i, g := range gens {
		data := g.Render(idx)
		f := File{Path: g.Path, Data: data}
		disk, err := safefile.ReadRegular(filepath.Join(root, filepath.FromSlash(g.Path)), maxGenerated)
		if g.Splice != nil && (err == nil || errors.Is(err, fs.ErrNotExist)) {
			if err != nil {
				disk = nil // missing: its part is spliced into nothing
			}
			f.Data, f.Foreign = spliced(g, disk, data)
			f.Changed = !f.Foreign && !sameFile(g, disk, f.Data) && !partial
			files[i] = f
			continue
		}
		switch {
		case errors.Is(err, fs.ErrNotExist):
			f.Changed = true
		case err != nil, g.Owned != nil && !g.Owned(disk):
			// A link, a directory, a file too large to read, or one without
			// its header: not compile's to replace.
			f.Foreign = true
		case g.Same != nil:
			f.Changed = !g.Same(disk, data)
		default:
			f.Changed = !sameText(disk, data)
		}
		if partial {
			f.Changed = false
		}
		files[i] = f
	}
	return files
}

// spliced is the file on disk with g's part replaced by data; foreign says
// g may not change it.
func spliced(g Generated, disk, data []byte) (out []byte, foreign bool) {
	out, ok := g.Splice(disk, data)
	return out, !ok
}

// sameFile reports whether the file on disk is up to date with want.
func sameFile(g Generated, disk, want []byte) bool {
	if g.Same != nil {
		return g.Same(disk, want)
	}
	return sameText(disk, want)
}

// sameText reports whether a and b are the same text, as a checkout may
// change line ends and add a byte order mark.
func sameText(a, b []byte) bool {
	norm := func(s []byte) []byte {
		s = bytes.TrimPrefix(s, []byte("\xef\xbb\xbf"))
		return bytes.ReplaceAll(s, []byte("\r\n"), []byte("\n"))
	}
	return bytes.Equal(norm(a), norm(b))
}

// staleGenerated reports whether a generated file differs from what idx
// gives.
func staleGenerated(root string, idx index.Index, gens []Generated) bool {
	l, err := lockFile(root)
	if err != nil {
		return false // a lock stele cannot read: no generated file is touched
	}
	for _, f := range generate(root, idx, l, gens) {
		if f.Changed {
			return true
		}
	}
	return false
}

// EnsureFresh re-reads only builtins, and only those whose fingerprint
// changed, or all of them when stele.lock no longer agrees with the index.
// Rules from every other source are carried over from the current index. With
// no usable index it builds one from the builtins alone; external rules come
// back at the next stele compile. The bool says whether it recompiled.
//
// It never reads an external source, so it keeps the lock entries of a source
// the index does not list: their rules keep their ids for the next stele
// compile. When a builtin changed, an entry the index does not hold, from a
// source it lists, is dropped.
//
// A lock that disagrees while every fingerprint matches is someone else's
// doing: a pull, perhaps still writing stele.md. stele.lock is then only ever
// read. A rebuild that keeps the lock as it is takes the ids and the project
// from it. One that would change it writes nothing at all, and the index goes
// on serving the rules. That path never waits for the compile lock, and a busy
// lock or a plan that fails leaves the index as it is, but a write does pay
// to plan again, each time, until the lock and stele.md agree.
//
// It never empties the lock either: git replaces stele.lock, then unlinks
// stele.md and creates it empty before filling it, so a rebuild that finds no
// rule from a builtin while the lock holds some writes nothing. stele compile
// is how a user really removes every rule.
//
// A generated file can be stale while the index is fresh, after a branch
// switch or a deletion: then only the file is rewritten, and only when that
// is cheap. The hook runs on every write, so it never waits for the compile
// lock or for a reader to close the file there, and a refresh that cannot
// be made at once is skipped, not an error: the index serves the rules, and
// stele check reports the file.
func EnsureFresh(ctx context.Context, root string, builtins []source.Source, gens []Generated, newID func() string, key sign.Key) (index.Index, bool, error) {
	cur, ok, stale, lockOnly, err := staleness(ctx, root, builtins, key)
	if err != nil || (ok && len(stale) == 0 && !staleGenerated(root, cur, gens)) {
		return cur, false, err
	}
	if ok && len(stale) == 0 {
		refresh(ctx, root, builtins, gens, key)
		return cur, false, nil
	}

	wait, total := lockWait, hookLockTotal
	if lockOnly {
		wait, total = 0, 0
	}
	unlock, err := lockCompile(root, wait, total)
	if err != nil {
		if lockOnly {
			return cur, false, nil
		}
		return index.Index{}, false, err
	}
	defer unlock()
	// Another process may have rebuilt while this one waited for the lock.
	cur, ok, stale, lockOnly, err = staleness(ctx, root, builtins, key)
	if err != nil {
		return cur, false, err
	}
	if ok && len(stale) == 0 {
		l, err := lockFile(root)
		if err != nil {
			return cur, false, nil
		}
		return cur, false, writeGenerated(root, generate(root, cur, l, gens), safefile.Replace)
	}

	r, err := rebuild(ctx, root, cur, ok, stale, builtins, gens, newID, key)
	if lockOnly && (err != nil || r.LockChanged) {
		return cur, false, nil
	}
	if err != nil {
		return index.Index{}, false, err
	}
	if emptiesLock(root, r, builtins) {
		return cur, false, nil
	}
	return r.Index, true, Apply(root, r, key)
}

// emptiesLock reports whether r leaves no rule from a builtin while stele.lock
// holds some.
func emptiesLock(root string, r Result, builtins []source.Source) bool {
	builtin := make(map[string]bool, len(builtins))
	for _, b := range builtins {
		builtin[b.Name()] = true
	}
	for _, e := range r.Index.Rules {
		if builtin[e.Source] {
			return false
		}
	}
	prev, err := lock.Load(root)
	if err != nil {
		return true
	}
	for _, e := range prev.Rules {
		if builtin[e.Source] {
			return true
		}
	}
	return false
}

// rebuild plans an index from cur, re-reading the stale builtins, and writes
// nothing. With ok false there is no index to carry anything over from.
func rebuild(ctx context.Context, root string, cur index.Index, ok bool, stale map[string]bool, builtins []source.Source, gens []Generated, newID func() string, key sign.Key) (Result, error) {
	// Rules keep the order Plan gives them: builtins first, then the rest in
	// index order.
	var rules []source.Rule
	// A pinned source the index holds at another commit than stele.lock pins,
	// after a pull that moved the pin, is not carried over: its rules in the
	// index are not the pinned ones. It counts as unread, so the plan keeps
	// its lock entries and pin exactly, and changes no generated file.
	moved := unreadPins(cur.Sources, lockPins(root))
	fps := make(map[string]string, len(cur.Sources))
	for name, fp := range cur.Sources {
		if !moved[name] {
			fps[name] = fp
		}
	}
	builtin := make(map[string]bool, len(builtins))
	for _, b := range builtins {
		builtin[b.Name()] = true
		if ok && !stale[b.Name()] {
			rules = append(rules, carried(cur, b.Name())...)
			continue
		}
		rs, fp, err := read(ctx, root, b)
		if err != nil {
			return Result{}, err
		}
		rules = append(rules, rs...)
		fps[b.Name()] = fp
	}
	for _, e := range cur.Rules {
		if !builtin[e.Source] && !moved[e.Source] {
			rules = append(rules, rule(e))
		}
	}
	return plan(root, rules, fps, nil, gens, newID, builtin, key)
}

// staleness loads the index and says which builtins changed since it was
// built. When none did but stele.lock no longer agrees with the index, every
// builtin is stale, so a rebuild takes its ids from that lock, and lockOnly
// is true. ok is false when there is no usable index; cur is then empty.
func staleness(ctx context.Context, root string, builtins []source.Source, key sign.Key) (cur index.Index, ok bool, stale map[string]bool, lockOnly bool, err error) {
	cur, err = index.Load(root, key)
	if errors.Is(err, index.ErrNoIndex) {
		return index.Index{}, false, nil, false, nil
	}
	if err != nil {
		return index.Index{}, false, nil, false, err
	}
	stale = make(map[string]bool)
	for _, b := range builtins {
		fp, err := b.Fingerprint(ctx, root)
		if err != nil {
			return index.Index{}, false, nil, false, fmt.Errorf("source %s: %w", b.Name(), err)
		}
		if old, found := cur.Sources[b.Name()]; !found || old != fp {
			stale[b.Name()] = true
		}
	}
	if len(stale) == 0 && !LockAgrees(root, cur) {
		lockOnly = true
		for _, b := range builtins {
			stale[b.Name()] = true
		}
	}
	return cur, true, stale, lockOnly, nil
}

// LockAgrees reports whether stele.lock gives the index's project and each of
// its rules the identity the index holds. A pull can change the lock while
// stele.md stays the same. Entries the index does not hold, such as an
// external source's, say nothing. Neither does a lock that is missing or
// invalid: the index serves the rules, and stele check reports the lock.
// EnsureFresh rebuilds when it is false; stele status calls the index stale.
func LockAgrees(root string, idx index.Index) bool {
	f, err := lock.Load(root)
	if err != nil || f.Project == "" {
		return true
	}
	if f.Project != idx.Project {
		return false
	}
	entries := make(map[string]lock.Entry, len(f.Rules))
	for _, e := range f.Rules {
		entries[e.ID] = e
	}
	for _, r := range idx.Rules {
		e, ok := entries[r.ID]
		if !ok || e.Source != r.Source || e.Hash != r.BodyHash {
			return false
		}
	}
	return true
}

// refresh rewrites stale generated files while the index is fresh, if it can
// at once: the compile lock taken without waiting, the file replaced without
// waiting for a reader. Anything else is a skip.
func refresh(ctx context.Context, root string, builtins []source.Source, gens []Generated, key sign.Key) {
	unlock, err := lockCompile(root, 0, 0)
	if err != nil {
		return
	}
	defer unlock()
	cur, ok, stale, _, err := staleness(ctx, root, builtins, key)
	if err != nil || !ok || len(stale) > 0 {
		return // another process is rebuilding; it writes the files too
	}
	if l, err := lockFile(root); err == nil {
		_ = writeGenerated(root, generate(root, cur, l, gens), safefile.ReplaceNow)
	}
}

// lacks reports whether entries, the lock's, hold a rule idx does not: one of
// a source the index was not built from, such as an external source on a
// machine whose index was rebuilt from the builtins alone, or one a pull
// added to a source it was (D81).
func lacks(idx index.Index, entries []lock.Entry) bool {
	ids := make(map[string]bool, len(idx.Rules))
	for _, r := range idx.Rules {
		ids[r.ID] = true
	}
	for _, e := range entries {
		if !ids[e.ID] {
			return true
		}
	}
	return false
}

// unreadPins are the pinned sources whose rules fps, a plan's or an index's
// fingerprints, did not come from at the pinned commit. A pinned source's
// fingerprint is its commit, and its exclude digest when it has one (D126).
func unreadPins(fps map[string]string, pins []source.Pin) map[string]bool {
	out := map[string]bool{}
	for _, p := range pins {
		if fp, ok := fps[p.Source]; !ok || fp != p.Fingerprint() {
			out[p.Source] = true
		}
	}
	return out
}

// lockPins are the pins of stele.lock, or none when it cannot be read.
func lockPins(root string) []source.Pin {
	l, _ := lockFile(root)
	return l.Sources
}

// lockFile is stele.lock. One that cannot be read, such as one with a
// merge's conflict markers, is an error: the hook then touches no generated
// file, since it cannot tell which rules they must hold.
func lockFile(root string) (lock.File, error) {
	f, err := lock.Load(root)
	if err != nil {
		return lock.File{}, err
	}
	return f, nil
}

// lockCompile takes the compile lock under .stele/, waiting at most wait for
// each holder in turn and total in all.
func lockCompile(root string, wait, total time.Duration) (func(), error) {
	if err := index.EnsureDir(root); err != nil {
		return nil, err
	}
	return safefile.LockInTurn(filepath.Join(root, index.Dir, lockName), wait, total, lockStale)
}

// readAll reads every source, in order, and returns the pins of the pinned
// ones. A pinned source gets the pins of stele.lock as it stands.
func readAll(ctx context.Context, root string, srcs []source.Source) ([]source.Rule, map[string]string, []source.Pin, error) {
	var rules []source.Rule
	var pins, prev []source.Pin
	loaded := false
	fps := make(map[string]string, len(srcs))
	for _, s := range srcs {
		var rs []source.Rule
		var fp string
		var err error
		if ps, ok := s.(source.Pinned); ok {
			if !loaded {
				f, err := lock.Load(root)
				if err != nil {
					return nil, nil, nil, err
				}
				prev, loaded = f.Sources, true
			}
			var pin source.Pin
			rs, fp, pin, err = ps.ReadPinned(ctx, root, prev)
			if err == nil {
				pins = append(pins, pin)
			}
			err = named(s, err)
		} else {
			rs, fp, err = read(ctx, root, s)
		}
		if err != nil {
			return nil, nil, nil, err
		}
		rules = append(rules, rs...)
		fps[s.Name()] = fp
	}
	return rules, fps, pins, nil
}

// read reads one source. A parse error already names its file and line, so
// only other errors are prefixed with the source.
func read(ctx context.Context, root string, s source.Source) ([]source.Rule, string, error) {
	rules, fp, err := s.Read(ctx, root)
	if err != nil {
		return nil, "", named(s, err)
	}
	return rules, fp, nil
}

// named prefixes err with the source, unless it is a parse error, which
// already names its file and line, or an error that names its source.
func named(s source.Source, err error) error {
	if err != nil {
		var pe *source.ParseError
		var sn source.SelfNamed
		if !errors.As(err, &pe) && !errors.As(err, &sn) {
			err = fmt.Errorf("source %s: %w", s.Name(), err)
		}
	}
	return err
}

// plan reconciles rules against stele.lock and builds the index. pins are the
// pinned sources' commits. A rebuild names the builtins it read: only their
// rules come from what was read, so every lock entry of another source that
// rules do not use is kept, and every pin, so a rebuild from the builtins
// alone does not cost external rules their ids, nor a pinned source its
// commit, nor a rule a pull added to a source the index carried (D81). nil
// builtins is stele compile, which read every source.
func plan(root string, rules []source.Rule, fps map[string]string, pins []source.Pin, gens []Generated, newID func() string, builtins map[string]bool, key sign.Key) (Result, error) {
	prev, err := lock.Load(root)
	if err != nil {
		return Result{}, err
	}
	ids, next, rep, err := lock.Reconcile(rules, prev, newID)
	if err != nil {
		return Result{}, err
	}
	if builtins != nil {
		used := make(map[string]bool, len(ids))
		for _, id := range ids {
			used[id] = true
		}
		for _, e := range prev.Rules {
			if !builtins[e.Source] && !used[e.ID] {
				next.Rules = append(next.Rules, e)
				rep.Dropped--
			}
		}
		pins = prev.Sources
	}
	next.Sources = pins

	idx := index.Index{
		Version: index.Version,
		Project: next.Project,
		Sources: fps,
		Rules:   make([]index.Entry, len(rules)),
	}
	for i, r := range rules {
		idx.Rules[i] = index.Entry{
			ID:          ids[i],
			Source:      r.Source,
			Position:    r.Position,
			Description: r.Description,
			Tags:        r.Tags,
			Scope:       r.Scope,
			Meta:        r.Meta,
			Body:        r.Body,
			BodyHash:    next.Rules[i].Hash,
		}
	}

	files := generate(root, idx, next, gens)
	for _, f := range files {
		if len(f.Data) > maxGenerated {
			return Result{}, fmt.Errorf("the rules make %s %d bytes, over the %d stele reads back: fewer or shorter rules", f.Path, len(f.Data), maxGenerated)
		}
	}
	cur, err := index.Load(root, key)
	if err != nil && !errors.Is(err, index.ErrNoIndex) {
		return Result{}, err
	}
	return Result{
		Index:        idx,
		Lock:         next,
		Report:       rep,
		LockChanged:  !lock.Equal(prev, next),
		IndexChanged: err != nil || !index.Equal(cur, idx),
		Files:        files,
	}, nil
}

// carried returns the index's rules from one source, in index order.
func carried(idx index.Index, src string) []source.Rule {
	var rules []source.Rule
	for _, e := range idx.Rules {
		if e.Source == src {
			rules = append(rules, rule(e))
		}
	}
	return rules
}

// rule turns an index entry back into the rule it was compiled from. The id
// is left out: the lock gives it back by hash, as for any rule.
func rule(e index.Entry) source.Rule {
	return source.Rule{
		Description: e.Description,
		Tags:        e.Tags,
		Scope:       e.Scope,
		Body:        e.Body,
		Meta:        e.Meta,
		Source:      e.Source,
		Position:    e.Position,
	}
}
