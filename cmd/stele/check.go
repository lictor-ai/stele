package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/lictor-ai/stele/internal/check"
	"github.com/lictor-ai/stele/internal/compile"
	"github.com/lictor-ai/stele/internal/enforce"
	"github.com/lictor-ai/stele/internal/index"
	"github.com/lictor-ai/stele/internal/journal"
	"github.com/lictor-ai/stele/internal/lock"
	"github.com/lictor-ai/stele/internal/plugin"
	"github.com/lictor-ai/stele/internal/push"
	"github.com/lictor-ai/stele/internal/scope"
	"github.com/lictor-ai/stele/internal/sign"
	"github.com/lictor-ai/stele/internal/source"
	"github.com/lictor-ai/stele/internal/source/gitrepo"
	"github.com/lictor-ai/stele/internal/toolpath"
)

// runCheck validates the rules, then runs the checkers on the selected files,
// and writes nothing (spec §8). It exits 1 for an invalid rule or a blocking
// violation, and 2 when it could not run. A root with no rule files has
// nothing to check: exit 0 (#49).
func runCheck(args []string, stdout, stderr io.Writer) int {
	// Ctrl-C stops the plugins this runs (D80).
	ctx, stop := interruptible()
	defer stop()
	fs := flag.NewFlagSet("stele check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	base := fs.String("base", "", "check the files changed between `ref` and HEAD (in CI: origin/main)")
	all := fs.Bool("all", false, "check every tracked file")
	format := fs.String("format", "text", "output `format`: text or json")
	pushFlag := fs.Bool("push", false, "then send the log's new lines, or in CI this run's counts, to every sink stele.json lists")
	if code, ok := parseFlags(fs, args, stdout); !ok {
		return code
	}
	paths := fs.Args()
	cantRun := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "stele check: "+format+"\n", a...)
		return exitCantRun
	}
	switch {
	case *format != "text" && *format != "json":
		return cantRun("--format is text or json, not %q", *format)
	case *all && (*base != "" || len(paths) > 0):
		return cantRun("--all checks every tracked file: give it no --base and no paths")
	case *base != "" && len(paths) > 0:
		return cantRun("give --base or paths, not both")
	case strings.HasPrefix(*base, "-"):
		// git would read it as an option.
		return cantRun("--base %q is not a ref", *base)
	}
	root, err := findRoot(".")
	if err != nil {
		return cantRun("%v", err)
	}
	// A checkout that does not use stele has no rules to validate or check,
	// but its files are still selected: a bad path or ref is still exit 2.
	none := noRuleFiles(root)

	// The sinks are found first too, so a missing one fails before the
	// check, not after it (D84).
	var ss []*plugin.Sink
	if *pushFlag && !none {
		if ss, err = listedSinks(root, stderr); err != nil {
			return cantRun("%v", err)
		}
		for _, s := range ss {
			if err := s.Missing(); err != nil {
				return cantRun("%v", err)
			}
		}
	}

	// 1. The rules.
	var r compile.Result
	var cs map[string]check.Checker
	if !none {
		// The checkers are found first: a missing one fails before anything
		// is read (D80).
		if cs, err = checkers(root, stderr); err != nil {
			return cantRun("%v", err)
		}
		// The git sources read their pinned commits and never move them (D72).
		srcs, err := sources(root, gitrepo.Frozen, stderr)
		if err != nil {
			return cantRun("%v", err)
		}
		r, err = compile.Plan(ctx, root, srcs, generated(root), uuid.NewString)
		if errors.Is(err, source.ErrUnpinned) {
			return ruleFileProblem(root, *format, fmt.Sprintf("%s is out of date with %s: run stele compile and commit %s",
				lock.FileName, enforce.FileName, lock.FileName), stdout, stderr)
		}
		if pluginFault(srcs, err) {
			return cantRun("%v", err)
		}
		if err != nil {
			var pe *source.ParseError
			if !errors.As(err, &pe) && !errors.Is(err, lock.ErrDuplicateID) && !errors.Is(err, lock.ErrInvalid) {
				return cantRun("%v", err)
			}
			return ruleFileProblem(root, *format, err.Error(), stdout, stderr)
		}
		// CI would otherwise report against ids that exist on nobody's machine.
		if r.LockChanged {
			return ruleFileProblem(root, *format, fmt.Sprintf("%s is out of date with the rules: run stele compile and commit %s",
				lock.FileName, lock.FileName), stdout, stderr)
		}
		// A stale rules file would deliver old rules to every session.
		for _, f := range r.Files {
			switch {
			case f.Foreign:
				return ruleFileProblem(root, *format, notStele(f.Path), stdout, stderr)
			case f.Changed:
				return ruleFileProblem(root, *format, fmt.Sprintf("%s is out of date with the rules: run stele compile and commit %s",
					f.Path, f.Path), stdout, stderr)
			}
		}
		for _, n := range generatedNotes(root, r.Files) {
			fmt.Fprintf(stderr, "stele check: %s\n", n)
		}
		for _, n := range excludeNotes(srcs) {
			fmt.Fprintf(stderr, "stele check: %s\n", n)
		}
	}

	// 2. The code.
	var files []string
	var g gitTool
	if len(paths) > 0 {
		files, err = explicitFiles(root, paths)
	} else if g, err = newGitTool(root); err == nil {
		files, err = gitFiles(g, *base, *all)
	}
	if err != nil {
		return cantRun("%v", err)
	}
	files, subs := ownedFiles(root, files)
	rep := check.NewReport("")
	if !none {
		if rep, err = check.Run(ctx, root, r.Index, files, cs); err != nil {
			return cantRun("%v", err)
		}
	}
	// A rules change passes CI, but reviewers must see it (#52). A stale
	// stele.lock has already failed above.
	if *base != "" {
		if rep.RuleFilesChanged, err = ruleFileChanges(g, *base); err != nil {
			return cantRun("%v", err)
		}
	}

	var run *journal.CheckRunRecord
	var key sign.Key
	var logErr error
	if !none {
		run, key, logErr = logCheck(root, r.Index, rep, checkMode(*base, *all, paths), len(files))
	}

	if *format == "json" {
		for _, sp := range subs {
			for _, f := range sp.files {
				rep.Skipped = append(rep.Skipped, check.Skip{File: f, Reason: "in subproject " + sp.dir + "/"})
			}
		}
		sort.SliceStable(rep.Skipped, func(i, j int) bool { return rep.Skipped[i].File < rep.Skipped[j].File })
		printJSON(stdout, rep)
	} else if none {
		printNoRules(stdout, root, rep, subs)
	} else {
		printCheck(stdout, r.Lock, rep, subs, len(r.Index.Rules), len(files))
	}
	code := rep.ExitCode()
	if !*pushFlag {
		return code
	}
	if none {
		fmt.Fprintln(stderr, "stele check --push: no stele.md, stele.json or stele.lock: nothing checked, nothing sent")
		return code
	}
	if logErr != nil {
		fmt.Fprintf(stderr, "stele check --push: this run could not be added to the log (%v); the rest of the log is pushed\n", logErr)
	}
	// What --push says goes to stderr with --format json, so stdout stays
	// one report.
	out := stdout
	if *format == "json" {
		out = stderr
	}
	return max(code, checkPush(ctx, root, r.Index.Project, run, key, ss, out, stderr))
}

// checkPush is stele check --push (D84). Where the run was logged, it pushes
// every pending line of the log, the run's own included; else, as in CI, it
// sends each sink one record of the run's counts, built as the log's check
// line, with no MAC. It never sends the report. It returns push's exit code.
func checkPush(ctx context.Context, root, project string, run *journal.CheckRunRecord, key sign.Key, ss []*plugin.Sink, stdout, stderr io.Writer) int {
	if len(ss) == 0 {
		fmt.Fprintln(stdout, "no sink in stele.json: nothing sent")
		return exitOK
	}
	if key != nil {
		return pushLog(root, key, ss, stdout, stderr, "stele check --push")
	}
	if project == "" {
		fmt.Fprintln(stderr, "stele check --push: stele.lock has no project id: run stele compile and commit stele.lock; nothing sent")
		return exitCantRun
	}
	rec, err := journal.Plain(run)
	if err != nil {
		fmt.Fprintf(stderr, "stele check --push: %v\n", err)
		return exitCantRun
	}
	return printPushOne(stdout, stderr, push.One(ctx, pushTargets(ss), project, rec))
}

// printPushOne says what each sink did with this run's record, and returns
// the exit code: 0 all took it or deferred (ADR-0021), 1 a sink did not, 2
// a sink failed. Nothing is kept to send again.
func printPushOne(stdout, stderr io.Writer, res push.Result) int {
	code := exitOK
	for _, r := range res.Sinks {
		switch {
		case r.Err != nil:
			fmt.Fprintf(stderr, "stele check --push: %s: %v; this run's record was not sent\n", r.Name, r.Err)
			code = exitCantRun
		case r.Deferred:
			fmt.Fprintf(stdout, "%s: nothing sent (%s); with no log here, this run's record is not kept for later\n", r.Name, deferredText(r.Reason))
		case r.Partial:
			fmt.Fprintf(stdout, "%s: did not take this run's record; it was not sent\n", r.Name)
			code = max(code, exitFailed)
		default:
			fmt.Fprintf(stdout, "%s: sent this run's record\n", r.Name)
		}
	}
	return code
}

// checkMode names how stele check chose its files, for the log.
func checkMode(base string, all bool, paths []string) string {
	switch {
	case len(paths) > 0:
		return "paths"
	case all:
		return "all"
	case base != "":
		return "base"
	}
	return "changed"
}

// logCheck records the run in the log (ADR-0010), only where stele already
// runs: a machine with a key and a project with .stele/. In CI, which has
// neither, it writes nothing. It returns the run's record, the key where
// there is a log (nil where there is none), and why the line could not be
// written, which only --push reports.
func logCheck(root string, idx index.Index, rep check.Report, mode string, files int) (*journal.CheckRunRecord, sign.Key, error) {
	rec := &journal.CheckRunRecord{Header: journal.Header{Project: idx.Project, TS: now().UTC()},
		Mode: mode, Files: files, Rules: len(idx.Rules), Problems: len(rep.Problems),
		Skipped: len(rep.Skipped), Truncated: rep.Truncated, Exit: rep.ExitCode(), Broken: map[string]int{}}
	for _, f := range rep.Violations {
		if f.Blocking {
			rec.Errors++
		} else {
			rec.Warnings++
		}
		rec.Broken[f.RuleID]++
	}
	key, err := loadExistingKey()
	if err != nil {
		return rec, nil, nil
	}
	if info, err := os.Lstat(filepath.Join(root, index.Dir)); err != nil || !info.IsDir() {
		return rec, nil, nil
	}
	return rec, key, journal.Append(root, key, rec)
}

// noRuleFiles reports whether root has no stele.md, stele.json or stele.lock:
// a checkout that does not use stele, such as a submodule or a worktree of a
// branch without rules (#49). Any entry counts, as findRoot counts it.
func noRuleFiles(root string) bool {
	for _, name := range []string{"stele.md", enforce.FileName, lock.FileName} {
		if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// ruleFileProblem reports rule files stele check cannot use: on stderr as #7
// did, or in --format json as a problem with no rule id. The project is the
// committed lock's, when there is one.
func ruleFileProblem(root, format, msg string, stdout, stderr io.Writer) int {
	if format != "json" {
		fmt.Fprintf(stderr, "stele check: %s\n", msg)
		return exitFailed
	}
	committed, _ := lock.Load(root)
	rep := check.NewReport(committed.Project)
	rep.Problems = append(rep.Problems, check.Problem{Message: msg})
	printJSON(stdout, rep)
	return exitFailed
}

// subproject is a directory below the root with its own stele.md or
// stele.json, and the selected files in it.
type subproject struct {
	dir   string // relative to the root, with / separators
	has   string // the rule file that makes it one
	files []string
}

// ownedFiles drops stele's own files, and files that belong to a subproject:
// the hook gives those the subproject's rules (ADR-0004), so CI does too,
// from the subproject. Each subproject is returned, so the skip is reported:
// adding a stele.json must not hide a directory from CI unseen.
func ownedFiles(root string, files []string) ([]string, []subproject) {
	owner := map[string]string{".": ""} // directory → the subproject it is in, or ""
	has := map[string]string{}
	var ownerOf func(dir string) string
	ownerOf = func(dir string) string {
		if o, ok := owner[dir]; ok {
			return o
		}
		o := ownerOf(path.Dir(dir))
		if o == "" {
			if name := ownProject(filepath.Join(root, filepath.FromSlash(dir))); name != "" {
				o, has[dir] = dir, name
			}
		}
		owner[dir] = o
		return o
	}
	var out []string
	bySub := map[string]*subproject{}
	var subs []subproject
	for _, f := range files {
		if own(root, f) {
			continue
		}
		o := ownerOf(path.Dir(f))
		if o == "" {
			out = append(out, f)
			continue
		}
		sp, ok := bySub[o]
		if !ok {
			sp = &subproject{dir: o, has: has[o]}
			bySub[o] = sp
		}
		sp.files = append(sp.files, f)
	}
	for _, sp := range bySub {
		subs = append(subs, *sp)
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].dir < subs[j].dir })
	return out, subs
}

// ownProject names what makes dir a project of its own, or "": a stele.md or
// stele.json, or a .git. Unlike usesStele, a rule file counts only as a
// regular file: a directory or a symlink named stele.json cannot hide files
// from CI. A .git counts only when git would recognise it (holdsGit): the
// outer git lists none of a nested repository's or a submodule's files
// anyway, and lists the files beside any other .git as its own.
func ownProject(dir string) string {
	var found []string
	for _, name := range []string{"stele.md", enforce.FileName} {
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			found = append(found, name)
		}
	}
	if holdsGit(dir) {
		found = append(found, ".git")
	}
	return strings.Join(found, " and ")
}

// explicitFiles turns paths given on the command line into paths relative to
// root. Each must be a file inside the project: a typo is an error, never a
// silent pass.
func explicitFiles(root string, paths []string) ([]string, error) {
	var files []string
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("%s is outside the project at %s", p, root)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("%s: no such file", p)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("%s is a directory: give files, or --all for every tracked file", p)
		}
		files = append(files, filepath.ToSlash(rel))
	}
	return dedupe(files), nil
}

// gitFiles asks git which files to check, relative to root: those changed
// against HEAD, staged, unstaged and untracked; those changed on this branch
// since it left base; or with all, every tracked file. Deleted files are
// left out. Only files under root are listed, so a stele.md in a subdirectory
// of the repository checks only its own files.
func gitFiles(g gitTool, base string, all bool) ([]string, error) {
	switch {
	case all:
		return g.list("ls-files", "-z")
	case base != "":
		if _, err := g.list("rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
			if errors.Is(err, errNoRepository) {
				return nil, err
			}
			return nil, fmt.Errorf("--base %s: unknown ref", base)
		}
		files, err := g.list("diff", "--name-only", "-z", "--relative", "--diff-filter=ACMRT", base+"...HEAD", "--")
		if err != nil && strings.Contains(err.Error(), "no merge base") {
			return nil, fmt.Errorf("%v (in CI, a shallow clone has no history: fetch with fetch-depth: 0)", err)
		}
		return files, err
	}
	if _, err := g.list("rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		// No commit yet, or not a repository: then ls-files says which.
		return g.list("ls-files", "-z", "--cached", "--others", "--exclude-standard")
	}
	changed, err := g.list("diff", "--name-only", "-z", "--relative", "--diff-filter=ACMRT", "HEAD", "--")
	if err != nil {
		return nil, err
	}
	untracked, err := g.list("ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	return dedupe(append(changed, untracked...)), nil
}

// list runs git in the project and splits its NUL-separated output, sorted
// and without repeats.
func (g gitTool) list(args ...string) ([]string, error) {
	files, err := g.raw(args...)
	return dedupe(files), err
}

// ruleFileChanges returns the stele.md and stele.json files, at any depth,
// that the branch adds, modifies or deletes since its merge base with base.
// A rename counts as a deletion and an addition: moving stele.json away
// drops it.
func ruleFileChanges(g gitTool, base string) ([]check.RuleFileChange, error) {
	out, err := g.raw("diff", "--name-status", "-z", "--relative", "--no-renames", base+"...HEAD", "--")
	if err != nil {
		return nil, err
	}
	changes := map[string]string{"A": "added", "M": "modified", "T": "modified", "D": "deleted"}
	var cs []check.RuleFileChange
	for i := 0; i+1 < len(out); i += 2 {
		status, file := out[i], out[i+1]
		c, ok := changes[status]
		if !ok {
			continue
		}
		// Case is ignored only where stele ignores it (scope.Match): on Linux
		// stele never reads a STELE.md.
		switch {
		case scope.Match("stele.md", file), scope.Match(enforce.FileName, file):
		case scope.Match(lock.FileName, file):
			// A moved pin changes the shared rules (D72); ids alone do not.
			if !pinsChanged(g, base, file) {
				continue
			}
		default:
			continue
		}
		cs = append(cs, check.RuleFileChange{File: file, Change: c})
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].File < cs[j].File })
	return cs, nil
}

// pinsChanged reports whether the stele.lock at file pins other commits at
// HEAD than at the merge base with base. A lock git cannot read, or that
// does not parse, on either side counts as changed.
func pinsChanged(g gitTool, base, file string) bool {
	mb, err := g.raw("merge-base", base, "HEAD")
	if err != nil || len(mb) == 0 {
		return true
	}
	pins := func(rev string) (string, bool) {
		cmd := g.command("cat-file", "blob", rev+":./"+file)
		data, err := cmd.Output()
		if err != nil {
			return "", true // absent on that side
		}
		f, err := lock.Decode(data)
		if err != nil {
			return "", false
		}
		b, _ := json.Marshal(f.Sources)
		if len(f.Sources) == 0 {
			b = nil
		}
		return string(b), true
	}
	before, ok1 := pins(strings.TrimSpace(mb[0]))
	after, ok2 := pins("HEAD")
	return !ok1 || !ok2 || before != after
}

// gitBin finds git on PATH, as stele publish does: one inside the project at
// root, which a cloned repository could have put there, is refused.
func gitBin(root string) (string, error) {
	p, err := exec.LookPath("git")
	if errors.Is(err, exec.ErrDot) {
		return "", fmt.Errorf("git: found through a relative PATH entry: %w", toolpath.ErrRefused)
	}
	if err != nil {
		return "", errors.New("stele check needs git to find changed files; pass paths instead")
	}
	return toolpath.Vet("git", p, root)
}

// gitTool is git for one stele check of the project at root, found once, with
// an environment worked out once: PATH can be long, and one check runs git
// several times.
type gitTool struct {
	bin, root string
	env       []string
}

// newGitTool finds git for the project at root. No PATH entry inside the
// project reaches it.
func newGitTool(root string) (gitTool, error) {
	bin, err := gitBin(root)
	if err != nil {
		return gitTool{}, err
	}
	return gitTool{bin: bin, root: root, env: toolpath.Env(os.Environ(), root)}, nil
}

// command is git with args, to run in the project, under toolpath.GitFlags as
// stele publish runs it.
func (g gitTool) command(args ...string) *exec.Cmd {
	cmd := exec.Command(g.bin, append(toolpath.GitFlags(), args...)...)
	cmd.Dir = g.root
	cmd.Env = g.env
	return cmd
}

// errNoRepository is git's "not a git repository", said for stele check.
var errNoRepository = errors.New("needs a git repository to find the changed files: run git init, or name the files to check")

// raw runs git in the project and splits its NUL-separated output, in order.
func (g gitTool) raw(args ...string) ([]string, error) {
	cmd := g.command(args...)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(errOut.String())
		// Only git's own "not a git repository (or any of the parent
		// directories)": a broken submodule's ".git/modules/x" is not fixed
		// by git init.
		if strings.Contains(msg, "not a git repository (or any") {
			return nil, errNoRepository
		}
		if msg != "" {
			return nil, fmt.Errorf("git %s: %s", args[0], msg)
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

func dedupe(files []string) []string {
	sort.Strings(files)
	out := files[:0]
	for i, f := range files {
		if i == 0 || f != files[i-1] {
			out = append(out, f)
		}
	}
	return out
}

// printCheck prints the report for a person: the rule problems, one line per
// violation, then a summary.
func printCheck(w io.Writer, lf lock.File, rep check.Report, subs []subproject, rules, files int) {
	printProblems(w, lf, rep.Problems)
	errs, warns := 0, 0
	for _, f := range rep.Violations {
		level := "error"
		if f.Blocking {
			errs++
		} else {
			level = "warning"
			warns++
		}
		quote, rest := check.Shown(f.Excerpt, f.Message)
		fmt.Fprintf(w, "%s:%d:%d: %s %s \"%s\"", showPath(f.File), f.Line, f.Column, level, f.RuleID, quote)
		if rest != "" {
			fmt.Fprintf(w, ": %s", rest)
		}
		fmt.Fprintln(w)
	}
	if rep.Truncated > 0 {
		fmt.Fprintf(w, "... %s not shown (at most 100 per rule and file)\n", more(rep.Truncated))
	}
	skipped := map[string]bool{}
	for _, s := range rep.Skipped {
		fmt.Fprintf(w, "%s: skipped: %s\n", showPath(s.File), s.Reason)
		skipped[s.File] = true
	}
	printSubprojects(w, subs)
	files -= len(skipped)
	printRuleFileChanges(w, rep.RuleFilesChanged)

	if len(rep.Problems) == 0 {
		fmt.Fprintf(w, "%s valid\n", plural(rules, "rule"))
	} else {
		fmt.Fprintf(w, "%s in the rules\n", plural(len(rep.Problems), "problem"))
	}
	switch {
	case files == 0 && len(skipped) == 0:
		fmt.Fprintln(w, "no files to check")
	case errs+warns == 0:
		fmt.Fprintf(w, "checked %s: no violations\n", plural(files, "file"))
	default:
		var counts []string
		if errs > 0 {
			counts = append(counts, plural(errs, "error"))
		}
		if warns > 0 {
			counts = append(counts, plural(warns, "warning"))
		}
		fmt.Fprintf(w, "checked %s: %s\n", plural(files, "file"), strings.Join(counts, ", "))
	}
}

// printNoRules is printCheck for a root with no rule files.
func printNoRules(w io.Writer, root string, rep check.Report, subs []subproject) {
	printSubprojects(w, subs)
	printRuleFileChanges(w, rep.RuleFilesChanged)
	fmt.Fprintf(w, "no stele.md or stele.json in %s: nothing to check\n", showPath(root))
}

// printSubprojects says which subprojects were skipped, and why.
func printSubprojects(w io.Writer, subs []subproject) {
	for _, sp := range subs {
		// git lists an untracked nested repository as one entry, nested/:
		// a directory, not a file to count.
		n := 0
		for _, f := range sp.files {
			if !strings.HasSuffix(f, "/") {
				n++
			}
		}
		if n == 0 {
			fmt.Fprintf(w, "%s/: skipped, it has its own %s\n", showPath(sp.dir), sp.has)
			continue
		}
		fmt.Fprintf(w, "%s/: skipped %s, it has its own %s\n", showPath(sp.dir), plural(n, "file"), sp.has)
	}
}

// printRuleFileChanges prints one line per rule file the branch changed.
func printRuleFileChanges(w io.Writer, cs []check.RuleFileChange) {
	for _, c := range cs {
		what := "it holds the project's rules"
		switch {
		case scope.Match(enforce.FileName, c.File):
			what = "it sets how strictly the rules are enforced"
		case scope.Match(lock.FileName, c.File):
			what = "it pins the shared rules"
		}
		fmt.Fprintf(w, "%s: %s on this branch: %s; review the change\n", showPath(c.File), c.Change, what)
	}
}

// printProblems prints one line per invalid rule, as stele check and stele
// compile do.
func printProblems(w io.Writer, lf lock.File, ps []check.Problem) {
	for _, p := range ps {
		fmt.Fprintf(w, "invalid rule %s \"%s\"%s: %s\n", p.RuleID, p.Excerpt, where(lf, p.RuleID), p.Message)
	}
}

// where says which rule in which source an id is, as printCompile does.
func where(lf lock.File, id string) string {
	for _, e := range lf.Rules {
		if e.ID == id {
			return fmt.Sprintf(" (%s rule %d)", e.Source, e.Position+1)
		}
	}
	return ""
}

// more is "1 more violation" or "N more violations".
func more(n int) string {
	if n == 1 {
		return "1 more violation"
	}
	return fmt.Sprintf("%d more violations", n)
}

// showPath prints a file name as is, or quoted when it holds a control
// character: a newline in a name must not forge a line of the CI log.
func showPath(name string) string {
	if strings.ContainsFunc(name, unicode.IsControl) {
		return strconv.Quote(name)
	}
	return name
}

func printJSON(w io.Writer, rep check.Report) {
	data, _ := json.MarshalIndent(rep, "", "  ")
	w.Write(append(data, '\n'))
}
