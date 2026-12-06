//go:build !windows

package dump

import "os"

func renameGenerationForRemoval(source, destination string, _ bool) (bool, error) {
	err := os.Rename(source, destination)
	return err == nil, err
}
