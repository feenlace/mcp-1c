package profile

import (
	"encoding/binary"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

func serviceLogPrivateACL(f *os.File) bool { return CheckClientDescriptorACL(int(f.Fd())) }

func privateACL(path string) bool {
	name, err := unix.BytePtrFromString(path)
	if err != nil {
		return false
	}
	attr := unix.Attrlist{Bitmapcount: 5, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	// The fixed reply is a length followed by attrreference_t (offset and length).
	var buf [64]byte
	_, _, errno := unix.Syscall6(unix.SYS_GETATTRLIST, uintptr(unsafe.Pointer(name)),
		uintptr(unsafe.Pointer(&attr)), uintptr(unsafe.Pointer(&buf)), uintptr(len(buf)), unix.FSOPT_NOFOLLOW, 0)
	return errno == 0 && noExtendedACL(buf[:])
}

// CheckClientDescriptorACL verifies that a client registration object has no extended ACL.
func CheckClientDescriptorACL(fd int) bool {
	attr := unix.Attrlist{Bitmapcount: 5, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	var buf [64]byte
	_, _, errno := unix.Syscall6(unix.SYS_FGETATTRLIST, uintptr(fd), uintptr(unsafe.Pointer(&attr)),
		uintptr(unsafe.Pointer(&buf)), uintptr(len(buf)), 0, 0)
	return errno == 0 && noExtendedACL(buf[:])
}

func noExtendedACL(buf []byte) bool {
	return binary.NativeEndian.Uint32(buf[:4]) >= 12 && binary.NativeEndian.Uint32(buf[8:12]) == 0
}
