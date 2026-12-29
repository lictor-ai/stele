package shell

import (
	"slices"
	"strings"
	"testing"
)

// Parameter operators on a known value are evaluated (D127, #296). Every result
// was checked against Git Bash 5.2.37: the value is set, the expansion is written
// in the name of a file, and that name is what stele gives. "?" is a word stele
// does not read: unknown, as before.
func TestParameterOperators(t *testing.T) {
	dir := forRoot(t)
	for _, tt := range []struct {
		val, op, want string
	}{
		// # ## % %%
		{"a.tar.gz", `%.*`, "a.tar"},
		{"a.tar.gz", `%%.*`, "a"},
		{"a.tar.gz", `#*.`, "tar.gz"},
		{"a.tar.gz", `##*.`, "gz"},
		{"a.go", `%.go`, "a"},
		{"a.go", `%"*"`, "a.go"}, // a quoted * is itself
		{"a.go", `%*`, "a.go"},   // the shortest suffix is empty
		{"a.go", `%'.go'`, "a"},
		{"a.go", `%\.go`, "a"},
		{"a.go", `%.g?`, "a"},
		{"a.go", `%[a-z]`, "a.g"},
		{"a.go", `%[!a-z]`, "a.go"},
		{"a.go", `%[^o]`, "a.go"},
		{"a.go", `%[[:alpha:]]`, "a.g"},
		{"a.go", `#a`, ".go"},
		{"a.go", `#?`, ".go"},
		{"a.go", `#*`, "a.go"},
		{"a.go", `##*`, ""},
		{"a.go", `%%*`, ""},
		{"a.go", `%`, "a.go"},
		{"a.go", `#`, "a.go"},
		{"a/b/c.go", `%/*`, "a/b"},
		{"a/b/c.go", `##*/`, "c.go"},
		{"a/b/c.go", `#*/`, "b/c.go"},
		{"a*b", `%\*b`, "a"},
		{"a*b", `%"*b"`, "a"},
		{"a*b", `%'*b'`, "a"},
		{"a?b", `%\?b`, "a"},
		{"a?b", `%?b`, "a"},
		{"a[b", `%[b`, "a"}, // a [ that nothing closes is a [
		{"a]b", `%]b`, "a"},
		{"a]b", `%[]]b`, "a"}, // a ] first in a set is a member
		{"a-b", `%[a-]b`, "a"},
		{"a-b", `%[a\-]b`, "a"},
		{"a^b", `%[^x]b`, "a"},
		{"a!b", `%[!x]b`, "a"},
		{"aXb", `%[[:upper:]]b`, "a"},
		{"aaa", `%a`, "aa"},
		{"aaa", `%%a`, "aa"},
		{"aaa", `%%a*`, ""},
		{"aaa", `%a*`, "aa"},
		{"aaa", `#a*a`, "a"},
		{"aaa", `##a*a`, ""},
		{"a=b", `%=*`, "a"},
		{"a=b", `#*=`, "b"},
		// / // /# /%
		{"aXb", `/X/Y`, "aYb"},
		{"aXbXc", `/X/Y`, "aYbXc"},
		{"aXbXc", `//X/Y`, "aYbYc"},
		{"aXbXc", `//X`, "abc"},
		{"aXbXc", `/X`, "abXc"},
		{"aXbXc", `/#a/Z`, "ZXbXc"},
		{"aXbXc", `/#X/Z`, "aXbXc"},
		{"aXbXc", `/%c/Z`, "aXbXZ"},
		{"aXbXc", `/%X/Z`, "aXbXc"},
		{"aXbXc", `//[bc]/Z`, "aXZXZ"},
		{"aXbXc", `/*X/Z`, "Zc"},
		{"aXbXc", `/X*/Z`, "aZ"},
		{"aXbXc", `//*/Z`, "Z"},
		{"aXbXc", `/#*/Z`, "Z"},
		{"aXbXc", `/%*/Z`, "Z"},
		{"aXbXc", `//?/Z`, "ZZZZZ"},
		{"aXbXc", `//X*/Z`, "aZ"},
		{"aXbXc", `//\X/Z`, "aZbZc"},
		{"aXbXc", `/X/\b`, "abbXc"}, // an unquoted backslash is removed
		{"aXbXc", `/X/'&'`, "a&bXc"},
		{"a/b/c", `//\//_`, "a_b_c"},
		{"a/b/c", `//"/"/_`, "a_b_c"},
		{"a/b/c", `/\//`, "ab/c"},
		{"a.b.c", `//./_`, "a_b_c"},
		{"a.b.c", `//\./_`, "a_b_c"},
		{"a.b.c", `//[.]/_`, "a_b_c"},
		{"a.b.c", `/#/p_`, "p_a.b.c"},
		{"a.b.c", `/%/_s`, "a.b.c_s"},
		{"", `/#/p_`, "p_"},
		{"", `/%/_s`, "_s"},
		{"abc", `//`, "abc"},
		{"abc", `//b/`, "ac"},
		{"abc", `//*/x`, "x"},
		{"abc", `/b*/x`, "ax"},
		{"abc", `/%b*/x`, "ax"},
		{"abc", `/#*b/x`, "xc"},
		{"aaa", `//a/b`, "bbb"},
		{"aaa", `//aa/b`, "ba"},
		{"aaa", `/aa/b`, "ba"},
		{"aaa", `//a*/b`, "b"},
		{"aaa", `//a?/b`, "ba"},
		{"aaa", `//?a/b`, "ba"},
		{"aab", `/%a?/x`, "ax"},
		{"aab", `/%?/x`, "aax"},
		{"aab", `/%*b/x`, "x"},
		{"aab", `/#a*/x`, "x"},
		{"abcabc", `//b?/_`, "a_a_"},
		{"abcabc", `//[ab]/_`, "__c__c"},
		{"abcabc", `//[!b]/_`, "_b__b_"},
		{"abcabc", `//[a-b]c/_`, "a_a_"},
		{"a-c", `//[a-c]/_`, "_-_"},
		{"abc", `//[]b]/_`, "a_c"},

		{"a.b", `//[[:punct:]]/_`, "a_b"},
		{"a1b", `//[[:digit:]]/_`, "a_b"},
		{"a1b", `//[[:alpha:][:digit:]]/_`, "___"},
		{"a1b", `//[^[:digit:]]/_`, "_1_"},
		// substrings
		{"abc", `:1`, "bc"},
		{"abc", `:0`, "abc"},
		{"abc", `:3`, ""},
		{"abc", `:4`, ""},
		{"abc", `:1:1`, "b"},
		{"abc", `:1:5`, "bc"},
		{"abc", `:1:0`, ""},
		{"abc", `: -1`, "c"},
		{"abc", `: -2:1`, "b"},
		{"abc", `: -3`, "abc"},
		{"abc", `: 1`, "bc"},
		{"abc", `: 1 : 1 `, "b"},
		{"abc", `:0:-1`, "ab"},
		{"abc", `:1:-1`, "b"},
		{"abc", `:1:-2`, ""},
		{"abc", `:0:-3`, ""},
		// case
		{"aBc", `^`, "ABc"},
		{"aBc", `^^`, "ABC"},
		{"aBc", `,`, "aBc"},
		{"aBc", `,,`, "abc"},
		{"aBc", `~`, "ABc"},
		{"aBc", `~~`, "AbC"},
		{"abc", `^^b`, "aBc"},
		{"abc", `^b`, "abc"},
		{"abc", `^^[ab]`, "ABc"},
		{"abc", `^^?`, "ABC"},
		{"", `^`, ""},
		{"1bc", `^`, "1bc"},
		// not read
		{"abc", `: -4`, "?"},     // bash gives nothing; not read
		{"abc", `:2:-2`, "?"},    // bash fails: substring expression < 0
		{"abc", `:0:-4`, "?"},    // the same
		{"abc", `:01`, "?"},      // octal
		{"abc", `:08`, "?"},      // an error
		{"abc", `:0x1`, "?"},     // arithmetic
		{"abc", `:1+1`, "?"},     // arithmetic
		{"abc", `:'1'`, "?"},     // an error
		{"abc", `:1:`, "?"},      // an empty length
		{"abc", `:(1)`, "?"},     // arithmetic
		{"a", `/?(a)/x`, "?"},    // an extended glob
		{"a", `/@(a)/x`, "?"},    // an extended glob
		{"a", `%+(a)`, "?"},      // an extended glob
		{"a", `#!(a)`, "?"},      // an extended glob
		{"aXb", `/X/&&`, "?"},    // & is the match in bash 5.2 and not before
		{"aXb", `/X/\&`, "?"},    // so is \&
		{"aXb", `/X/$v`, "?"},    // an expansion in the replacement
		{"a", `%$v`, "?"},        // an expansion in the pattern
		{"a", `%$(echo a)`, "?"}, // and a substitution
		{"a", `%${v}`, "?"},
		{"a", `#~`, "?"}, // a tilde in the pattern
		{"aXb", `%[[:foo:]]b`, "?"},
		{"aXb", `%[[=a=]]b`, "?"},
		{"abc", `%[c-a]`, "?"}, // a range that runs backwards
		{"aéb", `%b`, "?"},     // not ASCII: bash counts by locale
		{"aéb", `^^`, "?"},
		{"aéb", `:1:1`, "?"},
		{"abc", `/b/`, "ac"},
	} {
		name := tt.val + " " + tt.op
		t.Run(name, func(t *testing.T) {
			r := Read("v='"+tt.val+"'; touch p-${v"+tt.op+"}.t", dir)
			got := rels(t, r, dir)
			if tt.want == "?" {
				if len(got) != 0 || r.Unknown != 1 {
					t.Errorf("targets %v, unknown %d, want an unknown word", got, r.Unknown)
				}
				return
			}
			want := "p-" + tt.want + ".t"
			if !slices.Equal(got, []string{want}) || r.Unknown != 0 {
				t.Errorf("targets %v, unknown %d, want %v", got, r.Unknown, want)
			}
		})
	}
}

// ${#v} is the length.
func TestParameterLength(t *testing.T) {
	dir := forRoot(t)
	for _, tt := range []struct{ val, want string }{{"abc", "3"}, {"", "0"}, {"a.go", "4"}, {"aéb", "?"}} {
		r := Read("v='"+tt.val+"'; touch n${#v}", dir)
		got := rels(t, r, dir)
		if tt.want == "?" {
			if len(got) != 0 || r.Unknown != 1 {
				t.Errorf("%q: targets %v, unknown %d", tt.val, got, r.Unknown)
			}
			continue
		}
		if !slices.Equal(got, []string{"n" + tt.want}) {
			t.Errorf("%q: targets %v, want n%s", tt.val, got, tt.want)
		}
	}
}

// Inside double quotes the same operators are read, but a single quote in the
// pattern is not: older bash versions read it as a character.
func TestParameterOperatorsQuoted(t *testing.T) {
	dir := forRoot(t)
	for _, tt := range []struct {
		command string
		want    []string // nil: an unknown word
	}{
		{`v=a.go; touch "p-${v%.go}.t"`, []string{"p-a.t"}},
		{`v=a.go; touch "p-${v%\.go}.t"`, []string{"p-a.t"}},
		{`v=a.go; touch "p-${v%".go"}.t"`, []string{"p-a.t"}},
		{`v=a.go; touch "p-${v%'.go'}.t"`, nil},
		{`v=a.go; touch "p-${v%"*"}.t"`, []string{"p-a.go.t"}},
		{`v=a.go; touch "p-${v%*}.t"`, []string{"p-a.go.t"}},
		{`v='a b'; touch "p-${v%b}.t"`, []string{"p-a .t"}},
		{`v='a b'; touch "${v// /_}"`, []string{"a_b"}},
		{`v=a.go; touch "${v%.go}.txt" "${v%.go}.bak"`, []string{"a.txt", "a.bak"}},
	} {
		r := Read(tt.command, dir)
		got := rels(t, r, dir)
		if tt.want == nil {
			if len(got) != 0 || r.Unknown != 1 {
				t.Errorf("%s: targets %v, unknown %d, want unknown", tt.command, got, r.Unknown)
			}
			continue
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: targets %v, want %v", tt.command, got, tt.want)
		}
	}
}

// The loop the issue names: each word of the list is cut, and the targets are
// exact (D127, #296).
func TestParameterOperatorsInLoops(t *testing.T) {
	dir := forRoot(t)
	for _, tt := range []struct {
		name, command string
		want          []string
	}{
		{"rename each", `for f in *.go; do mv "$f" "${f%.go}.txt"; done`, []string{"x.go", "x.txt", "y.go", "y.txt"}},
		{"copy a backup", `f=a.go; cp "$f" "${f%.go}.bak"`, []string{"a.bak"}},
		{"a list", `for f in a.go b.go; do cp "$f" "${f%.go}.orig"; done`, []string{"a.orig", "b.orig"}},
		{"a path", `p=sub/dir/x.go; mkdir -p "${p%/*}"; touch "${p##*/}"`, []string{"sub/dir", "x.go"}},
		{"the base name", `for f in sub/p.go c/q.go; do touch "out-${f##*/}"; done`, []string{"out-p.go", "out-q.go"}},
		{"a positional parameter", `f() { touch "${1%.go}.bak"; }; f a.go`, []string{"a.bak"}},
		{"a positional parameter's length", `f() { touch "n${#1}"; }; f abc`, []string{"n3"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := Read(tt.command, dir)
			if r.Over || r.Unknown != 0 {
				t.Errorf("Over %v, unknown %d, targets %v", r.Over, r.Unknown, rels(t, r, dir))
			}
			got := sorted(rels(t, r, dir))
			if !slices.Equal(got, sorted(tt.want)) {
				t.Errorf("targets %v, want %v", got, sorted(tt.want))
			}
		})
	}
}

// A variable stele does not know stays unknown, and a pattern with a } in quotes
// ends where bash ends it (D127).
func TestParameterOperatorsUnknown(t *testing.T) {
	dir := forRoot(t)
	for _, tt := range []struct {
		name, command string
		unknown       int
		want          []string
	}{
		{"an unset variable", `touch "${NOPE_UNSET%.go}.txt"`, 1, nil},
		{"a substitution", `v=$(ls); touch "${v%.go}.txt"`, 1, nil},
		{"a brace in quotes", `v='a}b'; touch "p-${v%"}"}.t"`, 0, []string{"p-a}b.t"}},
		{"a brace escaped", `v='a}'; touch "p-${v%\}}.t"`, 0, []string{"p-a.t"}},
		{"a nested expansion ends it", `v=ab; touch "p-${v%${v#a}}.t"`, 1, nil},
		{"a default is not read", `v=a.go; touch "${v:-x}"`, 1, nil},
		{"a negated set that starts with ] is not read", `v='a]c'; touch "p${v//[!]b]/_}"`, 1, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := Read(tt.command, dir)
			if r.Unknown != tt.unknown {
				t.Errorf("unknown %d, want %d (targets %v)", r.Unknown, tt.unknown, rels(t, r, dir))
			}
			if tt.want != nil {
				got := rels(t, r, dir)
				if len(tt.want) == 2 && tt.want[0] == tt.want[1] {
					tt.want = tt.want[:1]
				}
				if !slices.Equal(got, tt.want) {
					t.Errorf("targets %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// Matching is bounded: a long value and a pattern of many stars are not read
// past the budget.
func TestParameterOperatorsBounded(t *testing.T) {
	dir := forRoot(t)
	long := strings.Repeat("a", 5000)
	r := Read("v="+long+"; touch ${v%a}", dir)
	if r.Unknown != 1 {
		t.Errorf("a value past the cap: unknown %d, want 1", r.Unknown)
	}
	stars := strings.Repeat("a*", 100)
	v := strings.Repeat("a", 3000)
	r = Read("v="+v+"; for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 24 25 26 27 28 29 30 31 32; do touch ${v//"+stars+"/x}; done", dir)
	if r.Unknown == 0 && len(r.Targets) == 0 {
		t.Errorf("no target and no unknown: %+v", r)
	}
}
