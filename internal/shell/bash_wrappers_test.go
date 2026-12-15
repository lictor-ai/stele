package shell

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// An external wrapper runs cd, pushd, popd and the assignment builtins as
// programs of their own, which move nothing of the shell's; command, builtin
// and time are the shell's own and still do (D119, #270).
func TestBashExternalWrapperBuiltins(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		command string
		want    []string
	}{
		// What bash does: the write is in the folder it started in.
		{`env cd exists; echo x > a`, []string{"a"}},
		{`nohup cd exists; echo x > a`, []string{"a"}},
		{`timeout 5 cd exists; echo x > a`, []string{"a"}},
		{`nice cd exists; echo x > a`, []string{"a"}},
		{`nice -n 5 cd exists; echo x > a`, []string{"a"}},
		{`sudo cd exists; echo x > a`, []string{"a"}},
		{`sudo -u root cd exists; echo x > a`, []string{"a"}},
		{`stdbuf -o0 cd exists; echo x > a`, []string{"a"}},
		{`ionice -c3 cd exists; echo x > a`, []string{"a"}},
		{`setsid cd exists; echo x > a`, []string{"a"}},
		{`chrt 1 cd exists; echo x > a`, []string{"a"}},
		{`taskset 1 cd exists; echo x > a`, []string{"a"}},
		{`xargs cd exists; echo x > a`, []string{"a"}},
		{`env pushd exists; echo x > a`, []string{"a"}},
		{`env cd exists && echo x > a`, []string{"a"}},
		{`cd exists; env cd internal; echo x > a`, []string{"exists/a"}},
		{`sudo env cd exists; echo x > a`, []string{"a"}},
		{`command sudo cd exists; echo x > a`, []string{"a"}},
		{`sudo command cd exists; echo x > a`, []string{"a"}},
		{`cd exists; env popd; echo x > a`, []string{"exists/a"}},
		// exec replaces the shell: nothing after it runs. stele reads on, as it
		// does after exit, and reports the write where the shell was.
		{`exec cd exists; echo x > a`, []string{"a"}},
		// The shell's own.
		{`command cd exists; echo x > a`, []string{"exists/a"}},
		{`builtin cd exists; echo x > a`, []string{"exists/a"}},
		{`time cd exists; echo x > a`, []string{"exists/a"}},
		{`time -p cd exists; echo x > a`, []string{"exists/a"}},
		{`command pushd exists; echo x > a`, []string{"exists/a"}},
		// A program of that name is a program.
		{`/usr/bin/time cd exists; echo x > a`, []string{"a"}},
		{`/usr/bin/command cd exists; echo x > a`, []string{"a"}},
		// export, declare, readonly and local set nothing here.
		{`X=docs; env export X=exists; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; sudo declare X=exists; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; nohup readonly X=exists; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; command export X=exists; echo x > $X/f`, []string{"exists/f"}},
		{`X=docs; export X=exists; echo x > $X/f`, []string{"exists/f"}},
		// Controls: what the wrappers run is still read.
		{`env FOO=1 make > out`, []string{"out"}},
		{`sudo -u x touch a`, []string{"a"}},
		{`nohup cmd > log &`, []string{"log"}},
		{`timeout 5 make`, nil},
		{`timeout 5 touch a`, []string{"a"}},
		{`setsid touch a`, []string{"a"}},
		{`env -C docs touch a`, []string{"docs/a"}},
		{`sudo -D docs touch a`, []string{"docs/a"}},
		{`env -C docs cd internal; echo x > a`, []string{"a"}},
		{`nohup bash -c 'cd exists; echo x > a'`, []string{"exists/a"}},
		{`cd exists; sudo -u x touch a`, []string{"exists/a"}},
		{`cd exists; nohup tee a`, []string{"exists/a"}},
	} {
		t.Run(tt.command, func(t *testing.T) {
			dir := andOrRoot(t)
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if r.Over || r.Unknown != 0 || !(slices.Equal(got, tt.want) || len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("targets %v, unknown %d, over %v; want %v, 0, false", got, r.Unknown, r.Over, tt.want)
			}
		})
	}
}

// env -S splits its string into the command and its words, at blanks and
// outside quotes. A string it reads in other ways asks (D119, #270).
func TestBashEnvSplitString(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		command string
		over    bool
		want    []string
	}{
		{`env -S 'touch a'`, false, []string{"a"}},
		{`env -S 'touch a b'`, false, []string{"a", "b"}},
		{`env -S"touch a"`, false, []string{"a"}},
		{`env --split-string='touch a'`, false, []string{"a"}},
		{`env --split-string 'touch a'`, false, []string{"a"}},
		{`env --split=touch\ a`, false, []string{"a"}},
		{`env -i -S 'touch a'`, false, []string{"a"}},
		{`env -iS 'touch a'`, false, []string{"a"}},
		{`env -S 'FOO=1 touch a'`, false, []string{"a"}},
		{`env -S 'FOO=1 BAR=2 touch a'`, false, []string{"a"}},
		{`env -S 'touch a' b`, false, []string{"a", "b"}},
		{`env -S 'env -u X touch a'`, false, []string{"a"}},
		{`env -S 'touch   "a b"  '"'c d'"`, false, []string{"a b", "c d"}},
		{`env -S "tee 'x y'"`, false, []string{"x y"}},
		{`env -S 'touch "a"b'`, false, []string{"ab"}},
		{`env -S 'touch ""' x`, false, []string{"x"}},
		{`env -S '  touch a  '`, false, []string{"a"}},
		{"env -S 'touch\ta'", false, []string{"a"}},
		{`env -S 'touch a' > log`, false, []string{"log", "a"}},
		{`env -S 'cd exists' ; echo x > a`, false, []string{"a"}},
		{`X=docs; env -S 'touch a'; echo > $X/f`, false, []string{"a", "docs/f"}},
		{`env -S 'make'`, false, nil},
		{`env -S ''  touch a`, false, []string{"a"}},
		{`env -C docs -S 'touch a'`, false, []string{"docs/a"}},
		{`sudo env -S 'touch a'`, false, []string{"a"}},
		// A string env reads in ways stele does not follow.
		{`env -S 'touch $X'`, true, nil},
		{`env -S 'touch ${X}'`, true, nil},
		{`env -S 'touch a\ b'`, true, nil},
		{`env -S 'touch a\_b'`, true, nil},
		{`env -S "touch 'a"`, true, nil},
		{`env -S 'touch "a'`, true, nil},
		{`env -S '#touch a'`, true, nil},
		{`env -S "$X"`, true, nil},
		{`env -S "$X touch a"`, true, nil},
		{`env -S touch*`, true, nil},
		{`env -S`, false, nil},
	} {
		t.Run(tt.command, func(t *testing.T) {
			dir := andOrRoot(t)
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v)", r.Over, tt.over, got)
			}
			if !tt.over && !(slices.Equal(got, tt.want) || len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("targets %v, want %v", got, tt.want)
			}
		})
	}
}

// sudo -R and --chroot take their folder, and a path the command writes is in
// the jail. A relative path, a glob or a jail stele cannot name asks (D119, #270).
func TestBashSudoChroot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sudo is not Git Bash's: every chroot asks there, below")
	}
	realFolders(t)
	for _, tt := range []struct {
		command string
		over    bool
		want    []string
	}{
		{`sudo -R {ROOT}/docs touch /a`, false, []string{"docs/a"}},
		{`sudo -R {ROOT}/docs touch /x/y`, false, []string{"docs/x/y"}},
		{`sudo -R {ROOT}/docs touch /a /b`, false, []string{"docs/a", "docs/b"}},
		{`sudo -R{ROOT}/docs touch /a`, false, []string{"docs/a"}},
		{`sudo --chroot={ROOT}/docs touch /a`, false, []string{"docs/a"}},
		{`sudo --chroot {ROOT}/docs touch /a`, false, []string{"docs/a"}},
		{`sudo --chr={ROOT}/docs touch /a`, false, []string{"docs/a"}},
		{`sudo -u x -R {ROOT}/docs touch /a`, false, []string{"docs/a"}},
		{`sudo -R {ROOT}/docs -u x touch /a`, false, []string{"docs/a"}},
		{`sudo -R docs touch /a`, false, []string{"docs/a"}},
		{`cd exists; sudo -R ../docs touch /a`, false, []string{"docs/a"}},
		{`sudo -R {ROOT}/docs tee /etc/x`, false, []string{"docs/etc/x"}},
		{`sudo -R {ROOT}/docs cp /a /b`, false, []string{"docs/b"}},
		{`sudo -R {ROOT}/docs rm /a`, false, []string{"docs/a"}},
		{`sudo -R {ROOT}/docs bash -c 'echo > /a'`, false, []string{"docs/a"}},
		{`sudo -R {ROOT}/docs touch /a; touch b`, false, []string{"docs/a", "b"}},
		// The redirection is the calling shell's, outside the jail.
		{`sudo -R {ROOT}/docs touch /a > out`, false, []string{"out", "docs/a"}},
		// The command is not run by sudo's own name.
		{`sudo -R {ROOT}/docs make`, false, nil},
		// Not placed: it asks.
		{`sudo -R {ROOT}/docs touch a`, true, nil},
		{`sudo -R {ROOT}/docs sh -c 'echo > a'`, true, nil},
		{`sudo -R {ROOT}/docs rm /a*`, true, nil},
		{`sudo -R {ROOT}/docs cp /a* /b`, true, nil},
		{`sudo -R $RANDOM touch /a`, true, nil},
		{`sudo -R "$RANDOM/x" touch /a`, true, nil},
		{`sudo -R '' touch /a`, true, nil},
		{`sudo -R /j* touch /a`, true, nil},
		{`sudo -R {ROOT}/docs sudo -R /x touch /a`, true, nil},
		{`cd $RANDOM; sudo -R docs touch /a`, true, nil},
	} {
		t.Run(tt.command, func(t *testing.T) {
			dir := andOrRoot(t)
			command := strings.ReplaceAll(tt.command, "{ROOT}", filepath.ToSlash(dir))
			r := Read(command, dir)
			got := rels(t, r, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v)", r.Over, tt.over, got)
			}
			if !tt.over && !(slices.Equal(got, tt.want) || len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("targets %v, want %v", got, tt.want)
			}
		})
	}
	// What follows the command is not in the jail.
	dir := andOrRoot(t)
	r := Read("sudo -R "+filepath.ToSlash(dir)+"/docs touch /a; touch /b", dir)
	if len(r.Targets) != 2 || r.Over || r.Targets[0].Path != filepath.Join(dir, "docs", "a") || r.Targets[1].Path != filepath.FromSlash("/b") {
		t.Errorf("a path after the command is not in the jail: %v, over %v", r.Targets, r.Over)
	}
}

// On Windows no chroot is placed.
func TestBashSudoChrootWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows")
	}
	r := Read("sudo -R C:/jail touch a", t.TempDir())
	if !r.Over {
		t.Errorf("a chroot on Windows is not Over: %+v", r)
	}
}

// Git Bash writes " * : < > ? | in a name as U+F000 plus the character (#207,
// #279): a relative name is placed so on Windows, where a folder part holding
// one, a drive, and a name in a mount stele does not know ask. Elsewhere they
// are ordinary names.
func TestBashRemappedNames(t *testing.T) {
	dir := t.TempDir()
	m := func(s string) string { // the name Git Bash writes
		var b strings.Builder
		for _, r := range s {
			if strings.ContainsRune(remapChars, r) {
				r += 0xF000
			}
			b.WriteRune(r)
		}
		return b.String()
	}
	type row struct {
		os      string // "" for every system, else "windows" or "unix"
		command string
		want    []string // names, relative to dir, as Git Bash writes them
		over    bool
	}
	for _, tt := range []row{
		{"windows", `echo > ab:c.go`, []string{m("ab:c.go")}, false},
		{"windows", `touch ab:c`, []string{m("ab:c")}, false},
		{"windows", `echo > 'a"b'`, []string{m(`a"b`)}, false},
		{"windows", `echo > 'a<b'`, []string{m(`a<b`)}, false},
		{"windows", `echo > 'a>b'`, []string{m(`a>b`)}, false},
		{"windows", `echo > 'a|b'`, []string{m(`a|b`)}, false},
		{"windows", `echo > 'a*b'`, nil, false}, // may be a glob: unknown as before (#207)
		{"windows", `echo > 'a?b'`, nil, false},
		{"windows", `echo > ab:c:d`, []string{m("ab:c:d")}, false},
		{"windows", `echo > d/ab:c`, []string{"d/" + m("ab:c")}, false},
		{"windows", `echo > ./ab:c`, []string{m("ab:c")}, false},
		{"windows", `echo > d/../ab:c`, []string{m("ab:c")}, false},
		{"windows", `cp x ab:c`, []string{m("ab:c")}, false},
		{"windows", `tee ab:c`, []string{m("ab:c")}, false},
		{"windows", `mkdir ab:c`, []string{m("ab:c")}, false},
		{"windows", `rm ab:c`, []string{m("ab:c")}, false},
		{"windows", `echo > $'a\x3eb'`, []string{m("a>b")}, false},
		{"windows", `echo > "a:b.go" > c`, nil, true},
		// A folder part, a drive, a mount, a control character.
		{"windows", `echo > ab:c/f`, nil, true},
		{"windows", `echo > d/ab:c/f`, nil, true},
		{"windows", `cp x 'ab:c/'`, nil, true},
		{"windows", `echo > a:b`, nil, true},
		{"windows", `echo > /tmp/a:b`, nil, true},
		{"windows", `echo > $'a\nb'`, nil, false},
		// A drive path is not changed.
		{"windows", `echo > C:/x/a.go`, []string{"../x/a.go"}, false},
		// Not placed, as before.
		{"windows", `echo > nomatch*`, nil, true},
		// Elsewhere they are names.
		{"unix", `echo > ab:c.go`, []string{"ab:c.go"}, false},
		{"unix", `touch ab:c`, []string{"ab:c"}, false},
		{"unix", `echo > 'a"b'`, []string{`a"b`}, false},
		{"unix", `echo > 'a|b'`, []string{"a|b"}, false},
		{"unix", `echo > ab:c/f`, []string{"ab:c/f"}, false},
		{"unix", `echo > a:b`, []string{"a:b"}, false},
	} {
		if tt.os == "windows" && runtime.GOOS != "windows" || tt.os == "unix" && runtime.GOOS == "windows" {
			continue
		}
		t.Run(tt.command, func(t *testing.T) {
			r := Read(tt.command, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (%v)", r.Over, tt.over, r.Targets)
			}
			if tt.over {
				return
			}
			var want []string
			for _, w := range tt.want {
				want = append(want, filepath.ToSlash(filepath.Join(dir, filepath.FromSlash(w))))
			}
			var got []string
			for _, g := range r.Targets {
				got = append(got, filepath.ToSlash(g.Path))
			}
			if tt.command == "echo > C:/x/a.go" {
				want = []string{"C:/x/a.go"}
			}
			if !slices.Equal(got, want) && !(len(got) == 0 && len(want) == 0) {
				t.Errorf("targets %q, want %q", got, want)
			}
		})
	}
}
