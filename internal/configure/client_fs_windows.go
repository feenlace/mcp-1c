package configure

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Pin this directory name while a caller addresses it by path or creates a child.
const clientDirectorySharing = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
const clientRead = windows.FILE_GENERIC_READ | windows.READ_CONTROL

func openWindowsClientDir(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, clientRead|windows.FILE_TRAVERSE, clientDirectorySharing, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	var resolved [32768]uint16
	n, err := windows.GetFinalPathNameByHandle(h, &resolved[0], uint32(len(resolved)), 0)
	if err != nil || n >= uint32(len(resolved)) ||
		!strings.EqualFold(windows.UTF16ToString(resolved[:n]), `\\?\`+path) || checkWindowsClientObject(f, true, false) != nil {
		f.Close()
		return nil, os.ErrPermission
	}
	return f, nil
}

func openWindowsClientChild(parent *os.File, name string, access, disposition uint32, directory bool) (*os.File, error) {
	return openWindowsClientChildWithOptions(parent, name, access, disposition, directory, 0)
}

func openWindowsClientChildWithOptions(parent *os.File, name string, access, disposition uint32, directory bool, options uint32) (*os.File, error) {
	return openWindowsClientChildWithSecurity(parent, name, access, disposition, directory, options, nil)
}

func openWindowsClientChildWithSecurity(parent *os.File, name string, access, disposition uint32, directory bool, options uint32, security *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	relative, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{Length: uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{})), RootDirectory: windows.Handle(parent.Fd()),
		ObjectName: relative, SecurityDescriptor: security, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE}
	kind := uint32(windows.FILE_NON_DIRECTORY_FILE)
	sharing := uint32(windows.FILE_SHARE_READ)
	if directory {
		kind = windows.FILE_DIRECTORY_FILE
		access |= windows.FILE_TRAVERSE
		sharing = clientDirectorySharing
	}
	var h windows.Handle
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE, &attrs, &windows.IO_STATUS_BLOCK{}, nil, windows.FILE_ATTRIBUTE_NORMAL,
		sharing, disposition, kind|options|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		switch err {
		case windows.STATUS_OBJECT_NAME_NOT_FOUND, windows.STATUS_OBJECT_PATH_NOT_FOUND:
			err = os.ErrNotExist
		case windows.STATUS_OBJECT_NAME_COLLISION:
			err = os.ErrExist
		}
		return nil, err
	}
	f := os.NewFile(uintptr(h), filepath.Join(parent.Name(), name))
	if err := checkWindowsClientObject(f, directory, false); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func checkWindowsClientObject(f *os.File, directory, inherited bool) error {
	h := windows.Handle(f.Fd())
	var file windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &file) != nil ||
		file.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(file.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory || (!directory && file.NumberOfLinks != 1) {
		return os.ErrPermission
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(tokenUser.User.Sid) {
		return os.ErrPermission
	}
	control, _, err := sd.Control()
	if err != nil || inherited && control&windows.SE_DACL_PROTECTED != 0 {
		return os.ErrPermission
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return os.ErrPermission
	}
	// Resolve the few SIDs allowed to write ordinary user-profile objects.
	const write = windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER |
		windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES | 0x40 // FILE_DELETE_CHILD
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			inherited && ace.Header.AceFlags&windows.INHERITED_ACE == 0 {
			return os.ErrPermission
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.IsValid() {
			return os.ErrPermission
		}
		if ace.Mask&write != 0 && !sid.Equals(owner) && !sid.IsWellKnown(windows.WinLocalSystemSid) &&
			!sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) &&
			!(directory && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 && sid.IsWellKnown(windows.WinCreatorOwnerSid)) {
			return os.ErrPermission
		}
	}
	return nil
}

func windowsClientID(f *os.File) (string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return "", err
	}
	return fmt.Sprintf("%08x:%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), nil
}

func removeWindowsClientObject(f *os.File) error {
	remove := byte(1)
	return errors.Join(windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, &remove, 1), f.Close())
}
