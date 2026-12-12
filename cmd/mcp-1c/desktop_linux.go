//go:build linux && !android

package main

import (
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func desktopConfigure() bool {
	return linuxDesktopConfigure(len(os.Args), unix.Stdin, unix.Stdout, unix.Stderr, directThunarParent)
}

func linuxDesktopConfigure(argc, stdin, stdout, stderr int, thunarParent func() bool) bool {
	if argc != 1 || !localX11Display(os.Getenv("DISPLAY")) ||
		os.Getenv("XDG_SESSION_TYPE") == "wayland" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return false
	}

	// Inspect the original descriptors without reading or changing the client streams.
	var fd, null unix.Stat_t
	return linuxFDMatches(stdin, unix.S_IFCHR, unix.O_RDONLY, &fd) &&
		unix.Stat(os.DevNull, &null) == nil && null.Mode&unix.S_IFMT == unix.S_IFCHR && fd.Rdev == null.Rdev &&
		linuxFDMatches(stdout, unix.S_IFIFO, unix.O_WRONLY, &fd) &&
		linuxFDMatches(stderr, unix.S_IFIFO, unix.O_WRONLY, &fd) &&
		thunarParent()
}

func localX11Display(display string) bool {
	address, ok := strings.CutPrefix(display, ":")
	if !ok {
		return false
	}
	number, screen, hasScreen := strings.Cut(address, ".")
	if _, err := strconv.ParseUint(number, 10, 32); err != nil {
		return false
	}
	if hasScreen {
		_, err := strconv.ParseUint(screen, 10, 32)
		return err == nil
	}
	return true
}

func linuxFDMatches(fd int, fileType uint32, accessMode int, info *unix.Stat_t) bool {
	if unix.Fstat(fd, info) != nil || info.Mode&unix.S_IFMT != fileType {
		return false
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	return err == nil && flags&(unix.O_ACCMODE|unix.O_PATH) == accessMode
}

func directThunarParent() bool {
	ppid := os.Getppid()
	if ppid <= 1 {
		return false
	}
	parent, err := unix.Open("/proc/"+strconv.Itoa(ppid), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(parent)

	started := procStartAt(parent)
	if started == 0 || !stockThunarExecutable(parent) || !procUserIsCurrentUser(parent) {
		return false
	}
	child, err := os.ReadFile("/proc/self/stat")
	// The pinned proc directory keeps the second read tied to the same process.
	return err == nil && thunarParentIsCurrent(parent, started, procStartTime(child)) && os.Getppid() == ppid
}

func stockThunarExecutable(parent int) bool {
	const thunar = "/usr/bin/thunar"
	var target [len(thunar) + 1]byte
	n, err := unix.Readlinkat(parent, "exe", target[:])
	if err != nil || n != len(thunar) || string(target[:n]) != thunar {
		return false
	}
	var image, installed unix.Stat_t
	return unix.Fstatat(parent, "exe", &image, 0) == nil &&
		unix.Stat(thunar, &installed) == nil && image.Dev == installed.Dev && image.Ino == installed.Ino
}

func procUserIsCurrentUser(parent int) bool {
	status, err := readProcFile(parent, "status")
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(string(status), "\n") {
		if uid, ok := strings.CutPrefix(line, "Uid:"); ok {
			ids := strings.Fields(uid)
			return len(ids) == 4 && ids[0] == strconv.Itoa(os.Getuid()) && ids[1] == strconv.Itoa(os.Geteuid())
		}
	}
	return false
}

func thunarParentIsCurrent(parent int, initiallyObserved, childStarted uint64) bool {
	return initiallyObserved != 0 && initiallyObserved < childStarted && procStartAt(parent) == initiallyObserved
}

func procStartAt(dir int) uint64 {
	stat, err := readProcFile(dir, "stat")
	if err != nil {
		return 0
	}
	return procStartTime(stat)
}

func procStartTime(stat []byte) uint64 {
	line := string(stat)
	open := strings.Index(line, " (")
	close := strings.LastIndex(line, ") ")
	if open < 0 || close < open+2 {
		return 0
	}
	// The command name may contain parentheses. Field 22 follows the last ')'.
	fields := strings.Fields(line[close+2:])
	const startTime = 22 - 3
	if len(fields) <= startTime || len(fields[0]) != 1 || strings.ContainsAny(fields[0], "ZXx") {
		return 0
	}
	ticks, err := strconv.ParseUint(fields[startTime], 10, 64)
	if err != nil {
		return 0
	}
	return ticks
}

func readProcFile(dir int, name string) ([]byte, error) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	return io.ReadAll(file)
}
