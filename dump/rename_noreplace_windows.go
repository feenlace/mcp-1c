package dump

import "golang.org/x/sys/windows"

func renameWithoutReplace(from, to string) error {
	source, err := generationWindowsPath(from)
	if err != nil {
		return err
	}
	target, err := generationWindowsPath(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(&source[0], &target[0], 0)
}
