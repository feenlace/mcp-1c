package profile

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func serviceLogPrivateACL(f *os.File) bool { return CheckClientDescriptorACL(int(f.Fd())) }

func CheckClientDescriptorACL(fd int) bool {
	for _, name := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		if _, err := unix.Fgetxattr(fd, name, nil); !errors.Is(err, unix.ENODATA) && !errors.Is(err, unix.ENOTSUP) {
			return false
		}
	}
	return true
}
