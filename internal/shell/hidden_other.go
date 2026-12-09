//go:build !windows

package shell

import (
	"io/fs"
	"strings"
)

// hiddenEntry reports whether PowerShell leaves a directory entry out of a
// wildcard's matches without -Force: on Linux and macOS pwsh hides a name
// starting with a dot.
func hiddenEntry(e fs.DirEntry) (hidden, ok bool) {
	return strings.HasPrefix(e.Name(), "."), true
}
