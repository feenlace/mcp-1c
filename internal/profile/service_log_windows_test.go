package profile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func writeServiceLogFixture(t *testing.T, root *os.Root, name string, data []byte) {
	t.Helper()
	path := filepath.Join(root.Name(), name)
	filename, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")")
	if err != nil {
		t.Fatal(err)
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	h, err := windows.CreateFile(filename, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ,
		&sa, windows.CREATE_NEW, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	assertServiceLogWindowsOwner(t, f, user.User.Sid)
	if _, err := f.Write(data); err != nil {
		t.Fatal(err)
	}
}

func assertServiceLogWindowsOwner(t *testing.T, f *os.File, user *windows.SID) {
	t.Helper()
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(user) {
		t.Fatal("file owner did not match TokenUser")
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("file DACL was not protected")
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		t.Fatal("file DACL did not contain exactly one ACE")
	}
	const fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
		ace.Header.AceFlags != 0 || ace.Mask != fileAllAccess || !(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user) {
		t.Fatal("file DACL did not grant full access only to TokenUser")
	}
}

func TestServiceLogWindowsFileOwnerAndPrivateDACL(t *testing.T) {
	cache, profileDir := serviceLogTestPaths(t)
	l := openTestServiceLog(t, cache, profileDir)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	assertServiceLogWindowsOwner(t, l.file, user.User.Sid)
	appendTestServiceEvent(t, l, ServiceRequest, "form_patterns")
	if err := l.rotate(); err != nil {
		t.Fatal(err)
	}
	assertServiceLogWindowsOwner(t, l.file, user.User.Sid)
	previous, err := l.root.Open(serviceLogPrevious)
	if err != nil {
		t.Fatal(err)
	}
	defer previous.Close()
	assertServiceLogWindowsOwner(t, previous, user.User.Sid)
}

func TestServiceLogWindowsRefusesPendingOwnedByAdministrators(t *testing.T) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	var ownerBuffer [128]uintptr
	size := uint32(unsafe.Sizeof(ownerBuffer))
	if err := windows.GetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&ownerBuffer[0])), size, &size); err != nil {
		t.Fatal(err)
	}
	defaultOwner := *(**windows.SID)(unsafe.Pointer(&ownerBuffer[0]))
	if defaultOwner == nil {
		t.Fatal("TokenOwner was missing")
	}
	if defaultOwner.Equals(user.User.Sid) || !defaultOwner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		t.Skip("requires TokenOwner=Administrators distinct from TokenUser")
	}
	cache, profileDir := serviceLogTestPaths(t)
	l := openTestServiceLog(t, cache, profileDir)
	appendTestServiceEvent(t, l, ServiceRequest, "form_patterns")
	if err := l.root.Rename(serviceLogName, serviceLogPrevious); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(l.root.Name(), serviceLogPending)
	written := []byte(l.header)
	if err := l.root.WriteFile(serviceLogPending, written, 0600); err != nil {
		t.Fatal(err)
	}
	old, oldSD := inspectServiceLogWindowsFixture(t, pending)
	owner, _, err := oldSD.Owner()
	if err != nil || owner == nil || !owner.Equals(defaultOwner) {
		t.Fatal("pending fixture was not owned by the Administrators default owner")
	}
	oldSecurity := oldSD.String()
	if oldSecurity == "" {
		t.Fatal("pending fixture security descriptor could not be read")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l, err = OpenServiceLog(cache, profileDir, []string{"form_patterns"})
	if l != nil {
		defer l.Close()
	}
	if !errors.Is(err, errServiceLogOwner) || l == nil || l.CurrentOpen() {
		t.Fatalf("expected the foreign pending file to block only the current writer: %v", err)
	}
	if history, err := l.Read(true); err != nil || !strings.Contains(history, "form_patterns") {
		t.Fatalf("foreign pending file prevented reading archived history: %v", err)
	}
	current, currentSD := inspectServiceLogWindowsFixture(t, pending)
	if got, err := os.ReadFile(pending); err != nil || !bytes.Equal(got, written) ||
		!os.SameFile(old, current) || oldSecurity != currentSD.String() {
		t.Fatal("refusal altered the pending file contents, identity or security descriptor")
	}
	t.Log("TokenOwner differs from TokenUser and matches the refused pending owner (Administrators)")
}

func inspectServiceLogWindowsFixture(t *testing.T, path string) (os.FileInfo, *windows.SECURITY_DESCRIPTOR) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return info, sd
}
