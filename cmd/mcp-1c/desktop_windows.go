package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

func desktopConfigure() bool {
	// Use the original handles without detaching Go's file objects from the poller.
	return windowsDesktopConfigure(len(os.Args), int(windows.Stdin), int(windows.Stdout), term.IsTerminal, func() bool {
		return directExplorerParent(os.Getppid())
	})
}

func windowsDesktopConfigure(argc, stdin, stdout int, isConsole func(int) bool, explorerParent func() bool) bool {
	return argc == 1 && isConsole(stdin) && isConsole(stdout) && explorerParent()
}

func directExplorerParent(parentPID int) bool {
	if parentPID <= 0 {
		return false
	}
	parent, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(parentPID))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(parent)

	var executable [windows.MAX_PATH]uint16
	length := uint32(len(executable))
	if windows.QueryFullProcessImageName(parent, 0, &executable[0], &length) != nil {
		return false
	}
	systemDir, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return false
	}
	var parentSession, session uint32
	if windows.ProcessIdToSessionId(uint32(parentPID), &parentSession) != nil ||
		windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil {
		return false
	}
	parentCreated, err := processCreatedAt(parent)
	if err != nil {
		return false
	}
	created, err := processCreatedAt(windows.CurrentProcess())
	if err != nil || !explorerParentMatches(windows.UTF16ToString(executable[:length]), systemDir, parentSession, session, parentCreated, created) {
		return false
	}
	// Check the same process handle again after resolving the parent PID's session.
	event, err := windows.WaitForSingleObject(parent, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}

func explorerParentMatches(image, systemDir string, parentSession, session uint32, parentCreated, created uint64) bool {
	return strings.EqualFold(image, filepath.Join(systemDir, "explorer.exe")) &&
		session != 0 && parentSession == session && parentCreated < created
}

func processCreatedAt(process windows.Handle) (uint64, error) {
	var created, exited, kernel, user windows.Filetime
	err := windows.GetProcessTimes(process, &created, &exited, &kernel, &user)
	return uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime), err
}
