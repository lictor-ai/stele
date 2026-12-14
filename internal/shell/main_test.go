package shell

import (
	"os"
	"testing"
	"time"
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
	old, limit, total := folderExists, lookLimit, lookTotal
	folderExists = isDir
	lookLimit, lookTotal = 5*time.Second, 30*time.Second // a slow runner is not a stall
	t.Cleanup(func() { folderExists, lookLimit, lookTotal = old, limit, total })
}
