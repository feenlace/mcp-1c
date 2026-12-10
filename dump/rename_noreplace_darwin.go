package dump

import "golang.org/x/sys/unix"

func renameWithoutReplace(from, to string) error {
	return unix.RenamexNp(from, to, unix.RENAME_EXCL)
}
