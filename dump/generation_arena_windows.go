package dump

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

func tryGenerationLock(path string) (*os.File, error) {
	name, err := generationWindowsPath(path)
	if err != nil {
		return nil, err
	}
	open := func(disposition, access uint32) (windows.Handle, error) {
		return windows.CreateFile(&name[0], access, generationReadShare, nil, disposition,
			windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	}
	handle, err := open(windows.OPEN_EXISTING, windows.GENERIC_READ)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		handle, err = open(windows.CREATE_NEW, windows.GENERIC_READ|windows.GENERIC_WRITE)
		if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			handle, err = open(windows.OPEN_EXISTING, windows.GENERIC_READ)
		}
	}
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(handle), path)
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(handle, &info)
	if err == nil {
		kind, kindErr := windows.GetFileType(handle)
		err = kindErr
		if err == nil && (kind != windows.FILE_TYPE_DISK ||
			info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0) {
			err = fmt.Errorf("generation lock is not a regular file")
		}
	}
	if err == nil {
		var overlapped windows.Overlapped
		err = windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
		if err == nil {
			return f, nil
		}
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			err = nil
		}
	}
	_ = f.Close()
	return nil, err
}

func legacyGenerationReserves(gensDir, sig string) ([]string, error) {
	entries, err := os.ReadDir(gensDir)
	if err != nil {
		return nil, fmt.Errorf("listing generation removal reserves: %w", err)
	}
	prefix := generationReservePrefix + sig + "-"
	var names []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

func generationPathInfo(path string, ordinaryDirectory bool) (os.FileInfo, error) {
	name, err := generationWindowsPath(path)
	if err != nil {
		return nil, err
	}
	flags := uint32(windows.FILE_FLAG_BACKUP_SEMANTICS)
	if ordinaryDirectory {
		flags |= windows.FILE_FLAG_OPEN_REPARSE_POINT
	}
	handle, err := windows.CreateFile(&name[0], 0, generationFullShare, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	if ordinaryDirectory {
		var attrs windows.ByHandleFileInformation
		err := windows.GetFileInformationByHandle(handle, &attrs)
		if err == nil && (attrs.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 ||
			attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0) {
			err = fmt.Errorf("generation path is not an ordinary directory: %s", path)
		}
		if err != nil {
			return nil, errors.Join(err, file.Close())
		}
	}
	info, err := file.Stat()
	return info, errors.Join(err, file.Close())
}
