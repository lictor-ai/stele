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
	os.Exit(m.Run())
}
