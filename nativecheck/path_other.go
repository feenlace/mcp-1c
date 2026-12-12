//go:build !windows

package nativecheck

import "path/filepath"

func physicalDirectoryPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
