package shell

import (
	"fmt"
	"strings"
	"testing"
)

// names is n file names, a00 a01 ...
func names(n int) string {
	var w []string
	for i := range n {
		w = append(w, fmt.Sprintf("a%02d", i))
	}
	return strings.Join(w, " ")
}

// A target past the cap is reported as dropped, in both dialects; duplicates
// and a command within the cap are not (#229).
func TestReadOver(t *testing.T) {
	cwd := t.TempDir()
	for _, c := range []struct {
		name, bash, ps string
		over           bool
	}{
		{"within the cap", "touch " + names(maxTargets), "ni " + strings.ReplaceAll(names(maxTargets), " ", ",") + " -Force", false},
		{"the cap and a redirect", "touch " + names(maxTargets) + "; echo x > secret.go", "ni " + strings.ReplaceAll(names(maxTargets), " ", ",") + " -Force; 'x' > secret.go", true},
		{"a duplicate past the cap", "touch " + names(maxTargets) + "; echo x > a00", "ni " + strings.ReplaceAll(names(maxTargets), " ", ",") + " -Force; 'x' > a00", false},
		{"nested", "bash -c 'touch " + names(maxTargets) + "; echo x > secret.go'", `bash -c "touch ` + names(maxTargets) + `; echo x > secret.go"`, true},
	} {
		if got := Read(c.bash, cwd); got.Over != c.over {
			t.Errorf("bash %s: Over = %v, want %v (%d targets)", c.name, got.Over, c.over, len(got.Targets))
		}
		if got := ReadPowerShell(c.ps, cwd); got.Over != c.over {
			t.Errorf("PowerShell %s: Over = %v, want %v (%d targets)", c.name, got.Over, c.over, len(got.Targets))
		}
	}
	if !Read(strings.Repeat("x", maxCommand+1), cwd).Over || !ReadPowerShell(strings.Repeat("x", maxCommand+1), cwd).Over {
		t.Error("a command too long to read is not Over")
	}
}
