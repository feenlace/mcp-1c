//go:build !windows

package profile

import (
	"os"
	"syscall"
)

// The object may change between Lstat and OpenFile. A FIFO cannot stall the editor.
const serviceLogNonblock = syscall.O_NONBLOCK

func (l *ServiceLog) createPending() (*os.File, error) {
	return l.root.OpenFile(serviceLogPending, serviceLogAppend|os.O_CREATE|os.O_EXCL, 0600)
}

func serviceLogDirectoryInfo(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !privateMode(info, true, 1) || !privateACL(path) {
		return nil, errServiceLogOwner
	}
	return info, nil
}

func checkServiceLogDescriptor(f *os.File, directory bool, links int) (os.FileInfo, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !privateMode(info, directory, links) || !serviceLogPrivateACL(f) {
		return nil, errServiceLogOwner
	}
	return info, nil
}
