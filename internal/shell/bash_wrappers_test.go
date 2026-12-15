package shell

import (
	"os"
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
		// The calling shell expands a source glob before sudo starts, outside the jail.
		{`sudo -R {ROOT}/docs cp /a* /b`, false, []string{"docs/b"}},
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
			if mapped(r) {
				r += 0xF000
			}
			b.WriteRune(r)
		}
		return b.String()
	}
	folder := "fo:ld"
	if windows {
		folder = m(folder)
	}
	for _, d := range []string{"d", folder} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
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
		{"windows", `echo > 'a*b'`, []string{m("a*b")}, false},
		{"windows", `echo > 'a?b'`, []string{m("a?b")}, false},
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
		{"windows", `echo > $'a\nb'`, []string{m("a\nb")}, false},
		{"windows", `X='a*b.go'; echo > "$X"`, []string{m("a*b.go")}, false},
		{"windows", `echo > a*b.go`, nil, true},
		{"windows", `cp 'x:y.go' d`, []string{"d/y.go"}, false}, // Git Bash drops a one-letter drive prefix of the word
		{"windows", `cp C:k d`, []string{"d/k"}, false},
		{"windows", `cp 'ab:c.go' d`, []string{"d/" + m("ab:c.go")}, false},
		{"windows", `cp 'sub/q:y.go' d`, []string{"d/" + m("q:y.go")}, false},
		{"unix", `cp 'x:y.go' d`, []string{"d/x:y.go"}, false},
		{"unix", `cp 'ab:c.go' d`, []string{"d/ab:c.go"}, false},
		{"windows", `cp a.go 'fo:ld'`, nil, true},
		{"unix", `cp a.go 'fo:ld'`, []string{"fo:ld/a.go"}, false},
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

// time is the shell's keyword only as the unquoted first word of a command:
// after an assignment or another wrapper, quoted or written \time, it is a
// program, and a cd in it moves nothing (D119).
func TestBashTimeKeyword(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		command string
		want    []string
	}{
		{`time cd exists; echo x > a`, []string{"exists/a"}},
		{`time -p cd exists; echo x > a`, []string{"exists/a"}},
		{`echo | time cd exists; echo x > a`, []string{"a"}},
		{`X=1 time cd exists; echo x > a`, []string{"a"}},
		{`\time cd exists; echo x > a`, []string{"a"}},
		{`"time" cd exists; echo x > a`, []string{"a"}},
		{`'time' cd exists; echo x > a`, []string{"a"}},
		{`command time cd exists; echo x > a`, []string{"a"}},
		{`env time cd exists; echo x > a`, []string{"a"}},
		{`time sudo cd exists; echo x > a`, []string{"a"}},
		// command -v and -V print: they run nothing.
		{`command -v cd exists; echo x > a`, []string{"a"}},
		{`command -V cd; echo x > a`, []string{"a"}},
		{`command -pv cd exists; echo x > a`, []string{"a"}},
		{`command -p cd exists; echo x > a`, []string{"exists/a"}},
		{`command -v touch a`, nil},
	} {
		t.Run(tt.command, func(t *testing.T) {
			dir := andOrRoot(t)
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if r.Over || !(slices.Equal(got, tt.want) || len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("targets %v, over %v; want %v", got, r.Over, tt.want)
			}
		})
	}
}

// An external wrapper runs every builtin as a program: none changes a variable,
// the arguments, the traps or the functions of this shell (D119).
func TestBashExternalWrapperState(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		command string
		want    []string
	}{
		{`X=docs; env unset X; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; sudo read X; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; nohup mapfile X; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; env getopts a X; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; env source x; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; env . x; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; env eval 'X=exists'; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; env trap 'X=exists' EXIT; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; env set -- a; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; env shift; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; env alias a=b; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; env hash -r; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; env wait; echo x > $X/f`, []string{"docs/f"}},
		{`X=docs; env let X=1; echo x > $X/f`, []string{"docs/f"}},
		// Its own: they do.
		{`X=docs; unset X; echo x > $X/f`, nil},
		{`X=docs; command unset X; echo x > $X/f`, nil},
	} {
		t.Run(tt.command, func(t *testing.T) {
			dir := andOrRoot(t)
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if tt.want == nil {
				if len(got) != 0 {
					t.Errorf("targets %v, want none", got)
				}
				return
			}
			if r.Over || !slices.Equal(got, tt.want) {
				t.Errorf("targets %v, over %v; want %v", got, r.Over, tt.want)
			}
		})
	}
}

// The options of a wrapper, long ones with a value in a word of its own too, are
// skipped to reach the command; one stele does not know asks (D119).
func TestBashWrapperOptions(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		command string
		over    bool
		want    []string
	}{
		{`sudo --user root touch a`, false, []string{"a"}},
		{`sudo --user=root touch a`, false, []string{"a"}},
		{`sudo --use root touch a`, false, []string{"a"}},
		{`sudo -T 10 touch a`, false, []string{"a"}},
		{`sudo -nH touch a`, false, []string{"a"}},
		{`sudo -E -n make > out`, false, []string{"out"}},
		{`sudo --preserve-env=PATH touch a`, false, []string{"a"}},
		{`sudo --non-interactive touch a`, false, []string{"a"}},
		{`sudo --group wheel --host h touch a`, false, []string{"a"}},
		{`timeout --signal KILL 5 touch a`, false, []string{"a"}},
		{`timeout --kill-after 1 5 touch a`, false, []string{"a"}},
		{`timeout -k 1 -s KILL 5 touch a`, false, []string{"a"}},
		{`timeout -sKILL 5 touch a`, false, []string{"a"}},
		{`timeout --foreground 5 touch a`, false, []string{"a"}},
		{`timeout --preserve-status 5 touch a`, false, []string{"a"}},
		{`nice --adjustment 5 touch a`, false, []string{"a"}},
		{`nice --adjustment=5 touch a`, false, []string{"a"}},
		{`nice -5 touch a`, false, []string{"a"}},
		{`nice -n5 touch a`, false, []string{"a"}},
		{`env --unset X touch a`, false, []string{"a"}},
		{`env -u X -u Y touch a`, false, []string{"a"}},
		{`env -i -0 touch a`, false, []string{"a"}},
		{`env --ignore-environment touch a`, false, []string{"a"}},
		{`env --argv0 x touch a`, false, []string{"a"}},
		{`env -- touch a`, false, []string{"a"}},
		{`stdbuf --output L touch a`, false, []string{"a"}},
		{`stdbuf -oL -eL touch a`, false, []string{"a"}},
		{`ionice --class 2 touch a`, false, []string{"a"}},
		{`ionice -c 2 -n 7 touch a`, false, []string{"a"}},
		{`ionice -t touch a`, false, []string{"a"}},
		{`setsid -w touch a`, false, []string{"a"}},
		{`setsid --fork --wait touch a`, false, []string{"a"}},
		{`chrt -f 1 touch a`, false, []string{"a"}},
		{`chrt --fifo 1 touch a`, false, []string{"a"}},
		{`chrt 0 touch a`, false, []string{"a"}},
		{`taskset 0x1 touch a`, false, []string{"a"}},
		{`taskset -c 0,1 touch a`, false, []string{"a"}},
		{`taskset --cpu-list 0 touch a`, false, []string{"a"}},
		{`nohup nice -n 5 timeout --signal KILL 5 touch a`, false, []string{"a"}},
		{`exec -a x touch a`, false, []string{"a"}},
		{`/usr/bin/time -o log touch a`, false, []string{"log", "a"}},
		// Unknown options.
		{`sudo --bogus touch a`, true, nil},
		{`sudo -Z touch a`, true, nil},
		{`sudo --s touch a`, true, nil},
		{`timeout --bogus 5 touch a`, true, nil},
		{`nice -x touch a`, true, nil},
		{`env -x touch a`, true, nil},
		{`env --bogus touch a`, true, nil},
		{`stdbuf -x touch a`, true, nil},
		{`ionice -Z touch a`, true, nil},
		{`setsid -Z touch a`, true, nil},
		{`chrt -Z 1 touch a`, true, nil},
		{`nohup -x touch a`, true, nil},
	} {
		t.Run(tt.command, func(t *testing.T) {
			dir := andOrRoot(t)
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v)", r.Over, tt.over, got)
			}
			if !tt.over && !slices.Equal(got, tt.want) {
				t.Errorf("targets %v, want %v", got, tt.want)
			}
		})
	}
}

// xargs runs a command on words it reads. It asks only when that command writes
// the files it is given, as stele reads it alone (rm, cp, touch, sed -i,
// gofmt -w, a git subcommand that changes the tree), is a shell or eval, or
// cannot be named; looking through wrappers. Any other does not, as without
// xargs (D119).
func TestBashXargs(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		command string
		over    bool
		want    []string
	}{
		{`ls | xargs -I{} touch out/{}`, true, nil},
		{`ls | xargs rm`, true, nil},
		{`ls | xargs -I {} cp {} out/`, true, nil},
		{`xargs -n1 sed -i s/a/b/`, true, nil},
		{`xargs sed -i.bak s/a/b/`, true, nil},
		{`xargs sed --in-place s/a/b/`, true, nil},
		{`xargs sed -ni p`, true, nil},
		{`xargs perl -pi -e s/a/b/`, true, nil},
		{`xargs gofmt -w`, true, nil},
		{`xargs gofmt -l -w`, true, nil},
		{`xargs mkdir -p`, true, nil},
		{`xargs chmod +x`, true, nil},
		{`xargs chown me`, true, nil},
		{`xargs tee a`, true, nil},
		{`xargs truncate -s 0`, true, nil},
		{`xargs install -m 644`, true, nil},
		{`xargs mv -t d`, true, nil},
		{`xargs ln -s`, true, nil},
		{`xargs git checkout --`, true, nil},
		{`xargs git -C d reset --hard`, true, nil},
		{`xargs git rm`, true, nil},
		{`xargs -0 sh -c 'echo x'`, true, nil},
		{`xargs bash -c 'echo x'`, true, nil},
		{`xargs eval x`, true, nil},
		{`xargs $CMD`, true, nil},
		{`xargs sudo rm`, true, nil},
		{`xargs sudo -u x rm`, true, nil},
		{`xargs env FOO=1 rm`, true, nil},
		{`xargs nice -n 5 touch`, true, nil},
		{`xargs xargs rm`, true, nil},
		{`sudo xargs rm`, true, nil},
		{`xargs --bogus grep x`, true, nil},
		{`xargs sudo -e`, true, nil},
		// Not writers: as without xargs.
		{`xargs -P4 gofmt -l`, false, nil},
		{`xargs git add`, false, nil},
		{`xargs git -C d status`, false, nil},
		{`xargs sed -n p`, false, nil},
		{`xargs sort`, false, nil},
		{`xargs go vet`, false, nil},
		{`xargs env echo`, false, nil},
		{`xargs sudo grep x`, false, nil},
		{`find . | xargs grep -l x`, false, nil},
		{`xargs echo`, false, nil},
		{`xargs`, false, nil},
		{`xargs -n 1 -P4 wc -l`, false, nil},
		{`xargs -I {} echo {}`, false, nil},
		{`xargs -I{} -0 cat`, false, nil},
		{`xargs --max-args 1 --null cat`, false, nil},
		{`xargs --replace --max-lines --eof grep x`, false, nil},
		{`xargs --replace={} --eof=x grep x`, false, nil},
		{`xargs -a list grep x`, false, nil},
		{`xargs grep x > out`, false, []string{"out"}},
	} {
		t.Run(tt.command, func(t *testing.T) {
			dir := andOrRoot(t)
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v)", r.Over, tt.over, got)
			}
			if !tt.over && !slices.Equal(got, tt.want) && !(len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("targets %v, want %v", got, tt.want)
			}
		})
	}
}

// sudo -e and sudoedit write the files they are given; /usr/bin/time -o writes
// its file, the keyword has no -o; chrt reads a priority only when it is a
// number (D119).
func TestBashWrapperWrites(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		command string
		want    []string
	}{
		{`sudo -e a`, []string{"a"}},
		{`sudo -e a b`, []string{"a", "b"}},
		{`sudo --edit a`, []string{"a"}},
		{`sudo -u root -e a`, []string{"a"}},
		{`sudo -e -u root -- a`, []string{"a"}},
		{`sudo -ne exists/a`, []string{"exists/a"}},
		{`sudoedit a`, []string{"a"}},
		{`sudoedit -u root exists/a`, []string{"exists/a"}},
		{`sudo -D docs -e a`, []string{"docs/a"}},
		{`sudo -u eve touch a`, []string{"a"}},
		{`sudo -ueve touch a`, []string{"a"}},
		{`sudo -E touch a`, []string{"a"}},
		{`/usr/bin/time -o log make`, []string{"log"}},
		{`/usr/bin/time -ao log make`, []string{"log"}},
		{`/usr/bin/time -olog make`, []string{"log"}},
		{`/usr/bin/time --output=log make`, []string{"log"}},
		{`/usr/bin/time --output log make`, []string{"log"}},
		{`/usr/bin/time -o log touch a`, []string{"log", "a"}},
		{`sudo time -o log make`, []string{"log"}},
		{`env -C docs /usr/bin/time -o log make`, []string{"docs/log"}},
		{`command time -o log make`, []string{"log"}},
		{`time -p make`, nil},
		{`chrt -o touch a`, []string{"a"}},
		{`chrt -o 0 touch a`, []string{"a"}},
		{`chrt -f 10 touch a`, []string{"a"}},
		{`chrt 10 touch a`, []string{"a"}},
	} {
		t.Run(tt.command, func(t *testing.T) {
			dir := andOrRoot(t)
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if r.Over || !(slices.Equal(got, tt.want) || len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("targets %v, over %v; want %v", got, r.Over, tt.want)
			}
		})
	}
	// A file stele cannot name asks.
	if r := Read(`sudo -e $RANDOM/a`, andOrRoot(t)); !r.Over && r.Unknown == 0 {
		t.Errorf("sudo -e of an unknown file: %+v", r)
	}
}

// env -S splits at a space or tab; env takes every word with an = as a
// variable, whatever its name (D119).
func TestBashEnvSplitEdges(t *testing.T) {
	realFolders(t)
	for _, tt := range []struct {
		command string
		over    bool
		want    []string
	}{
		{"env -S 'touch\na'", true, nil},
		{"env -S 'touch a\rb'", true, nil},
		{"env -S $'touch a\\vb'", true, nil},
		{"env -S $'touch a\\fb'", true, nil},
		{"env -S 'touch \"a\nb\"'", true, nil},
		{`env -S '=x touch a'`, false, []string{"a"}},
		{`env =x touch a`, false, []string{"a"}},
		{`env a-b=1 touch a`, false, []string{"a"}},
		{`env -S 'a-b=1 touch a'`, false, []string{"a"}},
		{`env FOO=1 =x touch a`, false, []string{"a"}},
		{`env =x FOO=1 touch a`, false, []string{"a"}},
	} {
		t.Run(tt.command, func(t *testing.T) {
			dir := andOrRoot(t)
			r := Read(tt.command, dir)
			got := rels(t, r, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v)", r.Over, tt.over, got)
			}
			if !tt.over && !slices.Equal(got, tt.want) {
				t.Errorf("targets %v, want %v", got, tt.want)
			}
		})
	}
}
