package profile

import (
	"errors"
	"testing"
)

func TestEPFOptionsKeepLegacyServiceAndProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("LOCALAPPDATA", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	store, err := Open(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordPort(t.Context(), 18900); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = OpenUnchangedEditor(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	defaults, err := store.ReadEPFOptions(t.Context())
	if err != nil || defaults != (EPFOptions{Mode: EPFAutomatic}) {
		t.Fatal("existing profile did not preserve the automatic EPF defaults")
	}
	chosen := EPFOptions{Mode: EPFFile, Name: "fixture", Port: 18700, CodeFile: "/synthetic/code", TimeoutSeconds: 2, MaxResponseMiB: 1}
	if revision, err := store.SaveEPFOptions(t.Context(), chosen); err != nil || revision != 1 {
		t.Fatalf("save isolated settings: revision %d, %v", revision, err)
	}
	if _, err := store.SaveEPFOptions(t.Context(), chosen); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale EPF options write: %v", err)
	}
	chosen.Revision = 1
	if got, err := store.ReadEPFOptions(t.Context()); err != nil || got != chosen {
		t.Fatal("could not restore saved EPF settings")
	}
	if service, err := store.Service(t.Context()); err != nil || service.Port != 18900 || service.EPF {
		t.Fatal("saving parameters enabled EPF or changed the existing service port")
	}
	if _, err := store.Read(t.Context()); !errors.Is(err, ErrMissing) {
		t.Fatal("saving parameters created a placeholder HTTP profile")
	}
}
