package shell

import (
	"path/filepath"
	"strings"
)

// repoTarget is repoRoot for PowerShell: the argument of a cd that is
// (git rev-parse --show-toplevel), $(…) or "$(…)" of it, or --show-cdup, which
// names the same folder. The location is known, and nothing made git another
// program or pointed it at another repository (D113).
func (p *psReader) repoTarget(t psTok) (string, bool) {
	var st []psStmt
	switch {
	case t.kind == psGroupK && !t.array && !t.comma && len(t.group) == 1:
		st = t.group
	case t.kind == psWordK && t.dynamic && t.text == "" && !t.param && !t.comma && !t.deep && len(t.subs) == 1:
		st = t.subs
	default:
		return "", false
	}
	toks := st[0].toks
	if len(toks) != 3 || st[0].piped || st[0].out || st[0].blk {
		return "", false
	}
	for i, want := range []string{"git", "rev-parse", ""} {
		u := toks[i]
		if u.kind != psWordK || u.quoted || u.dynamic || u.comma || len(u.subs) > 0 || i == 0 && u.param {
			return "", false
		}
		if want != "" && !strings.EqualFold(u.text, want) {
			return "", false
		}
	}
	if o := strings.ToLower(toks[2].text); o != "--show-toplevel" && o != "--show-cdup" {
		return "", false
	}
	if !p.dirOK || p.dirLost || p.dirMissing || p.dirSess || p.dirParam || p.remote > 0 || p.cur != nil || p.async > 0 ||
		p.blind || p.persist || p.alias || p.pathSet || p.fns["git"] || p.fns["git.exe"] || p.set[allEnv] {
		return "", false
	}
	for _, n := range append([]string{"PATH"}, gitEnv...) {
		k := "env:" + strings.ToLower(n)
		if _, ok := p.vars[k]; ok || p.set[k] || p.res.env(n) != "" && n != "PATH" {
			return "", false
		}
	}
	start := filepath.Clean(p.dir)
	root, ok := p.res.repoRoot(start)
	// git may fail, and then the location stays: the commands are in the root or
	// in the folder they started in. PowerShell does not follow two folders at
	// once, so it is placed only when they are the same (D113).
	if ok && !(root == start || windows && strings.EqualFold(root, start)) {
		return "", false
	}
	return root, ok
}

// homeSet reports whether the command set the environment variables ~ may be
// read from: it is then not the home the hook has (D113).
func (p *psReader) homeSet() bool {
	if p.set[allEnv] {
		return true
	}
	for _, k := range []string{"env:userprofile", "env:home", "env:homedrive", "env:homepath"} {
		if _, ok := p.vars[k]; ok || p.set[k] {
			return true
		}
	}
	return false
}
