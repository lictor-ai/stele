//go:build windows

package shell

import (
	"io/fs"
	"syscall"
)

// hiddenEntry reports whether PowerShell leaves a directory entry out of a
// wildcard's matches without -Force: on Windows, one with the hidden
// attribute. ok is false when stele cannot tell.
func hiddenEntry(e fs.DirEntry) (hidden, ok bool) {
	info, err := e.Info()
	if err != nil {
		return false, false
	}
	a, isAttr := info.Sys().(*syscall.Win32FileAttributeData)
	if !isAttr {
		return false, false
	}
	return a.FileAttributes&syscall.FILE_ATTRIBUTE_HIDDEN != 0, true
}
