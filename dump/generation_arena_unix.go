//go:build darwin || linux

package dump

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func tryGenerationLock(path string) (*os.File, error) {
	const flags = unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
	fd, err := unix.Open(path, flags|unix.O_WRONLY|unix.O_CREAT, 0o666)
	if errors.Is(err, os.ErrPermission) {
		fd, err = unix.Open(path, flags|unix.O_RDONLY, 0)
	}
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("generation lock is not a regular file")
	}
	if err == nil {
		err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if errors.Is(err, unix.EWOULDBLOCK) {
			err = nil
		}
	}
	_ = f.Close()
	return nil, err
}

func legacyGenerationReserves(_, _ string) ([]string, error) { return nil, nil }

func generationPathInfo(path string, ordinaryDirectory bool) (os.FileInfo, error) {
	if ordinaryDirectory {
		return os.Lstat(path)
	}
	return os.Stat(path)
}
