package profile

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

const serviceLogNonblock = 0

func (l *ServiceLog) createPending() (*os.File, error) {
	dir, err := l.root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	info, err := checkServiceLogDescriptor(dir, true, 1)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, l.dir) {
		return nil, errServiceLogOwner
	}
	conn, err := dir.SyscallConn()
	if err != nil {
		return nil, err
	}
	name, err := windows.NewNTUnicodeString(serviceLogPending)
	if err != nil {
		return nil, err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := user.User.Sid.String()
	// An elevated token can default to Administrators as owner even in a private directory.
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	var file windows.Handle
	var createErr error
	err = conn.Control(func(fd uintptr) {
		attributes := windows.OBJECT_ATTRIBUTES{
			Length:             uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{})),
			RootDirectory:      windows.Handle(fd),
			ObjectName:         name,
			Attributes:         windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE,
			SecurityDescriptor: sd,
		}
		access := uint32((windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE) &^ windows.FILE_WRITE_DATA)
		createErr = windows.NtCreateFile(&file, access, &attributes, &windows.IO_STATUS_BLOCK{}, nil,
			windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			windows.FILE_CREATE, windows.FILE_OPEN_REPARSE_POINT|windows.FILE_NON_DIRECTORY_FILE|
				windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_FOR_BACKUP_INTENT, 0, 0)
	})
	if err != nil {
		if file != 0 && file != windows.InvalidHandle {
			_ = windows.CloseHandle(file)
		}
		return nil, err
	}
	if createErr != nil {
		if createErr == windows.STATUS_OBJECT_NAME_COLLISION {
			createErr = os.ErrExist
		}
		return nil, &os.PathError{Op: "createat", Path: serviceLogPending, Err: createErr}
	}
	return os.NewFile(uintptr(file), filepath.Join(l.root.Name(), serviceLogPending)), nil
}

func serviceLogDirectoryInfo(path string) (os.FileInfo, error) {
	h, err := openPrivateHandle(path)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	return checkServiceLogDescriptor(f, true, 1)
}

func checkServiceLogDescriptor(f *os.File, directory bool, links int) (os.FileInfo, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if checkPrivateHandle(windows.Handle(f.Fd()), directory, links) != nil || (!directory && !info.Mode().IsRegular()) {
		return nil, errServiceLogOwner
	}
	return info, nil
}
