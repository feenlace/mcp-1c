package configure

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

type claudeFileMetadata string

func openClaudeParent(path string, _ bool) (*os.File, error) { return openWindowsClientDir(path) }

func openClaudeChild(dir *os.File, name string) (*os.File, error) {
	return openWindowsClientChild(dir, name, clientRead, windows.FILE_OPEN, true)
}

func createClaudeChild(parent *os.File, name string) (*os.File, error) {
	return openWindowsClientChild(parent, name, clientRead, windows.FILE_CREATE, true)
}

func claudeDirectoryIdentity(dir *os.File) (string, error) { return windowsClientID(dir) }

func lockClaudeTarget(t *claudeTarget) (func(), error) {
	lock, err := windowsClientLock(t.identity)
	if err != nil {
		return nil, errClaudeConfigBusy
	}
	return func() { windows.CloseHandle(lock) }, nil
}

func readClaudeFile(dir *os.File, name string, limit int64) (claudeConfigSnapshot, error) {
	file, err := openWindowsClientChild(dir, name, clientRead, windows.FILE_OPEN, false)
	if os.IsNotExist(err) {
		return claudeConfigSnapshot{}, nil
	}
	if err != nil {
		return claudeConfigSnapshot{}, err
	}
	defer file.Close()
	var reader io.Reader = file
	if limit > 0 {
		reader = io.LimitReader(reader, limit+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil || limit > 0 && int64(len(data)) > limit {
		return claudeConfigSnapshot{}, errors.Join(err, os.ErrInvalid)
	}
	id, idErr := windowsClientID(file)
	acl, aclErr := windowsFileOwnerAndDACL(file)
	return claudeConfigSnapshot{data, id, claudeFileMetadata(acl)}, errors.Join(idErr, aclErr)
}

type claudeStage struct {
	file      *os.File
	published bool
}

func stageClaudeFile(dir *os.File, before claudeConfigSnapshot, content []byte) (*claudeStage, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := user.User.Sid.String()
	ownerOnly, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	file, err := openWindowsClientChildWithSecurity(dir, ".mcp-1c-claude-"+rand.Text(), clientRead|windows.GENERIC_WRITE|windows.DELETE|windows.WRITE_DAC,
		windows.FILE_CREATE, false, 0, ownerOnly)
	if err != nil {
		return nil, err
	}
	stage := &claudeStage{file: file}
	if _, err := file.Write(content); err != nil {
		stage.close()
		return nil, err
	}
	if before.id != "" {
		if err := stage.copyACL(before.metadata); err != nil {
			stage.close()
			return nil, err
		}
	}
	if err := file.Sync(); err != nil {
		stage.close()
		return nil, err
	}
	return stage, nil
}

func (stage *claudeStage) copyACL(previous claudeFileMetadata) error {
	descriptor, err := windows.SecurityDescriptorFromString(string(previous))
	if err != nil {
		return err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return err
	}
	flags := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		flags = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	handle := windows.Handle(stage.file.Fd())
	if err := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, flags, nil, nil, dacl, nil); err != nil {
		return err
	}
	result, err := windowsFileOwnerAndDACL(stage.file)
	if err != nil || claudeFileMetadata(result) != previous {
		return errors.Join(os.ErrPermission, err)
	}
	return nil
}

func (stage *claudeStage) close() {
	if !stage.published {
		removeWindowsClientObject(stage.file)
	}
}

func (stage *claudeStage) publish(name string, replace bool) error {
	leaf, err := windows.UTF16FromString(name)
	if err != nil {
		return err
	}
	// A relative rename targets the same pinned parent as the staging file.
	type renameInformation struct {
		ReplaceIfExists uint32
		RootDirectory   windows.Handle
		FileNameLength  uint32
		FileName        [32]uint16
	}
	var info renameInformation
	if replace {
		info.ReplaceIfExists = 1
	}
	info.FileNameLength = uint32((len(leaf) - 1) * 2)
	copy(info.FileName[:], leaf)
	size := uint32(unsafe.Offsetof(info.FileName)) + info.FileNameLength
	err = windows.NtSetInformationFile(windows.Handle(stage.file.Fd()), &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&info)), size, windows.FileRenameInformation)
	if err != nil {
		return err
	}
	stage.published = true
	return stage.file.Close() // Release the stage's write handle before readback.
}
