package configure

import (
	"syscall"

	"golang.org/x/sys/windows"
)

func detachedProcess() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags:    windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_BREAKAWAY_FROM_JOB,
		NoInheritHandles: true,
	}
}

func discardInheritedDescriptors() error { return nil }
