package main

import (
	"os"
	"testing"

	"golang.org/x/term"
)

func TestWindowsDesktopConfigure(t *testing.T) {
	const consoleIn, consoleOut, pipe, invalid = 10, 20, 30, -1
	isConsole := func(handle int) bool { return handle == consoleIn || handle == consoleOut }
	for _, tc := range []struct {
		name                string
		argc, stdin, stdout int
		explorer, want      bool
	}{
		{"explorer", 1, consoleIn, consoleOut, true, true},
		{"interactive shell", 1, consoleIn, consoleOut, false, false},
		{"explicit argument", 2, consoleIn, consoleOut, true, false},
		{"piped input", 1, pipe, consoleOut, true, false},
		{"piped output", 1, consoleIn, pipe, true, false},
		{"piped input and output", 1, pipe, pipe, true, false},
		{"invalid input", 1, invalid, consoleOut, true, false},
		{"invalid output", 1, consoleIn, invalid, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkedParent := false
			got := windowsDesktopConfigure(tc.argc, tc.stdin, tc.stdout, isConsole, func() bool {
				checkedParent = true
				return tc.explorer
			})
			if got != tc.want {
				t.Fatalf("desktopConfigure = %v, want %v", got, tc.want)
			}
			if checkedParent != (tc.argc == 1 && isConsole(tc.stdin) && isConsole(tc.stdout)) {
				t.Fatal("parent lookup occurred at the wrong dispatch boundary")
			}
		})
	}
}

func TestWindowsExplorerParentMatches(t *testing.T) {
	const systemDir = `D:\Windows`
	const explorer = systemDir + `\explorer.exe`
	for _, tc := range []struct {
		name, image            string
		parentSession, session uint32
		parentCreated, created uint64
		want                   bool
	}{
		{"stock explorer", `d:\WINDOWS\EXPLORER.EXE`, 4, 4, 10, 20, true},
		{"interactive shell", systemDir + `\System32\cmd.exe`, 4, 4, 10, 20, false},
		{"different explorer image", `D:\Other\explorer.exe`, 4, 4, 10, 20, false},
		{"different session", explorer, 3, 4, 10, 20, false},
		{"noninteractive session", explorer, 0, 0, 10, 20, false},
		{"reused parent PID", explorer, 4, 4, 21, 20, false},
		{"equal creation times", explorer, 4, 4, 20, 20, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := explorerParentMatches(tc.image, systemDir, tc.parentSession, tc.session, tc.parentCreated, tc.created)
			if got != tc.want {
				t.Fatalf("explorerParentMatches = %v, want %v", got, tc.want)
			}
		})
	}
	if directExplorerParent(0) || directExplorerParent(-1) {
		t.Fatal("an unavailable parent PID passed the desktop check")
	}
}

func TestWindowsDesktopRejectsRealNonConsoleHandles(t *testing.T) {
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer out.Close()
	for _, handles := range [][2]int{{int(in.Fd()), int(out.Fd())}, {-1, -1}} {
		if windowsDesktopConfigure(1, handles[0], handles[1], term.IsTerminal, func() bool {
			t.Fatal("non-console handles reached the parent lookup")
			return false
		}) {
			t.Fatal("non-console handles selected desktop mode")
		}
	}
}
