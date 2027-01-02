package dump

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	generationClaimRetries = 4
	generationClaimDelay   = 25 * time.Millisecond
	generationReadShare    = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	generationFullShare    = generationReadShare | windows.FILE_SHARE_DELETE
)

type generationDirectoryID struct {
	volume uint64
	file   [16]byte
}

func (id generationDirectoryID) hasKnownFileID() bool {
	// MS-FSCC reserves zero for unsupported IDs and all ones for nonunique IDs.
	nonunique := [16]byte{
		0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
		0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
	}
	return id.file != [16]byte{} && id.file != nonunique
}

func renameGenerationForRemoval(source, destination string, retry bool) (bool, error) {
	if !retry {
		err := os.Rename(source, destination)
		return err == nil, removalSourceError(source, destination, err)
	}

	sourcePath, identityErr := generationWindowsPath(source)
	var saved windows.Handle
	var original generationDirectoryID
	if identityErr == nil {
		saved, identityErr = openGenerationDirectory(&sourcePath[0], windows.FILE_READ_ATTRIBUTES, generationFullShare)
		if identityErr == nil {
			defer windows.CloseHandle(saved)
			original, identityErr = generationDirectoryIdentity(saved)
		} else if errors.Is(identityErr, os.ErrNotExist) {
			identityErr = errGenerationVacant
		}
	}

	err := os.Rename(source, destination)
	cause := generationClaimBusyCode(err)
	if cause == 0 {
		return err == nil, removalSourceError(source, destination, err)
	}
	slog.Info("reindex: Windows removal claim is busy",
		"gen", filepath.Base(source), "stage", "rename", "errno", uint32(cause))
	if identityErr != nil {
		if identityErr == errGenerationVacant {
			return false, removalSourceError(source, destination, os.ErrNotExist)
		}
		return false, fmt.Errorf("generation directory identity unavailable: %v: %w", identityErr, err)
	}

	target, pathErr := generationWindowsPath(destination)
	if pathErr != nil {
		return false, fmt.Errorf("resolving removal destination: %w", pathErr)
	}
	for range generationClaimRetries {
		time.Sleep(generationClaimDelay)
		if _, statErr := os.Lstat(destination); !os.IsNotExist(statErr) {
			if statErr == nil {
				statErr = os.ErrExist
			}
			return false, fmt.Errorf("removal destination is not available: %w", statErr)
		}
		if checkErr := checkGenerationDirectory(&sourcePath[0], original); checkErr != nil {
			if checkErr == errGenerationVacant {
				checkErr = removalSourceError(source, destination, os.ErrNotExist)
			}
			return false, checkErr
		}
		if allowed, checkErr := canClaimGenerationForRemoval(source); checkErr != nil || !allowed {
			return false, checkErr
		}

		var busy bool
		busy, err = renameGenerationDirectory(&sourcePath[0], target, original)
		if !busy {
			if err == errGenerationVacant {
				err = removalSourceError(source, destination, os.ErrNotExist)
			}
			return err == nil, err
		}
	}
	return false, err
}

func removalSourceError(source, destination string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		if vacancy := generationVacant(source, destination); vacancy != nil {
			return vacancy
		}
	}
	return err
}

func moveAbandonedGeneration(source, destination string, observed os.FileInfo) (bool, error) {
	sourcePath, err := generationWindowsPath(source)
	if err != nil {
		return false, err
	}
	h, err := openGenerationDirectory(&sourcePath[0], windows.FILE_READ_ATTRIBUTES, generationFullShare)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	file := os.NewFile(uintptr(h), source)
	info, statErr := file.Stat()
	id, identityErr := generationDirectoryIdentity(h)
	if err := errors.Join(statErr, identityErr, file.Close()); err != nil {
		return false, err
	}
	if !os.SameFile(observed, info) {
		return false, nil
	}
	target, err := generationWindowsPath(destination)
	if err != nil {
		return false, err
	}
	_, err = renameGenerationDirectory(&sourcePath[0], target, id)
	if err == errGenerationVacant {
		return false, nil
	}
	return err == nil, err
}

func generationClaimBusyCode(err error) windows.Errno {
	var code windows.Errno
	if errors.As(err, &code) && (code == windows.ERROR_ACCESS_DENIED || code == windows.ERROR_SHARING_VIOLATION) {
		return code
	}
	return 0
}

func stageHeldByAnotherProgram(err error) bool { return generationClaimBusyCode(err) != 0 }

func openGenerationDirectory(path *uint16, access, share uint32) (windows.Handle, error) {
	return windows.CreateFile(path, access, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}

func generationDirectoryIdentity(handle windows.Handle) (generationDirectoryID, error) {
	var attrs struct {
		flags      uint32
		reparseTag uint32
	}
	var id generationDirectoryID
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileAttributeTagInfo,
		(*byte)(unsafe.Pointer(&attrs)), uint32(unsafe.Sizeof(attrs))); err != nil {
		return id, fmt.Errorf("reading generation directory attributes: %w", err)
	}
	if attrs.flags&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs.flags&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return id, errors.New("generation directory is not an ordinary directory")
	}
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileIdInfo,
		(*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))); err != nil {
		return id, fmt.Errorf("reading generation directory identity: %w", err)
	}
	if !id.hasKnownFileID() {
		return id, errors.New("generation directory file ID is unsupported or nonunique")
	}
	return id, nil
}

func checkGenerationDirectory(path *uint16, original generationDirectoryID) error {
	handle, err := openGenerationDirectory(path, windows.FILE_READ_ATTRIBUTES, generationFullShare)
	if errors.Is(err, os.ErrNotExist) {
		return errGenerationVacant
	}
	if err != nil {
		return fmt.Errorf("opening generation directory to check its identity: %w", err)
	}
	defer windows.CloseHandle(handle)
	return matchGenerationDirectory(handle, original)
}

func matchGenerationDirectory(handle windows.Handle, original generationDirectoryID) error {
	id, err := generationDirectoryIdentity(handle)
	if err != nil {
		return err
	}
	if id != original {
		return errors.New("generation directory changed before the removal claim")
	}
	return nil
}

func renameGenerationDirectory(source *uint16, target []uint16, original generationDirectoryID) (bool, error) {
	// Exclude other DELETE opens until this single attempt finishes.
	handle, err := openGenerationDirectory(source, windows.FILE_READ_ATTRIBUTES|windows.DELETE, generationReadShare)
	if errors.Is(err, os.ErrNotExist) {
		return false, errGenerationVacant
	}
	if err != nil {
		return generationClaimBusyCode(err) != 0, fmt.Errorf("opening generation removal handle: %w", err)
	}
	defer windows.CloseHandle(handle)
	if err := matchGenerationDirectory(handle, original); err != nil {
		return false, err
	}

	// FILE_RENAME_INFO leaves ReplaceIfExists and RootDirectory zero.
	var layout struct {
		replaceIfExists uint32
		rootDirectory   windows.Handle
		fileNameLength  uint32
		fileName        uint16
	}
	offset := unsafe.Offsetof(layout.fileName)
	buffer := make([]byte, int(offset)+len(target)*2)
	info := unsafe.Pointer(&buffer[0])
	*(*uint32)(unsafe.Add(info, unsafe.Offsetof(layout.fileNameLength))) = uint32((len(target) - 1) * 2)
	copy(unsafe.Slice((*uint16)(unsafe.Add(info, offset)), len(target)), target)
	err = windows.SetFileInformationByHandle(handle, windows.FileRenameInfo, &buffer[0], uint32(len(buffer)))
	if err != nil {
		return generationClaimBusyCode(err) != 0, fmt.Errorf("renaming generation by handle: %w", err)
	}
	return false, nil
}

func generationWindowsPath(path string) ([]uint16, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// Apply the extended prefix only to long ordinary paths, like os.Rename.
	if len(path) >= 248 {
		switch {
		case strings.HasPrefix(path, `\\?\`), strings.HasPrefix(path, `\\.\`), strings.HasPrefix(path, `\??\`):
		case strings.HasPrefix(path, `\\`):
			path = `\\?\UNC\` + path[2:]
		default:
			path = `\\?\` + path
		}
	}
	return windows.UTF16FromString(path)
}
