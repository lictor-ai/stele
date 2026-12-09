package shell

import (
	"fmt"
	"os"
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
		// A comma in front makes an array of what follows: ,'a'+'b' is
		// ('a','b'), $a + 'b' with $a = ,'x' is an array (x and b).
		{`$a = ,'x'; $n = $a + 'b'; Set-Content $n y`, nil, 1},
		{`$a = ,'x'; echo x > $a`, nil, 1},
		{`$n = ,'a' + 'b'; echo x > $n`, nil, 1},
		{`$n = (,'a') + 'b'; echo x > $n`, nil, 1},
		{`$n = (,'a' + 'b'); echo x > $n`, nil, 1},
		{`$n=,'a'+'b'; echo x > $n`, nil, 1},
		{`$n = 'a' + ,'b'; echo x > $n`, nil, 1},
		{`$q = 'a'; $p = ,$q; $n = $p + 'b'; echo x > $n`, nil, 1},
		{`Set-Content ,'a' x`, []tg{{"a", Redirect}}, 0}, // an array of one: the file a
		{`[IO.File]::WriteAllText(,'a','x')`, nil, 1},
		// Variables with a type or an attribute are not known strings:
		// [string[]]$a='x' holds an array, [int]$n='01' is 1, a refused
		// assignment keeps the old value.
		{`[string[]]$a='p'; $a='x'; $n=$a+'b'; echo x > $n`, nil, 1},
		{`[string[]]$a='p'; $a='x'; $n=$a + 'b'; echo x > $n`, nil, 1},
		{`[array]$a='p'; $a='x'; $n=$a + 'b'; echo x > $n`, nil, 1},
		{`[char[]]$n='abc'; $n='b'; echo x > $n`, nil, 1},
		{`[int]$n=0; $n='01'; echo x > $n`, nil, 1},
		{`[int] $n = 0; $n='01'; echo x > $n`, nil, 1},
		{`[ValidateLength(5,9)]$n='zzzzz'; $n='ab'; echo x > $n`, nil, 1},
		{`[ValidateLength(5,9)][string]$n='zzzzz'; $n='ab'; echo x > $n`, nil, 1},
		{`$n='ab'; [int]$n=1; echo x > $n`, nil, 1},
		{`New-Variable n 'z' -Option ReadOnly; $n='ab'; echo x > $n`, nil, 1},
		{`New-Variable -Name n -Value z -Option Constant; $n='ab'; echo x > $n`, nil, 1},
		{`Set-Variable n 'z' -Option ReadOnly; $n='ab'; echo x > $n`, nil, 1},
		{`New-Variable n 'z' -Visibility Private; $n='ab'; echo x > $n`, nil, 1},
		{`New-Variable $u 'z' -Option ReadOnly; $n='ab'; echo x > $n`, nil, 1},
		{`New-Variable n* 'z' -Option ReadOnly; $n='ab'; echo x > $n`, nil, 1},
		// A scope in front, or several variables assigned at once.
		{`[int]$global:n = 0; $n='01'; echo x > $n`, nil, 1},
		{`[int]$script:n = 0; $n='01'; echo x > $n`, nil, 1},
		{`[int]$local:n=0; $n='01'; echo x > $n`, nil, 1},
		{`[int]$private:n = 0; $n='01'; echo x > $n`, nil, 1},
		{`[int]${script:n} = 0; $n='01'; echo x > $n`, nil, 1},
		{`[int]${global:n}=0; $n='01'; echo x > $n`, nil, 1},
		{`[string[]]$script:a = 'p'; $a='x'; $n=$a + 'b'; echo x > $n`, nil, 1},
		{`$y, [int]$n = 1, 0; $n='01'; echo x > $n`, nil, 1},
		{`$y,[int]$n = 1,0; $n='01'; echo x > $n`, nil, 1},
		{`[int]$y, [int]$n = 1, 0; $n='01'; echo x > $n`, nil, 1},
		{`$y='a'; $y, $z = 1, 2; echo x > $y`, nil, 1},
		{`$y='a'; ($y, $z) = 1, 2; echo x > $y`, nil, 1},
		{`$y='a'; echo a = b; echo x > $y`, []tg{{"a", Redirect}}, 0},
		{`Set-Content out.txt = x`, []tg{{"out.txt", Redirect}}, 0},
		// The right side runs first: a group in it may assign the variable too.
		{`$n='a'; $y, $n = ($n = 'q'), 'b'; Set-Content $n y`, nil, 1},
		{`$n='a'; ($y, $n) = ($n = 'q'), 'b'; Set-Content $n y`, nil, 1},
		{`$n='a'; $n = ($n = 'q') + 'r'; Set-Content $n y`, nil, 1},
		{`$n='a'; $n = ($n = 'q'); Set-Content $n y`, nil, 1},
		{`$n='a'; $n += ($n = 'q'); Set-Content $n y`, nil, 1},
		// Others stay known.
		{`$m='ok'; [int]$n=1; echo x > $m`, []tg{{"ok", Redirect}}, 0},
		{`New-Variable n 'z'; $n='ab'; echo x > $n`, []tg{{"ab", Redirect}}, 0},
		{`New-Variable m 'z' -Option ReadOnly; $n='ab'; echo x > $n`, []tg{{"ab", Redirect}}, 0},
		{`[void]$x; $n='ab'; echo x > $n`, []tg{{"ab", Redirect}}, 0},
		// An assignment whose output is piped on: the pipeline's last
		// command assigns nothing, but the variable holds what it gives.
		{`$n = 'a' + 'b' | % { $_ + 'c' }; echo x > $n`, nil, 1},
		{`$n = 'ab' | % { $_ + 'c' }; echo x > $n`, nil, 1},
		{`$n = 'ab' | Out-Null; echo x > $n`, nil, 1},
		{`$n = 'ab'; echo x > $n`, []tg{{"ab", Redirect}}, 0},
		{`$n = 'ab'; 'z' | Out-Null; echo x > $n`, []tg{{"ab", Redirect}}, 0},
		// -Path:('a'+'b'): the value is the group after it.
		{`Set-Content -Path:('a'+'b') x`, nil, 1},
		{`Set-Content -LiteralPath:('a') x`, nil, 1},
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
		`[System.Environment,mscorlib]::SetEnvironmentVariable($q,'x')` + use,
		`[system.ENVIRONMENT]::SetEnvironmentVariable($q, 'x')` + use,
		`[System.Environment, mscorlib]::SetEnvironmentVariable('BASH'+'_ENV', 'x')` + use,
		`[Environment]::SetEnvironmentVariable.Invoke($q,'x')` + use,
		`[ Environment ]::SetEnvironmentVariable($q,'x')` + use,
		`$q='env:BASH'+'_ENV'; $p=,$q; Set-Item ($p+'b') ./e.sh` + use,
		`$q='env:BASH'+'_ENV'; $p=,$q; Set-Item ($p + 'b') ./e.sh` + use,
		`Set-Item -Path:('env:'+'BASH_ENV') x` + use,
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
		`[system.ENVIRONMENT]::SetEnvironmentVariable('FOO', 'x')` + use,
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

// PowerShell reads U+2018 to U+201B as ' and U+201C to U+201E as ", and any
// quote of a kind closes a string of it, ASCII or not. stele read the curly
// quotes as part of the word and reported ‘a’ for Set-Content ‘a’ x. Checked
// against Windows PowerShell 5.1: ‘x y’ is x y, ‘x' is x, 'it’s' is an
// unterminated string, "p’q" is p’q, "p“q" is unterminated, ‘a’b is a and b.
func TestPowerShellCurlyQuotes(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	at := func(rel string) Target { return Target{Path: filepath.Join(cwd, rel), Kind: Redirect} }
	const lq, rq, lb, hr, ld, rd, ld2 = "\u2018", "\u2019", "\u201A", "\u201B", "\u201C", "\u201D", "\u201E"
	tests := []struct {
		cmd     string
		want    []Target
		unknown int
	}{
		{"Set-Content " + lq + "a" + rq + " x", []Target{at("a")}, 0},
		{"Set-Content " + lq + "a b" + rq + " x", []Target{at("a b")}, 0},
		{"Set-Content " + lb + "a" + hr + " x", []Target{at("a")}, 0},
		{"Set-Content " + ld + "a b" + rd + " x", []Target{at("a b")}, 0},
		{"Set-Content " + ld2 + "a" + ld + " x", []Target{at("a")}, 0},
		{"Set-Content " + lq + "a' x", []Target{at("a")}, 0},
		{"Set-Content " + ld + "a\" x", []Target{at("a")}, 0},
		{"Set-Content " + lq + "a;b" + rq + " x", []Target{at("a;b")}, 0},
		{"Set-Content -Path:" + lq + "a b" + rq + " x", []Target{at("a b")}, 0},
		{"Set-Content " + lq + "a" + rq + "b x", nil, 1},
		{"Set-Content " + lq + "a" + rq + "+" + lq + "b" + rq + " x", nil, 1},
		{"Set-Content 'it" + rq + "s' x", nil, 1},
		{"Set-Content " + lq + "it" + rq + rq + "s" + rq + " x", nil, 1},
		{"Set-Content \"p" + rq + "q\" x", []Target{at("p" + rq + "q")}, 0},
		{"Set-Content \"p" + ld + "q\" x", nil, 1},
		{"$n=" + lq + "a" + rq + "+" + lq + "b" + rq + "; echo x > $n", []Target{at("ab")}, 0},
		{"$n='a'+" + ld + "b" + rd + "; echo x > $n", []Target{at("ab")}, 0},
		{"$n=" + lq + "it" + rq + rq + "s" + rq + "; echo x > $n", nil, 1},
		{"$n=" + lq + "a" + rq + "; echo x > $n", []Target{at("a")}, 0},
		{"echo x > " + lq + "a b" + rq, []Target{at("a b")}, 0},
		{"[IO.File]::WriteAllText(" + lq + "a" + rq + "+" + lq + "b" + rq + ",'x')", []Target{at("ab")}, 0},
	}
	for _, tc := range tests {
		got, unknown := PowerShellTargets(tc.cmd, cwd)
		if !cmp.Equal(got, tc.want) || unknown != tc.unknown {
			t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want %v, unknown %d", tc.cmd, got, unknown, tc.want, tc.unknown)
		}
	}
}

// Past the budget of nested scripts read (#171), a bash -c, pwsh -c or iex
// is not read and counts as unknown, and what is left of the command costs
// a step each: thousands of them stay within the budget and its bound. An
// iex it does not read makes every variable unknown, as one it cannot read.
func TestPowerShellNestedBudget(t *testing.T) {
	for _, one := range []string{"bash -c x;", "pwsh -c x;", "iex 'x';", "powershell -Command 'x';", "sh -c 'x';"} {
		cmd := "$f = 'a.go'; " + strings.Repeat(one, 3000) + " echo y > $f"
		r := &results{seen: map[string]int{}}
		p := &psReader{res: r, vars: map[string]string{}, set: map[string]bool{}, dir: "/w", dirOK: true}
		start := time.Now()
		p.run(cmd)
		if r.nested <= maxNested {
			t.Errorf("%s x 3000: nested %d, the budget %d was not reached", one, r.nested, maxNested)
		}
		if limit := maxNested + readCost + len(cmd); r.nested > limit {
			t.Errorf("%s x 3000: nested %d, past the bound %d", one, r.nested, limit)
		}
		if r.unknown == 0 {
			t.Errorf("%s x 3000: nothing unknown", one)
		}
		if one == "iex 'x';" && len(r.out) != 0 {
			t.Errorf("%s x 3000: %v: $f is unknown once an iex is not read", one, r.out)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s x 3000 took %v", one, d)
		}
	}
}

// A here-string opens with @ and a quote, and the curly quotes PowerShell
// reads as quotes too: its body is text up to a line that starts with a quote
// of the same kind and @, ASCII or curly. Read as an ordinary string that
// any ' in the body closed, so the body was read as code: x for $n, and a cd
// into its folder. Checked against Windows PowerShell 5.1: @‘ is closed by ’@
// or '@, @' by ’@, @“ by ”@ or "@, @" by ”@; ‘ with ” is no here-string.
func TestPowerShellCurlyHereStrings(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	at := func(rel string) Target { return Target{Path: filepath.Join(cwd, rel), Kind: Redirect} }
	const lq, rq, ld, rd = "\u2018", "\u2019", "\u201C", "\u201D"
	tests := []struct {
		name, open, close, quote string
	}{
		{"curly single", lq, rq, "'"},
		{"curly single, ASCII closer", lq, "'", rq},
		{"ASCII single, curly closer", "'", rq, "'"},
		{"ASCII single", "'", "'", rq},
		{"curly double", ld, rd, `"`},
		{"curly double, ASCII closer", ld, `"`, rd},
		{"ASCII double, curly closer", `"`, rd, `"`},
		{"ASCII double", `"`, `"`, rd},
	}
	for _, tc := range tests {
		// A quote in the body, on a line of its own, is no closer: no @ after it.
		body := tc.quote + "\n$n = 'x'\n" + tc.quote + "\ncd C:\\other\n"
		here := "@" + tc.open + "\n" + body + tc.close + "@"
		for _, c := range []struct {
			cmd  string
			want []Target
		}{
			{"$n='a'; $s = " + here + "; Set-Content $n y", []Target{at("a")}},
			{"$s = " + here + "; Set-Content f y", []Target{at("f")}},
			{"$s = " + here + "\nSet-Content f y", []Target{at("f")}},
		} {
			if got, unknown := PowerShellTargets(c.cmd, cwd); !cmp.Equal(got, c.want) || unknown != 0 {
				t.Errorf("%s: PowerShellTargets(%q) = %v, unknown %d; want %v", tc.name, c.cmd, got, unknown, c.want)
			}
		}
	}
	// A quote of the other kind does not close it: PowerShell finds no end and
	// runs nothing, and stele reads the body on to the end, not as code.
	cmd := "$s = @" + lq + "\nx\n" + rd + "@; Set-Content f y"
	if got, _ := PowerShellTargets(cmd, cwd); len(got) != 0 {
		t.Errorf("mixed kinds: PowerShellTargets(%q) = %v; want none", cmd, got)
	}
}

// A PowerShell command that sets GLOBIGNORE, SHELLOPTS or BASHOPTS, by a name it
// builds too, changes what a glob matches in the bash -c it runs: the folder
// of a cd * is unknown there, as when the bash script names them (#225, #226).
func TestPowerShellBashGlobEnv(t *testing.T) {
	env(t, map[string]string{})
	cwd := t.TempDir()
	for _, d := range []string{"sub", ".hid"} {
		if err := os.Mkdir(filepath.Join(cwd, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const bash = `; bash -c 'cd *; rm f'`
	want := []Target{{Path: filepath.Join(cwd, "sub", "f"), Kind: Remove}}
	if got, unknown := PowerShellTargets(`bash -c 'cd *; rm f'`, cwd); !cmp.Equal(got, want) || unknown != 0 {
		t.Errorf("plain: %v, unknown %d; want %v", got, unknown, want)
	}
	for _, command := range []string{
		`$env:GLOBIGNORE = 'x'` + bash,
		`$env:SHELLOPTS = 'noglob'` + bash,
		`$env:BASHOPTS = 'dotglob'` + bash,
		`Set-Item env:BASHOPTS dotglob` + bash,
		`Set-Item ('env:BASH'+'OPTS') dotglob` + bash,
		`Set-Item env:GLOBIGNORE x` + bash,
		`[Environment]::SetEnvironmentVariable('GLOB'+'IGNORE', 'x')` + bash,
		`Set-Item ('env:GLOB'+'IGNORE') x` + bash,
		`Set-Item $n x` + bash,
	} {
		if got, unknown := PowerShellTargets(command, cwd); len(got) != 0 || unknown == 0 {
			t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want none, unknown", command, got, unknown)
		}
	}
	// Another variable leaves it known; one set after the bash -c does too.
	for _, command := range []string{`$env:FOO = 'x'` + bash, `Set-Item ('env:F'+'OO') x` + bash, `bash -c 'cd *; rm f'; $env:GLOBIGNORE = 'x'`} {
		if got, unknown := PowerShellTargets(command, cwd); !cmp.Equal(got, want) || unknown != 0 {
			t.Errorf("PowerShellTargets(%q) = %v, unknown %d; want %v", command, got, unknown, want)
		}
	}
}

// GLOBIGNORE, SHELLOPTS or BASHOPTS in stele's own environment is read by the
// agent's bash and by a bash -c in the command: dotglob or nullglob in
// BASHOPTS change what cd * matches (#225).
func TestBashGlobOptsFromEnvironment(t *testing.T) {
	cwd := t.TempDir()
	for _, d := range []string{"sub", ".hid"} {
		if err := os.Mkdir(filepath.Join(cwd, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"GLOBIGNORE", "SHELLOPTS", "BASHOPTS"} {
		env(t, map[string]string{name: "dotglob"})
		for _, run := range []func(string, string) ([]Target, int){Targets, PowerShellTargets} {
			if got, unknown := run(`bash -c 'cd *; rm f'`, cwd); len(got) != 0 || unknown == 0 {
				t.Errorf("%s: %v, unknown %d; want none, unknown", name, got, unknown)
			}
		}
		if got, unknown := Targets(`cd *; rm f`, cwd); len(got) != 0 || unknown == 0 {
			t.Errorf("%s: Targets cd * = %v, unknown %d; want none, unknown", name, got, unknown)
		}
	}
}
