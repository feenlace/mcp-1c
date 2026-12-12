package profile

import (
	"os"
	"path/filepath"
	"syscall"
)

// LockShortcutUpdate gives manual launches shared admission around a native update.
func LockShortcutUpdate(dir string, shared bool) (*os.File, error) {
	if err := checkPrivate(dir, true); err != nil {
		return nil, err
	}
	mode := syscall.LOCK_EX
	if shared {
		mode = syscall.LOCK_SH
	}
	file, failure := lockFile(filepath.Join(dir, "shortcut-update.lock"), func(f *os.File) (bool, error) {
		err := syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB)
		if err == syscall.EWOULDBLOCK {
			return false, nil
		}
		return err == nil, err
	})
	if failure != nil {
		return nil, failure.settingsErr
	}
	return file, nil
}
