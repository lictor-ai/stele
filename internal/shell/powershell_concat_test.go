package shell

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// + joins strings in an expression, and the value is the joined string, or
// unknown: never the text as written, which was "a+b" (#226). Checked against
// Windows PowerShell 5.1: 'a'+'b' is ab, 'a'+1 is a1, 1+'a' fails, 1+2 is 3,
// 'a'*2 is aa, 'a','b'+'c' is an array of three, 'a'+'b','c' is the string
// "ab c", 0x10 is 16, 007 is 7, $a=foo runs a command. As a command's
// argument a word that starts with a quote ends at the closing one: with
// Write-Output, 'a'+'b' is the two arguments a and +b, 'a'b is a and b, while
// a+b and $x+'b' are one word.
func TestPowerShellConcat(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	type tg struct {
		rel  string
		kind Kind
	}
	tests := []struct {
		cmd     string
		want    []tg
		unknown int
	}{
		// Strings joined.
		{`$n='a'+'b'; echo x > $n`, []tg{{"ab", Redirect}}, 0},
		{`$n = 'a' + 'b'; echo x > $n`, []tg{{"ab", Redirect}}, 0},
		{`$n='a'+'b'+'c'; echo x > $n`, []tg{{"abc", Redirect}}, 0},
		{`$n='a' + 'b'+'c' + 'd'; echo x > $n`, []tg{{"abcd", Redirect}}, 0},
		{`$n="a"+'b'; echo x > $n`, []tg{{"ab", Redirect}}, 0},
		{`$n='a'+"b"; Set-Content $n x`, []tg{{"ab", Redirect}}, 0},
		{`$x='X'; $n='a'+$x; echo x > $n`, []tg{{"aX", Redirect}}, 0},
		{`$x='X'; $n='a'+"$x"+'b'; echo x > $n`, []tg{{"aXb", Redirect}}, 0},
		{`$x='X'; $n = 'a' + $x + 'b'; echo x > $n`, []tg{{"aXb", Redirect}}, 0},
		{`$x='X'; $n = $x + 'b'; echo x > $n`, []tg{{"Xb", Redirect}}, 0},
		{`$n=('a')+('b'); echo x > $n`, []tg{{"ab", Redirect}}, 0},
		{`$n = ('a'+'b'); echo x > $n`, []tg{{"ab", Redirect}}, 0},
		{`$n = ('a'+'b') + 'c'; echo x > $n`, []tg{{"abc", Redirect}}, 0},
		{`$n='a'+'b'; $m=$n + 'c'; echo x > $m`, []tg{{"abc", Redirect}}, 0},
		{`$n='a'+'b'; $m=$n+'c'; echo x > $m`, nil, 1},
		{`$n='a'+'''b'; echo x > $n`, []tg{{"a'b", Redirect}}, 0},
		{`$n='a'+'b'; $n='c'; echo x > $n`, []tg{{"c", Redirect}}, 0},
		{`$n='a'+'b'; Set-Content "$n.txt" x`, []tg{{"ab.txt", Redirect}}, 0},
		{`$n='dir/'+'f.txt'; New-Item -ItemType File $n`, []tg{{"dir/f.txt", Redirect}}, 0},
		// Not a string to start with, or anything but +: unknown. 1+2 is 3,
		// 'a'*2 is aa, 1+'a' fails, 'a','b'+'c' is an array.
		{`$n='a'+1; echo x > $n`, nil, 1},
		{`$n=1+'a'; echo x > $n`, nil, 1},
		{`$n=1+2; echo x > $n`, nil, 1},
		{`$n='a'*2; echo x > $n`, nil, 1},
		{`$n='a'+'b'*2; echo x > $n`, nil, 1},
		{`$n='a'+'b'-'c'; echo x > $n`, nil, 1},
		{`$n='a','b'+'c'; echo x > $n`, nil, 1},
		{`$n='a'+'b','c'; echo x > $n`, nil, 1},
		{`$n='a','b'; echo x > $n`, nil, 1},
		{`$n=@('a')+@('b'); echo x > $n`, nil, 1},
		{`$n='a'+$u; echo x > $n`, nil, 1},
		{`$u='U'; $n=$u+'b'+1; echo x > $n`, nil, 1},
		{`$n=$x+'b'; echo x > $n`, nil, 1},
		{`$n='a'+$x.Length; echo x > $n`, nil, 1},
		{`$n='a'+$x[0]; echo x > $n`, nil, 1},
		{`$n='a'+"$($x)"; echo x > $n`, nil, 1},
		{`$n='a'+(1+2); echo x > $n`, nil, 1},
		{`$n='a'+'b'.Length; echo x > $n`, nil, 1},
		{`$n='a'+'b' -replace 'a','c'; echo x > $n`, nil, 1},
		{`$n='a'+-join('b','c'); echo x > $n`, nil, 1},
		{`$n='a'+; echo x > $n`, nil, 1},
		{`$n='a' + ; echo x > $n`, nil, 1},
		{`$n=[string]::Concat('a','b'); echo x > $n`, nil, 1},
		{`$n='a'; $n+='b'; echo x > $n`, nil, 1},
		{`$n=0x10; echo x > $n`, nil, 1},
		{`$n=007; echo x > $n`, nil, 1},
		{`$n=1.0; echo x > $n`, nil, 1},
		{`$n=1..3; echo x > $n`, nil, 1},
		{`$n=foo; echo x > $n`, nil, 1},
		{`$n=C:\x\y; echo x > $n`, nil, 1},
		{`$n='a'+'b'; if ($c) { $n='z' }; echo x > $n`, nil, 1},
		// A quoted string is one still.
		{`$n='a+b'; echo x > $n`, []tg{{"a+b", Redirect}}, 0},
		{`$n="a+b"; echo x > $n`, []tg{{"a+b", Redirect}}, 0},
		{`$n=''; echo x > a.go; Set-Content $n x`, []tg{{"a.go", Redirect}}, 0},
		{`$n=@'
a
'@; echo x > $n`, []tg{{"a", Redirect}}, 0},
		// A command's argument: a word that starts with a quote ends at the
		// closing one, so 'a'+'b' is not ab, nor a+b. a is the path, and
		// stele does not tell what the rest is.
		{`Set-Content 'a'+'b' x`, nil, 1},
		{`Set-Content 'a'b x`, nil, 1},
		{`Set-Content "a"b x`, nil, 1},
		{`Set-Content "a"'b' x`, nil, 1},
		{`Set-Content 'a'.b x`, nil, 1},
		{`Set-Content 'a'$x x`, nil, 1},
		{`Set-Content -Path:'a'b x`, nil, 1},
		{`Set-Content -Path:'a'+'b' x`, nil, 1},
		{`Set-Content -Path 'a'+'b' x`, nil, 1},
		{`Set-Content 'a','b'+'c' x`, []tg{{"a", Redirect}}, 1},
		{`echo x > 'a'+'b'`, nil, 1},
		{`echo x > 'a'b`, nil, 1},
		// A bare word, or one that starts with a variable, is one word.
		{`Set-Content a+b x`, []tg{{"a+b", Redirect}}, 0},
		{`$x='X'; Set-Content $x+'b' v`, []tg{{"X+b", Redirect}}, 0},
		{`$x='X'; Set-Content a'b' v`, []tg{{"ab", Redirect}}, 0},
		{`Set-Content 'a' x`, []tg{{"a", Redirect}}, 0},
		{`Set-Content 'a b.txt' x`, []tg{{"a b.txt", Redirect}}, 0},
		{`Set-Content -Path:'a b' x`, []tg{{"a b", Redirect}}, 0},
		{`Set-Content "a" x`, []tg{{"a", Redirect}}, 0},
		{`Set-Content 'a',"b" x`, []tg{{"a", Redirect}, {"b", Redirect}}, 0},
		{`Set-Content ('a'+'b') x`, nil, 1},
		{`Set-Content @('a'+'b') x`, nil, 1},
		{`Set-Content @('a','b'+'c') x`, []tg{{"a", Redirect}}, 1},
		// A method's arguments are an expression each.
		{`[IO.File]::WriteAllText('a'+'b','x')`, []tg{{"ab", Redirect}}, 0},
		{`[IO.File]::WriteAllText('a'+'b','x'+'y')`, []tg{{"ab", Redirect}}, 0},
		{`[IO.File]::WriteAllText('a' + 'b','x')`, []tg{{"ab", Redirect}}, 0},
		{`[IO.File]::WriteAllText('a' + 'b' + $u,'x')`, nil, 1},
		{`[IO.File]::WriteAllText('a' + 1,'x')`, nil, 1},
		{`[IO.File]::WriteAllText(1 + 'a','x')`, nil, 1},
		{`[IO.File]::WriteAllText('a' * 2,'x')`, nil, 1},
		{`[IO.File]::Copy('s', 'a' + 'b')`, []tg{{"ab", Copy}}, 0},
		{`Set-Content @('a' + 'b') x`, nil, 1},
		{`Set-Content @('a', 'b' + 'c') x`, []tg{{"a", Redirect}}, 1},
		{`Set-Content @(Get-Item x) v`, nil, 1},
		{`[IO.File]::Copy('a','b'+'c')`, []tg{{"bc", Copy}}, 0},
		{`[IO.File]::WriteAllText('a'+1,'x')`, nil, 1},
		{`[IO.File]::WriteAllLines('a', @('x','y'+'z'))`, []tg{{"a", Redirect}}, 0},
		{`[IO.File]::WriteAllText(@('a','b'+'c'),'x')`, []tg{{"a", Redirect}}, 1},
	}
	for _, tc := range tests {
		var want []Target
		for _, w := range tc.want {
			want = append(want, Target{Path: filepath.Join(cwd, filepath.FromSlash(w.rel)), Kind: w.kind})
		}
		got, unknown := PowerShellTargets(tc.cmd, cwd)
		if !cmp.Equal(got, want) || unknown != tc.unknown {
			t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want %v, unknown %d", tc.cmd, got, unknown, want, tc.unknown)
		}
	}
}

// An environment variable a command sets by a name or path that is computed,
// or that stele cannot read, is unknown, BASH_ENV included: a bash -c in the
// command sources it first, and it may set IFS (#224, #226). The bash script
// is read with IFS unknown, so its unquoted expansion is not seen as a path.
func TestPowerShellEnvComputed(t *testing.T) {
	env(t, map[string]string{})
	dir := t.TempDir()
	const use = `; bash -c 'Y=axb; rm $Y'`
	for _, command := range []string{
		// The issue's: a path joined from strings.
		`Set-Item -Path ('env:'+'BASH'+'_ENV') './e.sh'` + use,
		`Set-Item -Path ('env:' + 'BASH' + '_ENV') './e.sh'` + use,
		`Set-Item ('env:'+'BASH_ENV') './e.sh'` + use,
		`Set-Item -Path:('env:'+'BASH_ENV') './e.sh'` + use,
		`Set-Item (('env:')+('BASH_ENV')) './e.sh'` + use,
		`Set-Item -LiteralPath ('env:BASH_'+'ENV') -Value x` + use,
		`si ('env:BASH'+'_ENV') x` + use,
		`$n='env:'+'BASH'+'_ENV'; Set-Item $n './e.sh'` + use,
		`$n='env:'+'BASH'+'_ENV'; Set-Item -Path $n './e.sh'` + use,
		`$n='BASH'+'_ENV'; Set-Item "env:$n" './e.sh'` + use,
		`$n='BASH'+'_ENV'; Set-Item env:$n './e.sh'` + use,
		`$n='BASH_'; Set-Item "env:${n}ENV" x` + use,
		// Cmdlets that write items.
		`New-Item -Path ('env:'+'BASH_ENV') -Value ./e.sh` + use,
		`ni ('env:'+'BASH_ENV') -Value ./e.sh` + use,
		`Set-Content ('env:'+'BASH_ENV') ./e.sh` + use,
		`Add-Content -Path ('env:'+'BASH_ENV') ./e.sh` + use,
		`Clear-Item ('env:'+'BASH_ENV')` + use,
		`Remove-Item ('env:'+'BASH_ENV')` + use,
		`Rename-Item env:A ('BASH'+'_ENV')` + use,
		`Rename-Item -Path env:A -NewName ('BASH'+'_ENV')` + use,
		`Rename-Item env:A $n` + use,
		`Copy-Item env:A ('env:'+'BASH_ENV')` + use,
		`Move-Item env:A -Destination ('env:'+'BASH_ENV')` + use,
		`Set-ItemProperty -Path ('env:'+'BASH_ENV') -Name x -Value y` + use,
		// A name or path stele cannot read.
		`Set-Item $n './e.sh'` + use,
		`Set-Item -Path $n './e.sh'` + use,
		`Set-Item "$d/x" './e.sh'` + use,
		`Set-Item $(Get-Name) './e.sh'` + use,
		`Set-Item -Path:$n './e.sh'` + use,
		`Set-Item (Join-Path env: BASH_ENV) './e.sh'` + use,
		`Set-Item (Get-Name) './e.sh'` + use,
		`Set-Item @args` + use,
		`Set-Item -Value x @a` + use,
		`Set-Content $n x` + use,
		`Remove-Item $n` + use,
		`Copy-Item a $n` + use,
		`Copy-Item $n b` + use,
		`Get-Item env:BASH_ENV | Set-Item -Value ./e.sh` + use,
		`Get-ChildItem env: | Remove-Item` + use,
		`& (Get-Command Set-Item) ('env:'+$u) x` + use,
		`& $cmd $n x` + use,
		`cd env:; Set-Item ('BASH'+'_ENV') x` + use,
		`cd env:; Set-Item BASH_ENV x` + use,
		`cd env:; Set-Item $n x` + use,
		`Set-Location env:; si BASH_ENV ./e.sh` + use,
		// A name a .NET call builds.
		`[Environment]::SetEnvironmentVariable('BASH'+'_ENV', './e.sh')` + use,
		`[Environment]::SetEnvironmentVariable(('BASH'+'_ENV'), './e.sh')` + use,
		`[System.Environment]::SetEnvironmentVariable($n, './e.sh')` + use,
		`[Environment]::SetEnvironmentVariable('BASH_ENV'+$u, './e.sh')` + use,
		`[Environment]::('Set'+'EnvironmentVariable')('BASH_ENV', './e.sh')` + use,
		`[Environment]::$m('BASH_ENV', './e.sh')` + use,
		`$t=[Environment]; $t::SetEnvironmentVariable('BASH_ENV', './e.sh')` + use,
		`([Environment])::SetEnvironmentVariable('BASH_ENV', './e.sh')` + use,
		`[Environment].GetMethod('SetEnvironmentVariable').Invoke($null, @('BASH_ENV', 'x'))` + use,
		// Run from a string stele cannot read.
		`Invoke-Expression $s` + use,
		`iex ('$env:BASH'+'_ENV=1')` + use,
		// A literal.
		`$env:BASH_ENV = './e.sh'` + use,
		`${env:BASH_ENV} = './e.sh'` + use,
		`Set-Item env:BASH_ENV './e.sh'` + use,
		`$n='bash_env'; Set-Item env:$n './e.sh'` + use,
		`[Environment]::SetEnvironmentVariable('BASH_ENV', './e.sh')` + use,
		`[Environment]::SetEnvironmentVariable($n, './e.sh')` + use,
	} {
		// The command's own writes may be unknown too: what matters is that
		// $Y, which IFS may split, is not seen as the file axb.
		got, unknown := PowerShellTargets(command, dir)
		for _, g := range got {
			if g.Path == filepath.Join(dir, "axb") {
				t.Errorf("PowerShellTargets(%q) = %v, unknown %d; $Y is not known", command, got, unknown)
			}
		}
		if unknown == 0 {
			t.Errorf("PowerShellTargets(%q) = %v, unknown 0; want unknown", command, got)
		}
	}
	// Another variable, however it is named, leaves the script's expansions
	// known: the rule is for BASH_ENV, or a name that is no name.
	want := []Target{{Path: filepath.Join(dir, "axb"), Kind: Remove}}
	for _, command := range []string{
		`$env:FOO = 'x'` + use,
		`Set-Item ('env:'+'FOO') x` + use,
		`Set-Item -Path ('env:FO'+'O') x` + use,
		`$n='FOO'; Set-Item env:$n x` + use,
		`$n='env:'+'FOO'; Set-Item $n x` + use,
		`$n='env:'+'FOO'; Set-Item -Path $n x` + use,
		`[Environment]::SetEnvironmentVariable('FO'+'O', 'x')` + use,
		`[Environment]::GetFolderPath('Desktop')` + use,
		`[Environment]::MachineName` + use,
		`[Environment]::GetEnvironmentVariable('FOO')` + use,
		`Get-Item env:FOO` + use,
		`Set-Item ('a'+'b') x` + use,
		`Set-Content ('a'+'b') x` + use,
		`Rename-Item a ('b'+'c')` + use,
		`Set-Content a.txt $v` + use,
		`Set-Content -Value $v a.txt` + use,
		`Set-Content C:\out\$n.txt x` + use,
		`$d='src'; Set-Content $d/a.txt x` + use,
		`Get-Item $n` + use,
	} {
		got, unknown := PowerShellTargets(command, dir)
		var extra []Target
		for _, g := range got {
			if g.Path == want[0].Path {
				extra = append(extra, g)
			}
		}
		if !cmp.Equal(extra, want) {
			t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want %v", command, got, unknown, want)
		}
	}
}

// A variable stele cannot name or read is any of the variables and
// environment variables (#226): the one a later path names is unknown.
func TestPowerShellItemUnknown(t *testing.T) {
	env(t, map[string]string{"FOO": "from-env"})
	cwd := t.TempDir()
	for _, command := range []string{
		// Set-Item $n may be variable:f.
		`$f='a.go'; Set-Item $n w.go; Set-Content $f x`,
		`$f='a.go'; Set-Item ('variable:'+'f') w.go; Set-Content $f x`,
		`$f='a.go'; Set-Item (Join-Path variable: f) w.go; Set-Content $f x`,
		`$f='a.go'; Set-Item (Join-Path variable: f) w.go; Set-Content $env:FOO x`,
		`$f='a.go'; Set-Item $(Get-Name) w.go; Set-Content $f x`,
		`$f='a.go'; Rename-Item variable:f ('g'+$u); Set-Content $f x`,
		`$f='a.go'; Invoke-Expression $s; Set-Content $f x`,
		`$f='a.go'; $env:X = 1; Set-Item $n w.go; Set-Content $env:FOO\x.go x`,
	} {
		if got, unknown := PowerShellTargets(command, cwd); len(got) != 0 || unknown == 0 {
			t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want none, unknown", command, got, unknown)
		}
	}
	// What is not a write to an item leaves them known.
	want := []Target{{Path: filepath.Join(cwd, "a.go"), Kind: Redirect}}
	for _, command := range []string{
		`$f='a.go'; Get-Item $n; Set-Content $f x`,
		`$f='a.go'; Set-Content w.go $v; Set-Content $f x`,
		`$f='a.go'; Write-Output $n ('a'+$u); Set-Content $f x`,
		`$f='a.go'; go build $n ./...; Set-Content $f x`,
	} {
		if got, _ := PowerShellTargets(command, cwd); len(got) == 0 || got[len(got)-1] != want[0] {
			t.Errorf("PowerShellTargets(%q) = %v, want it to end with %v", command, got, want[0])
		}
	}
}

// Many environment variables set before many bash -c: each read took the
// variables set, so the cost was their product, 3.6 s for this size (#226).
// The variables are noted once as the command sets them. This one keeps a
// clock, as there is no count of what each read cost to read: it is a bound,
// well above the tenth of a second it takes.
func TestPowerShellEnvBashLinear(t *testing.T) {
	for _, tc := range []struct{ set, bash string }{
		{"$env:A%d=1;", "bash -c 'echo';"},
		{"Set-Item env:A%d 1;", "bash -c 'echo x > a';"},
		{"$env:A%d=1;", "bash -c 'bash -c a; bash -c b';"},
		{"$env:A%d=1;", "bash -c 'echo > $Y';"},
	} {
		var b strings.Builder
		for i := 0; b.Len() < 100<<10; i++ {
			fmt.Fprintf(&b, tc.set, i)
		}
		sets := b.Len()
		for b.Len() < 200<<10 {
			b.WriteString(tc.bash)
		}
		command := b.String()
		start := time.Now()
		PowerShellTargets(command, "/w")
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s…%s (%d bytes, %d of them set): took %v", command[:20], tc.bash, len(command), sets, d)
		}
	}
}
