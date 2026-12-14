package shell

import (
	"fmt"
	"os"
	"path/filepath"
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

// Matches past the 1,000 a command's globs may take are dropped, and the
// read says so, though there are fewer than maxTargets different files (#229).
func TestReadOverGlob(t *testing.T) {
	cwd := t.TempDir()
	mk(t, cwd, "d", 60)
	star := func(n int, sep, pre string) string { return pre + strings.Repeat("d/*"+sep, n) }
	for _, c := range []struct {
		name, bash, ps string
		over           bool
	}{
		{"within the budget", star(16, " ", "sed -i s/a/b/ "), star(16, ",", "Remove-Item ") + "x", false},
		{"past it", star(17, " ", "sed -i s/a/b/ "), star(17, ",", "Remove-Item ") + "x", true},
	} {
		if got := Read(c.bash, cwd); got.Over != c.over {
			t.Errorf("bash %s: Over = %v, want %v (%d targets, %d unknown)", c.name, got.Over, c.over, len(got.Targets), got.Unknown)
		}
		if got := ReadPowerShell(c.ps, cwd); got.Over != c.over {
			t.Errorf("PowerShell %s: Over = %v, want %v (%d targets, %d unknown)", c.name, got.Over, c.over, len(got.Targets), got.Unknown)
		}
	}
}

// mk makes n files in the folder dir under cwd.
func mk(t *testing.T, cwd, dir string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(cwd, dir), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		if err := os.WriteFile(filepath.Join(cwd, dir, fmt.Sprintf("f%02d", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A command with a CR LF line continuation is not read at all (#229).
func TestReadOverCRLF(t *testing.T) {
	if !Read("echo x \\\r\n > a.go", t.TempDir()).Over {
		t.Error("a CR LF continuation is not Over")
	}
	if !Read("eval 'echo x \\\r\n > a.go'", t.TempDir()).Over {
		t.Error("an eval with a CR LF continuation is not Over")
	}
}

// A word whose value is unknown, or a path too long, is plain unknown: the
// rest of the command is read (#229).
func TestReadNotOver(t *testing.T) {
	cwd := t.TempDir()
	for _, command := range []string{"echo x > $RANDOM/a.go", "echo x > " + strings.Repeat("a/", maxPath) + "x", "echo $(date) > a.go"} {
		if got := Read(command, cwd); got.Over || got.Unknown == 0 && len(got.Targets) == 0 {
			t.Errorf("%.40q: Over = %v, %d unknown, %d targets", command, got.Over, got.Unknown, len(got.Targets))
		}
	}
}

// A cd to a directory too long to follow, whose value is known, is Over; one
// to a variable stele cannot know is Over too, since the folder is not known (D101, D113).
func TestReadOverLongCd(t *testing.T) {
	cwd := t.TempDir()
	long := strings.Repeat("a/", maxPath)
	for _, c := range []struct {
		name, bash, ps string
		over           bool
	}{
		{"long", "cd " + long + " || true; echo x > secret.go", "cd " + long + "; 'x' > secret.go", true},
		{"pushd", "pushd " + long + "; echo x > secret.go", "Push-Location " + long + "; 'x' > secret.go", true},
		{"unknown", "cd $RANDOM; echo x > secret.go", "cd $env:NOPE_X; 'x' > secret.go", true},
		{"short", "cd sub; echo x > secret.go", "cd sub; 'x' > secret.go", false},
	} {
		if got := Read(c.bash, cwd); got.Over != c.over {
			t.Errorf("bash %s: Over = %v, want %v", c.name, got.Over, c.over)
		}
		if got := ReadPowerShell(c.ps, cwd); got.Over != c.over {
			t.Errorf("PowerShell %s: Over = %v, want %v", c.name, got.Over, c.over)
		}
	}
}
