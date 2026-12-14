package shell

import (
	"os"
	"testing"
)

// TestMain clears BASH_ENV, which makes every unquoted expansion unknown
// (#224): the tests do not depend on the developer's environment. Those
// about BASH_ENV set it themselves.
func TestMain(m *testing.M) {
	os.Unsetenv("BASH_ENV")
	// Most tests cd to folders that are not there: a change of folder is taken
	// to succeed. The tests about a missing folder look at the disk (realFolders).
	folderExists = func(string) bool { return true }
	os.Exit(m.Run())
}

// realFolders makes a change of folder look at the disk, as it does outside
// the tests (D106).
func realFolders(t *testing.T) {
	t.Helper()
	old := folderExists
	folderExists = isDir
	t.Cleanup(func() { folderExists = old })
}
