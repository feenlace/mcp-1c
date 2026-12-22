//go:build !windows

package profile

import (
	"os"
	"os/user"
	"strconv"
	"syscall"
)

func createDirectory(path string) error { return os.Mkdir(path, 0700) }

func createPrivateFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
}

func prepareCompanions(string) error { return nil }

func checkPrivate(path string, directory bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !privateMode(info, directory, 1) || !privateACL(path) {
		return errPrivate
	}
	return nil
}

func privateMode(info os.FileInfo, directory bool, links int) bool {
	stat := info.Sys().(*syscall.Stat_t)
	if int(stat.Uid) != os.Geteuid() {
		return false
	}
	if directory {
		return info.IsDir() && info.Mode().Perm() == 0700
	}
	return info.Mode().IsRegular() && info.Mode().Perm() == 0600 && int(stat.Nlink) == links
}

func tryInstanceLock(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == syscall.EWOULDBLOCK {
		return false, nil
	}
	return err == nil, err
}

// Resolve the effective OS account independently of the caller's HOME.
func accountDataDir() (string, error) {
	account, err := user.LookupId(strconv.Itoa(os.Geteuid()))
	if err != nil {
		return "", err
	}
	return account.HomeDir, nil
}
