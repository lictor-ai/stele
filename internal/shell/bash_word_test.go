package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// wcase is a bash command, and what stele reads of it: the files it writes,
// each as {D}, the folder it runs in, and {H}, the home, followed by a path
// with slashes.
type wcase struct {
	os      string // "" for every system, else "windows" or "unix"
	files   []string
	command string
	want    []string
	over    bool
	loose   bool // the targets are not compared: only Over
	env     map[string]string
}

func (c wcase) run(t *testing.T) {
	t.Helper()
	switch {
	case c.os == "windows" && !windows, c.os == "unix" && windows:
		return
	}
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	temp := filepath.Join(dir, "tmp")
	vars := map[string]string{"HOME": home, "TEMP": temp}
	for k, v := range c.env {
		vars[k] = v
	}
	env(t, vars)
	for _, f := range c.files {
		path := filepath.Join(dir, filepath.FromSlash(f))
		if strings.HasSuffix(f, "/") {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sub := func(s string) string {
		return strings.NewReplacer("{D}", filepath.ToSlash(dir), "{H}", filepath.ToSlash(home), "{T}", filepath.ToSlash(temp), "{M}", msys(filepath.ToSlash(home))).Replace(s)
	}
	r := Read(sub(c.command), dir)
	var got []string
	for _, tg := range r.Targets {
		got = append(got, filepath.ToSlash(tg.Path))
	}
	var want []string
	for _, w := range c.want {
		want = append(want, sub(w))
	}
	if !c.loose && strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%q: targets\n got %q\nwant %q (unknown %d, over %v)", c.command, got, want, r.Unknown, r.Over)
	}
	if r.Over != c.over {
		t.Errorf("%q: Over = %v, want %v (targets %q, unknown %d)", c.command, r.Over, c.over, got, r.Unknown)
	}
}

func runCases(t *testing.T, cases []wcase) {
	for _, c := range cases {
		t.Run(c.command, c.run)
	}
}

// Brace expansion is read as bash does, before globs and before anything else
// (D117, #205).
func TestBraceExpansion(t *testing.T) {
	runCases(t, []wcase{
		// A list.
		{command: "touch {a,b}", want: []string{"{D}/a", "{D}/b"}},
		{command: "touch {x,y}/f", want: []string{"{D}/x/f", "{D}/y/f"}},
		{command: "touch f.{go,md}", want: []string{"{D}/f.go", "{D}/f.md"}},
		{command: "touch a{b,c}d", want: []string{"{D}/abd", "{D}/acd"}},
		{command: "touch {a,b}{c,d}", want: []string{"{D}/ac", "{D}/ad", "{D}/bc", "{D}/bd"}},
		{command: "touch {a,b}/{c,d}", want: []string{"{D}/a/c", "{D}/a/d", "{D}/b/c", "{D}/b/d"}},
		{command: "echo hi | tee {a,b}.log", want: []string{"{D}/a.log", "{D}/b.log"}},
		{command: "rm -f {a,b}", want: []string{"{D}/a", "{D}/b"}},
		{command: "mkdir -p {src,docs}/x", want: []string{"{D}/src/x", "{D}/docs/x"}},
		// Nested.
		{command: "touch {a,b{c,d}}", want: []string{"{D}/a", "{D}/bc", "{D}/bd"}},
		{command: "touch {a,{b,c}}", want: []string{"{D}/a", "{D}/b", "{D}/c"}},
		{command: "touch {{a,b},c}", want: []string{"{D}/a", "{D}/b", "{D}/c"}},
		{command: "touch {{a,b}}", want: []string{"{D}/{a}", "{D}/{b}"}},
		{command: "touch {a,b{c,d}e}", want: []string{"{D}/a", "{D}/bce", "{D}/bde"}},
		// A sequence.
		{command: "touch {1..3}", want: []string{"{D}/1", "{D}/2", "{D}/3"}},
		{command: "touch {a..c}", want: []string{"{D}/a", "{D}/b", "{D}/c"}},
		{command: "touch {3..1}", want: []string{"{D}/3", "{D}/2", "{D}/1"}},
		{command: "touch {01..10..2}", want: []string{"{D}/01", "{D}/03", "{D}/05", "{D}/07", "{D}/09"}},
		{command: "touch {1..10..3}", want: []string{"{D}/1", "{D}/4", "{D}/7", "{D}/10"}},
		{command: "touch {10..1..-4}", want: []string{"{D}/10", "{D}/6", "{D}/2"}},
		{command: "touch f{-2..1}", want: []string{"{D}/f-2", "{D}/f-1", "{D}/f0", "{D}/f1"}},
		{command: "touch {a..e..2}", want: []string{"{D}/a", "{D}/c", "{D}/e"}},
		{command: "touch {z..x}", want: []string{"{D}/z", "{D}/y", "{D}/x"}},
		{command: "touch {001..003}", want: []string{"{D}/001", "{D}/002", "{D}/003"}},
		{command: "touch {8..11}", want: []string{"{D}/8", "{D}/9", "{D}/10", "{D}/11"}},
		{command: "touch f{1..2}.{go,md}", want: []string{"{D}/f1.go", "{D}/f1.md", "{D}/f2.go", "{D}/f2.md"}},
		{command: "touch {1..2}{a,b}", want: []string{"{D}/1a", "{D}/1b", "{D}/2a", "{D}/2b"}},
		{command: "touch {1..1}", want: []string{"{D}/1"}},
		// Not a list or a sequence: as written.
		{command: "touch {a}", want: []string{"{D}/{a}"}},
		{command: "touch {}", want: []string{"{D}/{}"}},
		{command: "touch a{b}c", want: []string{"{D}/a{b}c"}},
		{command: "touch {1..a}", want: []string{"{D}/{1..a}"}},
		{command: "touch {a..3}", want: []string{"{D}/{a..3}"}},
		{command: "touch {aa..cc}", want: []string{"{D}/{aa..cc}"}},
		{command: "touch {1..3..}", want: []string{"{D}/{1..3..}"}},
		{command: "touch {1.3}", want: []string{"{D}/{1.3}"}},
		{command: "touch {a,b", want: []string{"{D}/{a,b"}},
		{command: "touch a,b}", want: []string{"{D}/a,b}"}},
		{command: "touch a,b", want: []string{"{D}/a,b"}},
		// A { with no } is a character; the text after it is read again.
		{command: "touch {a{b,c}", want: []string{"{D}/{ab", "{D}/{ac"}},
		{command: "touch {a,b}}", want: []string{"{D}/a}", "{D}/b}"}},
		{command: "touch {a,b}{", want: []string{"{D}/a{", "{D}/b{"}},
		{command: "touch {{a,b}", want: []string{"{D}/{a", "{D}/{b"}},
		// A } with no comma before it does not close: bash reads {a}b,c} as a}b and c.
		{command: "touch {a}b,c}", want: []string{"{D}/a}b", "{D}/c"}},
		{command: "touch X{}b,c}", want: []string{"{D}/X}b", "{D}/Xc"}},
		{command: "touch {}b,c}", want: []string{"{D}/{}b,c}"}}, // a { and } at the start are a pair of characters
		// An empty word is gone.
		{command: "touch {a,}", want: []string{"{D}/a"}},
		{command: "touch {,a}", want: []string{"{D}/a"}},
		{command: "touch x{,}y", want: []string{"{D}/xy"}},
		{command: "touch {,}"},
		{command: "touch {a,,b}", want: []string{"{D}/a", "{D}/b"}},
		// Quoted, escaped or inside ${…}: not read.
		{command: `touch "{a,b}"`, want: []string{"{D}/{a,b}"}},
		{command: `touch '{a,b}'`, want: []string{"{D}/{a,b}"}},
		{command: `touch \{a,b\}`, want: []string{"{D}/{a,b}"}},
		{command: `touch {a\,b,c}`, want: []string{"{D}/a,b", "{D}/c"}},
		{command: `touch {a,"b,c"}`, want: []string{"{D}/a", "{D}/b,c"}},
		{command: `touch "{"a,b"}"`, want: []string{"{D}/{a,b}"}},
		{command: `touch a"{b,c}"d`, want: []string{"{D}/a{b,c}d"}},
		{command: `touch '{'1..3'}'`, want: []string{"{D}/{1..3}"}},
		{command: `touch {1..3"}"`, want: []string{"{D}/{1..3}"}},
		{command: `X=p; touch ${X}{a,b}`, want: []string{"{D}/pa", "{D}/pb"}},
		{command: `X=p; touch {a,b}$X`, want: []string{"{D}/ap", "{D}/bp"}},
		{command: `X=p; touch {$X,b}`, want: []string{"{D}/p", "{D}/b"}},
		{command: `X=p; touch "{$X,b}"`, want: []string{"{D}/{p,b}"}},
		{command: `touch ${X:-a,b}`},
		{command: `X=3; touch {1..$X}`, want: []string{"{D}/{1..3}"}},
		// Before a glob: the expanded words are the glob's patterns.
		{files: []string{"a1.go", "b1.go", "c1.go"}, command: "rm {a,b}*.go", want: []string{"{D}/a1.go", "{D}/b1.go"}},
		{files: []string{"a1.go", "b1.go", "c1.go"}, command: "rm {a*,c*}.go", want: []string{"{D}/a1.go", "{D}/c1.go"}},
		{files: []string{"a/x.go", "b/y.go"}, command: "rm {a,b}/*.go", want: []string{"{D}/a/x.go", "{D}/b/y.go"}},
		// A redirection to several words is ambiguous, and runs nothing.
		{command: "echo hi > {a,b}", over: true},
		{command: "echo hi >> {1..3}", over: true},
		{command: "echo hi > {a}", want: []string{"{D}/{a}"}},
		{command: "echo hi > {a,b}x; echo y > c", over: true, want: []string{"{D}/c"}},
		// An assignment before a command is not expanded; one after it is a word.
		{command: "x={a,b}; touch $x", want: []string{"{D}/{a,b}"}},
		{command: "x={a,b} touch f", want: []string{"{D}/f"}},
		{command: "touch x={a,b}", want: []string{"{D}/x=a", "{D}/x=b"}},
		{command: "export y={a,b}; touch $y", want: []string{"{D}/b"}},
		// A command word is expanded too.
		{command: "{touch,echo} f", want: []string{"{D}/echo", "{D}/f"}},
		// A group, a function and a loop are not braces.
		{command: "{ echo > a; }", want: []string{"{D}/a"}},
		{command: "f() { echo > a; }; f", want: []string{"{D}/a"}},
		{command: "find . -exec touch {} \\;"},
		{command: "echo {} > a", want: []string{"{D}/a"}},
		// $x{a,b} is $xa and $xb: not read.
		{command: "x=p; touch $x{a,b}", over: true},
		{command: "x=p; touch $x{1..3}", over: true},
		{command: "x=p; touch ${x}{a,b}", want: []string{"{D}/pa", "{D}/pb"}},
		{command: "x=p; touch \"$x\"{a,b}", want: []string{"{D}/pa", "{D}/pb"}},
		{command: "x=p; touch $x-{a,b}", want: []string{"{D}/p-a", "{D}/p-b"}},
		// A command substitution in the word.
		{command: "touch {a,b}$(date)"},
	})
}

// The budgets of brace expansion: past one the word is unknown and the command
// is Over; a list within them is read in full.
func TestBraceBudget(t *testing.T) {
	big := strings.Repeat("{a,b}", 11) // 2048 words
	runCases(t, []wcase{
		{command: "touch {1..100000}", over: true},
		{command: "touch {1..1025}", over: true},
		{command: "touch {1..1024}x", over: true, loose: true}, // 1024 targets: more than maxTargets
		{command: "touch " + big, over: true},
		{command: "touch " + strings.Repeat("{a,b}", 10), over: true, loose: true}, // 1024 words: within the budget, past the targets
		{command: "echo {1..1000}", over: false},
		{command: "echo {1..5000} > a", over: true, want: []string{"{D}/a"}},
		{command: "touch {1..100000}; echo y > a", over: true, want: []string{"{D}/a"}},
		{command: "touch " + strings.Repeat("{a,", 70) + "x" + strings.Repeat("}", 70), over: true},
		{command: "touch " + strings.Repeat("{a,", 20) + "x" + strings.Repeat("}", 20), want: []string{"{D}/a", "{D}/x"}}, // 21 words
	})
}

// Brace expansion is bounded: a large sequence, deep nesting, a long list and
// a word of braces that match nothing cost steps counted, not time. The work is
// counted, and a loose time guard keeps a slow runner from failing it.
func TestBraceWork(t *testing.T) {
	dir := t.TempDir()
	deep := strings.Repeat("{a,", 100000) + "x" + strings.Repeat("}", 100000)
	for _, c := range []struct {
		name, command string
		over          bool
		work          int // at most
	}{
		{"a large sequence", "touch {1..100000}", true, 64},
		{"a larger one", "touch {1..9223372036854775807}", true, 64},
		{"a large sequence with a step", "touch {1..100000..2}", true, 64},
		{"nested sequences", "touch {1..100000}{1..100000}", true, 256},
		{"deep nesting", "touch " + deep, true, 1 << 21},
		{"nested lists", "touch " + strings.Repeat("{a,", 1000) + "x" + strings.Repeat("}", 1000), true, 1 << 21},
		{"a long list", "touch {" + strings.Repeat("a,", 100000) + "a}", true, 1 << 21},
		{"opens that match nothing", "touch " + strings.Repeat("{", 100000), false, 1 << 21},
		{"opens and a close", "touch " + strings.Repeat("{", 100000) + "}", true, 1 << 21},
		{"opens and commas", "touch " + strings.Repeat("{,", 100000), false, 1 << 21},
		{"opens, commas and dots", "touch " + strings.Repeat("{,..", 50000) + "}", true, 1 << 21},
		{"many small lists", "touch " + strings.Repeat("{a,b}x ", 2000), false, 1 << 21},
		{"many sequences of the largest size", "touch " + strings.Repeat("{1..1023} ", 26000), true, 1 << 21},
		{"a list within the budget", "touch {1..1000}", true, 1 << 21}, // 1,000 targets: past maxTargets
	} {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			r := readCommand(c.command, dir, false)
			if d := time.Since(start); d > 10*time.Second {
				t.Errorf("took %v", d)
			}
			if r.over != c.over {
				t.Errorf("Over = %v, want %v", r.over, c.over)
			}
			if r.braceWork > c.work {
				t.Errorf("brace work = %d, want at most %d", r.braceWork, c.work)
			}
			if r.braced > maxBraced+1 || r.braceBytes > maxBraceBytes+maxBraceWords*64 {
				t.Errorf("braced %d words, %d bytes: past the budgets", r.braced, r.braceBytes)
			}
		})
	}
}

// $"…" is read as "…" (D117, #205).
func TestLocaleString(t *testing.T) {
	runCases(t, []wcase{
		{command: `echo > $"x"`, want: []string{"{D}/x"}},
		{command: `echo > $"a b"`, want: []string{"{D}/a b"}},
		{command: `X=v; echo > $"a$X"`, want: []string{"{D}/av"}},
		{command: `X=v; echo > $"a\$X"`, want: []string{"{D}/a$X"}},
		{command: `echo > d/$"x"`, want: []string{"{D}/d/x"}},
		{command: `echo > $"x"y`, want: []string{"{D}/xy"}},
		{command: `echo > $"{a,b}"`, want: []string{"{D}/{a,b}"}},
		{command: `echo > $"*"`, want: []string{"{D}/*"}, os: "unix"},
		{files: []string{"a.go", "b.go"}, command: `rm $"*.go"`, want: []string{"{D}/*.go"}, os: "unix"},
		{command: `touch $"a" $"b"`, want: []string{"{D}/a", "{D}/b"}},
		// A $ before a quote inside "…" is a $, and one with no quote is as before.
		{command: `echo > "$"x`, want: []string{"{D}/$x"}},
		{command: `echo > $x"y"`, want: nil},
		{command: `echo > $'x'`, want: []string{"{D}/x"}},
		{command: `echo > "x"`, want: []string{"{D}/x"}},
	})
}

// A heredoc's delimiter is taken as written: <<$X ends at a line $X, whatever X
// holds, and its body is not commands (D117, #205).
func TestHeredocDelimiter(t *testing.T) {
	runCases(t, []wcase{
		{command: "X=q; cat <<$X\necho > b\n$X\necho > a", want: []string{"{D}/a"}},
		{command: "X=q; cat <<$X\necho > b\nq\necho > c\n$X\necho > a", want: []string{"{D}/a"}},
		{command: "cat <<$X\necho > b\n$X\necho > a", want: []string{"{D}/a"}},
		{command: "X=q; cat <<${X}\necho > b\n${X}\necho > a", want: []string{"{D}/a"}},
		{command: "X=q; cat <<\"$X\"\necho > b\n$X\necho > a", want: []string{"{D}/a"}},
		{command: "X=q; cat <<'$X'\necho > b\n$X\necho > a", want: []string{"{D}/a"}},
		{command: "X=q; cat <<\\$X\necho > b\n$X\necho > a", want: []string{"{D}/a"}},
		{command: "X=q; cat <<$X\n$(echo > b)\n$X\necho > a", want: []string{"{D}/b", "{D}/a"}},
		{command: "X=q; cat <<-$X\n\techo > b\n\t$X\necho > a", want: []string{"{D}/a"}},
		// A locale string is a quoted delimiter: the text of it.
		{command: "cat <<$\"EOF\"\necho > b\nEOF\necho > a", want: []string{"{D}/a"}},
		{command: "cat <<$\"EOF\"\n$(echo > b)\nEOF\necho > a", want: []string{"{D}/a"}},
		// A delimiter with braces is one word.
		{command: "cat <<{a,b}\necho > b\n{a,b}\necho > a", want: []string{"{D}/a"}},
		// What a body of a delimiter that is a name does not end is not read.
		{command: "X=q; cat <<$X\necho > b\nq\necho > a", want: nil},
	})
}

// ;; ;& and ;;& outside a case are a syntax error: bash runs nothing of the line,
// and stele does not read two commands (D117, #205).
func TestStrayCaseEnd(t *testing.T) {
	runCases(t, []wcase{
		{command: "true;; echo > a", over: true},
		{command: "true;& echo > a", over: true},
		{command: "true;;& echo > a", over: true},
		{command: "echo > a;; echo > b", over: true},
		{command: "echo > a; echo > b;;", over: true, want: []string{"{D}/a"}},
		{command: ";; echo > a", over: true},
		{command: "echo > a\ntrue;; echo > b", over: true, want: []string{"{D}/a"}},
		{command: "(true;; echo > a)", over: true},
		{command: "echo $(true;; echo > a)", over: true},
		{command: "{ true;; echo > a; }", over: true},
		{command: "if true; then echo > a;; fi", over: true},
		{command: "case x in a) echo > a;; ;; esac", over: true, want: []string{"{D}/a"}},
		// In a case they end an arm.
		{command: "case x in a) echo > a;; b) echo > b;; esac", want: []string{"{D}/a", "{D}/b"}},
		{command: "case x in a) echo > a;& b) echo > b;;& c) echo > c;; esac", want: []string{"{D}/a", "{D}/b", "{D}/c"}},
		{command: "case x in a) ;; esac; echo > d", want: []string{"{D}/d"}},
		{command: "case x in a) echo > a ;; esac", want: []string{"{D}/a"}},
		{command: "case x in a)\n echo > a\n ;;\nesac\necho > z", want: []string{"{D}/a", "{D}/z"}},
		{command: "case x in a) (echo > a);; esac", want: []string{"{D}/a"}},
		{command: "echo ';;' > a", want: []string{"{D}/a"}},
		{command: "echo \\;\\; > a", want: []string{"{D}/a"}},
		{command: "for ((;;)); do break; done; echo > a", want: []string{"{D}/a"}},
	})
}

// A tilde in an assignment is expanded at the start of the value and after each
// unquoted :, as in bash (D117, #268).
func TestTildeInAssignment(t *testing.T) {
	runCases(t, []wcase{
		{command: "x=~/a; echo > $x", want: []string{"{H}/a"}},
		{command: "x=~; touch $x/b", want: []string{"{H}/b"}},
		{command: "x=~/a/b; touch $x", want: []string{"{H}/a/b"}},
		{command: "x=~+/a; echo > $x", want: []string{"{D}/a"}},
		{command: "cd sub; x=~+/a; echo > $x", want: []string{"{D}/sub/a"}},
		{command: "cd sub; x=~-/a; echo > $x", want: []string{"{D}/a"}},
		{command: "cd sub; x=~+; echo > $x/b", want: []string{"{D}/sub/b"}},
		{command: "x=a:~/b; touch $x", want: []string{"{D}/a:{H}/b"}, os: "unix"},
		{command: "P=~/bin:~/x; touch $P", want: []string{"{H}/bin:{H}/x"}, os: "unix"},
		{command: "P=~:~; touch $P", want: []string{"{H}:{H}"}, os: "unix"},
		{command: "P=x:~; touch $P", want: []string{"{D}/x:{H}"}, os: "unix"},
		{command: "P=~/a:b; touch $P", want: []string{"{H}/a:b"}, os: "unix"},
		{command: "P=~+/a:~+/b; touch $P", want: []string{"{D}/a:{D}/b"}, os: "unix"},
		{command: "x=~/a y=~/b; touch $x $y", want: []string{"{H}/a", "{H}/b"}},
		{command: "export x=~/a; touch $x", want: []string{"{H}/a"}},
		{command: "declare x=~/a; touch $x", want: []string{"{H}/a"}},
		{command: "x=~/a touch f", want: []string{"{D}/f"}},
		{command: "x=~/a; x+=/b; touch $x", want: nil, over: false},
		{command: "a[1]=~/a; echo > b", want: []string{"{D}/b"}},
		// A word of the form NAME=value is an assignment's: touch a=~/b is a=<home>/b.
		{command: "touch a=~/b", want: []string{"{D}/a={H}/b"}, os: "unix"},
		// Not at the start of the value or after a :, and not an assignment.
		{command: "x=a~/b; touch $x", want: []string{"{D}/a~/b"}},
		{command: "x=a:b~; touch $x", want: []string{"{D}/a:b~"}, os: "unix"},
		{command: "touch --x=~/b", want: nil},
		{command: "touch 1x=~/b", want: []string{"{D}/1x=~/b"}},
		// Quoted: a character.
		{command: `x="~/a"; touch $x`, want: []string{"{D}/~/a"}},
		{command: `x='~'/a; touch $x`, want: []string{"{D}/~/a"}},
		{command: `x=\~/a; touch $x`, want: []string{"{D}/~/a"}},
		{command: `x=~"/a"; touch $x`, want: []string{"{D}/~/a"}},
		{command: `x=a:"~"/b; touch $x`, want: []string{"{D}/a:~/b"}, os: "unix"},
		{command: `x=a:\~/b; touch $x`, want: []string{"{D}/a:~/b"}, os: "unix"},
		// Controls: a tilde at the start of a word.
		{command: "echo > ~/a", want: []string{"{H}/a"}},
		{command: "touch ~", want: []string{"{H}"}},
		{command: "echo > ~+/a", want: []string{"{D}/a"}},
		{command: "cd sub; echo > ~+/a", want: []string{"{D}/sub/a"}},
		{command: "cd sub; echo > ~-/a", want: []string{"{D}/a"}},
		{command: "echo > a~/b", want: []string{"{D}/a~/b"}},
		{command: `echo > "~"/a`, want: []string{"{D}/~/a"}},
		{command: `echo > \~/a`, want: []string{"{D}/~/a"}},
		{command: "echo > ~/a/~/b", want: []string{"{H}/a/~/b"}},
	})
}

// A tilde or a brace read in a loop is a read of what it holds, as a variable is
// (D116): a change after it is one the next lap reads.
func TestWordDepsInLoops(t *testing.T) {
	runCases(t, []wcase{
		{command: "for i in 1 2; do x=~/a; echo > $x; HOME=/q; done", over: true, loose: true},
		{command: "for i in 1 2; do x=~/a; echo > $x; done", want: []string{"{H}/a"}},
		{command: "X=a; for i in 1 2; do touch {$X,b}; X=c; done", over: true, loose: true},
		{command: "X=a; for i in 1 2; do touch {$X,b}; done", want: []string{"{D}/a", "{D}/b"}},
		{command: "X=a; for i in 1 2; do touch {1..2}$X; X=c; done", over: true, loose: true},
		{command: "for i in 1 2; do touch {a,b}; HOME=/q; done", want: []string{"{D}/a", "{D}/b"}},
		{command: "for i in 1 2; do touch ~/{a,b}; HOME=/q; done", over: true, loose: true},
	})
}

// ~user asks; a quoted tilde-prefix is not expanded, and is exact (D117, #268).
func TestTildeUser(t *testing.T) {
	runCases(t, []wcase{
		{command: "echo > ~root/a", over: true},
		{command: "echo > ~nosuchuser", over: true},
		{command: "touch ~root", over: true},
		{command: "x=~root/a; echo > $x", over: true},
		{command: "x=a:~root; touch $x", over: true},
		{command: "export x=~root/a", over: true},
		{command: "echo > ~1/a", over: true},
		{command: "echo > ~+1/a", over: true},
		{command: "echo ~root > a", want: []string{"{D}/a"}}, // read only
		{command: "cat ~root/a > b", want: []string{"{D}/b"}},
		{command: "echo ~root/a; echo > b", want: []string{"{D}/b"}},
		// A quoted suffix stops the expansion: the tilde is a character.
		{command: `echo > ~+"/a b"`, want: []string{"{D}/~+/a b"}},
		{command: `echo > ~-"/a b"`, want: []string{"{D}/~-/a b"}},
		{command: `echo > ~"/a"`, want: []string{"{D}/~/a"}},
		{command: `echo > ~'/a'`, want: []string{"{D}/~/a"}},
		{command: `echo > ~"root"/a`, want: []string{"{D}/~root/a"}},
		{command: `echo > ~\+/a`, want: []string{"{D}/~+/a"}},
		{command: `X=root; echo > ~$X/a`, want: []string{"{D}/~root/a"}},
		{command: `cd sub; echo > ~+"/a b"`, want: []string{"{D}/sub/~+/a b"}},
		// With braces each word is read by itself.
		{command: "touch {~,x}/a", want: []string{"{H}/a", "{D}/x/a"}},
		{command: "touch ~{a,b}", over: true},
		{command: "touch {~,~root}/a", over: true, want: []string{"{H}/a"}},
	})
}

// A glob that matches nothing is written as it is, which stele knows only where
// Git Bash writes it as it is; where it does not, or where the shell may match
// other names, it asks (D117, #268).
func TestUnmatchedGlob(t *testing.T) {
	runCases(t, []wcase{
		// bash writes the pattern.
		{os: "unix", command: "echo y > *.go", want: []string{"{D}/*.go"}},
		{os: "unix", command: "echo y >> *.go", want: []string{"{D}/*.go"}},
		{os: "unix", command: "echo y > d/*.go", want: []string{"{D}/d/*.go"}},
		{os: "unix", command: "touch *.go", want: []string{"{D}/*.go"}},
		{os: "unix", command: "tee *.go", want: []string{"{D}/*.go"}},
		{os: "unix", command: "rm *.go", want: []string{"{D}/*.go"}},
		{os: "unix", command: "echo y > [ab].go", want: []string{"{D}/[ab].go"}},
		{os: "unix", command: "echo y > a?.go", want: []string{"{D}/a?.go"}},
		{os: "unix", files: []string{"b.txt"}, command: "echo y > *.go", want: []string{"{D}/*.go"}},
		{os: "unix", files: []string{"a.go"}, command: "echo y > b*.go", want: []string{"{D}/b*.go"}},
		{os: "unix", files: []string{".hidden.go"}, command: "echo y > *.go", want: []string{"{D}/*.go"}},
		// Git Bash writes a * or ? under another name: the file is not known.
		{os: "windows", command: "echo y > *.go", over: true},
		{os: "windows", command: "echo y >> *.go", over: true},
		{os: "windows", command: "echo y > d/*.go", over: true},
		{os: "windows", command: "touch *.go", over: true},
		// Nothing matched is nothing removed or edited in place: no ask.
		{os: "windows", command: "rm *.go"},
		{os: "windows", command: "rm -rf dist/*"},
		{os: "windows", command: "sed -i s/a/b/ *.go"},
		{os: "windows", command: "perl -pi -e s/a/b/ *.go"},
		{os: "windows", command: "cp a *.go", over: true, loose: true}, // written as it is, \uF02A\r

		{os: "windows", command: "mkdir *.d", over: true},
		{os: "windows", command: "shopt -s nullglob; rm *.go", over: true},
		{os: "windows", command: "echo y > a?.go", over: true},
		{os: "windows", files: []string{"b.txt"}, command: "echo y > *.go", over: true},
		// A glob that matches is its matches, whatever the system.
		{files: []string{"a.go"}, command: "echo y > *.go", want: []string{"{D}/a.go"}},
		{files: []string{"a.go", "b.go"}, command: "touch *.go", want: []string{"{D}/a.go", "{D}/b.go"}},
		{files: []string{"d/a.go"}, command: "echo y > d/*.go", want: []string{"{D}/d/a.go"}},
		{files: []string{"a.go"}, command: "echo y > a.*", want: []string{"{D}/a.go"}},
		{files: []string{"a.go"}, command: "echo y > [a].go", want: []string{"{D}/a.go"}},
		// A quoted glob is the name.
		{os: "unix", command: `echo y > "*.go"`, want: []string{"{D}/*.go"}},
		{os: "unix", files: []string{"a.go"}, command: `echo y > '*.go'`, want: []string{"{D}/*.go"}},
		{os: "unix", files: []string{"a.go"}, command: `echo y > \*.go`, want: []string{"{D}/*.go"}},
		// A shell that may match otherwise: nullglob and failglob write nothing, dotglob
		// matches dotfiles, nocaseglob other cases, noglob nothing, GLOBIGNORE some.
		{os: "unix", command: "shopt -s nullglob; echo y > *.go", want: []string{"{D}/*.go"}, over: true},
		{os: "windows", command: "shopt -s nullglob; echo y > *.go", over: true},
		{os: "unix", command: "shopt -s failglob; echo y > *.go", want: []string{"{D}/*.go"}, over: true},
		{os: "windows", command: "shopt -s failglob; echo y > *.go", over: true},
		{os: "unix", command: "shopt -s nullglob\necho y > *.go", want: []string{"{D}/*.go"}, over: true},
		{os: "windows", command: "shopt -s nullglob\necho y > *.go", over: true},
		{os: "unix", command: "shopt -s dotglob; echo y > *", want: []string{"{D}/*"}, over: true},
		{os: "windows", command: "shopt -s dotglob; echo y > *", over: true},
		{os: "unix", command: "shopt -s nocaseglob; echo y > *.go", want: []string{"{D}/*.go"}, over: true},
		{os: "windows", command: "shopt -s nocaseglob; echo y > *.go", over: true},
		{os: "unix", command: "set -f; echo y > *.go", want: []string{"{D}/*.go"}, over: true},
		{os: "windows", command: "set -f; echo y > *.go", over: true},
		{os: "unix", command: "GLOBIGNORE='*.go'; echo y > *", want: []string{"{D}/*"}, over: true},
		{os: "windows", command: "GLOBIGNORE='*.go'; echo y > *", over: true},
		{os: "unix", command: "bash -O failglob -c 'echo y > *.go'", want: []string{"{D}/*.go"}, over: true},
		{os: "windows", command: "bash -O failglob -c 'echo y > *.go'", over: true},
		{os: "unix", command: "shopt -s nullglob; touch *.go", want: []string{"{D}/*.go"}, over: true},
		{os: "windows", command: "shopt -s nullglob; touch *.go", over: true},
		{files: []string{"a.go"}, command: "shopt -s nullglob; echo y > *.go", want: []string{"{D}/a.go"}, over: true},
		{files: []string{"a.go"}, command: "shopt -s dotglob; rm *", want: []string{"{D}/a.go"}, over: true},
		{command: "shopt -s nullglob; echo y > a.go", want: []string{"{D}/a.go"}},
		{command: "shopt -s nullglob; echo y > $X/a.go", want: nil},
		{command: "shopt -s nullglob; echo > a.go *", want: []string{"{D}/a.go"}},
		// A glob of a variable the command does not know is unknown, as before.
		{command: "echo y > $X*", want: nil},
		// A glob past the budgets asks.
		{os: "unix", files: []string{"a/b"}, command: "echo y > a/*/*", want: []string{"{D}/a/*/*"}},
	})
}

// A path in Git Bash's mount table, /tmp and the like, is not known on Windows:
// it asks. On Linux and macOS a path starting with / is exact; devices never ask
// (D117, #268).
func TestMountPaths(t *testing.T) {
	runCases(t, []wcase{
		{os: "unix", command: "echo y > /tmp/x", want: []string{"/tmp/x"}},
		{os: "unix", command: "echo y > /usr/local/x", want: []string{"/usr/local/x"}},
		{os: "unix", command: "touch /tmp/a /tmp/b", want: []string{"/tmp/a", "/tmp/b"}},
		{os: "unix", command: "echo y > /tmp/../x", want: []string{"/x"}},
		{os: "unix", command: "cd /tmp && echo y > x", want: []string{"/tmp/x"}},
		{os: "unix", command: "cp a /tmp/zz-no-such/b", want: []string{"/tmp/zz-no-such/b"}},
		{os: "unix", command: "rm /tmp/x", want: []string{"/tmp/x"}},
		{os: "unix", command: "cd $D && go test ./... > /tmp/out.txt 2>&1", want: []string{"/tmp/out.txt"}},
		{os: "windows", command: "echo y > /tmp/x", want: []string{"{T}/x"}},
		{os: "windows", command: "echo y >> /tmp/x", want: []string{"{T}/x"}},
		{os: "windows", command: "echo y > /bin/x", over: true},
		{os: "windows", command: "echo y > /cygdrive/c/x", over: true},
		{os: "windows", command: "echo y > /tmp/../x", over: true},
		{os: "windows", command: "echo y > /tmpx/y", over: true},
		{os: "windows", command: "echo y > /tmp/x", env: map[string]string{"TEMP": ""}, over: true},
		{os: "windows", command: "echo y > /tmp/x", env: map[string]string{"TEMP": "rel"}, over: true},
		{os: "windows", command: "cat /tmp/x > a", env: map[string]string{"TEMP": ""}, want: []string{"{D}/a"}},
		{os: "windows", command: "echo y > /usr/local/x", over: true},
		{os: "windows", command: "echo y > /etc/x", over: true},
		{os: "windows", command: "echo y > //server/share/x", over: true},
		{os: "windows", command: "touch /tmp/a", want: []string{"{T}/a"}},
		{os: "windows", command: "mkdir -p /tmp/a/b", want: []string{"{T}/a/b"}},
		{os: "windows", command: "rm /tmp/x", want: []string{"{T}/x"}},
		{os: "windows", command: "tee /tmp/x", want: []string{"{T}/x"}},
		{os: "windows", command: "cp a /tmp/zz-no-such/b", want: []string{"{T}/zz-no-such/b"}},
		{os: "windows", command: "mv a /tmp/b", want: []string{"{D}/a", "{T}/b"}},
		{os: "windows", command: "sed -i s/a/b/ /tmp/x", want: []string{"{T}/x"}},
		{os: "windows", command: "cd $D && go test ./... > /tmp/out.txt 2>&1", want: []string{"{T}/out.txt"}},

		{os: "windows", command: "echo y > /tmp/x; echo z > a", want: []string{"{T}/x", "{D}/a"}},
		{os: "windows", command: `echo y > \\server\share\x`, over: true},
		{os: "windows", command: `echo y > C:x`, over: true},
		// A read of a path in a mount does not ask.
		{command: "cat /tmp/x > a", want: []string{"{D}/a"}},
		{command: "cp /tmp/x a", want: []string{"{D}/a"}},
		{command: "ls /usr/bin; echo y > a", want: []string{"{D}/a"}},
		{os: "unix", command: "cd /tmp; echo y > a", want: []string{"/tmp/a"}},
		{os: "windows", command: "cd /tmp; echo y > a", want: []string{"{T}/a"}},
		{os: "windows", command: "cd /tmp && echo y > x", want: []string{"{T}/x"}},
		{os: "windows", command: "echo y > //tmp/x", over: true},
		{os: "windows", command: "cd /tmp && cd sub && cd .. && echo y > a", want: []string{"{T}/a"}},
		{os: "windows", command: "cd /tmp && echo y > sub/../a", want: []string{"{T}/a"}},
		// /tmp is a mount: its .. is the root of Git Bash, not the parent of TEMP.
		{os: "windows", command: "cd /tmp && cd ../../../../c/proj && echo > stele.md", over: true},
		{os: "windows", command: "cd /tmp && echo > ../../../../c/proj/stele.md", over: true},
		{os: "windows", command: "cd /tmp; cd ..; echo > a", over: true},
		{os: "windows", command: "cd /tmp && echo > ~+/../x", over: true},
		{os: "windows", command: "cd /tmp && echo > ../x", over: true},
		{os: "windows", command: "cd /tmp && pushd .. && echo > a", over: true},
		{os: "windows", command: "cd /tmp/a && echo > ../../x", over: true},
		{os: "windows", command: "cd /tmp && echo > ../x && cd /c/other && echo > ../y", want: []string{"C:/y"}, over: true},
		// A folder of the project is not under the floor.
		{os: "windows", command: "echo > /tmp/x; echo > ../y", over: false, want: []string{"{T}/x"}, loose: true},
		// Below a device or a process's folder is a file: not a device.
		{command: "echo y > /dev/fd/3/stele.md", over: true, loose: true},
		{command: "echo y > /dev/fd/3/../x", over: true, loose: true},
		{command: "echo y > /proc/self/fd/3/x", over: true, loose: true},
		{command: "echo y > /proc/self/cwd/x", over: true, loose: true},
		{command: "echo y > /proc/self/root/x", over: true, loose: true},
		{command: "echo y > /proc/123/cwd/x", over: true, loose: true},
		{command: "echo y > /proc/123/root/x", over: true, loose: true},
		{command: "echo y > /dev/fd/3"},
		{command: "echo y > /proc/self/fd/3"},
		{command: "echo y > /dev/tcp/h/80/x"},
		{os: "unix", command: "echo y > /dev/fd/3/stele.md", want: []string{"/dev/fd/3/stele.md"}, over: true},
		// A path that climbs out of a device is the path it names.
		{os: "unix", command: "echo y > /dev/../c/x", want: []string{"/c/x"}},
		{os: "unix", command: "echo y > /dev/null/../../tmp/x", want: []string{"/tmp/x"}},
		{os: "unix", command: "echo y > /proc/self/fd/../../../tmp/x", want: []string{"/tmp/x"}},
		{os: "unix", command: "rm -rf /dev/../c/x", want: []string{"/c/x"}},
		{os: "windows", command: "echo y > /dev/../c/x", over: true},
		{os: "windows", command: "echo y > /dev/null/../../tmp/x", want: []string{"{T}/x"}},
		{os: "windows", command: "echo y > /proc/self/fd/../../../tmp/x", want: []string{"{T}/x"}},
		{os: "windows", command: "rm -rf /dev/../c/x", over: true},
		{command: "echo y > /dev//null"},
		{command: "echo y > /dev/./null"},
		{command: "echo y > /dev/null/../null"},
		// Devices never ask.
		{command: "echo y > /dev/null"},
		{command: "echo y > /dev/stdout"},
		{command: "echo y > /dev/stderr"},
		{command: "echo y >/dev/null 2>&1; echo z > a", want: []string{"{D}/a"}},
		{command: "echo y > /dev/fd/2"},
		{command: "echo y > /dev/tcp/localhost/80"},
		{command: "exec 3>/dev/null"},
		{command: "touch /dev/null"},
		{command: "tee /dev/null"},
		// A drive path is exact on Windows, a relative one too.
		{os: "windows", command: "echo y > C:/x/y", want: []string{"C:/x/y"}},
		{os: "windows", command: `echo y > 'C:\x\y'`, want: []string{"C:/x/y"}},
		{os: "windows", command: "echo y > /c/x/y", want: []string{"C:/x/y"}},
		{os: "windows", command: "echo y > /c", want: []string{"C:/"}},
		{os: "windows", command: "echo y > a/b", want: []string{"{D}/a/b"}},
		{os: "windows", command: "echo y > ./a", want: []string{"{D}/a"}},
	})
}

// An unreadable expansion inside a brace group makes names stele cannot list:
// it asks. One outside every group is as it was (D117, review of #276).
func TestBraceDynamic(t *testing.T) {
	runCases(t, []wcase{
		{command: "touch {$X,y.go}", loose: true, over: true},
		{command: "touch {a,$(cmd)}", loose: true, over: true},
		{command: "touch {a,`cmd`}", loose: true, over: true},
		{command: "touch x{a,${H:-q}}", loose: true, over: true},
		{command: `touch {a,"$X"}`, loose: true, over: true},
		{command: `touch {1..3}$X`, want: []string{}, loose: true},
		{command: "touch $D/{a,b}"},
		{command: `mkdir -p "$OUT"/{bin,lib}`},
		// A literal group still lists its names.
		{command: "touch {a,b}", want: []string{"{D}/a", "{D}/b"}},
		// Brace expansion switched off: the braces are the name, which stele
		// does not follow.
		{command: "set +B; touch {a,b}", loose: true, over: true},
		{command: "set +o braceexpand; touch {a,b}", loose: true, over: true},
		{command: "bash +B -c 'touch {a,b}'", loose: true, over: true},
		{command: "set +B\ntouch a", want: []string{"{D}/a"}},
	})
}

// A drive colon in the middle of a word is not a path Git Bash reads as one.
func TestDriveColonMidWord(t *testing.T) {
	runCases(t, []wcase{
		// The home is /c/Users/u as Git Bash has it, so no colon splits it.
		{os: "windows", command: "touch a=~/b", want: []string{"{D}/a={M}/b"}},
		{os: "windows", command: "export PATH=$PATH:~/go/bin; go test ./..."},
		{os: "windows", command: "PATH=$PATH:~/bin go build"},
		{os: "windows", command: "CLASSPATH=.:~/lib/x.jar java X"},
		{os: "windows", command: "P=~/bin; echo y > $P/f", want: []string{"{H}/bin/f"}},
		{os: "windows", command: "echo y > ~/b", want: []string{"{H}/b"}},
	})
}

// device reads the path as it is cleaned: climbing out of /dev is no device.
// PowerShell calls it too.
func TestDevice(t *testing.T) {
	for p, want := range map[string]bool{
		"/dev/null": true, "/dev//null": true, "/dev/./null": true, "/dev/null/../null": true,
		"/dev/fd/2": true, "/proc/self/fd/1": true, "/dev/tcp/h/80": true, "/dev/udp/h/80": true,
		"/dev/fd/3/stele.md": false, "/dev/fd/3/../x": false, "/proc/self/fd/3/x": false, "/dev/fd/x": false,
		"/proc/self/cwd/x": false, "/proc/self/root/x": false, "/proc/12/cwd/x": false, "/dev/a/b": false,
		"/dev/../c/x": false, "/dev/null/../../tmp/x": false, "/proc/self/fd/../../../tmp/x": false,
		"/dev": false, "/devx": false, "dev/null": false, "": false,
	} {
		if got := device(p); got != want {
			t.Errorf("device(%q) = %v, want %v", p, got, want)
		}
	}
}
