package safefile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// maxHops bounds the links Resolve follows, against a loop.
const maxHops = 32

// ErrStop is what a look given to ResolveWith returns, wrapped or not, to make
// it give up: a caller's budget of looks is spent, say.
var ErrStop = errors.New("no more looks")

// Resolve returns where a write to file lands, following each link on the
// way, a dangling final one included, which a write would create. It follows
// Windows junctions too, which filepath.EvalSymlinks does not. ok is false
// when it cannot tell.
func Resolve(file string) (string, bool) {
	return ResolveWith(file, os.Lstat, os.Readlink)
}

// ResolveWith is Resolve looking at each part of the path with lstat and
// reading links with readlink, which a caller can count or cache. It looks at
// each part once, from the top, and stops at the first that does not exist
// when Plain says nothing below it can (#209): nothing there is a link. It
// gives up, ok false, when lstat or readlink returns ErrStop.
func ResolveWith(file string, lstat func(string) (fs.FileInfo, error), readlink func(string) (string, error)) (string, bool) {
	p := filepath.Clean(file)
	sep := string(filepath.Separator)
	for hops := 0; ; {
		vol := filepath.VolumeName(p)
		if !strings.HasPrefix(p[len(vol):], sep) {
			p = vol + sep + p[len(vol):] // read from the root, as the parts were joined to it
		}
		top := len(vol) + 1 // the root's length
		if top >= len(p) {  // the root alone
			if _, err := lstat(p); errors.Is(err, ErrStop) {
				return "", false
			}
			return p, true
		}
		next := ""
		plain := true
		for start := top; start <= len(p); {
			end := strings.IndexByte(p[start:], filepath.Separator)
			if end < 0 {
				end = len(p)
			} else {
				end += start
			}
			step := p[:end]
			plain = plain && Plain(p[start:end])
			info, err := lstat(step)
			if errors.Is(err, ErrStop) {
				return "", false
			}
			start = end + 1
			if err != nil {
				if plain && errors.Is(err, fs.ErrNotExist) {
					return p, true // nothing below a path that is not there exists
				}
				continue // a directory the write would create
			}
			if info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
				continue // a plain directory
			}
			to, err := readlink(step)
			if errors.Is(err, ErrStop) {
				return "", false
			}
			if err != nil {
				continue // a reparse point that is not a link
			}
			if !filepath.IsAbs(to) {
				to = filepath.Join(p[:max(top, strings.LastIndexByte(step, filepath.Separator))], to)
			}
			next = to
			if end < len(p) {
				next = filepath.Join(to, p[end+1:])
			}
			break
		}
		if next == "" {
			return p, true
		}
		if hops++; hops > maxHops {
			return "", false
		}
		p = filepath.Clean(next)
	}
}

// windows is whether names follow Windows rules; tests replace it.
var windows = runtime.GOOS == "windows"

// Plain reports whether name, one part of a path, is read as written
// wherever it is in a path, so that when a path ending in it does not exist,
// no path below it does. On Windows a name ending in a dot or a space is
// trimmed at the end of a path but not inside one, or the other way with a
// long path's \\?\ prefix, a device name such as NUL is a device only at the
// end, and a colon names a stream: none is plain there.
func Plain(name string) bool {
	if !windows {
		return true
	}
	if name == "" || strings.ContainsRune(name, ':') || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	return !(strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT"))
}
