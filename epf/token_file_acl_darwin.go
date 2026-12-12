package epf

import (
	"encoding/binary"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Sizes and ACE values from Darwin sys/attr.h and sys/kauth.h.
const (
	attrReferenceHeader = 12
	fileSecurityHeader  = 44
	fileSecurityMagic   = 0x012cc16d
	fileSecurityNoACL   = 0xffffffff
	aclMaxEntries       = 128
	aclEntrySize        = 24
	aceFlagsOffset      = 16
	aceKindMask         = 0xf
	aceDeny             = 2
)

func privateCodeFileACL(fd int) bool {
	attr := unix.Attrlist{Bitmapcount: 5, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	var data [attrReferenceHeader + fileSecurityHeader + aclMaxEntries*aclEntrySize]byte
	_, _, errno := unix.Syscall6(unix.SYS_FGETATTRLIST, uintptr(fd), uintptr(unsafe.Pointer(&attr)),
		uintptr(unsafe.Pointer(&data)), uintptr(len(data)), unix.FSOPT_REPORT_FULLSIZE, 0)
	return errno == 0 && denyOnlyCodeFileACL(data[:])
}

func denyOnlyCodeFileACL(data []byte) bool {
	if len(data) < attrReferenceHeader {
		return false
	}
	size := int64(binary.NativeEndian.Uint32(data[0:4]))
	start := 4 + int64(int32(binary.NativeEndian.Uint32(data[4:8])))
	length := int64(binary.NativeEndian.Uint32(data[8:12]))
	if size < attrReferenceHeader || size > int64(len(data)) {
		return false
	}
	if length == 0 {
		return size == attrReferenceHeader
	}
	if start < attrReferenceHeader || start+length != size || length < fileSecurityHeader {
		return false
	}
	security := data[start:size]
	if binary.NativeEndian.Uint32(security[:4]) != fileSecurityMagic {
		return false
	}
	count := binary.NativeEndian.Uint32(security[36:40])
	if count == fileSecurityNoACL {
		return length == fileSecurityHeader
	}
	if count > aclMaxEntries || length != fileSecurityHeader+int64(count)*aclEntrySize {
		return false
	}
	for at := fileSecurityHeader + aceFlagsOffset; at < len(security); at += aclEntrySize {
		if binary.NativeEndian.Uint32(security[at:at+4])&aceKindMask != aceDeny {
			return false
		}
	}
	return true
}
