package profile

import (
	"errors"
	"testing"
)

func TestDumpSettingsDoNotMigrateUnchangedEditor(t *testing.T) {
	settingsHome(t)
	ctx := t.Context()
	store := openEditor(t)
	legacy := Defaults()
	legacy.Name, legacy.Base, legacy.Password = "Учебная база", "http://example.test/1c/hs/mcp", "synthetic-password"
	if _, err := store.Save(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordPort(ctx, 18351); err != nil {
		t.Fatal(err)
	}
	if err := store.SelectEPF(ctx, true); err != nil {
		t.Fatal(err)
	}
	trial, err := OpenUnchangedEditor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer trial.Close()
	if got, err := trial.ReadDump(ctx); err != nil || got != (DumpSettings{}) {
		t.Fatalf("unexpected settings in previous schema: %+v, %v", got, err)
	}
	var exists bool
	if err := trial.db.QueryRow("SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE name='dump_settings')").Scan(&exists); err != nil || exists {
		t.Fatalf("read-only trial created a table: %v, %v", exists, err)
	}

	selected := DumpSettings{Path: t.TempDir(), Mode: "offline", CacheRoot: t.TempDir(), DeepScan: 3}
	revision, err := store.SaveDump(ctx, selected)
	if err != nil || revision != 1 {
		t.Fatalf("initial write: %d, %v", revision, err)
	}
	if _, err := trial.SaveDump(ctx, selected); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale writer: %v", err)
	}
	selected.Revision = revision
	if got, err := trial.ReadDump(ctx); err != nil || got != selected {
		t.Fatalf("saved choice: %+v, %v", got, err)
	}
	if got, err := trial.Service(ctx); err != nil || !got.EPF || got.Port != 18351 {
		t.Fatalf("legacy service settings changed: %+v, %v", got, err)
	}
	if got, err := trial.Read(ctx); err != nil || got.Base != legacy.Base || got.Password != legacy.Password {
		t.Fatalf("legacy connection did not survive: %v", err)
	}
}
