// Package scope matches a rule's scope globs against a file path.
//
// In v1 a rule's scope decides which files the hook shows it for (D58), and
// which files a checker runs it on (spec §8). A path is relative to the
// project root and uses / on every platform. A pattern is matched like this:
//
//   - **  matches any number of directories, including none: "**/*.go"
//   - *, ?, [a-z]  match within one path segment, as path.Match does
//   - {a,b}  matches either alternative: "src/**/*.{go,ts}"
//   - a pattern with no / matches the file's name at any depth: "*.go"
//   - a leading / or ./ anchors it at the root: "/*.go" is root files only
//   - a pattern ending in / matches everything under that directory: "docs/"
//   - a leading ! excludes: ["internal/**/*.go", "!**/*_test.go"]. Order
//     does not matter, and a scope of only exclusions means every other file.
//     A literal leading ! is written \!
//
// On Windows and macOS, whose file systems ignore case, so does matching: an
// agent that writes Internal/x.go writes into internal/.
//
// A malformed pattern, one longer than 1 KB, or one that expands to more than
// 256 alternatives matches nothing; as an exclusion, it excludes nothing, so
// it never hides a rule. Those caps bound the work whatever the
// pattern: stele.md comes from the repository, and the hook runs on every
// write. Real scope globs are a few dozen characters.
package scope

import (
	"fmt"
	"path"
	"runtime"
	"strings"
)

const (
	// maxPattern caps a pattern's length. Brace expansion and matching are
	// bounded by it, times maxAlternatives.
	maxPattern = 1024
	// maxAlternatives caps brace expansion.
	maxAlternatives = 256
)

// foldCase is whether matching ignores case, as the platform's file system
// does. Tests set it.
var foldCase = runtime.GOOS == "windows" || runtime.GOOS == "darwin"

// Applies reports whether a rule with these scope patterns applies to file.
// A pattern starting with ! excludes: the rule applies when file matches no
// exclusion and at least one other pattern. With no other pattern (no scope,
// or only exclusions) it applies to every file not excluded.
func Applies(patterns []string, file string) bool {
	included, includes := false, false
	for _, p := range patterns {
		if rest, ok := strings.CutPrefix(p, "!"); ok {
			if Match(rest, file) {
				return false
			}
			continue
		}
		includes = true
		if !included {
			included = Match(p, file)
		}
	}
	return included || !includes
}

// AppliesUnder reports whether a rule with these scope patterns may apply to a
// file somewhere under the folder dir (relative to the project root, "" or "."
// for the root itself): a tool that rewrites every file of a folder, gofmt -w .,
// writes files nobody named. It errs towards true, as a folder is not a file:
// an exclusion drops the folder only when it excludes everything below it.
func AppliesUnder(patterns []string, dir string) bool {
	dir = strings.TrimPrefix(path.Clean("/"+dir), "/")
	included, includes := false, false
	for _, p := range patterns {
		if rest, ok := strings.CutPrefix(p, "!"); ok {
			if excludesUnder(rest, dir) {
				return false
			}
			continue
		}
		includes = true
		if !included {
			included = MayMatchUnder(p, dir)
		}
	}
	return included || !includes
}

// excludesUnder reports whether pattern matches every file under dir: it is *
// or **, or it ends in /** (or /) and what is before matches dir or a folder dir
// is in. !gen* or !**/internal match files by name and leave the folder.
func excludesUnder(pattern, dir string) bool {
	if len(pattern) > maxPattern {
		return false
	}
	alts, ok := expand(pattern)
	if !ok {
		return false
	}
	for _, p := range alts {
		if p == "*" || p == "**" {
			return true
		}
		p = strings.TrimPrefix(strings.TrimPrefix(p, "./"), "/")
		if strings.HasSuffix(p, "/") {
			p += "**"
		}
		head, ok := strings.CutSuffix(p, "/**")
		if !ok {
			continue
		}
		if head == "**" {
			return true
		}
		for d := dir; d != "" && d != "."; d = path.Dir(d) {
			if Match("/"+head, d) {
				return true
			}
		}
	}
	return false
}

// MayMatchUnder reports whether some file under the folder dir may match the glob
// pattern, as Match would say of it.
func MayMatchUnder(pattern, dir string) bool {
	if len(pattern) > maxPattern {
		return false
	}
	if foldCase {
		pattern, dir = strings.ToLower(pattern), strings.ToLower(dir)
	}
	alts, ok := expand(pattern)
	if !ok {
		return false
	}
	for _, p := range alts {
		if mayUnder(p, dir) {
			return true
		}
	}
	return false
}

func mayUnder(pattern, dir string) bool {
	anchored := strings.HasPrefix(pattern, "/") || strings.HasPrefix(pattern, "./")
	pattern = strings.TrimPrefix(strings.TrimPrefix(pattern, "./"), "/")
	if strings.HasSuffix(pattern, "/") {
		pattern += "**"
	}
	if pattern == "" {
		return false
	}
	if !anchored && !strings.Contains(pattern, "/") {
		return true // a name at any depth: some file in the folder may have it
	}
	pat := strings.Split(pattern, "/")
	var segs []string
	if dir != "" {
		segs = strings.Split(dir, "/")
	}
	n, m := len(pat), len(segs)
	memo := make([]int8, (n+1)*(m+1))
	var at func(i, j int) bool
	at = func(i, j int) bool {
		k := i*(m+1) + j
		if memo[k] != 0 {
			return memo[k] > 0
		}
		var r bool
		switch {
		case j == m:
			r = i < n // something of the pattern is left for the files in the folder
		case i == n:
			r = false
		case pat[i] == "**":
			r = at(i+1, j) || at(i, j+1)
		default:
			ok, err := path.Match(pat[i], segs[j])
			r = err == nil && ok && at(i+1, j+1)
		}
		memo[k] = -1
		if r {
			memo[k] = 1
		}
		return r
	}
	return at(0, 0)
}

// Validate reports the first pattern that cannot be used: an exclusion with
// no pattern after the !, whitespace after the !, or a second !.
func Validate(patterns []string) error {
	for _, p := range patterns {
		rest, ok := strings.CutPrefix(p, "!")
		switch {
		case !ok:
		case strings.TrimSpace(rest) == "":
			return fmt.Errorf("%q has no pattern after the !", p)
		case strings.TrimLeft(rest, " \t") != rest:
			return fmt.Errorf("%q has whitespace after the !", p)
		case strings.HasPrefix(rest, "!"):
			return fmt.Errorf("%q: one ! only", p)
		}
	}
	return nil
}

// Match reports whether file matches the glob pattern.
func Match(pattern, file string) bool {
	if len(pattern) > maxPattern {
		return false
	}
	file = strings.TrimPrefix(path.Clean("/"+file), "/")
	if foldCase {
		pattern, file = strings.ToLower(pattern), strings.ToLower(file)
	}
	alts, ok := expand(pattern)
	if !ok {
		return false
	}
	for _, p := range alts {
		if match(p, file) {
			return true
		}
	}
	return false
}

func match(pattern, file string) bool {
	anchored := strings.HasPrefix(pattern, "/") || strings.HasPrefix(pattern, "./")
	pattern = strings.TrimPrefix(strings.TrimPrefix(pattern, "./"), "/")
	if strings.HasSuffix(pattern, "/") {
		pattern += "**"
	}
	if pattern == "" {
		return false
	}
	if !anchored && !strings.Contains(pattern, "/") {
		ok, err := path.Match(pattern, path.Base(file))
		return err == nil && ok
	}
	ok, _ := segments(strings.Split(pattern, "/"), strings.Split(file, "/"))
	return ok
}

// segments matches pattern segments against path segments, ** spanning any
// number of path segments. Each (pattern, path) position is computed once,
// so many ** cannot make it backtrack exponentially: computed counts them, at
// most (len(pat)+1)·(len(file)+1).
func segments(pat, file []string) (ok bool, computed int) {
	n, m := len(pat), len(file)
	const (
		unknown = iota
		yes
		no
	)
	memo := make([]uint8, (n+1)*(m+1))
	var at func(i, j int) bool
	at = func(i, j int) bool {
		k := i*(m+1) + j
		if memo[k] != unknown {
			return memo[k] == yes
		}
		computed++
		var r bool
		switch {
		case i == n:
			r = j == m
		case pat[i] == "**":
			r = at(i+1, j) || (j < m && at(i, j+1))
		case j == m:
			r = false
		default:
			ok, err := path.Match(pat[i], file[j])
			r = err == nil && ok && at(i+1, j+1)
		}
		memo[k] = no
		if r {
			memo[k] = yes
		}
		return r
	}
	ok = at(0, 0)
	return ok, computed
}

// expand returns the pattern with every {a,b} group expanded, nested groups
// included, or false when that would make more than maxAlternatives. It
// builds left to right and stops as soon as the cap is passed, so the work is
// bounded too, not only the result. An unbalanced brace is left as it is.
func expand(pattern string) ([]string, bool) {
	out := []string{""}
	for pattern != "" {
		open := strings.IndexByte(pattern, '{')
		close, commas := group(pattern, open)
		if open < 0 || close < 0 {
			for i := range out {
				out[i] += pattern
			}
			return out, true
		}
		literal := pattern[:open]
		var alts []string
		start := open + 1
		for _, c := range append(commas, close) {
			sub, ok := expand(pattern[start:c])
			if !ok {
				return nil, false
			}
			alts = append(alts, sub...)
			start = c + 1
		}
		if len(out)*len(alts) > maxAlternatives {
			return nil, false
		}
		next := make([]string, 0, len(out)*len(alts))
		for _, prefix := range out {
			for _, a := range alts {
				next = append(next, prefix+literal+a)
			}
		}
		out, pattern = next, pattern[close+1:]
	}
	return out, true
}

// group finds the } closing the { at open, and the commas at its own depth.
// close is -1 when there is no group or it never closes.
func group(pattern string, open int) (close int, commas []int) {
	if open < 0 {
		return -1, nil
	}
	depth := 0
	for i := open; i < len(pattern); i++ {
		switch pattern[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, commas
			}
		case ',':
			if depth == 1 {
				commas = append(commas, i)
			}
		}
	}
	return -1, nil
}
