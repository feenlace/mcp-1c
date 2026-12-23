//go:build !darwin && !linux && !windows

package dump

import (
	"errors"
	"os"
)

func tryGenerationLock(string) (*os.File, error) {
	return nil, errors.New("generation arena locking is unavailable on this platform")
}

func legacyGenerationReserves(_, _ string) ([]string, error) { return nil, nil }

func generationPathInfo(path string, ordinaryDirectory bool) (os.FileInfo, error) {
	if ordinaryDirectory {
		return os.Lstat(path)
	}
	return os.Stat(path)
}
