//go:build !windows

package dump

import (
	"errors"
	"os"
)

func renameGenerationForRemoval(source, destination string, _ bool) (bool, error) {
	err := renameWithoutReplace(source, destination)
	if errors.Is(err, os.ErrNotExist) {
		if vacancy := generationVacant(source, destination); vacancy != nil {
			err = vacancy
		}
	}
	return err == nil, err
}

// An open file does not stop a rename outside Windows.
func stageHeldByAnotherProgram(error) bool { return false }

func moveAbandonedGeneration(source, destination string, observed os.FileInfo) (bool, error) {
	info, err := generationDirectoryInfo(source)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !os.SameFile(info, observed) {
		return false, err
	}
	err = renameWithoutReplace(source, destination)
	return err == nil, err
}
