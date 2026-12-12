package installer

import (
	"debug/pe"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func windowsInstallExecutable(explicit string) (string, os.FileInfo, designerPathGuard, error) {
	path := filepath.Join(windowsX86PlatformRoot, windowsFirstInstallPlatformVersion, "bin", "1cv8.exe")
	failure := InvalidFirstInstallInput{"platform", "Не удалось подтвердить полный Конфигуратор 1С 8.3.27.2342 (x86) по этому пути. Укажите полный путь к проверенной установке или установите расширение в Конфигураторе."}
	if explicit != "" && explicit != path {
		selected, err := findInstallPlatform(explicit)
		if err != nil {
			return "", nil, nil, failure
		}
		selected = filepath.Clean(selected)
		registered := registeredWindowsDesigner()
		if !filepath.IsAbs(selected) || !strings.EqualFold(selected, registered) || !directWindowsInstallPath(selected) {
			return "", nil, nil, failure
		}
		info, release, err := holdRegisteredWindowsDesigner(registered, nil)
		if err != nil {
			return "", nil, nil, failure
		}
		defer release()
		if !sameWindowsDesignerSelection(selected, info) {
			return "", nil, nil, failure
		}
		return registered, info, func(cmd *exec.Cmd) (func(), error) {
			if err := setWindowsDesignerLoaderEnvironment(cmd); err != nil {
				return nil, err
			}
			_, release, err := holdRegisteredWindowsDesigner(registered, info)
			return release, err
		}, nil
	}
	if !directWindowsInstallPath(path) {
		return "", nil, nil, failure
	}
	executable, err := os.Open(path)
	if err != nil {
		return "", nil, nil, failure
	}
	defer executable.Close()
	// Stat on the handle pins Windows file identity before the first read.
	info, err := executable.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", nil, nil, failure
	}
	image, err := pe.NewFile(executable)
	if err != nil || image.Machine != pe.IMAGE_FILE_MACHINE_I386 || !qualifiedWindowsInstallVersion(path) {
		return "", nil, nil, failure
	}
	return path, info, nil, nil
}

func qualifiedWindowsInstallVersion(path string) bool {
	var handle windows.Handle
	size, err := windows.GetFileVersionInfoSize(path, &handle)
	if err != nil || size == 0 {
		return false
	}
	resource := make([]byte, size)
	if windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&resource[0])) != nil {
		return false
	}
	var info *windows.VS_FIXEDFILEINFO
	var length uint32
	if windows.VerQueryValue(unsafe.Pointer(&resource[0]), `\`, unsafe.Pointer(&info), &length) != nil ||
		info == nil || length < uint32(unsafe.Sizeof(*info)) || info.Signature != 0xfeef04bd {
		return false
	}
	version := fmt.Sprintf("%d.%d.%d.%d", info.FileVersionMS>>16, info.FileVersionMS&0xffff, info.FileVersionLS>>16, info.FileVersionLS&0xffff)
	return version == windowsFirstInstallPlatformVersion
}
