package nativecheck

import (
	"os"

	"golang.org/x/sys/windows"
)

// The normalized GUID path keeps ancestor checks on the physical volume.
// A DOS drive mapping can begin inside a project and hide its real ancestors.
func physicalDirectoryPath(path string) (string, error) {
	directory, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer directory.Close()
	const volumeNameGUID = 0x1
	buffer := make([]uint16, 256)
	for {
		size, err := windows.GetFinalPathNameByHandle(windows.Handle(directory.Fd()), &buffer[0], uint32(len(buffer)), volumeNameGUID)
		if err != nil {
			return "", err
		}
		if size < uint32(len(buffer)) {
			return windows.UTF16ToString(buffer[:size]), nil
		}
		buffer = make([]uint16, size)
	}
}
