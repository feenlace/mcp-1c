package profile

import (
	"os"
	"path/filepath"
	"testing"
)

// On Windows this proves the fix only in an elevated process, where new files
// belong to Administrators by default. The windows-latest runner is elevated.
func TestCreatedSettingsFilesPassTheirOwnPrivacyCheck(t *testing.T) {
	settingsHome(t)
	checkFiles := func(s *Store, written bool) {
		t.Helper()
		for _, name := range []string{databaseName, databaseName + "-wal", databaseName + "-shm"} {
			err := checkPrivate(filepath.Join(s.Directory, name), false)
			// SQLite may postpone its own files, but not beyond the first write.
			if os.IsNotExist(err) && !written && name != databaseName {
				continue
			}
			if err != nil {
				t.Errorf("%s (after a write: %t): %v", name, written, err)
			}
		}
	}
	for range 2 {
		s, err := Open(t.Context(), true)
		if err != nil {
			t.Fatal(err)
		}
		checkFiles(s, false)
		// Closing another window must not make SQLite replace the files.
		other, err := OpenUnchangedEditor(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := other.Close(); err != nil {
			t.Fatal(err)
		}
		if err := s.SetTheme(t.Context(), "dark"); err != nil {
			t.Fatal(err)
		}
		checkFiles(s, true)
		// The second pass opens the lock file left by the first one.
		lock, err := LockInstance(s.Directory)
		if err != nil || lock == nil {
			t.Fatalf("lock: %v", err)
		}
		lock.Close()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
