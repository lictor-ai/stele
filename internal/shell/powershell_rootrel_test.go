package shell

import (
	"path/filepath"
	"runtime"
	"testing"
)

// A written path that is root-relative (\x, /x) or drive-relative (C:x) is
// placed by the drive of the location when it is known, and asks when it is
// not (D118). Both modes: Codex (a new process, netKnown) and a session
// (Claude Code's PowerShell tool, D104).
func TestPowerShellRootRelative(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("reads Windows paths with the host's filepath")
	}
	old := windows
	windows = true
	t.Cleanup(func() { windows = old })
	const c = `C:\proj`
	for _, tt := range []struct {
		name, cmd, cwd string
		want           []string // slash-separated targets
		over           bool
	}{
		{"\\x from C:", `Set-Content \proj\stele.md x`, c, []string{"C:/proj/stele.md"}, false},
		{"/x from C:", `Set-Content /proj/stele.md x`, c, []string{"C:/proj/stele.md"}, false},
		{"\\x, from a sub folder", `Set-Content \x y`, `C:\proj\sub`, []string{"C:/x"}, false},
		{"redirect /tmp/x", `"x" > /tmp/x`, c, []string{"C:/tmp/x"}, false},
		{"/dev/../x", `Set-Content /dev/../x y`, c, []string{"C:/x"}, false},
		{"\\x\\..\\..\\y stays in the root", `Set-Content \x\..\..\y y`, c, []string{"C:/y"}, false},
		{"from drive D", `Set-Content \x y`, `D:\w`, []string{"D:/x"}, false},
		{"after cd to D:", `cd D:\a; Set-Content \x y`, c, []string{"D:/x"}, false},
		{"after popd", `pushd D:\a; popd; Set-Content \x y`, c, []string{"C:/x"}, false},
		{"Add-Content -Path", `Add-Content -Path \x -Value y`, c, []string{"C:/x"}, false},
		{"Out-File -LiteralPath", `'y' | Out-File -LiteralPath \x`, c, []string{"C:/x"}, false},
		{"New-Item", `New-Item -Path \x -ItemType File`, c, []string{"C:/x"}, false},
		{"Remove-Item", `Remove-Item \x`, c, []string{"C:/x"}, false},
		{"Rename-Item", `Rename-Item -Path \x -NewName z`, c, []string{"C:/x", "C:/z"}, false},
		{"Copy-Item destination", `Copy-Item a.go \d\b.go`, c, []string{"C:/d/b.go"}, false},
		{"Move-Item -Destination", `Move-Item a.go -Destination \d\b.go`, c, []string{"C:/proj/a.go", "C:/d/b.go"}, false},
		{"C:x on the same drive", `Set-Content C:x y`, c, []string{"C:/proj/x"}, false},
		{"c:x, any case", `Set-Content c:sub\x y`, c, []string{"C:/proj/sub/x"}, false},
		{"C:..\\x", `Set-Content C:..\x y`, c, []string{"C:/x"}, false},
		{"C: alone, the location", `Remove-Item C:`, c, []string{"C:/proj"}, false},
		{"C:x on another drive", `Set-Content D:x y`, c, nil, true},
		{"D: alone, another drive", `Remove-Item D:`, c, nil, true},
		{"C:x on a UNC location", `Set-Content C:x y`, `\\srv\sh\a`, nil, true},
		{"C:x after cd to D:", `cd D:\a; Set-Content C:x y`, c, nil, true},
		{"C:x after cd to D:, same drive", `cd D:\a; Set-Content D:x y`, c, []string{"D:/a/x"}, false},
		// A location stele cannot name: the drive is not known.
		{"unnameable cd", `cd $v; Set-Content \x y`, c, nil, true},
		{"unnameable cd, C:x", `cd $v; Set-Content C:x y`, c, nil, true},
		{"unnameable cd, redirect", `cd $v; "y" > /tmp/x`, c, nil, true},
		{"a missing folder", `cd -; Set-Content \x y`, c, nil, true},
		{"cd env: names an item, no file", `cd env:; Set-Content \x y`, c, nil, false},
		{"cd HKLM: names a registry item", `cd HKLM:\; Set-Content \x y`, c, nil, false},
		{"cd env:, C:x", `cd env:; Set-Content C:x y`, c, nil, true},
		{"a function body that moves", `function f { cd D:\a }; f; Set-Content \x y`, c, nil, true},
		{"a parameter", `param($d); cd $d; Set-Content \x y`, c, nil, true},
		{"no location", `Set-Content \x y`, "", nil, true},
		// A change of folder asks about nothing when nothing is written.
		{"cd D: and no write", `cd D:; git status`, c, nil, false},
		{"Set-Location D:", `Set-Location D:`, c, nil, false},
		{"cd - then cd \\", `cd -; cd \; ls`, c, nil, false},
		{"cd $v then cd \tmp", `cd $v; cd \tmp; git status`, c, nil, false},
		{"pushd D: and no write", `pushd D:; git status`, c, nil, false},
		{".NET SetCurrentDirectory of a root path, no write", `[IO.Directory]::SetCurrentDirectory('\a'); git status`, c, nil, false},
		{"a read", `Get-Content \x; Test-Path D:x`, c, nil, false},
		// On Windows /dev/... is a folder of the drive; only the reserved names are devices.
		{"/dev/null is a file", `"x" > /dev/null`, c, []string{"C:/dev/null"}, false},
		{"/dev/stdout is a file", `Set-Content /dev/stdout y`, c, []string{"C:/dev/stdout"}, false},
		{"/dev/fd/3/x is a file", `Set-Content /dev/fd/3/x y`, c, []string{"C:/dev/fd/3/x"}, false},
		{"NUL.txt is a device", `"x" > NUL.txt`, c, nil, false},
		{"COM1 is a device", `"x" > COM1`, c, nil, false},
		{"Start-Process, output", `Start-Process cmd -RedirectStandardOutput \x`, c, []string{"C:/x"}, false},
		{"Start-Process, error", `Start-Process cmd -RedirectStandardError out\e.txt`, c, []string{"C:/proj/out/e.txt"}, false},
		{"Start-Process, both", `Start-Process cmd -RedirectStandardOutput o.txt -RedirectStandardError /e.txt`, c, []string{"C:/proj/o.txt", "C:/e.txt"}, false},
		{"Start-Process, input is a read", `Start-Process cmd -RedirectStandardInput \x`, c, nil, false},
		{"Start-Process, another drive", `Start-Process cmd -RedirectStandardOutput D:x`, c, nil, true},
		{"Start-Process, unnameable cd", `cd $v; Start-Process cmd -RedirectStandardOutput \x`, c, nil, true},
		// cmd writes \x at the root of the drive.
		{"cmd, root of the drive", `cmd /c "echo x > \stele.md"`, c, []string{"C:/stele.md"}, false},
		{"cmd, an apostrophe in the text", `cmd /c "echo it's> stele.md"`, c, []string{"C:/proj/stele.md"}, false},
		{"cmd, an escaped apostrophe", `cmd /c "echo it\'s> stele.md"`, c, []string{"C:/proj/stele.md"}, false},
		{"cmd, $ and a backtick are text", "cmd /c 'echo $x `y> stele.md'", c, []string{"C:/proj/stele.md"}, false},
		{"cmd, a script bash cannot read", `cmd /c "echo ( > stele.md"`, c, nil, true},
		{"cmd, & runs the next command after", `cmd /c "cd sub & echo x> y1"`, c, []string{"C:/proj/sub/y1"}, false},
		{"cmd, cd /d", `cmd /c "cd /d D:\x & echo x> y"`, c, []string{"D:/x/y"}, false},
		{"cmd, CD /D", `cmd /c "CD /D D:\x & echo x> y"`, c, []string{"D:/x/y"}, false},
		{"cmd, &&", `cmd /c "echo a && echo b> z"`, c, []string{"C:/proj/z"}, false},
		{"cmd, 2>&1", `cmd /c "echo a 2>&1 > z"`, c, []string{"C:/proj/z"}, false},
		{"cmd, a path below the folder", `cmd /c "echo x > sub\a.go"`, c, []string{"C:/proj/sub/a.go"}, false},
		{"cmd, a full path", `cmd /c "echo x > C:\a\b.go"`, c, []string{"C:/a/b.go"}, false},
		{"cmd, root, from drive D", `cmd /c "echo x > \x"`, `D:\w`, []string{"D:/x"}, false},
		{"cmd, root, UNC folder", `cmd /c "echo x > \x"`, `\\srv\sh\a`, nil, true},
		{"cmd, root, unnameable cd", `cd $v; cmd /c "echo x > \x"`, c, nil, true},
		{"cmd, drive-relative", `cmd /c "echo x > D:x"`, c, nil, true},
		// Exact, as before.
		{"absolute", `Set-Content C:\x y`, c, []string{"C:/x"}, false},
		{"absolute, slashes", `Set-Content C:/x y`, c, []string{"C:/x"}, false},
		{"relative", `Set-Content x y`, c, []string{"C:/proj/x"}, false},
		{"UNC path", `Set-Content \\srv\sh\x y`, c, []string{`//srv/sh/x`}, false},
		{"$null", `"x" > $null`, c, nil, false},
		{"NUL", `"x" > NUL`, c, nil, false},
		{"Out-File NUL", `"x" | Out-File NUL`, c, nil, false},
	} {
		for _, net := range []bool{true, false} {
			mode := "codex"
			if !net {
				mode = "session"
			}
			t.Run(tt.name+"/"+mode, func(t *testing.T) {
				r := ReadPowerShellIn(tt.cmd, tt.cwd, net)
				var got []string
				for _, x := range r.Targets {
					got = append(got, filepath.ToSlash(x.Path))
				}
				if r.Over != tt.over {
					t.Errorf("Over = %v, want %v (targets %v)", r.Over, tt.over, got)
				}
				if tt.over {
					return // what an asked-for command also placed is not the point
				}
				if len(got) != len(tt.want) {
					t.Fatalf("targets %v, want %v", got, tt.want)
				}
				for i := range got {
					if got[i] != tt.want[i] {
						t.Errorf("target %d = %q, want %q", i, got[i], tt.want[i])
					}
				}
			})
		}
	}
}

// A UNC, \\?\ or FileSystem:: location is a provider path: \x is relative to
// the process's folder, not to the share or the drive of the location. Codex
// knows the process's folder; a session does not (D104, D118).
func TestPowerShellRootRelativeProvider(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("reads Windows paths with the host's filepath")
	}
	old := windows
	windows = true
	t.Cleanup(func() { windows = old })
	for _, tt := range []struct {
		name, cmd, cwd, want string
	}{
		{"cd to a UNC folder", `cd \\srv\sh\a; Set-Content \x y`, `C:\proj`, "C:/proj/x"},
		{"pushd to a UNC folder", `pushd \\srv\sh\a; Set-Content /x y`, `C:\proj`, "C:/proj/x"},
		{"FileSystem::", `cd FileSystem::D:\a; Set-Content \x y`, `C:\proj`, "C:/proj/x"},
		{"a qualified FileSystem::", `cd Microsoft.PowerShell.Core\FileSystem::D:\a; Set-Content \x y`, `C:\proj`, "C:/proj/x"},
		{"extended-length prefix", `cd \\?\D:\a; Set-Content \x y`, `C:\proj`, "C:/proj/x"},
		{"a UNC location the hook starts in", `Set-Content \x y`, `\\srv\sh\a`, "//srv/sh/a/x"},
		{"below the process folder", `cd \\srv\sh\a; Set-Content \d\x y`, `C:\proj`, "C:/proj/d/x"},
		{"a drive cd leaves it", `cd FileSystem::D:\a; cd D:\w; Set-Content \x y`, `C:\proj`, "D:/x"},
		{"a UNC cd and back to a drive", `cd \\srv\sh\a; cd D:\w; Set-Content \x y`, `C:\proj`, "D:/x"},
		{"a pushd of a drive, and its popd", `cd FileSystem::D:\a; pushd D:\w; Set-Content \x y`, `C:\proj`, "D:/x"},
		{"a popd back into it", `cd D:\w; pushd FileSystem::D:\a; popd; Set-Content \x y`, `C:\proj`, "D:/x"},
		{"a path from the UNC location is the share's", `Set-Content \\srv\sh\x y`, `\\srv\sh\a`, "//srv/sh/x"},
	} {
		t.Run(tt.name+"/codex", func(t *testing.T) {
			r := ReadPowerShellIn(tt.cmd, tt.cwd, true)
			if r2 := ReadPowerShellIn(tt.cmd, tt.cwd, false); tt.want == "D:/x" && (r2.Over || len(r2.Targets) != 1 || filepath.ToSlash(r2.Targets[0].Path) != "D:/x") {
				t.Errorf("session: %+v, want D:/x", r2)
			}
			if r.Over || len(r.Targets) != 1 || filepath.ToSlash(r.Targets[0].Path) != tt.want {
				t.Errorf("%+v, want %s", r, tt.want)
			}
		})
		if tt.want == "D:/x" || tt.name == "a path from the UNC location is the share's" {
			continue // a drive named by a cd, or an absolute path: exact in a session too
		}
		t.Run(tt.name+"/session", func(t *testing.T) {
			r := ReadPowerShellIn(tt.cmd, tt.cwd, false)
			if !r.Over || !r.NetFolder {
				t.Errorf("%+v, want NetFolder", r)
			}
		})
	}
	// The process's drive is not changed by the folder: \x after a qualified
	// folder that was pushed over is the process's again.
	r0 := ReadPowerShellIn(`cd FileSystem::D:\a; pushd D:\w; popd; Set-Content \x y`, `C:\proj`, true)
	if r0.Over || len(r0.Targets) != 1 || filepath.ToSlash(r0.Targets[0].Path) != "C:/proj/x" {
		t.Errorf("popd into a qualified folder: %+v", r0)
	}
	// C:x is relative to drive C's own last location, not tracked; and a .. does not leave the folder.
	for _, c := range []string{`cd FileSystem::D:\a; Set-Content C:x y`, `cd \\srv\sh\a; Set-Content C:x y`, `cd \\srv\sh\a; Set-Content \..\x y`} {
		for _, net := range []bool{true, false} {
			if r := ReadPowerShellIn(c, `C:\proj`, net); !r.Over {
				t.Errorf("%s (codex=%v): %+v, want Over", c, net, r)
			}
		}
	}
	// A relative path is the location's, as before.
	r := ReadPowerShellIn(`cd \\srv\sh\a; Set-Content x y`, `C:\proj`, false)
	if r.Over || len(r.Targets) != 1 || filepath.ToSlash(r.Targets[0].Path) != "//srv/sh/a/x" {
		t.Errorf("relative after a UNC cd: %+v", r)
	}
}

// What the session asks for it says as it does for any path: a folder an
// earlier call set is SessionSet, and the process's folder is NetFolder.
func TestPowerShellRootRelativeSession(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("reads Windows paths with the host's filepath")
	}
	old := windows
	windows = true
	t.Cleanup(func() { windows = old })
	const c = `C:\proj`
	r := ReadPowerShellIn(`cd $v; Set-Content \x y`, c, false)
	if !r.Over || !r.SessionSet {
		t.Errorf("cd $v, session: %+v, want SessionSet", r)
	}
	r = ReadPowerShellIn(`cd $v; Set-Content \x y`, c, true)
	if !r.Over || r.SessionSet {
		t.Errorf("cd $v, codex: %+v, want a plain Over", r)
	}
	// .NET resolves \x against the process's drive: known to Codex, which
	// starts it in the location, and not to a session (D104).
	w := `[IO.File]::WriteAllText('\x','y')`
	r = ReadPowerShellIn(w, c, true)
	if r.Over || len(r.Targets) != 1 || filepath.ToSlash(r.Targets[0].Path) != "C:/x" {
		t.Errorf(".NET, codex: %+v, want C:/x", r)
	}
	r = ReadPowerShellIn(w, c, false)
	if !r.Over || !r.NetFolder {
		t.Errorf(".NET, session: %+v, want NetFolder", r)
	}
	// Moving the PowerShell location does not move the .NET folder.
	r = ReadPowerShellIn(`cd D:\a; `+w, c, true)
	if r.Over || len(r.Targets) != 1 || filepath.ToSlash(r.Targets[0].Path) != "C:/x" {
		t.Errorf(".NET after cd, codex: %+v, want C:/x", r)
	}
	r = ReadPowerShellIn(`[IO.Directory]::SetCurrentDirectory('D:\a'); `+w, c, true)
	if r.Over || len(r.Targets) != 1 || filepath.ToSlash(r.Targets[0].Path) != "D:/x" {
		t.Errorf(".NET after SetCurrentDirectory, codex: %+v, want D:/x", r)
	}
	r = ReadPowerShellIn(`[IO.File]::WriteAllText('C:x','y')`, c, false)
	if !r.Over {
		t.Errorf(".NET C:x, session: %+v, want Over", r)
	}
}

// pwsh on Linux: / is the root, so /x is exact, and a path through /dev or
// /proc that stele does not place asks (D117, D118).
func TestPowerShellRootRelativeLinux(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("reads Unix paths with the host's filepath")
	}
	old := windows
	windows = false
	t.Cleanup(func() { windows = old })
	const c = "/work/proj"
	for _, tt := range []struct {
		name, cmd string
		want      []string
		over      bool
	}{
		{"/x is exact", `Set-Content /x y`, []string{"/x"}, false},
		{"/tmp/x is exact", `"x" > /tmp/x`, []string{"/tmp/x"}, false},
		{"/dev/../x is /x", `Set-Content /dev/../x y`, []string{"/x"}, false},
		{"\\x is /x", `Set-Content \x y`, []string{"/x"}, false},
		{"relative", `Set-Content x y`, []string{"/work/proj/x"}, false},
		{"/dev/null", `"x" > /dev/null`, nil, false},
		{"/dev/stdout", `"x" > /dev/stdout`, nil, false},
		{"/dev/fd/3", `"x" > /dev/fd/3`, nil, false},
		{"$null", `"x" > $null`, nil, false},
		{"/dev/fd/3/x", `Set-Content /dev/fd/3/x y`, nil, true},
		{"redirect /dev/fd/3/x", `"y" > /dev/fd/3/x`, nil, true},
		{"/dev/fd/3/../../../x is a path", `Set-Content /dev/fd/3/../../../x y`, []string{"/x"}, false},
		{"/dev/foo/x", `Set-Content /dev/foo/x y`, nil, true},
		{"/proc/self/cwd/x", `Set-Content /proc/self/cwd/x y`, nil, true},
		{"/proc/self/root/x", `Add-Content -Path /proc/self/root/x -Value y`, nil, true},
		{"/proc/12/cwd/x", `Out-File -LiteralPath /proc/12/cwd/x`, nil, true},
		{"/proc/self/fd/3/x", `Set-Content /proc/self/fd/3/x y`, nil, true},
		{"backslashes", `Set-Content \proc\self\cwd\x y`, nil, true},
		{"/proc/self/status is not deep", `Set-Content /proc/self/status y`, []string{"/proc/self/status"}, false},
	} {
		for _, net := range []bool{true, false} {
			mode := "codex"
			if !net {
				mode = "session"
			}
			t.Run(tt.name+"/"+mode, func(t *testing.T) {
				r := ReadPowerShellIn(tt.cmd, c, net)
				var got []string
				for _, x := range r.Targets {
					got = append(got, x.Path)
				}
				if r.Over != tt.over {
					t.Errorf("Over = %v, want %v (targets %v)", r.Over, tt.over, got)
				}
				if tt.over {
					return
				}
				if len(got) != len(tt.want) {
					t.Fatalf("targets %v, want %v", got, tt.want)
				}
				for i := range got {
					if got[i] != tt.want[i] {
						t.Errorf("target %d = %q, want %q", i, got[i], tt.want[i])
					}
				}
			})
		}
	}
}
