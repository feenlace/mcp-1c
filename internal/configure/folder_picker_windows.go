package configure

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	folderOle32            = windows.NewLazySystemDLL("ole32.dll")
	folderUser32           = windows.NewLazySystemDLL("user32.dll")
	folderCoCreateInstance = folderOle32.NewProc("CoCreateInstance")
	folderGetWindowStation = folderUser32.NewProc("GetProcessWindowStation")
	folderGetObjectInfo    = folderUser32.NewProc("GetUserObjectInformationW")
	clsidFileOpenDialog    = windows.GUID{Data1: 0xdc1c5a9c, Data2: 0xe88a, Data3: 0x4dde, Data4: [8]byte{0xa5, 0xa1, 0x60, 0xf8, 0x2a, 0x20, 0xae, 0xf7}}
	clsidFileSaveDialog    = windows.GUID{Data1: 0xc0b4e2f3, Data2: 0xba21, Data3: 0x4773, Data4: [8]byte{0x8d, 0xba, 0x33, 0x5e, 0xc9, 0x46, 0xeb, 0x8b}}
	iidFileDialog          = windows.GUID{Data1: 0x42f85136, Data2: 0xdb7e, Data3: 0x439c, Data4: [8]byte{0x85, 0xf1, 0xe4, 0x07, 0x5d, 0x13, 0x5f, 0xc8}}
)

const (
	clsctxInprocServer    = 1
	fosOverwritePrompt    = 0x2
	fosPickFolders        = 0x20
	fosForceFilesystem    = 0x40
	fosNoReadonlyReturn   = 0x8000
	fosNoTestFileCreate   = 0x10000
	fosNoDereferenceLinks = 0x100000
	sigdnFileSysPath      = 0x80058000
	hresultCancelled      = 0x80070000 | uint32(windows.ERROR_CANCELLED)
	uoiFlags              = 1
	wsfVisible            = 1
)

// Prefixes of the Windows SDK vtables, including their inherited entries.
type fileDialog struct {
	vtbl *struct {
		_                      [2]uintptr // QueryInterface and AddRef
		release, show          uintptr
		setFileTypes           uintptr
		_                      [4]uintptr // file type index, Advise and Unadvise
		setOptions, getOptions uintptr
		_                      [9]uintptr // folders, filename and dialog labels
		getResult              uintptr
	}
}

type folderShellItem struct {
	vtbl *struct {
		_              [2]uintptr // QueryInterface and AddRef
		release        uintptr
		_              [2]uintptr // BindToHandler and GetParent
		getDisplayName uintptr
	}
}

func nativePicker(ctx context.Context, mode pickerMode) (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", errFolderUnavailable
	}
	args := []string{"configure", FolderPickerChildArg}
	if mode != pickFolder {
		args = append(args, string(mode))
	}
	child := exec.CommandContext(ctx, executable, args...)
	child.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return folderCommandOutput(child, 0)
}

// RunFolderPickerChild is the fixed private mode for the blocking Windows dialog.
func RunFolderPickerChild(output io.Writer, args []string) error {
	mode := pickFolder
	if len(args) != 0 {
		mode = pickerMode(args[0])
		if len(args) != 1 || mode != pickExecutable && mode != pickXML && mode != pickFileName {
			return errFolderUnavailable
		}
	}
	path, err := selectWindowsPath(mode)
	if errors.Is(err, errFolderCancelled) {
		path, err = "cancelled", nil
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(output, path)
	return err
}

func interactiveWindowStation() bool {
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil || session == 0 {
		return false
	}
	station, _, _ := folderGetWindowStation.Call()
	var flags struct {
		inherit, reserved int32
		flags             uint32
	}
	var written uint32
	if station == 0 {
		return false
	}
	result, _, _ := folderGetObjectInfo.Call(station, uoiFlags, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags), uintptr(unsafe.Pointer(&written)))
	return result != 0 && flags.flags&wsfVisible != 0
}

func selectWindowsPath(mode pickerMode) (string, error) {
	if !interactiveWindowStation() {
		return "", errFolderUnavailable
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// S_FALSE also initializes COM for this call and requires CoUninitialize.
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(1) {
		return "", errFolderUnavailable
	}
	defer windows.CoUninitialize()

	clsid := &clsidFileOpenDialog
	if mode == pickFileName {
		clsid = &clsidFileSaveDialog
	}
	var dialog *fileDialog
	status, _, _ := folderCoCreateInstance.Call(uintptr(unsafe.Pointer(clsid)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidFileDialog)), uintptr(unsafe.Pointer(&dialog)))
	if failedFolderHRESULT(status) || dialog == nil {
		return "", errFolderUnavailable
	}
	defer syscall.SyscallN(dialog.vtbl.release, uintptr(unsafe.Pointer(dialog)))
	var options uint32
	status, _, _ = syscall.SyscallN(dialog.vtbl.getOptions, uintptr(unsafe.Pointer(dialog)), uintptr(unsafe.Pointer(&options)))
	if failedFolderHRESULT(status) {
		return "", errFolderUnavailable
	}
	options |= fosForceFilesystem
	switch mode {
	case pickFolder:
		options |= fosPickFolders
	case pickXML:
		options |= fosNoDereferenceLinks
	case pickFileName:
		// The application checks write access only when the user applies the path.
		options = options&^(fosOverwritePrompt|fosNoReadonlyReturn) | fosNoTestFileCreate
	}
	status, _, _ = syscall.SyscallN(dialog.vtbl.setOptions, uintptr(unsafe.Pointer(dialog)), uintptr(options))
	if failedFolderHRESULT(status) {
		return "", errFolderUnavailable
	}
	if mode == pickExecutable || mode == pickXML {
		label, pattern := "Исполняемые файлы (*.exe)", "*.exe"
		if mode == pickXML {
			label, pattern = "XML-файлы (*.xml)", "*.xml"
		}
		filter := struct{ name, pattern *uint16 }{
			windows.StringToUTF16Ptr(label), windows.StringToUTF16Ptr(pattern),
		}
		status, _, _ = syscall.SyscallN(dialog.vtbl.setFileTypes, uintptr(unsafe.Pointer(dialog)), 1, uintptr(unsafe.Pointer(&filter)))
		if failedFolderHRESULT(status) {
			return "", errFolderUnavailable
		}
	}
	status, _, _ = syscall.SyscallN(dialog.vtbl.show, uintptr(unsafe.Pointer(dialog)), 0)
	if uint32(status) == hresultCancelled {
		return "", errFolderCancelled
	}
	if failedFolderHRESULT(status) {
		return "", errFolderUnavailable
	}

	var item *folderShellItem
	status, _, _ = syscall.SyscallN(dialog.vtbl.getResult, uintptr(unsafe.Pointer(dialog)), uintptr(unsafe.Pointer(&item)))
	if failedFolderHRESULT(status) || item == nil {
		return "", errFolderUnavailable
	}
	defer syscall.SyscallN(item.vtbl.release, uintptr(unsafe.Pointer(item)))
	var nativePath *uint16
	status, _, _ = syscall.SyscallN(item.vtbl.getDisplayName, uintptr(unsafe.Pointer(item)), sigdnFileSysPath, uintptr(unsafe.Pointer(&nativePath)))
	if failedFolderHRESULT(status) || nativePath == nil {
		return "", errFolderUnavailable
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(nativePath))
	path := windows.UTF16PtrToString(nativePath)
	// Reject an unpaired UTF-16 surrogate rather than silently replacing it.
	for i, unit := range utf16.Encode([]rune(path)) {
		original := *(*uint16)(unsafe.Add(unsafe.Pointer(nativePath), 2*i))
		if unit != original {
			return "", errFolderUnavailable
		}
	}
	return path, nil
}

func failedFolderHRESULT(code uintptr) bool { return int32(code) < 0 }
