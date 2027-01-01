package dump

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtensionSmartSelection(t *testing.T) {
	const file = "Расширения/Addon/CommonModules/Items/Ext/Module.bsl"
	const id = "ext.Addon.ОбщийМодуль.Items.Модуль"
	const content = "ПрефиксМаячок\n"
	p := SearchParams{Namespace: "ext", Query: "рефиксМаячо", Limit: 1}
	for _, tc := range []string{"file", "outside", "live", "added", "reload", "stale", "cancel", "closed"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			writeBSLTB(t, dir, file, content)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			put := func(key string) {
				t.Helper()
				if err := idx.IndexDocWithMeta(key, content, "ОбщийМодуль", "Модуль"); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "live" {
				put(id)
			}
			hits, stats, sel, err := idx.SearchExtensionSmart(p)
			if err != nil || len(hits) != 0 || stats.ScopedModules != 1 || sel.extension == nil || sel.extension.ids[0] != id {
				t.Fatal(stats, err, idx.ModuleNames())
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			called := false
			_, valid, err := idx.scanExtension(ctx, sel, func(line string) (int, int) {
				if called || line != "префиксмаячок" {
					t.Fatal("unexpected line", line)
				}
				called = true
				switch tc {
				case "file":
					writeBSLTB(t, dir, file, "Different text\n")
				case "outside":
					original := filepath.Join(dir, file)
					external := writeBSLTB(t, t.TempDir(), "copy.bsl", content)
					info := statTB(t, original)
					setModTime(t, external, info.ModTime())
					if err := os.Remove(original); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(external, original); err != nil {
						t.Skip(err)
					}
					if stampOf(statTB(t, original)) != stampOf(info) {
						t.Fatal("stamp changed")
					}
				case "live":
					put(id) // Same overlay and bytes, new revision.
				case "added":
					put("ext.Addon.ОбщийМодуль.More.Модуль")
				case "reload":
					writeBSLTB(t, dir, file, "Different text\n")
					if !mustReload(t, idx).Changed {
						t.Fatal("generation unchanged")
					}
				case "stale":
					if sel.notice == nil {
						t.Fatal("no notice")
					}
					sel.notice.status.Store(uint32(SearchStale))
				case "cancel":
					cancel()
				case "closed":
					idx.cancel() // First step in Close. The fixture completes Close once.
				}
				return exactMatcher(p.Query)(line)
			})
			if !called || valid {
				t.Fatalf("unexpected evidence valid=%v, called=%v", valid, called)
			}
			switch tc {
			case "reload", "stale":
				if err != nil || idx.SearchSelectionFreshness(sel) == SearchCurrent {
					t.Fatal(err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case "closed":
				if err == nil {
					t.Fatal("close ignored")
				}
			default:
				if !errors.Is(err, ErrDumpSourceChanged) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestExtensionSmartFilteredScan(t *testing.T) {
	dir := t.TempDir()
	const inside = "Расширения/Me/Documents/Alpha/Ext/ObjectModule.bsl"
	const outside = "Расширения/Me/Documents/Beta/Ext/ManagerModule.bsl"
	const base = "Documents/Buyer/Ext/ObjectModule.bsl"
	writeBSLTB(t, dir, inside, "НачалоСинийЙод\n")
	writeBSLTB(t, dir, outside, "НачалоСинийЙод\n")
	writeBSLTB(t, dir, base, "НачалоСинийЙод\n")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	lockFile(t, filepath.Join(dir, outside))
	lockFile(t, filepath.Join(dir, base))
	check := func(want SmartEmptyEvidence) {
		t.Helper()
		_, st, sel, err := idx.SearchExtensionSmart(SearchParams{Namespace: "ext", Module: "ObjectModule", Query: "ачалосинии\u0306и\u0306о"})
		if err != nil || st.Total != 0 || st.ScopedModules != 1 {
			t.Fatal(st, err)
		}
		got, valid, err := idx.ExtensionSmartEvidence(t.Context(), sel)
		if err != nil || !valid || got != want {
			t.Fatal(got, err)
		}
	}
	check(SmartEmptyEvidence{Literal: true})
	idx.contentMu.RLock()
	n, bad := len(idx.contentByName), len(idx.unreadable)
	idx.contentMu.RUnlock()
	if n != 0 || bad != 0 {
		t.Fatal("populated cache or read outside scope", n, bad)
	}
	path := filepath.Join(dir, inside)
	lockFile(t, path)
	check(SmartEmptyEvidence{Incomplete: true})
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	check(SmartEmptyEvidence{Incomplete: true})
	mustReload(t, idx)
	check(SmartEmptyEvidence{Literal: true})
}

func TestExtensionSmartStaleIncomplete(t *testing.T) {
	for _, status := range []SearchFreshness{SearchRefreshing, SearchStale} {
		dir := t.TempDir()
		for _, mod := range []string{"Alpha", "Beta", "Gamma", "Omega", "Omega2", "Omega3"} {
			writeBSLTB(t, dir, "Расширения/Addon/CommonModules/"+mod+"/Ext/Module.bsl", mod+"Line")
		}
		idx := newReadOnlyGenIndex(t, dir, t.TempDir())
		_, st, sel, err := idx.SearchExtensionSmart(SearchParams{Namespace: "ext", Query: "zz"})
		if err != nil || st.ScopedModules != 6 || sel.notice == nil || sel.extension == nil {
			t.Fatal(st, err)
		}
		if err := os.Remove(sel.extension.sources[0].path); err != nil {
			t.Fatal(err)
		}
		target := filepath.Base(filepath.Dir(filepath.Dir(sel.extension.sources[1].path))) + "Line"
		got, valid, err := idx.scanExtension(t.Context(), sel, func(line string) (int, int) {
			if strings.EqualFold(line, target) {
				sel.notice.status.Store(uint32(status))
				return 0, 1
			}
			return -1, -1
		})
		if err != nil || sel.Freshness() != status || valid || !got.Incomplete || got.Literal {
			t.Errorf("status=%v lost known partial scan or claimed match: %+v %v", status, got, err)
		}
	}
}
