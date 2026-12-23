package profile

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/onec"
)

func settingsHome(t *testing.T) {
	t.Helper()
	useSettingsHome(t, t.TempDir())
}

func useSettingsHome(t *testing.T, root string) {
	t.Helper()
	t.Setenv("HOME", root)
	t.Setenv("LOCALAPPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
}

func openEditor(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenUnchangedEditorRefusesMigration(t *testing.T) {
	settingsHome(t)
	ctx := t.Context()
	if _, err := OpenUnchangedEditor(ctx); !errors.Is(err, ErrMissing) {
		t.Fatalf("missing profile: %v", err)
	}
	store := openEditor(t)
	current, err := OpenUnchangedEditor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	current.Close()
	if _, err := store.db.ExecContext(ctx, "PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenUnchangedEditor(ctx); !errors.Is(err, errSchema) {
		t.Fatalf("old profile should require migration: %v", err)
	}
	var version int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatalf("old profile schema version %d: %v", version, err)
	}
}

func TestProfileSQLite(t *testing.T) {
	settingsHome(t)
	ctx := t.Context()
	if _, err := Open(ctx, false); !errors.Is(err, ErrMissing) {
		t.Fatalf("unconfigured profile: %v", err)
	}
	s := openEditor(t)
	other := openEditor(t)
	var version, mode string
	if err := s.db.QueryRow("SELECT sqlite_version()").Scan(&version); err != nil || version != "3.54.1" {
		t.Fatalf("SQLite version = %q, err=%v", version, err)
	}
	if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode = %q, err=%v", mode, err)
	}
	p := Connection{TimeoutSeconds: 300, MaxResponseMiB: 128, Name: "Учебная база", Base: "http://example.test/1c", User: "reader", Password: "synthetic-profile-password"}
	if revision, err := s.Save(ctx, p); revision != 1 || err != nil {
		t.Fatalf("initial save: %d %v", revision, err)
	}
	if _, err := other.Save(ctx, p); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate writer: %v", err)
	}
	for _, file := range []string{databaseName, databaseName + "-wal", databaseName + "-shm"} {
		if err := checkPrivate(filepath.Join(s.Directory, file), false); err != nil {
			t.Fatalf("%s is not private: %v", file, err)
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(s.Directory)
		if err != nil || info.Mode().Perm() != 0700 {
			t.Fatalf("settings directory mode: %v", err)
		}
	}

	p.Revision = 1
	if err := s.RecordCheck(ctx, p, Check{Status: "available", Name: "Native configuration"}); err != nil {
		t.Fatal(err)
	}
	p.Name = "Переименованная база"
	if revision, err := other.Save(ctx, p); revision != 2 || err != nil {
		t.Fatalf("new revision: %d, %v", revision, err)
	}
	if err := s.RecordCheck(ctx, p, Check{Status: "available"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale probe: %v", err)
	}
	readonly, err := Open(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer readonly.Close()
	final, err := readonly.Read(ctx)
	if err != nil || final.Revision != 2 || final.Name != p.Name || final.Check.Status != "" || final.Password != p.Password {
		t.Fatal("saved profile did not survive the new reader")
	}
}

func TestOpenReadOnlyDirectoryKeepsProfileScopeAndChecksPrivacy(t *testing.T) {
	settingsHome(t)
	ctx := t.Context()
	s := openEditor(t)
	want := Defaults()
	want.Name = "Сохранённый профиль"
	want.Base = "http://example.test/1c"
	if _, err := s.Save(ctx, want); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}

	settingsHome(t)
	store, err := OpenReadOnlyDirectory(ctx, s.Directory)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	saved, err := store.Read(ctx)
	if err != nil || saved.Name != want.Name || saved.Base != want.Base || store.version != 1 {
		t.Fatal("the explicit directory did not open the selected legacy profile read-only")
	}

	missingDatabase := filepath.Join(t.TempDir(), directoryName())
	if err := createDirectory(missingDatabase); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", directoryName(), filepath.Join(s.Directory, databaseName), filepath.Join(t.TempDir(), directoryName()), missingDatabase} {
		if opened, err := OpenReadOnlyDirectory(ctx, path); err == nil {
			opened.Close()
			t.Fatal("an invalid path or a missing database opened as the selected profile")
		}
	}
	if err := os.Mkdir(filepath.Join(missingDatabase, databaseName), 0700); err != nil {
		t.Fatal(err)
	}
	if opened, err := OpenReadOnlyDirectory(ctx, missingDatabase); !errors.Is(err, errPrivate) {
		if opened != nil {
			opened.Close()
		}
		t.Fatalf("the profile reader accepted a directory in place of its database file: %v", err)
	}
}

func TestProfileBusyAndRetry(t *testing.T) {
	settingsHome(t)
	ctx := t.Context()
	s := openEditor(t)
	other := openEditor(t)
	p := Connection{TimeoutSeconds: 300, MaxResponseMiB: 128, Name: "Учебная база", Base: "http://example.test/1c"}
	held, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		_, err := other.Save(ctx, p)
		done <- err
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("writer did not wait: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := held.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	held, err = s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback()
	start := time.Now()
	p.Revision = 1
	if _, err := other.Save(ctx, p); !errors.Is(err, ErrBusy) || time.Since(start) < 4500*time.Millisecond {
		t.Fatalf("unexpected result under long contention: %v", err)
	}
	if err := held.Rollback(); err != nil {
		t.Fatal(err)
	}
	if rev, err := other.Save(ctx, p); rev != 2 || err != nil {
		t.Fatalf("retry: %d %v", rev, err)
	}
}

func TestProfilePreservesUnusableSettings(t *testing.T) {
	settingsHome(t)
	ctx := t.Context()
	s := openEditor(t)
	raw := "https://synthetic-user:synthetic-url-secret@example.test/1c"
	p := Connection{TimeoutSeconds: 300, MaxResponseMiB: 128, Name: "Учебная база", Base: raw}
	if _, err := s.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	rejected, err := s.Read(ctx)
	if rejected.Base != "" || rejected.Password != "" || !errors.Is(err, onec.ErrPublicationURL) {
		t.Fatal("unusable address escaped validation")
	}
	var unchanged string
	if err := s.db.QueryRowContext(ctx, "SELECT base FROM profile").Scan(&unchanged); err != nil || unchanged != raw {
		t.Fatal("unusable address was changed during read")
	}
	if _, err := s.db.ExecContext(ctx, "PRAGMA user_version=7"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Directory, databaseName)
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), true); !errors.Is(err, errSchema) {
		t.Fatalf("unknown schema: %v", err)
	}
	now, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(old, now) {
		t.Fatal("unknown schema was changed by the editor")
	}
}

func TestServiceEPFSelectionPreservesProfileAndPort(t *testing.T) {
	settingsHome(t)
	s := openEditor(t)
	old := openEditor(t)
	ctx := t.Context()
	if state, err := s.Service(ctx); err != nil || state != (ServiceSettings{}) {
		t.Fatal("an unused HTTP service must allow automatic port allocation")
	}
	if err := s.SelectEPF(ctx, true); err == nil {
		t.Fatal("EPF selected before the existing client port was allocated")
	}
	if err := s.RecordPort(ctx, 24567); err != nil {
		t.Fatal(err)
	}
	p := Defaults()
	p.Name, p.Base, p.User, p.Password, p.UseInMarketplace = "Synthetic", "http://example.test/1c", "reader", "synthetic-password", true
	revision, err := s.SaveFromEditor(ctx, p, "synthetic-entry")
	if err != nil {
		t.Fatal(err)
	}
	p.Revision = revision
	if err := s.RecordCheck(ctx, p, Check{Status: "available", Name: "Synthetic"}); err != nil {
		t.Fatal(err)
	}
	initial, initialEntry, err := s.ReadMarketplace(ctx)
	if err != nil || initialEntry != "synthetic-entry" {
		t.Fatal("could not read the initial Marketplace profile")
	}
	if err := s.SelectEPF(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SelectEPF(ctx, true); err != nil {
		t.Fatal("repeating the desired state failed")
	}
	var port int
	if err := old.db.QueryRow("SELECT mcp_port FROM service WHERE id=1").Scan(&port); err == nil {
		t.Fatal("the old editor could address the former HTTP port table")
	}
	if state, err := old.Service(ctx); err != nil || state != (ServiceSettings{Port: 24567, EPF: true}) {
		t.Fatal("another handle lost the selected EPF source or the original service port")
	}
	if _, err := old.db.Exec("CREATE TABLE service (id INTEGER, mcp_port INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Service(ctx); err == nil || s.SelectEPF(ctx, false) == nil {
		t.Fatal("ambiguous tables permitted the service to choose a source")
	}
	if _, err := old.db.Exec("DROP TABLE service"); err != nil {
		t.Fatal(err)
	}
	if err := s.SelectEPF(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := old.db.QueryRow("SELECT mcp_port FROM service WHERE id=1").Scan(&port); err != nil || port != 24567 {
		t.Fatal("the old editor could not recover its original HTTP port")
	}
	final, finalEntry, err := old.ReadMarketplace(ctx)
	if err != nil || final != initial || finalEntry != initialEntry {
		t.Fatal("EPF source selection altered the HTTP profile, check or Marketplace binding")
	}
	var version int
	if err := old.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 2 {
		t.Fatal("source selection changed the schema version")
	}
}
