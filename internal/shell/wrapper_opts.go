package shell

import "strings"

// wrapOpt lists the options of a wrapper that runs another command: the short
// ones that take a value (val) and those that do not (flag), those whose value
// is only ever attached (optv), and the long ones that take a value (lval) or
// not (lflag), a value after = allowed to either. An option not listed is one
// stele does not know: it cannot tell where the command starts, so the command
// asks (D119).
type wrapOpt struct {
	val, flag, optv string
	lval, lflag     []string
}

const digits10 = "0123456789"

var wrapOpts = map[string]wrapOpt{
	"sudo": {
		val: "CDghpRrTtUu", flag: "AbBEeHiKklnPSsVv",
		lval:  []string{"close-from", "chdir", "group", "host", "prompt", "chroot", "role", "command-timeout", "type", "other-user", "user"},
		lflag: []string{"askpass", "background", "bell", "preserve-env", "edit", "set-home", "help", "login", "remove-timestamp", "reset-timestamp", "list", "non-interactive", "preserve-groups", "stdin", "shell", "validate", "version"},
	},
	"command": {flag: "pvV"},
	"env": {
		val: "uCSaP", flag: "i0v",
		lval:  []string{"unset", "chdir", "split-string", "argv0"},
		lflag: []string{"ignore-environment", "null", "debug", "list-signal-handling", "block-signal", "default-signal", "ignore-signal", "help", "version"},
	},
	"exec":    {val: "a", flag: "cl"},
	"nohup":   {lflag: []string{"help", "version"}},
	"nice":    {val: "n", flag: digits10, lval: []string{"adjustment"}, lflag: []string{"help", "version"}},
	"time":    {val: "of", flag: "apvVq", lval: []string{"output", "format"}, lflag: []string{"append", "portability", "verbose", "quiet", "help", "version"}},
	"timeout": {val: "sk", flag: "fpv", lval: []string{"kill-after", "signal"}, lflag: []string{"foreground", "preserve-status", "verbose", "help", "version"}},
	"builtin": {},
	"stdbuf":  {val: "ioe", lval: []string{"input", "output", "error"}, lflag: []string{"help", "version"}},
	"ionice":  {val: "cnpPu", flag: "thV", lval: []string{"class", "classdata", "pid", "pgid", "uid"}, lflag: []string{"ignore", "help", "version"}},
	"setsid":  {flag: "cfwhV", lflag: []string{"ctty", "fork", "wait", "help", "version"}},
	"chrt": {
		val: "TPD", flag: "abdfimoprRvhV",
		lval:  []string{"sched-runtime", "sched-period", "sched-deadline"},
		lflag: []string{"all-tasks", "batch", "deadline", "fifo", "idle", "max", "other", "pid", "reset-on-fork", "rr", "verbose", "help", "version"},
	},
	"taskset": {val: "c", flag: "apchV", lval: []string{"cpu-list"}, lflag: []string{"all-tasks", "pid", "help", "version"}},
	"xargs": {
		val: "adEILnPsS", optv: "eil", flag: "0oprtxv",
		lval:  []string{"arg-file", "delimiter", "max-args", "max-procs", "max-chars", "process-slot-var", "max-lines", "replace", "eof"},
		lflag: []string{"null", "open-tty", "interactive", "no-run-if-empty", "verbose", "exit", "show-limits", "help", "version"},
	},
}

// wrappers run the command after them; each maps the options that take an
// argument.
var wrappers = func() map[string]map[string]bool {
	m := map[string]map[string]bool{}
	for n, o := range wrapOpts {
		if n == "xargs" {
			continue // read on its own
		}
		t := map[string]bool{}
		for i := 0; i < len(o.val); i++ {
			t["-"+o.val[i:i+1]] = true
		}
		m[n] = t
	}
	return m
}()

// positional counts the words a wrapper takes after its options, before the
// command.
var positional = map[string]int{"timeout": 1, "chrt": 1, "taskset": 1}

// skipOpt reads the option opt of the wrapper wn that no other reader took: it
// reports how many words of rest are its value, and not ok when the option is
// not one stele knows, or is the prefix of two.
func skipOpt(wn, opt string, rest []word) (used int, ok bool) {
	o, found := wrapOpts[wn]
	if !found {
		return 0, true
	}
	if strings.HasPrefix(opt, "--") {
		n, _, has := strings.Cut(opt[2:], "=")
		if n == "" {
			return 0, false
		}
		var hits []string
		val := false
		look := func(list []string, v bool) {
			for _, x := range list {
				if x == n {
					hits, val = []string{x}, v
					return
				}
				if strings.HasPrefix(x, n) && (len(hits) != 1 || hits[0] != n) {
					hits, val = append(hits, x), v
				}
			}
		}
		exact := false
		for _, l := range []struct {
			list []string
			v    bool
		}{{o.lval, true}, {o.lflag, false}} {
			for _, x := range l.list {
				if x == n {
					exact, val = true, l.v
				}
			}
		}
		if !exact {
			look(o.lval, true)
			look(o.lflag, false)
			if len(hits) != 1 {
				return 0, false
			}
		}
		if val && !has && len(rest) > 0 {
			return 1, true
		}
		return 0, true
	}
	for j := 1; j < len(opt); j++ {
		c := opt[j]
		switch {
		case strings.IndexByte(o.val, c) >= 0:
			if j+1 < len(opt) || len(rest) == 0 {
				return 0, true
			}
			return 1, true
		case strings.IndexByte(o.optv, c) >= 0:
			return 0, true
		case strings.IndexByte(o.flag, c) >= 0:
		default:
			return 0, false
		}
	}
	return 0, true
}

// xargsReadOnly are the commands xargs may run that write nothing.
var xargsReadOnly = map[string]bool{
	"echo": true, "printf": true, "head": true, "tail": true, "cut": true, "grep": true, "egrep": true,
	"fgrep": true, "rg": true, "uniq": true, "wc": true, "cat": true, "ls": true, "test": true, "[": true,
	"true": true, "false": true, "basename": true, "dirname": true, "stat": true, "file": true, "du": true,
	"md5sum": true, "sha1sum": true, "sha256sum": true, "diff": true, "cmp": true, "realpath": true,
	"readlink": true, "which": true, "tr": true,
}

// externalWrapper reports whether the wrapper w starts a program. command and
// builtin are the shell's own, unless written as a path. time is the shell's
// keyword only as the unquoted first word of a command, with nothing before it
// (fresh): after an assignment or another wrapper, quoted, or written \time, it
// is the program (D119).
func externalWrapper(w word, fresh bool) bool {
	switch name(w) {
	case "command", "builtin":
		return strings.ContainsAny(w.text, `/\`)
	case "time":
		return !fresh || w.raw != "time"
	}
	return true
}

// shellBuiltins are the builtins whose effect is on the shell that runs them:
// run by a wrapper as a program, they change nothing here (D119).
var shellBuiltins = map[string]bool{
	"cd": true, "pushd": true, "popd": true, "dirs": true, "exit": true, "return": true,
	"break": true, "continue": true, "export": true, "local": true, "declare": true,
	"readonly": true, "typeset": true, "unset": true, "read": true, "mapfile": true,
	"readarray": true, "printf": true, "wait": true, "getopts": true, "for": true,
	"select": true, "let": true, "source": true, ".": true, "shift": true, "set": true,
	"trap": true, "eval": true, "alias": true, "unalias": true, "hash": true, "shopt": true,
}
