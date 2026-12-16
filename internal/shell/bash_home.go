package shell

import (
	"errors"
	"io/fs"
	"os"
	"strings"
)

// statHome is os.Stat, a variable so a test can answer for a folder on a
// system that has no such drive.
var statHome = os.Stat

// bashEnvLookup is bashEnvVar that also says whether the name is in the
// environment: a variable that is there and empty is not the same as one that
// is not there.
func (r *results) bashEnvLookup(name string) (string, bool) {
	if !windows {
		v := r.env(name)
		return v, v != ""
	}
	v := r.bashEnvVar(name)
	_, set := r.bashView[name]
	return v, set
}

// startHome is the home folder a Git Bash that starts with no HOME in the
// Windows environment gives the command, as a Windows path, or "" when stele
// cannot tell (D124). Two programs answer, and they answer alike only in the
// cases below, so where they differ nothing is guessed:
//
//   - bin\bash.exe, the one Git puts on PATH, is a launcher: it reads
//     HOMEDRIVE+HOMEPATH, and uses it when that is a folder that exists; else it
//     uses USERPROFILE; else it leaves HOME to the runtime. Names are Windows',
//     so any case.
//   - usr\bin\bash.exe, the MSYS2 runtime, uses HOMEDRIVE+HOMEPATH as it is,
//     folder or not, when both are set (names of exactly this case); else
//     USERPROFILE; else the account's profile folder, which the environment
//     does not tell (db_home in /etc/nsswitch.conf is "env windows cygwin
//     desc": the Windows account's home, then the passwd file, then AD).
//
// One folder is looked at, so the work is bounded. It is read once a command.
func (r *results) startHome() string {
	if r.homeDone {
		return r.homeVal
	}
	r.homeDone = true
	launcher, ok1 := r.launcherHome()
	runtime, ok2 := r.runtimeHome()
	if ok1 && ok2 && strings.EqualFold(launcher, runtime) {
		r.homeVal = launcher
	}
	return r.homeVal
}

// homeDrivePath is HOMEDRIVE+HOMEPATH as get gives them: set is false when one
// is not there, ok is false when what is there is not a drive and an absolute
// path with backslashes, the only form stele knows how both programs read.
func homeDrivePath(get func(string) string) (home string, set, ok bool) {
	hd, hp := get("HOMEDRIVE"), get("HOMEPATH")
	if hd == "" || hp == "" {
		return "", false, true
	}
	if len(hd) != 2 || !letter(hd[0]) || hd[1] != ':' || hp[0] != '\\' || strings.ContainsAny(hp, "/\x00") {
		return "", false, false
	}
	if p := strings.TrimRight(hp, `\`); p != "" {
		hp = p
	}
	return hd + hp, true, true
}

// runtimeHome is what usr\bin\bash.exe gives: ok is false when it is not known.
func (r *results) runtimeHome() (string, bool) {
	if h, set, ok := homeDrivePath(r.bashEnvVar); !ok || set {
		return h, ok
	}
	// The account's own home folder (AD, or the profile) is what it reads when
	// USERPROFILE is not there, and one named by HOMESHARE may be it.
	if up := r.bashEnvVar("USERPROFILE"); up != "" && r.env("HOMESHARE") == "" {
		return up, true
	}
	return "", false
}

// launcherHome is what bin\bash.exe gives: ok is false when it is not known.
func (r *results) launcherHome() (string, bool) {
	hd, hp := r.env("HOMEDRIVE"), r.env("HOMEPATH")
	if hp != "" && hd == "" {
		return "", false // HOMEPATH on the drive of the process, which is not known here
	}
	h, set, ok := homeDrivePath(r.env)
	if !ok {
		return "", false
	}
	if set {
		fi, err := statHome(h)
		switch {
		case err == nil && fi.IsDir():
			return h, true
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return "", false // cannot be told: denied, a bad name, a drive that is gone
		}
	}
	if up := r.env("USERPROFILE"); up != "" {
		return up, true
	}
	return r.runtimeHome()
}

// homeEnv is $HOME as the environment gives it, where the command did not set
// it: HOME; on Windows, where it is not there, what Git Bash makes of it (D124).
// "" is not known, or the command or a PowerShell command around it set one of
// the variables the home is made of.
func (p *parser) homeEnv() string {
	r := p.res
	if h, set := r.bashEnvLookup("HOME"); set || !windows {
		return h
	}
	if r.env("HOME") != "" {
		return "" // Windows spells it in another case: the launcher sees it, the runtime does not
	}
	for _, n := range [...]string{"USERPROFILE", "HOMEDRIVE", "HOMEPATH", "HOMESHARE"} {
		if p.setHere(n) {
			return ""
		}
	}
	return r.startHome()
}
