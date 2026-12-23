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
// The behavior of an elevated process itself is tested in internal/profile.
func TestMain(m *testing.M) {
	if err := useOrdinaryFixtures(); err != nil {
		fmt.Fprintln(os.Stderr, "prepare Windows fixtures:", err)
		os.Exit(1)
	}
	protectTestDir = allowOnlyUser
	os.Exit(m.Run())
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
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT, &token); err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	owner := struct{ sid *windows.SID }{user.User.Sid}
	return windows.SetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&owner)), uint32(unsafe.Sizeof(owner)))
}
