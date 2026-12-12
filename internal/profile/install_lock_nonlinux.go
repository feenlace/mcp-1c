//go:build !linux

package profile

import "path/filepath"

func installLockDirectory() (string, error) {
	parent, err := accountDataDir()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(parent) {
		return "", errDatabase
	}
	return filepath.Join(parent, ".mcp-1c-installer"), nil
}
