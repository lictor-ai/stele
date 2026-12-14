package shell

import "strings"

// Location stacks (D108). Push-Location, Pop-Location and Set-Location take a
// -StackName: a named stack, made by a push and gone when it is empty. Without
// it they use the current stack, which is "default" until Set-Location
// -StackName makes another one current.

const (
	// maxStacks is the most named stacks followed at once: past it the stacks
	// are not known, and a pop asks.
	maxStacks = 8
	// stkDefault is the key of the stack PowerShell starts with.
	stkDefault = "default"
	// stkSess is the key of the current stack in a session (D104): an earlier
	// call may have made another one current.
	stkSess = "\x00"
)

// psStacks are the location stacks of one process, or of one job's (D107).
type psStacks struct {
	m   map[string][]psLoc // by name, lower case; no key for an empty stack
	cur string             // the key the unnamed stack is
	// base is set in a session: an earlier call may have pushed to any stack, so
	// a stack this command never pushed to is not known to be empty (D104).
	base bool
	// unk is set once stele cannot say which stack a push or a pop used, or what
	// the stacks hold: code it cannot read, a name it cannot read, past the cap.
	unk bool
}

// newStacks are the stacks of a process: a new one, as Codex starts for each
// command, has none; a session (D104) may have some.
func newStacks(session bool) psStacks {
	if session {
		return psStacks{cur: stkSess, base: true}
	}
	return psStacks{cur: stkDefault}
}

// popResult is what a Pop-Location did, as far as stele can tell.
type popResult int

const (
	popOK      popResult = iota // it returned to a location stele has
	popNone                     // the stack is empty: it fails, and the location stays
	popSess                     // an earlier call may have pushed to the stack
	popUnknown                  // which stack, or what it held, is not known
)

// key is the stack a name stands for. name is "" for none given. An explicit
// "default" in a session may be the current stack, or not: not known.
func (s *psStacks) key(name string) (string, bool) {
	if name == "" {
		return s.cur, true
	}
	k := strings.ToLower(name)
	if s.base && k == stkDefault {
		return "", false
	}
	return k, true
}

// push saves a location on the stack named, and returns its key: ok is false
// when the entry went to a stack stele cannot name.
func (s *psStacks) push(name string, nameOK bool, e psLoc) (key string, ok bool) {
	if !nameOK {
		s.unk = true
		return "", false
	}
	k, ok := s.key(name)
	if !ok {
		s.unk = true
		return "", false
	}
	if _, has := s.m[k]; !has && len(s.m) >= maxStacks {
		s.unk = true
		return "", false
	}
	if s.m == nil {
		s.m = map[string][]psLoc{}
	}
	s.m[k] = append(s.m[k], e)
	return k, true
}

// unsure marks the last entry pushed on key: its folder may not be there (D106).
func (s *psStacks) unsure(key string) {
	if n := len(s.m[key]); n > 0 {
		s.m[key][n-1].unsure = true
	}
}

// pop takes the last location of the stack named.
func (s *psStacks) pop(name string, nameOK bool) (psLoc, popResult) {
	k, ok := s.key(name)
	if !nameOK || !ok {
		s.unk = true
		return psLoc{}, popUnknown
	}
	if s.unk {
		return psLoc{}, popUnknown
	}
	st := s.m[k]
	if n := len(st); n > 0 {
		e := st[n-1]
		if n == 1 {
			delete(s.m, k)
		} else {
			s.m[k] = st[:n-1]
		}
		return e, popOK
	}
	if s.base {
		return psLoc{}, popSess
	}
	return psLoc{}, popNone
}

// current makes a stack the current one, as Set-Location -StackName does: one
// that is not there is an error, and the current stack stays. "default" with
// nothing pushed to it is not one, and not an error either.
func (s *psStacks) current(name string, nameOK bool) {
	if !nameOK {
		s.unk = true
		return
	}
	k := strings.ToLower(name)
	if len(s.m[k]) > 0 {
		s.cur = k
		return
	}
	if s.base {
		s.unk = true // an earlier call may have pushed to it
	}
}

// markUnsure marks every entry: a pop that returned to a folder that is not
// known returns to the one before it, or to one before that (D106).
func (s *psStacks) markUnsure() {
	for _, st := range s.m {
		for i := range st {
			st[i].unsure = true
		}
	}
}

// stackName reads the -StackName of a command: "" and true for none given, ok
// false for a name stele cannot read, or an empty one.
func (p *psReader) stackName(vals []psTok, given bool) (string, bool) {
	if !given {
		return "", true
	}
	if len(vals) != 1 {
		return "", false
	}
	v, ok := p.value(vals[0])
	if !ok || v == "" {
		return "", false
	}
	return v, true
}
