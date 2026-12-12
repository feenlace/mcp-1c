//go:build !windows

package configure

import (
	"errors"
	"os"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

func detachedProcess() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

func discardInheritedDescriptors() error {
	directory, err := os.Open("/dev/fd")
	if err != nil {
		return err
	}
	files, err := directory.Readdirnames(-1)
	directory.Close()
	if err != nil {
		return err
	}
	for _, file := range files {
		fd, err := strconv.Atoi(file)
		if err != nil || fd < 3 {
			continue
		}
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if errors.Is(err, unix.EBADF) {
			continue
		}
		if err != nil {
			return err
		}
		// Go's own runtime descriptors are opened close-on-exec.
		if flags&unix.FD_CLOEXEC == 0 {
			if err := unix.Close(fd); err != nil {
				return err
			}
		}
	}
	return nil
}
