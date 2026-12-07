package dump

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestDumpInfoWindowsSharing(t *testing.T) {
	t.Run("ImportRefusal", func(t *testing.T) {
		cpath, path, standard := dumpInfoSharingFixture(t)
		saved := dumpInfoBytes(t, path)
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		lock, err := windows.CreateFile(name, windows.GENERIC_READ, 0,
			nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if lock != windows.InvalidHandle {
				_ = windows.CloseHandle(lock)
			}
		})

		probe, err := os.Open(path)
		if err == nil {
			_ = probe.Close()
			t.Fatal("the exclusive fixture handle still permits opening the mapping for reading")
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			t.Fatalf("want fixture open sharing violation (32): %v", err)
		}

		standard.Modules = 2
		err = publishDumpInfo(cpath, standard)
		var openErr *os.PathError
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || !strings.Contains(err.Error(), "dump.json import:") ||
			!errors.As(err, &openErr) || openErr.Op != "open" || filepath.Clean(openErr.Path) != filepath.Clean(path) {
			t.Fatalf("want terminal import/open sharing violation (32) at the mapping: %v", err)
		}

		if err := windows.CloseHandle(lock); err != nil {
			t.Fatal(err)
		}
		lock = windows.InvalidHandle
		assertDumpInfoUnchanged(t, path, saved)
		if err := publishDumpInfo(cpath, standard); err != nil {
			t.Fatal(err)
		}
		doc := readSupplementDoc(t, path)
		if string(doc["modules"]) != "2" || string(doc["disk_only"]) != "true" {
			t.Fatal("standard recovery lost the disk extra or did not publish the new module count")
		}
	})

	t.Run("ReplacementRefusal", func(t *testing.T) {
		cpath, path, standard := dumpInfoSharingFixture(t)
		saved := dumpInfoBytes(t, path)
		m, err := openDumpInfoMetadata(cpath, standard.DumpPath)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		file := openDumpInfoReader(t, path)
		field := DumpInfoField{"uncommitted", json.RawMessage("true")}
		for _, change := range []func() error{
			func() error { return m.Update(field) },
			func() error { return m.Remove("disk_only") },
		} {
			requireDumpInfoReplacementRefusal(t, change())
			assertDumpInfoUnchanged(t, path, saved)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := publishDumpInfo(cpath, standard); err != nil {
			t.Fatal(err)
		}
		doc := readSupplementDoc(t, path)
		if string(doc["disk_only"]) != "true" || doc["uncommitted"] != nil {
			t.Fatal("a refused replacement changed retained extras")
		}
		if err := m.Update(field); err != nil {
			t.Fatal(err)
		}
		if err := m.Remove("disk_only"); err != nil {
			t.Fatal(err)
		}
		doc = readSupplementDoc(t, path)
		if string(doc["uncommitted"]) != "true" || doc["disk_only"] != nil {
			t.Fatal("supplement mutations did not recover after the reader closed")
		}
	})

	t.Run("StandardReplacementRefusalRetainsPeerField", func(t *testing.T) {
		cpath, path, standard := dumpInfoSharingFixture(t)
		m, err := openDumpInfoMetadata(cpath, standard.DumpPath)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()

		doc := readSupplementDoc(t, path)
		doc["peer_only"] = json.RawMessage("true")
		peer, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := replaceDumpInfo(cpath, path, peer); err != nil {
			t.Fatal(err)
		}
		file := openDumpInfoReader(t, path)
		standard.Modules = 2
		requireDumpInfoReplacementRefusal(t, publishDumpInfo(cpath, standard))
		assertDumpInfoUnchanged(t, path, peer)

		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := publishDumpInfo(cpath, standard); err != nil {
			t.Fatal(err)
		}
		doc = readSupplementDoc(t, path)
		if string(doc["modules"]) != "2" || string(doc["peer_only"]) != "true" || string(doc["disk_only"]) != "true" {
			t.Fatal("standard recovery lost metadata committed before the refused publication")
		}
	})

	t.Run("ReplacementRetryReadsFreshDocument", func(t *testing.T) {
		cpath, path, standard := dumpInfoSharingFixture(t)
		m, err := openDumpInfoMetadata(cpath, standard.DumpPath)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		doc := readSupplementDoc(t, path)
		doc["modules"] = json.RawMessage("7")
		doc["peer_only"] = json.RawMessage("true")
		peer, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		sibling := filepath.Join(cpath, "peer-dump.json")
		if err := os.WriteFile(sibling, peer, 0o644); err != nil {
			t.Fatal(err)
		}
		file := openDumpInfoReader(t, path)
		observer := &dumpInfoSharingObserver{
			levelRecorder: &levelRecorder{},
			onReplaceBusy: func() error {
				if err := file.Close(); err != nil {
					return err
				}
				return os.Rename(sibling, path)
			},
		}
		previous := slog.Default()
		slog.SetDefault(slog.New(observer))
		defer slog.SetDefault(previous)
		if err := m.Update(DumpInfoField{"local_only", json.RawMessage("true")}); err != nil {
			t.Fatal(err)
		}
		if observer.replacements != 1 || observer.err != nil {
			t.Fatalf("want one actual replacement refusal followed by peer publication: count=%d, error=%v", observer.replacements, observer.err)
		}
		doc = readSupplementDoc(t, path)
		if string(doc["modules"]) != "7" || string(doc["peer_only"]) != "true" || string(doc["local_only"]) != "true" {
			t.Fatal("retried update did not merge its change into the new standard and peer extras")
		}
	})
}

func dumpInfoSharingFixture(t *testing.T) (string, string, dumpInfo) {
	t.Helper()
	cpath, dir := t.TempDir(), t.TempDir()
	standard := dumpInfo{Schema: 1, DumpPath: dir, Modules: 1, BuiltAt: time.Now().Format(time.RFC3339), Platform: "windows"}
	if err := publishDumpInfo(cpath, standard); err != nil {
		t.Fatal(err)
	}
	m, err := openDumpInfoMetadata(cpath, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.Update(DumpInfoField{"disk_only", json.RawMessage("true")}); err != nil {
		t.Fatal(err)
	}
	return cpath, filepath.Join(cpath, "dump.json"), standard
}

func dumpInfoBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func requireDumpInfoReplacementRefusal(t *testing.T, err error) {
	t.Helper()
	if (!errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION)) ||
		!strings.Contains(err.Error(), "dump.json replace:") {
		t.Fatalf("want terminal replacement conflict (5 or 32): %v", err)
	}
}

func assertDumpInfoUnchanged(t *testing.T, path string, saved []byte) {
	t.Helper()
	if !bytes.Equal(dumpInfoBytes(t, path), saved) {
		t.Fatal("a refused operation changed the live mapping")
	}
	if extras := readSupplementDoc(t, path); string(extras["disk_only"]) != "true" {
		t.Fatal("the previously committed extra is missing")
	}
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".dump-info-*"))
	if err != nil || len(leftovers) != 0 {
		t.Fatalf("temporary mappings leaked: %v, %v", leftovers, err)
	}
}

func openDumpInfoReader(t *testing.T, path string) *os.File {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

type dumpInfoSharingObserver struct {
	*levelRecorder
	onReplaceBusy func() error
	replacements  int
	err           error
}

func (o *dumpInfoSharingObserver) Handle(ctx context.Context, r slog.Record) error {
	if r.Level == slog.LevelInfo && r.Message == "dump: Windows dump.json is busy" {
		var stage string
		var code uint64
		r.Attrs(func(a slog.Attr) bool {
			switch a.Key {
			case "stage":
				stage = a.Value.String()
			case "errno":
				code = a.Value.Uint64()
			}
			return true
		})
		if stage == dumpInfoReplace && (code == uint64(windows.ERROR_SHARING_VIOLATION) || code == uint64(windows.ERROR_ACCESS_DENIED)) {
			o.replacements++
			if o.replacements == 1 {
				o.err = o.onReplaceBusy()
			}
		}
	}
	return o.levelRecorder.Handle(ctx, r)
}
