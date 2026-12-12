package profile

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

func installLockDirectory() (string, error) {
	const parent = "/tmp"
	info, err := os.Stat(parent)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode()&os.ModeSticky == 0 {
		return "", errPrivate
	}
	// Linux users without a local passwd entry must share the same lock regardless of HOME.
	return filepath.Join(parent, "mcp-1c-installer-"+strconv.Itoa(os.Geteuid())), nil
}
