package profile

import (
	"errors"
	"testing"
)

func TestDiagnosticsSettingsDefaultsAndRevision(t *testing.T) {
	path := t.TempDir()
	t.Setenv("HOME", path)
	t.Setenv("LOCALAPPDATA", path)
	t.Setenv("XDG_CONFIG_HOME", path)
	store, err := Open(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = OpenUnchangedEditor(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	settings, err := store.ReadDiagnostics(t.Context())
	if err != nil || settings != (DiagnosticsSettings{Verbosity: ServiceDefault}) {
		t.Fatalf("default diagnostics state not readable: %v", err)
	}
	settings.Debug, settings.Verbosity = true, ServiceQuiet
	if revision, err := store.SaveDiagnostics(t.Context(), settings); err != nil || revision != 1 {
		t.Fatalf("save diagnostics: revision %d, %v", revision, err)
	}
	if _, err := store.SaveDiagnostics(t.Context(), settings); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale diagnostics write: %v", err)
	}
	settings.Revision = 1
	if got, err := store.ReadDiagnostics(t.Context()); err != nil || got != settings {
		t.Fatalf("accepted diagnostic settings changed: %v", err)
	}
	if legacy, err := store.ReadDump(t.Context()); err != nil || legacy != (DumpSettings{}) {
		t.Fatal("saving diagnostics changed the dump selection")
	}
}
