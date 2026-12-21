package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/lictor-ai/stele/internal/lock"
	"github.com/lictor-ai/stele/internal/plugin"
	"github.com/lictor-ai/stele/internal/push"
	"github.com/lictor-ai/stele/internal/sign"
	"github.com/lictor-ai/stele/internal/status"
)

// runStatus describes the install (D85). It writes nothing. Unless
// --offline it asks each listed plugin its version and each external source
// its fingerprint, so it may start plugins; it is never on the hook's path.
// It exits 0 whenever it could describe the install, a missing plugin
// included, and 2 when it could not.
func runStatus(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("stele status", flag.ContinueOnError)
	flags.SetOutput(stderr)
	format := flags.String("format", "text", "output `format`: text or json")
	offline := flags.Bool("offline", false, "start no plugin: versions and external sources' freshness are unknown")
	if code, ok := parseFlags(flags, args, stdout); !ok {
		return code
	}
	cantRun := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "stele status: "+format+"\n", a...)
		return exitCantRun
	}
	if *format != "text" && *format != "json" {
		return cantRun("--format is text or json, not %q", *format)
	}
	if flags.NArg() > 0 {
		return cantRun("takes no arguments, got %q", flags.Arg(0))
	}
	root, err := findRoot(".")
	if err != nil {
		return cantRun("%v", err)
	}
	items, run, err := inventory(root, *offline, stderr)
	if err != nil {
		return cantRun("%v", err)
	}
	in := status.Input{Version: binaryVersion(), Agents: agents, Items: items, Run: run}
	switch key, err := loadExistingKey(); {
	case err == nil:
		in.Key = key
	case !errors.Is(err, fs.ErrNotExist):
		in.KeyError = err
	}
	in.Sinks = statusSinks(root, in.Key)
	ctx, stop := interruptible()
	defer stop()
	st, err := status.Collect(ctx, root, in)
	if err != nil {
		return cantRun("%v", err)
	}
	if *format == "json" {
		data, err := json.MarshalIndent(st, "", "  ")
		if err != nil {
			return cantRun("%v", err)
		}
		fmt.Fprintf(stdout, "%s\n", data)
		return exitOK
	}
	printStatus(stdout, root, st)
	return exitOK
}

// printStatus is the text form of st: a short summary, one section each.
func printStatus(w io.Writer, root string, st status.Status) {
	project := st.Project
	if project == "" {
		project = "none yet"
	}
	fmt.Fprintf(w, "stele %s in %s, project %s\n", st.Version, showPath(root), project)

	fmt.Fprintln(w, "\nagents")
	for _, a := range st.Agents {
		switch {
		case !a.Hooks:
			fmt.Fprintf(w, "  %-12s not set up\n", a.Name)
		default:
			stamp := a.Installed
			if stamp == "" {
				stamp = "no stamp"
			}
			rules := "no rules file"
			if a.RulesPresent {
				rules = a.RulesFile
			}
			fmt.Fprintf(w, "  %-12s hooks in %s (%s), remind %s, check %s, %s\n",
				a.Name, a.SettingsFile, stamp, onOff(a.Remind), onOff(a.Check), rules)
		}
	}

	fmt.Fprintln(w, "\nplugins")
	for _, p := range st.Plugins {
		var state string
		switch {
		case p.Builtin && p.Error == "":
			state = "built in"
		case p.Error != "":
			state = p.Error
		case p.Found != nil && !*p.Found:
			state = plugin.Exe(p.Kind, p.Name) + " not found on PATH"
		case p.Found == nil:
			state = "not looked up (--offline)"
		default:
			state = p.Version
		}
		fmt.Fprintf(w, "  %-8s %-30s %s\n", p.Kind, p.Name, state)
	}

	fmt.Fprintln(w, "\nsources")
	if len(st.Sources) == 0 {
		fmt.Fprintln(w, "  none")
	}
	for _, s := range st.Sources {
		line := plural(s.Rules, "rule") + ", " + freshText(s.Fresh)
		if s.Excluded != nil && *s.Excluded > 0 {
			line += fmt.Sprintf(", %d excluded", *s.Excluded)
		}
		fmt.Fprintf(w, "  %-38s %s\n", s.Name, line)
	}
	idx := "none"
	switch {
	case st.Index.Present && st.Index.Valid:
		idx = freshText(st.Index.Fresh)
	case st.Index.Present:
		idx = "present, not checked"
	}
	fmt.Fprintf(w, "\nindex: %s\n", idx)

	if len(st.Sinks) > 0 {
		fmt.Fprintln(w, "\nsinks")
		for _, s := range st.Sinks {
			line := plural(s.Pending, "line") + " to send"
			if s.Deferred {
				line += " (" + deferredText(s.DeferReason) + ")"
			}
			if s.Error != "" {
				line = s.Error
			}
			if s.LastPush != "" {
				line += ", last push " + s.LastPush
			}
			fmt.Fprintf(w, "  %-12s %s\n", s.Name, line)
		}
	}
	if len(st.Notes) > 0 {
		fmt.Fprintln(w)
		for _, n := range st.Notes {
			fmt.Fprintln(w, "note: "+strings.TrimSpace(n))
		}
	}
}

// statusSinks is the sinks stele.json lists and the log lines waiting for
// each. It reads the log and the cursors; it starts and sends nothing.
func statusSinks(root string, key sign.Key) []status.Sink {
	names, err := plugin.SinkNames(root)
	if err != nil {
		return []status.Sink{{Name: "sinks", Error: err.Error()}}
	}
	f, lerr := lock.Load(root)
	var out []status.Sink
	for _, name := range names {
		s := status.Sink{Name: name}
		switch {
		case lerr != nil:
			s.Error = lerr.Error()
		case f.Project == "":
			s.Error = "stele.lock has no project id yet: run stele compile"
		case key == nil:
			s.Error = "no log on this machine"
		default:
			w, err := push.Pending(root, key, f.Project, name)
			s.Pending, s.Deferred, s.DeferReason = w.Lines, w.Deferred, w.Reason
			if err != nil {
				s.Error = err.Error()
			}
			if !w.LastPush.IsZero() {
				s.LastPush = w.LastPush.Format(time.RFC3339)
			}
		}
		out = append(out, s)
	}
	return out
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func freshText(f *bool) string {
	switch {
	case f == nil:
		return "freshness unknown"
	case *f:
		return "fresh"
	}
	return "stale: run stele compile"
}
