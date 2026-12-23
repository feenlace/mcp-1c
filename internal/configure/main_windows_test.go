package configure

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The fixtures stand for files of an ordinary user. An elevated runner would give them
// to Administrators, and its TEMP may use an 8.3 name that the client checks refuse.
// A test of the owner that the client itself sets calls restoreProcessOwner first.
func TestMain(m *testing.M) {
	if err := useOrdinaryFixtures(); err != nil {
		fmt.Fprintln(os.Stderr, "prepare Windows fixtures:", err)
		os.Exit(1)
	}
	protectTestDir = allowOnlyUser
	os.Exit(m.Run())
}

var processOwner *windows.SID

// restoreProcessOwner gives new files of the test the owner they get without TestMain.
func restoreProcessOwner(t *testing.T) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := setTokenOwner(processOwner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := setTokenOwner(user.User.Sid); err != nil {
			t.Error(err)
		}
	})
}

func allowOnlyUser(dir string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

func useOrdinaryFixtures() error {
	temp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return err
	}
	for _, name := range []string{"TMP", "TEMP"} {
		if err := os.Setenv(name, temp); err != nil {
			return err
		}
	}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	var buffer [128]uintptr
	size := uint32(unsafe.Sizeof(buffer))
	if err := windows.GetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&buffer[0])), size, &size); err != nil {
		return err
	}
	if processOwner, err = (*(**windows.SID)(unsafe.Pointer(&buffer[0]))).Copy(); err != nil {
		return err
	}
	return setTokenOwner(user.User.Sid)
}

func setTokenOwner(sid *windows.SID) error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_DEFAULT, &token); err != nil {
		return err
	}
	defer token.Close()
	owner := struct{ sid *windows.SID }{sid}
	return windows.SetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&owner)), uint32(unsafe.Sizeof(owner)))
}
