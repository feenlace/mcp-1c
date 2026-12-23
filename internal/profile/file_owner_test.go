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

// The process stops inside a schema migration, after SQLite has already changed the
// database file. The next start must accept the rollback journal and undo the change.
func TestInterruptedMigrationIsRolledBack(t *testing.T) {
	const interrupted = 3
	if os.Getenv("MCP1C_TEST_INTERRUPT_MIGRATION") != "" {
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
		os.Exit(interrupted)
	}
	settingsHome(t)
	child := exec.Command(os.Args[0], "-test.run=^TestInterruptedMigrationIsRolledBack$")
	child.Env = append(os.Environ(), "MCP1C_TEST_INTERRUPT_MIGRATION=1")
	out, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != interrupted {
		t.Fatalf("child: %v\n%s", err, out)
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
