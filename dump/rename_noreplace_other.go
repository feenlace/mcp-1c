//go:build !darwin && !linux && !windows

package dump

import "errors"

func renameWithoutReplace(_, _ string) error {
	return errors.New("atomic rename without replacement is unavailable on this platform")
}
