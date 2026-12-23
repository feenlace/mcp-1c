package profile

import (
	"errors"
	"os"
	"os/exec"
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

// interruptedHome names the directory a child process may put its profile in. The
// parent creates interruptedMarker there, so an inherited variable cannot point the
// child to a profile somebody uses.
const (
	interruptedHome   = "MCP1C_TEST_INTERRUPTED_HOME"
	interruptedMarker = "interrupted-migration-test"
	interruptedExit   = 3
)

func interruptedChild(t *testing.T, test, home string) ([]byte, int) {
	t.Helper()
	child := exec.Command(os.Args[0], "-test.run=^"+test+"$")
	child.Env = append(os.Environ(), interruptedHome+"="+home)
	out, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("child: %v\n%s", err, out)
	}
	return out, exit.ExitCode()
}

// The process stops inside a schema migration, after SQLite has already changed the
// database file. The next start must accept the rollback journal and undo the change.
func TestInterruptedMigrationIsRolledBack(t *testing.T) {
	if home, child := os.LookupEnv(interruptedHome); child {
		if _, err := os.Stat(filepath.Join(home, interruptedMarker)); !filepath.IsAbs(home) || err != nil {
			t.Fatalf("%s=%q is not a directory of this test: %v", interruptedHome, home, err)
		}
		useSettingsHome(t, home)
		s, err := Open(t.Context(), true)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetTheme(t.Context(), "dark"); err != nil {
			t.Fatal(err)
		}
		conn, err := s.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, query := range []string{
			"PRAGMA journal_mode = DELETE",
			"DROP TABLE service",
			"ALTER TABLE profile DROP COLUMN timeout_seconds",
			"ALTER TABLE profile DROP COLUMN max_response_mib",
			"PRAGMA user_version = 1",
			"PRAGMA cache_size = 1", // write changed pages before the commit
			"BEGIN IMMEDIATE",
			"UPDATE preferences SET theme = 'light'",
			`CREATE TABLE unfinished AS WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 200)
				SELECT i, randomblob(4000) AS data FROM n`,
		} {
			if _, err := conn.ExecContext(t.Context(), query); err != nil {
				t.Fatalf("%s: %v", query, err)
			}
		}
		os.Exit(interruptedExit)
	}
	home := t.TempDir()
	useSettingsHome(t, home)
	if err := os.WriteFile(filepath.Join(home, interruptedMarker), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if out, code := interruptedChild(t, t.Name(), home); code != interruptedExit {
		t.Fatalf("child exited with %d\n%s", code, out)
	}
	dir, err := Directory(false)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, databaseName+"-journal")); err != nil || info.Size() == 0 {
		t.Fatalf("the interrupted migration left no journal: %v", err)
	}
	s := openEditor(t)
	if theme, err := s.Theme(t.Context()); err != nil || theme != "dark" {
		t.Errorf("theme %q, want the one saved before the migration: %v", theme, err)
	}
	var version, unfinished int
	if err := s.db.QueryRow(`SELECT user_version, (SELECT count(*) FROM sqlite_schema WHERE name='unfinished')
		FROM pragma_user_version`).Scan(&version, &unfinished); err != nil || version != 2 || unfinished != 0 {
		t.Errorf("schema version %d, unfinished tables %d: %v", version, unfinished, err)
	}
}

// Without a directory prepared by the parent the child stops before it opens a profile.
func TestInterruptedMigrationNeedsItsOwnDirectory(t *testing.T) {
	settingsHome(t)
	unmarked := t.TempDir()
	for _, home := range []string{"1", unmarked} {
		if out, code := interruptedChild(t, "TestInterruptedMigrationIsRolledBack", home); code == interruptedExit {
			t.Errorf("%q: the child interrupted a migration\n%s", home, out)
		}
		if _, err := Directory(false); !errors.Is(err, ErrMissing) {
			t.Errorf("%q: the child created a profile: %v", home, err)
		}
	}
	useSettingsHome(t, unmarked)
	if _, err := Directory(false); !errors.Is(err, ErrMissing) {
		t.Errorf("unmarked directory: the child created a profile: %v", err)
	}
}
