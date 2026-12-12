//go:build darwin || linux

package profile

import (
	"os"
	"syscall"
)

func CheckOwnedClientDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() ||
		info.Mode().Perm()&022 != 0 || !privateACL(path) {
		return errPrivate
	}
	return nil
}
