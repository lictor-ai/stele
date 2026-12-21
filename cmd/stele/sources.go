package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/lictor-ai/stele/internal/check"
	"github.com/lictor-ai/stele/internal/gitexec"
	"github.com/lictor-ai/stele/internal/lock"
	"github.com/lictor-ai/stele/internal/plugin"
	"github.com/lictor-ai/stele/internal/pluginexec"
	"github.com/lictor-ai/stele/internal/source"
	"github.com/lictor-ai/stele/internal/source/gitrepo"
)

// This file is the one in cmd/stele that reaches git for the git source
// (ADR-0011) and starts external plugins (ADR-0013). runCompile, runCheck
// and init call sources; stele hook and stele stats never do:
// TestHookCallsNeverReachGit and TestStatsNeverReachesNetwork follow their
// calls.

// gitCacheDir is where the git source keeps its clones: the user's cache
// directory. Tests point it at a temp directory.
var gitCacheDir = os.UserCacheDir

// localRemotes, set only by tests, maps a repo in stele.json to a bare
// repository on disk. It is never a flag, an environment variable or a
// stele.json value.
var localRemotes map[string]string

// sources is every source compile reads under root: the builtins, then the
// sources stele.json lists: git sources, which treat their pins as mode
// says, and external ones, whose stderr goes to stderr.
func sources(root string, mode gitrepo.Mode, stderr io.Writer) ([]source.Source, error) {
	f := gitexec.NewFetcher(root)
	f.CacheDir = gitCacheDir
	f.Remotes = localRemotes
	return plugin.Sources(root, f, mode, pluginexec.New(root, stderr))
}

// excludeNotes are the warnings of the git sources' "exclude" lists after a
// read: each excluded id that matched no shared rule (D126). The notes are
// the ones the same Source values kept from the read srcs just did: a Source
// never read has none.
func excludeNotes(srcs []source.Source) []string {
	var out []string
	for _, s := range srcs {
		if g, ok := s.(*gitrepo.Source); ok {
			notes, _ := g.Notes(context.Background(), "")
			out = append(out, notes...)
		}
	}
	return out
}

// checkers is every checker stele check runs under root: the built-ins, then
// the external ones stele.json lists, whose stderr goes to stderr. Only
// runCheck calls it (D79).
func checkers(root string, stderr io.Writer) (map[string]check.Checker, error) {
	return plugin.Checkers(root, pluginexec.New(root, stderr))
}

// listedSinks is every sink stele.json lists under root, found on PATH, whose
// stderr goes to stderr. Only runPush and runCheck's --push call it (D82).
func listedSinks(root string, stderr io.Writer) ([]*plugin.Sink, error) {
	return plugin.Sinks(root, pluginexec.New(root, stderr))
}

// inventory is every plugin of the install under root, for stele status:
// with offline nothing is looked up and no runner is handed out; else each
// external plugin is found, and the runner returned starts them. Only
// runStatus calls it.
func inventory(root string, offline bool, stderr io.Writer) ([]plugin.Item, plugin.Runner, error) {
	f := gitexec.NewFetcher(root)
	f.CacheDir = gitCacheDir
	f.Remotes = localRemotes
	if offline {
		items, err := plugin.Inventory(root, f, nil)
		return items, nil, err
	}
	run := pluginexec.New(root, stderr)
	items, err := plugin.Inventory(root, f, run)
	return items, run, err
}

// interruptible is the context of a command that runs plugins: Ctrl-C, or a
// signal to stop, cancels it, which stops the plugin and what it started,
// and the call says it was cancelled (D80). The hook never uses it.
func interruptible() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// printPins says, for each pinned source, which commit it was read at, and
// whether that moved since prev.
func printPins(w io.Writer, prev, next []source.Pin, update bool) {
	before := make(map[string]source.Pin, len(prev))
	for _, p := range prev {
		before[p.Source] = p
	}
	for _, p := range next {
		label := strings.TrimPrefix(p.Source, gitrepo.Name+":")
		ref := p.Ref
		if ref == "" {
			ref = "default branch"
		}
		old, ok := before[p.Source]
		switch {
		case !ok:
			fmt.Fprintf(w, "%s: pinned %s at %s\n", label, ref, short(p.Commit))
		case old.Commit != p.Commit:
			fmt.Fprintf(w, "%s: %s %s -> %s\n", label, ref, short(old.Commit), short(p.Commit))
		case update:
			fmt.Fprintf(w, "%s: %s already at %s\n", label, ref, short(p.Commit))
		}
	}
}

// committedPins are the pins of stele.lock as it stands, or none.
func committedPins(root string) []source.Pin {
	f, err := lock.Load(root)
	if err != nil {
		return nil
	}
	return f.Sources
}

func short(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

// pluginFault reports whether err, from planning srcs, is a duplicate id an
// external source supplied: the plugin's fault, so stele check exits 2, not
// 1 as for a project's own rule files.
func pluginFault(srcs []source.Source, err error) bool {
	var de *lock.DuplicateError
	if !errors.As(err, &de) {
		return false
	}
	for _, s := range srcs {
		if plugin.IsExternal(s) && slices.Contains(de.Sources, s.Name()) {
			return true
		}
	}
	return false
}
