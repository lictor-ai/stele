package shell

import (
	"path"
	"path/filepath"
	"strings"
)

// chrootUnnamed is results.chroot while a sudo -R runs a command in a root
// folder stele cannot name (D119).
const chrootUnnamed = "\x00"

// remapChars are the characters Git Bash writes in a file name as U+F000 plus
// the character, as Windows forbids them (#207, #279).
const remapChars = `"*:<>?|`

// cygwinName is the name Git Bash gives a relative path t on Windows: each of
// " * : < > ? | and each control character in its last part written as U+F000
// plus the character. A folder part holding one is not ok: it is not placed
// (#279).
func cygwinName(t string) (string, bool) {
	i := strings.LastIndexAny(t, `/\`)
	if strings.IndexFunc(t[:i+1], mapped) >= 0 {
		return "", false
	}
	var b strings.Builder
	b.WriteString(t[:i+1])
	for _, r := range t[i+1:] {
		if mapped(r) {
			r += 0xF000
		}
		b.WriteRune(r)
	}
	return b.String(), true
}

// mapped reports whether Git Bash writes r in a name as U+F000 plus r.
func mapped(r rune) bool {
	return 0 < r && r < 0x20 || r < 0x80 && strings.IndexByte(remapChars, byte(r)) >= 0
}

// rebase puts the absolute path under the root folder jail.
func rebase(jail, path string) (string, bool) {
	return short(filepath.Join(jail, path))
}

// jail names the root folder sudo -R gives a command, as a path outside it. A
// folder stele cannot name, a second chroot, or any on Windows, where sudo
// is not Git Bash's, is Over (D119).
func (p *parser) jail(ws []word) string {
	w := ws[0]
	if len(ws) > 1 || p.res.chroot != "" || windows || w.dynamic || w.glob || w.split || w.braced || w.tilde || w.text == "" {
		p.res.over = true
		return chrootUnnamed
	}
	p.quiet = true
	to, ok := p.resolve(w)
	p.quiet = false
	if !ok {
		p.res.over = true
		return chrootUnnamed
	}
	return to
}

// baseName is the last part of the path n. Git Bash's cp drops a leading
// one-letter X: of the written name, as a drive (cp q:y.go d is d/y.go, cp
// C:k d is d/k), but only at the start of the word: cp sub/q:y.go d is
// d/q:y.go, which resolve maps, and ab:c.go keeps its colon too (#279).
func baseName(n string) string {
	if windows {
		n = strings.ReplaceAll(n, `\`, "/")
		if len(n) >= 2 && letter(n[0]) && n[1] == ':' {
			n = n[2:]
		}
	}
	return path.Base(n)
}
