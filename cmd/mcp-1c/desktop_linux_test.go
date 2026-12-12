//go:build linux && !android

package main

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func TestLinuxDesktopConfigure(t *testing.T) {
	nullRead := openDesktopTestFD(t, os.DevNull, unix.O_RDONLY)
	nullReadWrite := openDesktopTestFD(t, os.DevNull, unix.O_RDWR)
	nullPath := openDesktopTestFD(t, os.DevNull, unix.O_PATH)
	terminal := openDesktopTestFD(t, "/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY)
	if !term.IsTerminal(terminal) {
		t.Fatal("pty master is not a terminal")
	}

	inPipe, outPipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inPipe.Close(); outPipe.Close() })
	errRead, errWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { errRead.Close(); errWrite.Close() })
	in, out, stderr := int(inPipe.Fd()), int(outPipe.Fd()), int(errWrite.Fd())
	t.Setenv("DISPLAY", ":71.0")
	t.Setenv("XDG_SESSION_TYPE", "")
	t.Setenv("WAYLAND_DISPLAY", "")

	for _, tc := range []struct {
		name                string
		argc, in, out, err  int
		thunar, check, want bool
	}{
		{"stock launch", 1, nullRead, out, stderr, true, true, true},
		{"explicit argument", 2, nullRead, out, stderr, true, false, false},
		{"client pipes", 1, in, out, stderr, true, false, false},
		{"terminal", 1, terminal, terminal, terminal, true, false, false},
		{"reopened null", 1, nullReadWrite, out, stderr, true, false, false},
		{"null path handle", 1, nullPath, out, stderr, true, false, false},
		{"read end of output pipe", 1, nullRead, in, stderr, true, false, false},
		{"non-pipe stderr", 1, nullRead, out, nullReadWrite, true, false, false},
		{"direct caller with matching streams", 1, nullRead, out, stderr, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checked := false
			got := linuxDesktopConfigure(tc.argc, tc.in, tc.out, tc.err, func() bool {
				checked = true
				return tc.thunar
			})
			if got != tc.want || checked != tc.check {
				t.Fatalf("desktop mode = %t, parent checked = %t; want %t, %t", got, checked, tc.want, tc.check)
			}
		})
	}

	for _, tc := range []struct {
		name, display, session, wayland string
	}{
		{"no display", "", "", ""},
		{"unknown display", "invalid", "", ""},
		{"Wayland session", ":71.0", "wayland", ""},
		{"XWayland display", ":71.0", "", "wayland-0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DISPLAY", tc.display)
			t.Setenv("XDG_SESSION_TYPE", tc.session)
			t.Setenv("WAYLAND_DISPLAY", tc.wayland)
			if linuxDesktopConfigure(1, nullRead, out, stderr, func() bool {
				t.Fatal("non-X11 launch reached the parent lookup")
				return false
			}) {
				t.Fatal("non-X11 launch selected desktop mode")
			}
		})
	}
}

func TestLinuxDirectThunarParentRejectsOtherProcess(t *testing.T) {
	if directThunarParent() {
		t.Fatal("test runner was accepted as stock Thunar")
	}
}

func TestLinuxProcParentIdentity(t *testing.T) {
	proc := openDesktopTestFD(t, "/proc/self", unix.O_RDONLY|unix.O_DIRECTORY)
	started := procStartAt(proc)
	if started == 0 || !thunarParentIsCurrent(proc, started, started+1) {
		t.Fatal("could not reread start time through the same live proc directory")
	}
	if thunarParentIsCurrent(proc, started, started) || thunarParentIsCurrent(proc, started, started-1) {
		t.Fatal("parent created no earlier than the child was accepted")
	}
	if thunarParentIsCurrent(-1, started, started+1) || thunarParentIsCurrent(proc, started+1, started+2) {
		t.Fatal("unavailable or changed parent was accepted")
	}
}

func TestLinuxProcStartTime(t *testing.T) {
	fields := " " + strings.Repeat("0 ", 18)
	given := uint64(9001)
	live := "23 (name ) with spaces and\na line break) S" + fields + strconv.FormatUint(given, 10)
	if got := procStartTime([]byte(live)); got != given {
		t.Fatalf("start time = %d, want %d", got, given)
	}
	for _, stat := range []string{
		"23 (name) Z" + fields + "9001",
		"23 (name) S" + fields + "bad",
		"23 (name) S 0 0",
		"23 name S" + fields + "9001",
	} {
		if got := procStartTime([]byte(stat)); got != 0 {
			t.Fatalf("start time = %d for unavailable process %q", got, stat)
		}
	}
}

func openDesktopTestFD(t *testing.T, path string, flags int) int {
	t.Helper()
	fd, err := unix.Open(path, flags|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	return fd
}
