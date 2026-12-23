package profile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCompanionOfAnotherOwnerIsRefused(t *testing.T) {
	settingsHome(t)
	s, err := Open(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		path := filepath.Join(s.Directory, databaseName+suffix)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION,
			administrators, nil, nil, nil); err != nil {
			t.Skipf("only an elevated process can give a file to Administrators: %v", err)
		}
		if other, err := Open(t.Context(), true); !errors.Is(err, errPrivate) {
			if err == nil {
				other.Close()
			}
			t.Errorf("%s: got %v, want %v", suffix, err, errPrivate)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
